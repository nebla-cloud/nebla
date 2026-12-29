// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package osimages_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

var newSum = strings.Repeat("ef56", 32)

// listServer serves a signed list over TLS; handle may answer any request first.
type listServer struct {
	mu        sync.Mutex
	url, sig  string
	body      []byte
	requests  []*http.Request
	client    *http.Client
	handle    func(w http.ResponseWriter, r *http.Request) bool
	closeDown func()
}

func newListServer(t *testing.T) *listServer {
	l := &listServer{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.requests = append(l.requests, r.Clone(context.Background()))
		switch {
		case l.handle != nil && l.handle(w, r):
		case r.URL.Path == "/os.json" && l.body != nil:
			_, _ = w.Write(l.body)
		case r.URL.Path == "/os.json.sig" && l.body != nil:
			fmt.Fprintln(w, l.sig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	l.url, l.client, l.closeDown = srv.URL+"/os.json", srv.Client(), srv.Close
	return l
}

func (l *listServer) publish(body []byte) { l.body, l.sig = body, osimages.Sign(testPriv, body) }

func (l *listServer) seen() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.requests)
}

// checker is e's service with its list at l; l's client also reaches the plain upstream.
func (e *env) checker(l *listServer) *osimages.Service {
	return osimages.New(osimages.Options{SQL: e.sql, Ent: e.ent, Catalog: e.cat, Entries: e.up.entries, HTTP: l.client,
		ListURL: l.url, Keys: []ed25519.PublicKey{testPub}, Jobs: e.jobs, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func check(t *testing.T, svc *osimages.Service) osimages.Source {
	t.Helper()
	require.NoError(t, osimages.NewCheckWorker(svc).Work(context.Background(),
		&river.Job[osimages.CheckArgs]{JobRow: &rivertype.JobRow{}}))
	src, err := svc.Source(context.Background())
	require.NoError(t, err)
	require.NotNil(t, src.CheckedAt)
	require.WithinDuration(t, time.Now(), *src.CheckedAt, time.Minute)
	return src
}

// readyRow enables key and marks its row ready with the given checksum.
func (e *env) readyRow(key string, loc int64, sum string) int64 {
	e.t.Helper()
	_, err := e.svc.Enable(context.Background(), key, loc)
	require.NoError(e.t, err)
	id := e.rows(key, loc)[0].ID
	e.markReady(id, 7000+int(id), "aa")
	require.NoError(e.t, e.ent.CatalogBuild.UpdateOneID(id).SetChecksum(sum).Exec(context.Background()))
	return id
}

func updateAvailable(t *testing.T, svc *osimages.Service, key string, loc int64) bool {
	t.Helper()
	list, err := svc.List(context.Background())
	require.NoError(t, err)
	return locState(t, list, key, loc).UpdateAvailable
}

func (e *env) requireUnchecked(id int64) {
	e.t.Helper()
	r := e.ent.CatalogBuild.GetX(context.Background(), id)
	require.Nil(e.t, r.AvailableFile)
	require.Nil(e.t, r.AvailableChecksum)
	require.Nil(e.t, r.CheckedAt)
}

func TestCheckFindsUpdate(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc, other := e.location("eu-1", "ceph", "imp"), e.location("eu-2", "ceph", "imp")
	e.offline()
	id := e.readyRow("debian-13", loc, debianSum)
	e.readyRow("debian-13", other, newSum)
	e.setSum("debian", newSum)

	svc := e.checker(newListServer(t))
	require.Empty(t, check(t, svc).Error)

	r := e.ent.CatalogBuild.GetX(ctx, id)
	require.Equal(t, "debian.qcow2", *r.AvailableFile)
	require.Equal(t, newSum, *r.AvailableChecksum)
	require.Equal(t, debianSum, *r.Checksum)
	require.Equal(t, catalogbuild.StatusReady, r.Status)
	require.True(t, updateAvailable(t, svc, "debian-13", loc))
	require.False(t, updateAvailable(t, svc, "debian-13", other))
	require.Empty(t, e.jobArgs(osimages.KindBuild)[2:], "the check never starts a build")

	require.NoError(t, e.ent.CatalogBuild.UpdateOneID(id).SetStatus(catalogbuild.StatusFailed).Exec(ctx))
	require.False(t, updateAvailable(t, svc, "debian-13", loc))
}

func TestCheckClearsWhenCurrent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	id := e.readyRow("debian-13", loc, debianSum)
	require.NoError(t, e.ent.CatalogBuild.UpdateOneID(id).SetAvailableFile("old").SetAvailableChecksum("old").Exec(ctx))

	check(t, e.checker(newListServer(t)))

	r := e.ent.CatalogBuild.GetX(ctx, id)
	require.Nil(t, r.AvailableFile)
	require.Nil(t, r.AvailableChecksum)
	require.NotNil(t, r.CheckedAt)
}

func TestCheckSkipsRetired(t *testing.T) {
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	id := e.readyRow("debian-13", loc, "stale")
	e.up.entries[0].Retired = true

	require.Empty(t, check(t, e.checker(newListServer(t))).Error)
	e.requireUnchecked(id)
}

func TestUpdateClearsFlag(t *testing.T) {
	ctx := context.Background()
	e := runEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	e.enable("debian-13", loc)
	svc := e.checker(newListServer(t))

	e.setSum("debian", newSum)
	check(t, svc)
	require.True(t, updateAvailable(t, svc, "debian-13", loc))
	e.refresh("debian-13", loc)
	r := e.rows("debian-13", loc)[0]
	require.Equal(t, newSum, *r.Checksum)
	require.Nil(t, r.AvailableFile)
	require.Nil(t, r.AvailableChecksum)

	e.setSum("debian", debianSum)
	check(t, svc)
	require.True(t, updateAvailable(t, svc, "debian-13", loc))
	// The distro goes back before the update, so the build ends already current.
	e.setSum("debian", newSum)
	e.refresh("debian-13", loc)
	require.False(t, updateAvailable(t, svc, "debian-13", loc))
	r = e.ent.CatalogBuild.GetX(ctx, r.ID)
	require.Nil(t, r.AvailableFile)
	require.Nil(t, r.AvailableChecksum)
}

func TestCheckRacesBuild(t *testing.T) {
	for name, change := range map[string]func(e *env, id int64) error{
		"rebuilt": func(e *env, id int64) error {
			return e.ent.CatalogBuild.UpdateOneID(id).SetChecksum("rebuilt").Exec(context.Background())
		},
		"building": func(e *env, id int64) error {
			return e.ent.CatalogBuild.UpdateOneID(id).SetStatus(catalogbuild.StatusBuilding).Exec(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			loc := e.location("eu-1", "ceph", "imp")
			e.offline()
			id := e.readyRow("debian-13", loc, "stale")
			// The distro request happens between the check's read and write of the row.
			distro := newListServer(t)
			distro.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if err := change(e, id); err != nil {
					t.Error(err)
				}
				fmt.Fprintf(w, "%s  debian.qcow2\n", newSum)
				return true
			}
			e.up.entries[0].Dirs = []string{strings.TrimSuffix(distro.url, "os.json")}

			check(t, e.checker(distro))
			require.Equal(t, 1, distro.seen())
			e.requireUnchecked(id)
		})
	}
}

func TestCheckOneDistroDown(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	down := e.readyRow("debian-13", loc, "stale")
	up := e.readyRow("alma-10", loc, "stale")
	distro := newListServer(t)
	distro.handle = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	e.up.entries[0].Dirs = []string{strings.TrimSuffix(distro.url, "os.json")}

	src := check(t, e.checker(distro))
	require.Equal(t, "could not check Debian 13 for updates", src.Error)
	e.requireUnchecked(down)
	require.Equal(t, almaSum, *e.ent.CatalogBuild.GetX(ctx, up).AvailableChecksum)
}

func TestCheckListDown(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	id := e.readyRow("debian-13", loc, "stale")
	l := newListServer(t)
	svc := e.checker(l)
	l.closeDown()

	require.Equal(t, "could not reach the OS list", check(t, svc).Error)
	require.Equal(t, debianSum, *e.ent.CatalogBuild.GetX(ctx, id).AvailableChecksum)
	list, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
}

func TestCheckUsesTheNewList(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	id := e.readyRow("debian-13", loc, debianSum)
	l := newListServer(t)
	dir := strings.TrimSuffix(l.url, "os.json")
	l.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/SUMS" {
			return false
		}
		fmt.Fprintf(w, "%s  x.qcow2\n", newSum)
		return true
	}
	l.publish(rawList(t, 10, listEntry("debian-13", "dirs", []string{dir}), listEntry("alma-10")))
	svc := e.checker(l)

	require.Empty(t, check(t, svc).Error)
	src, err := svc.Source(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(10), src.Serial)
	require.Equal(t, "x.qcow2", *e.ent.CatalogBuild.GetX(ctx, id).AvailableFile)
}

func TestCheckRejectsList(t *testing.T) {
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	const unreadable = "the OS list could not be read"
	for _, c := range []struct {
		name, want string
		publish    func(t *testing.T, l *listServer)
	}{
		{"foreign key", "the OS list has a bad signature", func(t *testing.T, l *listServer) {
			l.body = successor(t, 10)
			l.sig = osimages.Sign(otherPriv, l.body)
		}},
		{"not JSON", unreadable, func(t *testing.T, l *listServer) { l.publish([]byte("{")) }},
		{"over 1 MiB", unreadable, func(t *testing.T, l *listServer) { l.publish([]byte(strings.Repeat(" ", 1<<20+1))) }},
		{"ahead of the clock", "the OS list is dated in the future; check this server's clock", func(t *testing.T, l *listServer) {
			l.publish(successor(t, time.Now().Add(48*time.Hour).Unix()))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			l := newListServer(t)
			c.publish(t, l)
			require.Equal(t, c.want, check(t, e.checker(l)).Error)
			require.Empty(t, e.stored())
		})
	}
}

// A cache can serve the old signature with a new list just after a publish.
func TestCheckFetchesAMismatchedPairAgain(t *testing.T) {
	for name, c := range map[string]struct {
		stale int
		want  string
	}{
		"once":   {stale: 1},
		"always": {stale: 99, want: "the OS list has a bad signature"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			l := newListServer(t)
			l.publish(successor(t, 10))
			old := osimages.Sign(testPriv, successor(t, 9))
			served := 0
			l.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/os.json.sig" || served >= c.stale {
					return false
				}
				served++
				fmt.Fprintln(w, old)
				return true
			}

			require.Equal(t, c.want, check(t, e.checker(l)).Error)
			require.Len(t, l.requests, 5, "two tries for the OS list and one for the app list")
			require.Equal(t, c.want == "", e.stored() != "")
		})
	}
}

func TestCheckRefusesAReplacedKey(t *testing.T) {
	e := newEnv(t)
	l := newListServer(t)
	svc := e.checker(l)
	osimages.SetKeys(svc, testPub, sparePub)
	l.body = successor(t, 10)
	l.sig = osimages.Sign(sparePriv, l.body)
	require.Empty(t, check(t, svc).Error)

	l.publish(successor(t, 20))
	require.Equal(t, "the OS list is signed with a key that has been replaced", check(t, svc).Error)
}

func TestCheckStaysOnHTTPS(t *testing.T) {
	e := newEnv(t)
	var plain sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { plain.Store(r.URL.Path, true) }))
	t.Cleanup(srv.Close)
	l := newListServer(t)
	l.handle = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, srv.URL+r.URL.Path, http.StatusFound)
		return true
	}

	require.Equal(t, "could not reach the OS list", check(t, e.checker(l)).Error)
	_, reached := plain.Load("/os.json")
	require.False(t, reached)
}

func TestCheckOffline(t *testing.T) {
	e := newEnv(t)
	e.offline()
	l := newListServer(t)
	l.publish(successor(t, 10))

	require.Empty(t, check(t, e.checker(l)).Error)
	require.Zero(t, l.seen())
	require.Empty(t, e.stored())
}

// Turning the list off mid-check must not leave that check's list error behind.
func TestCheckTurnedOffWhileRunning(t *testing.T) {
	e := newEnv(t)
	l := newListServer(t)
	l.handle = func(w http.ResponseWriter, _ *http.Request) bool {
		e.offline()
		w.WriteHeader(http.StatusBadGateway)
		return true
	}

	require.Empty(t, check(t, e.checker(l)).Error)
	require.Equal(t, 2, l.seen(), "each list once")
}

func TestCheckSendsNothing(t *testing.T) {
	e := newEnv(t)
	l := newListServer(t)
	l.publish(successor(t, 10))

	require.Empty(t, check(t, e.checker(l)).Error)
	require.Len(t, l.requests, 3)
	for _, r := range l.requests {
		require.Empty(t, r.URL.RawQuery)
		require.Equal(t, "Go-http-client/1.1", r.UserAgent())
		for k, v := range r.Header {
			require.NotContains(t, strings.ToLower(k+strings.Join(v, "")), "nebla")
		}
	}
}

func TestCheckNowTwice(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	src, err := e.svc.Source(ctx)
	require.NoError(t, err)
	require.False(t, src.Checking)

	require.NoError(t, e.svc.CheckNow(ctx))
	require.NoError(t, e.svc.CheckNow(ctx))
	require.Len(t, e.jobArgs(osimages.KindCheck), 1)
	require.Equal(t, 2, e.ent.AuditEntry.Query().Where(auditentry.Event(string(audit.OSCatalogCheck))).CountX(ctx))
	src, err = e.svc.Source(ctx)
	require.NoError(t, err)
	require.True(t, src.Checking)

	svc := osimages.New(osimages.Options{SQL: e.sql, Ent: e.ent, Catalog: e.cat})
	requireCode(t, svc.CheckNow(ctx), http.StatusServiceUnavailable, "service_unavailable")
}

// badlySigned publishes a list the check must reject.
func (l *listServer) badlySigned(t *testing.T) {
	l.publish(successor(t, 10))
	l.sig = "bm90IGl0"
}

func work(ctx context.Context, svc *osimages.Service) error {
	return osimages.NewCheckWorker(svc).Work(ctx, &river.Job[osimages.CheckArgs]{JobRow: &rivertype.JobRow{}})
}

func TestCheckKeepsListErrorWhenTemplatesFail(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		publish func(t *testing.T, l *listServer)
		want    string
	}{
		"list failed": {func(t *testing.T, l *listServer) { l.badlySigned(t) }, "the OS list has a bad signature"},
		"list fine":   {func(t *testing.T, l *listServer) { l.publish(successor(t, 10)) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			l := newListServer(t)
			c.publish(t, l)
			boom := errors.New("boom")
			e.ent.CatalogBuild.Intercept(ent.InterceptFunc(func(ent.Querier) ent.Querier {
				return ent.QuerierFunc(func(context.Context, ent.Query) (ent.Value, error) { return nil, boom })
			}))
			svc := e.checker(l)

			require.ErrorIs(t, work(ctx, svc), boom)
			src, err := svc.Source(ctx)
			require.NoError(t, err)
			require.Equal(t, c.want, src.Error)
			// Without a failure to report, an unfinished check isn't recorded as one that went well.
			require.Equal(t, c.want != "", src.CheckedAt != nil)
		})
	}
}

func TestCheckRowUpdateFails(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	first := e.readyRow("debian-13", loc, "stale")
	next := e.readyRow("alma-10", loc, "stale")
	e.setSum("debian", newSum)
	e.ent.CatalogBuild.Use(func(m ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mu ent.Mutation) (ent.Value, error) {
			if v, _ := mu.(*ent.CatalogBuildMutation).AvailableChecksum(); v == newSum {
				return nil, errors.New("boom")
			}
			return m.Mutate(ctx, mu)
		})
	})

	require.Equal(t, "could not check Debian 13 for updates", check(t, e.checker(newListServer(t))).Error)
	e.requireUnchecked(first)
	require.Equal(t, almaSum, *e.ent.CatalogBuild.GetX(ctx, next).AvailableChecksum)
}

func TestCheckStopped(t *testing.T) {
	for name, c := range map[string]struct {
		context func() (context.Context, context.CancelFunc)
		stored  string
	}{
		"deadline": {func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 2*time.Second)
		}, "could not check Debian 13 for updates"},
		"cancelled": {func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			loc := e.location("eu-1", "ceph", "imp")
			e.offline()
			e.readyRow("debian-13", loc, "stale")
			ctx, cancel := c.context()
			defer cancel()
			distro := newListServer(t)
			distro.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if c.stored == "" {
					cancel()
				}
				<-r.Context().Done()
				return true
			}
			e.up.entries[0].Dirs = []string{strings.TrimSuffix(distro.url, "os.json")}
			svc := e.checker(distro)

			err := work(ctx, svc)
			src, serr := svc.Source(context.Background())
			require.NoError(t, serr)
			require.Equal(t, c.stored, src.Error)
			if c.stored == "" {
				require.ErrorIs(t, err, context.Canceled)
				require.Nil(t, src.CheckedAt)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, src.CheckedAt)
		})
	}
}

func TestCheckStorageError(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_, err := e.sql.ExecContext(ctx, `
		create function refuse() returns trigger language plpgsql as $$ begin raise exception 'disk full'; end $$;
		create trigger refuse before insert on settings for each row when (new.key = 'os_catalog_list') execute function refuse()`)
	require.NoError(t, err)
	l := newListServer(t)
	l.publish(successor(t, 10))
	svc := e.checker(l)

	require.ErrorContains(t, work(ctx, svc), "disk full")
	src, err := svc.Source(ctx)
	require.NoError(t, err)
	require.Empty(t, src.Error)
	require.Nil(t, src.CheckedAt)
}

func TestCheckLogsDownloadCause(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(l *listServer)
		want    []string
	}{
		"list": {func(l *listServer) { l.closeDown() }, []string{"file=list", "connection refused"}},
		"signature": {func(l *listServer) {
			l.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/os.json.sig" {
					panic(http.ErrAbortHandler)
				}
				return false
			}
		}, []string{"file=signature", "EOF"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			l := newListServer(t)
			l.publish(successor(t, 10))
			svc := e.checker(l)
			var log bytes.Buffer
			osimages.SetLogger(svc, slog.New(slog.NewTextHandler(&log, nil)))
			c.breakIt(l)

			require.Equal(t, "could not reach the OS list", check(t, svc).Error)
			for _, want := range c.want {
				require.Contains(t, log.String(), want)
			}
		})
	}
}

func TestCheckLogsDistroCause(t *testing.T) {
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	e.readyRow("debian-13", loc, "stale")
	distro := newListServer(t)
	e.up.entries[0].Dirs = []string{strings.TrimSuffix(distro.url, "os.json")}
	svc := e.checker(distro)
	var log bytes.Buffer
	osimages.SetLogger(svc, slog.New(slog.NewTextHandler(&log, nil)))
	distro.closeDown()

	require.Equal(t, "could not check Debian 13 for updates", check(t, svc).Error)
	require.Contains(t, log.String(), "connection refused")
}

func TestCheckDistroHangs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	e.offline()
	hung := e.readyRow("debian-13", loc, "stale")
	next := e.readyRow("alma-10", loc, "stale")
	distro := newListServer(t)
	distro.handle = func(_ http.ResponseWriter, r *http.Request) bool {
		<-r.Context().Done()
		return true
	}
	e.up.entries[0].Dirs = []string{strings.TrimSuffix(distro.url, "os.json")}
	t.Cleanup(osimages.SetRequestTimeout(time.Second))

	require.Equal(t, "could not check Debian 13 for updates", check(t, e.checker(distro)).Error)
	e.requireUnchecked(hung)
	require.Equal(t, almaSum, *e.ent.CatalogBuild.GetX(ctx, next).AvailableChecksum)
}

func TestCPUChangeIsAnUpdate(t *testing.T) {
	e := runEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	requireReady(t, e.enable("alma-10", loc)[0])
	require.False(t, updateAvailable(t, e.svc, "alma-10", loc))

	// No check has run and the distro is down, so only the list in use says so.
	i := slices.IndexFunc(e.up.entries, func(en osimages.Entry) bool { return en.Key == "alma-10" })
	dirs := e.up.entries[i].Dirs
	e.up.entries[i].Dirs = []string{"http://127.0.0.1:1/"}
	e.setCPU("alma-10", "x86-64-v2")
	require.True(t, updateAvailable(t, e.svc, "alma-10", loc))
	e.up.entries[i].Dirs = dirs

	r := e.refresh("alma-10", loc)[0]
	requireReady(t, r)
	require.False(t, updateAvailable(t, e.svc, "alma-10", loc))

	e.setCPU("alma-10", "x86-64-v3")
	require.True(t, updateAvailable(t, e.svc, "alma-10", loc))
	require.Len(t, e.jobArgs(osimages.KindBuild), 2, "a CPU change never starts a build")
	e.up.entries[i].Retired = true
	require.False(t, updateAvailable(t, e.svc, "alma-10", loc))
}
