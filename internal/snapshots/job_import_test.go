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

package snapshots_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

const gib = int64(1) << 30

// qcowHeader builds an 80-byte qcow2 header followed by pad bytes.
func qcowHeader(version uint32, backingOff uint64, incompat uint64, pad int) []byte {
	b := make([]byte, 80+pad)
	copy(b, "QFI\xfb")
	binary.BigEndian.PutUint32(b[4:], version)
	binary.BigEndian.PutUint64(b[8:], backingOff)
	binary.BigEndian.PutUint64(b[72:], incompat)
	return b
}

// qcow2 is a body the fake accepts as a qcow2 image.
func qcow2(n int) []byte {
	b := make([]byte, n)
	copy(b, "QFI\xfb")
	return b
}

// serveBytes serves body with its Content-Length; hits counts the requests.
func serveBytes(t *testing.T, body []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	})
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

// importSetup gives both nodes an import storage and lets the job reach the loopback test server.
func (e *env) importSetup(t *testing.T) {
	t.Helper()
	for _, n := range []string{"pve1", "pve2"} {
		e.App.PVE.AddStorage(n, "local", []string{"iso", "import"}, false)
	}
	require.NoError(t, e.settings.SetString(context.Background(), settings.KeyImageImports, "any"))
}

func importJobEnv(t *testing.T) *env {
	t.Helper()
	e := importEnv(t)
	e.importSetup(t)
	return e
}

// start queues an import of url as a qcow2 image.
func (e *env) start(t *testing.T, url string, mod ...func(*snapshots.ImportInput)) (snapshots.Snapshot, actions.Action) {
	t.Helper()
	in := snapshots.ImportInput{URL: url, Location: "eu-1", Name: "imported", Format: "qcow2"}
	for _, m := range mod {
		m(&in)
	}
	snap, act, err := e.svc.Import(context.Background(), e.Project, in)
	require.NoError(t, err)
	return snap, act
}

// importOpts are worker options that set the virtual size of the uploaded image once it is uploaded, then call extra.
func (e *env) importOpts(t *testing.T, snapID, virt int64, extra func(step int)) snapshots.WorkerOptions {
	t.Helper()
	o := e.opts(nil)
	o.Box, o.Settings = e.box, e.settings
	return snapshots.SetAfterStep(o, func(n int) {
		if n == 2 {
			row := e.App.Ent.Snapshot.GetX(context.Background(), snapID)
			e.App.PVE.SetImportVirtualSize(*row.ImportVolid, virt)
		}
		if extra != nil {
			extra(n)
		}
	})
}

// runImport works the action's job, attempt by attempt, until the action is finished.
func (e *env) runImport(t *testing.T, o snapshots.WorkerOptions, actionID int64) actions.Action {
	t.Helper()
	for attempt := 1; attempt <= servers.MaxAttempts; attempt++ {
		_ = e.work(context.Background(), t, o, actionID, attempt)
		if a := e.action(t, actionID); a.Finished != nil {
			return a
		}
	}
	t.Fatalf("action %d still running after %d attempts", actionID, servers.MaxAttempts)
	return actions.Action{}
}

// volumes lists the import volumes left on the nodes.
func (e *env) importVolumes(t *testing.T) []string {
	t.Helper()
	pc, err := e.App.Catalog.ProxmoxFor(context.Background(), e.Location)
	require.NoError(t, err)
	var out []string
	for _, n := range []string{"pve1", "pve2"} {
		items, err := pc.StorageContent(context.Background(), n, "local", 0)
		require.NoError(t, err)
		for _, it := range items {
			out = append(out, it.Volid)
		}
	}
	return out
}

// requireForgotten asserts no import volume is left and the row's URL and volume id are NULL.
func (e *env) requireForgotten(t *testing.T, id int64) {
	t.Helper()
	require.Empty(t, e.importVolumes(t), "no import volume")
	ok, err := e.App.Ent.Snapshot.Query().Where(snapshot.ID(id), snapshot.ImportURLIsNil(), snapshot.ImportVolidIsNil()).Exist(context.Background())
	require.NoError(t, err)
	require.True(t, ok, "import_url and import_volid are NULL")
}

// requireClean is requireForgotten and no VM either.
func (e *env) requireClean(t *testing.T, id int64) {
	t.Helper()
	require.Empty(t, e.templates(t, id), "no VM")
	e.requireForgotten(t, id)
}

func (e *env) requireImportFailed(t *testing.T, a actions.Action, snapID int64, code string) {
	t.Helper()
	require.Equal(t, actions.StatusError, a.Status)
	require.NotNil(t, a.Error)
	require.Equal(t, code, a.Error.Code, "%+v", a.Error)
	row := e.App.Ent.Snapshot.GetX(context.Background(), snapID)
	require.Equal(t, snapshot.StatusError, row.Status)
	require.Zero(t, row.SizeGB, "no GB reserved")
	e.requireClean(t, snapID)
}

func TestImportJobHappyPath(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	body := qcow2(4096)
	srv := serveBytes(t, body, nil)
	sum := sha256.Sum256(body)
	snap, act := e.start(t, srv.URL+"/disk.qcow2", func(in *snapshots.ImportInput) { in.Checksum = "sha256:" + hex.EncodeToString(sum[:]) })
	rec := &recorder{}
	// The fake reports sizes in whole MiB, so one MiB over 10 GiB stands for "just over".
	o := e.importOpts(t, snap.ID, 10*gib+(1<<20), nil)
	o.Bus = rec

	a := e.runImport(t, o, act.ID)
	require.Equal(t, actions.StatusSuccess, a.Status, "%+v", a.Error)
	require.Equal(t, 100, a.Progress)
	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Equal(t, snapshot.StatusAvailable, row.Status)
	require.Equal(t, 11, row.SizeGB, "virtual size rounded up")
	require.Equal(t, "scsi0", row.BootKey)
	require.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), row.ImportChecksum)
	require.Equal(t, "pve1", *row.ImportNode)
	require.Equal(t, "", row.Node, "shared disk storage")
	e.requireForgotten(t, snap.ID)

	require.Len(t, e.templates(t, snap.ID), 1)
	n, gb := e.usage(t)
	require.Equal(t, 1, n)
	require.Equal(t, 11, gb)
	evs := rec.all()
	require.Len(t, evs, 1)
	require.Equal(t, ext.SnapshotCreated, evs[0].Kind)

	// A server builds from the imported image.
	_, _, err := e.servers().Create(ctx, e.Project, servers.CreateInput{Name: "web", ServerType: "small", Snapshot: "imported",
		IPv4: servers.IPChoice{New: true}, StartAfter: true})
	require.NoError(t, err)
	create, err := e.App.Ent.Action.Query().Where(action.Command("create_server")).Only(ctx)
	require.NoError(t, err)
	sid := create.Resources[0].ID
	w := servers.NewCreateServerWorker(servers.WorkerOptions{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog, Logger: quiet()})
	require.NoError(t, w.Work(ctx, &river.Job[servers.CreateServerArgs]{
		JobRow: &rivertype.JobRow{ID: 1, Attempt: 1, MaxAttempts: servers.MaxAttempts + 2},
		Args:   servers.CreateServerArgs{ServerID: sid, ActionID: create.ID, StartAfter: true}}))
	e.requireServer(t, sid, 100+int(sid), servers.StatusRunning)
}

func TestImportJobChecksumAlgorithms(t *testing.T) {
	ctx := context.Background()
	body := qcow2(2048)
	sum512 := sha512.Sum512(body)
	sum256 := sha256.Sum256(body)
	for name, c := range map[string]struct{ given, want string }{
		"none given: sha256": {"", "sha256:" + hex.EncodeToString(sum256[:])},
		"sha512":             {"sha512:" + hex.EncodeToString(sum512[:]), "sha512:" + hex.EncodeToString(sum512[:])},
	} {
		t.Run(name, func(t *testing.T) {
			e := importJobEnv(t)
			srv := serveBytes(t, body, nil)
			snap, act := e.start(t, srv.URL+"/d.qcow2", func(in *snapshots.ImportInput) { in.Checksum = c.given })
			a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
			require.Equal(t, actions.StatusSuccess, a.Status, "%+v", a.Error)
			require.Equal(t, c.want, e.App.Ent.Snapshot.GetX(ctx, snap.ID).ImportChecksum)
		})
	}
}

func TestImportJobChecksumMismatch(t *testing.T) {
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2", func(in *snapshots.ImportInput) { in.Checksum = "sha256:" + strings.Repeat("0", 64) })
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "checksum_mismatch")
}

func TestImportJobSourceStatus(t *testing.T) {
	t.Run("404 is permanent", func(t *testing.T) {
		e := importJobEnv(t)
		var hits atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); http.NotFound(w, nil) })
		snap, act := e.start(t, srv.URL+"/missing.qcow2")
		a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
		e.requireImportFailed(t, a, snap.ID, "download_failed")
		require.EqualValues(t, 1, hits.Load(), "no retry")
		require.Contains(t, a.Error.Detail, "the server answered 404")
		require.Equal(t, "Couldn't download the image. Check the URL, then try again.", a.Error.Message)
	})
	t.Run("503 then 200 succeeds on the retry", func(t *testing.T) {
		e := importJobEnv(t)
		body := qcow2(2048)
		var hits atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			if hits.Add(1) == 1 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body)
		})
		snap, act := e.start(t, srv.URL+"/d.qcow2")
		o := e.importOpts(t, snap.ID, gib, nil)
		require.Error(t, e.work(context.Background(), t, o, act.ID, 1))
		require.Equal(t, actions.StatusRunning, e.action(t, act.ID).Status, "left for the retry")
		require.NoError(t, e.work(context.Background(), t, o, act.ID, 2))
		require.Equal(t, actions.StatusSuccess, e.action(t, act.ID).Status)
	})
	t.Run("503 forever ends as download_failed", func(t *testing.T) {
		e := importJobEnv(t)
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) })
		snap, act := e.start(t, srv.URL+"/d.qcow2")
		a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
		e.requireImportFailed(t, a, snap.ID, "download_failed")
	})
}

func TestImportJobTruncatedBody(t *testing.T) {
	e := importJobEnv(t)
	var hits atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write(qcow2(500))
		// The handler returns short: the server closes the connection.
	})
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "download_failed")
	require.EqualValues(t, servers.MaxAttempts, hits.Load(), "a broken transfer restarts from zero")
}

func TestImportJobUnknownLength(t *testing.T) {
	e := importJobEnv(t)
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(qcow2(100))
		w.(http.Flusher).Flush() // chunked: no Content-Length
		_, _ = w.Write(qcow2(100))
	})
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "download_failed")
	require.Contains(t, a.Error.Detail, "The server didn't say how big the file is.")
}

func TestImportJobNotAnImage(t *testing.T) {
	e := importJobEnv(t)
	srv := serveBytes(t, []byte(strings.Repeat("not a disk image ", 100)), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "image_invalid")
	require.Equal(t, "The file isn't a valid disk image in the chosen format.", a.Error.Message)
	require.Equal(t, 1, e.App.Ent.Snapshot.Query().CountX(context.Background()), "the row stays for the member to read")
}

func TestImportJobRefusesFilesThatReferenceOtherFiles(t *testing.T) {
	cases := map[string]struct {
		format, file string
		body         []byte
		detail       string
	}{
		"qcow2 backing file":  {"qcow2", "d.qcow2", qcowHeader(3, 512, 0, 4096), "backing file"},
		"qcow2 external data": {"qcow2", "d.qcow2", qcowHeader(3, 0, 1<<2, 4096), "external data file"},
		"vmdk flat extent":    {"vmdk", "d.vmdk", vmdkImage(1, 20, descriptor("monolithicFlat", `RW 2048 FLAT "/etc/shadow" 0`), 4096), "single sparse file"},
		"vmdk text":           {"vmdk", "d.vmdk", []byte(descriptor("monolithicFlat", `RW 2048 FLAT "/etc/shadow" 0`)), "The file isn't a vmdk image."},
		"qcow2 as vmdk":       {"vmdk", "d.vmdk", qcowHeader(3, 0, 0, 4096), "The file isn't a vmdk image."},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := importJobEnv(t)
			var hits atomic.Int32
			srv := serveBytes(t, c.body, &hits)
			snap, act := e.start(t, srv.URL+"/"+c.file, func(in *snapshots.ImportInput) { in.Format = c.format })
			a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
			e.requireImportFailed(t, a, snap.ID, "image_invalid")
			require.Contains(t, a.Error.Detail, c.detail)
			require.EqualValues(t, 1, hits.Load(), "a refused image isn't downloaded again")
		})
	}
}

func TestImportJobNoOnlineNodeIsRetried(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	e.App.Ent.Node.Update().SetStatus("offline").ExecX(ctx)

	err := e.work(ctx, t, e.importOpts(t, snap.ID, gib, nil), act.ID, 1)
	require.Error(t, err)
	var cancel *rivertype.JobCancelError
	require.NotErrorAs(t, err, &cancel, "a node coming back is worth another attempt")
	require.Nil(t, e.action(t, act.ID).Finished)

	e.App.Ent.Node.Update().SetStatus("online").ExecX(ctx)
	require.NoError(t, e.work(ctx, t, e.importOpts(t, snap.ID, gib, nil), act.ID, 2))
	require.Equal(t, actions.StatusSuccess, e.action(t, act.ID).Status)

	// With the attempts used up, the member reads import_unavailable, not a generic failure.
	snap2, act2 := e.start(t, srv.URL+"/e.qcow2", func(in *snapshots.ImportInput) { in.Name = "second" })
	e.App.Ent.Node.Update().SetStatus("offline").ExecX(ctx)
	a := e.runImport(t, e.importOpts(t, snap2.ID, gib, nil), act2.ID)
	e.requireImportFailed(t, a, snap2.ID, "import_unavailable")
}

func TestImportJobDownloadTimeoutIsPermanent(t *testing.T) {
	e := importJobEnv(t)
	var hits atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", "1048576")
		_, _ = w.Write(qcow2(100))
		w.(http.Flusher).Flush()
		<-r.Context().Done() // a mirror that stalls until the job's deadline
	})
	snap, act := e.start(t, srv.URL+"/slow.qcow2")
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	// The first attempt hits the deadline; it must not be left for a retry from zero.
	_ = e.work(ctx, t, e.importOpts(t, snap.ID, gib, nil), act.ID, 1)
	a := e.action(t, act.ID)
	require.NotNil(t, a.Finished, "the action ends on the first attempt")
	e.requireImportFailed(t, a, snap.ID, "download_failed")
	require.Contains(t, a.Error.Detail, "The download took longer than 60 minutes. Try a closer mirror.")
	require.EqualValues(t, 1, hits.Load(), "not downloaded again")
}

func TestImportJobQuotaExceeded(t *testing.T) {
	e := importJobEnv(t)
	e.setQuota(t, 10, 10)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, 11*gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "quota_exceeded")
	n, gb := e.usage(t)
	require.Equal(t, 1, n, "the count stays reserved until the snapshot is deleted")
	require.Zero(t, gb)
}

func TestImportJobTooLarge(t *testing.T) {
	e := importJobEnv(t)
	e.setQuota(t, 10, 1)
	// Another snapshot already uses the project's one GB, so nothing is left to download into.
	e.App.Ent.Snapshot.Create().SetProjectID(e.Project).SetLocationID(e.Location).SetName("full").SetLabels(map[string]string{}).
		SetSizeGB(1).SetStatus(snapshot.StatusAvailable).SaveX(context.Background())
	var hits atomic.Int32
	srv := serveBytes(t, qcow2(2048), &hits)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "image_too_large")
	require.Zero(t, e.countCalls("POST /nodes/pve1/storage/local/upload"), "nothing was uploaded")
	require.EqualValues(t, 1, hits.Load(), "no retry")
}

func TestImportJobResumesEveryStep(t *testing.T) {
	for step := 1; step <= 6; step++ {
		t.Run(fmt.Sprint("after step ", step), func(t *testing.T) {
			ctx := context.Background()
			e := importJobEnv(t)
			srv := serveBytes(t, qcow2(2048), nil)
			snap, act := e.start(t, srv.URL+"/d.qcow2")

			crashCtx, crash := context.WithCancel(ctx)
			defer crash()
			o := e.importOpts(t, snap.ID, 3*gib, func(n int) {
				if n == step {
					crash()
				}
			})
			require.Error(t, e.work(crashCtx, t, o, act.ID, 1))
			require.Equal(t, actions.StatusRunning, e.action(t, act.ID).Status)
			require.Equal(t, step, e.App.Ent.Snapshot.GetX(ctx, snap.ID).Step)

			require.NoError(t, e.work(ctx, t, e.importOpts(t, snap.ID, 3*gib, nil), act.ID, 2))
			require.Equal(t, actions.StatusSuccess, e.action(t, act.ID).Status)
			require.Len(t, e.templates(t, snap.ID), 1, "a single VM")
			e.requireForgotten(t, snap.ID)
			require.Equal(t, 3, e.App.Ent.Snapshot.GetX(ctx, snap.ID).SizeGB)
			n, gb := e.usage(t)
			require.Equal(t, 1, n)
			require.Equal(t, 3, gb, "reserved once")
		})
	}
}

func TestImportJobImportStorageCleared(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("").Exec(ctx))
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "import_unavailable")
	require.Equal(t, "Image imports aren't available at this location right now.", a.Error.Message)
}

func TestImportJobForbiddenAddress(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	// The request passed when imports allowed any address; the admin tightens the setting before the job runs.
	require.NoError(t, e.settings.SetString(ctx, settings.KeyImageImports, "public"))
	var mode fetch.Mode
	o := snapshots.SetFetchClient(e.importOpts(t, snap.ID, gib, nil), func(m fetch.Mode) *http.Client {
		mode = m
		return fetch.NewClient(m, "test")
	})
	a := e.runImport(t, o, act.ID)
	require.Equal(t, fetch.ModePublic, mode)
	e.requireImportFailed(t, a, snap.ID, "import_url_forbidden")
}

// A URL with credentials and a signed query never reaches an action, a log line or a row.
func TestImportJobKeepsURLSecrets(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"404": func(t *testing.T) string {
			return serve(t, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }).URL
		},
		"refused": func(t *testing.T) string {
			s := httptest.NewServer(http.NotFoundHandler())
			s.Close()
			return s.URL
		},
		"truncated": func(t *testing.T) string {
			return serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "1000")
				_, _ = w.Write(qcow2(10))
			}).URL
		},
	}
	for name, base := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := importJobEnv(t)
			u := strings.Replace(base(t), "http://", "http://user:secret@", 1) + "/x.qcow2?sig=TOKEN"
			snap, act := e.start(t, u)
			var logs bytes.Buffer
			o := e.importOpts(t, snap.ID, gib, nil)
			o.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			a := e.runImport(t, o, act.ID)
			e.requireImportFailed(t, a, snap.ID, "download_failed")

			row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
			all := fmt.Sprintf("%+v %+v %s", a, row, logs.String())
			require.NotContains(t, all, "secret")
			require.NotContains(t, all, "TOKEN")
			require.NotEmpty(t, logs.String(), "the failure is logged")
		})
	}
}

func TestImportJobRetryCleanupKeepsFailedRow(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	srv := serveBytes(t, []byte(strings.Repeat("x", 2048)), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	a := e.runImport(t, e.importOpts(t, snap.ID, gib, nil), act.ID)
	e.requireImportFailed(t, a, snap.ID, "image_invalid")
	e.retryCleanup(t, snap.ID)
	require.Equal(t, snapshot.StatusError, e.App.Ent.Snapshot.GetX(ctx, snap.ID).Status, "the member still sees why")
}

// A crash between the create POST and saving its UPID must not lose the boot disk key.
func TestImportJobResumesAfterCreatePost(t *testing.T) {
	ctx := context.Background()
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	crashCtx, crash := context.WithCancel(ctx)
	defer crash()
	o := snapshots.SetAfterCreatePost(e.importOpts(t, snap.ID, 3*gib, nil), crash)
	require.Error(t, e.work(crashCtx, t, o, act.ID, 1))
	require.Equal(t, actions.StatusRunning, e.action(t, act.ID).Status)

	require.NoError(t, e.work(ctx, t, e.importOpts(t, snap.ID, 3*gib, nil), act.ID, 2))
	require.Equal(t, actions.StatusSuccess, e.action(t, act.ID).Status)
	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Equal(t, "scsi0", row.BootKey)
	require.Equal(t, 3, row.SizeGB)
	require.Len(t, e.templates(t, snap.ID), 1)
}

// refusingCreate is a client whose create request is refused outright, as a missing privilege is.
type refusingCreate struct{ pve.Client }

func (refusingCreate) CreateVM(context.Context, string, int, map[string]string) (pve.UPID, error) {
	return "", &pve.Error{Status: http.StatusForbidden, Message: "Permission check failed (/vms/100, VM.Allocate)"}
}

// refusingTemplate is a client whose template conversion is refused.
type refusingTemplate struct{ pve.Client }

func (refusingTemplate) ConvertToTemplate(context.Context, string, int) (pve.UPID, error) {
	return "", &pve.Error{Status: http.StatusForbidden, Message: "Permission check failed (/vms/100, VM.Config.Options)"}
}

// A job that fails after the size step gives its GB reservation back.
func TestImportJobFailureAfterSizeReleasesQuota(t *testing.T) {
	e := importJobEnv(t)
	e.setQuota(t, 10, 10)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	o := e.importOpts(t, snap.ID, 3*gib, nil)
	reserved := 0
	o = snapshots.SetAfterStep(o, func(n int) {
		if n == 2 {
			e.App.PVE.SetImportVirtualSize(*e.App.Ent.Snapshot.GetX(context.Background(), snap.ID).ImportVolid, 3*gib)
		}
		if n == 5 { // the size step: 3 GB are reserved now
			reserved = e.App.Ent.Snapshot.GetX(context.Background(), snap.ID).SizeGB
		}
	})
	o = snapshots.SetPVEFor(o, func(ctx context.Context, id int64) (pve.Client, error) {
		pc, err := e.App.Catalog.ProxmoxFor(ctx, id)
		return refusingTemplate{pc}, err
	})
	a := e.runImport(t, o, act.ID)
	require.Equal(t, 3, reserved, "the reservation was made before the failure")
	e.requireImportFailed(t, a, snap.ID, "failed") // requireImportFailed asserts size_gb is 0
	_, gb := e.usage(t)
	require.Zero(t, gb, "the project's snapshot GB drop back")
}

// Only a failed create task means the image is bad; a refused request is a Proxmox problem.
func TestImportJobSynchronousCreateErrorIsNotInvalidImage(t *testing.T) {
	e := importJobEnv(t)
	srv := serveBytes(t, qcow2(2048), nil)
	snap, act := e.start(t, srv.URL+"/d.qcow2")
	o := e.importOpts(t, snap.ID, gib, nil)
	o = snapshots.SetPVEFor(o, func(ctx context.Context, id int64) (pve.Client, error) {
		pc, err := e.App.Catalog.ProxmoxFor(ctx, id)
		return refusingCreate{pc}, err
	})
	a := e.runImport(t, o, act.ID)
	require.Equal(t, actions.StatusError, a.Status)
	require.Equal(t, actions.CodeFailed, a.Error.Code, "a generic failure, not image_invalid: %+v", a.Error)
	require.Contains(t, a.Error.Detail, "Permission check failed")
	e.requireClean(t, snap.ID)
}

// uploadJobEnv queues an upload of size bytes and returns a manager with the idle timeout; the job's options carry it.
func uploadJobEnv(t *testing.T, size int64, idle time.Duration) (*env, *snapshots.Uploads, snapshots.Snapshot, actions.Action, snapshots.WorkerOptions) {
	t.Helper()
	e := importJobEnv(t)
	snap, act, err := e.svc.Upload(context.Background(), e.Project, snapshots.UploadInput{FileName: "disk.qcow2", Size: size, Location: "eu-1", Name: "uploaded"})
	require.NoError(t, err)
	u := snapshots.NewUploads(e.opts(nil), idle)
	t.Cleanup(u.Close)
	o := e.importOpts(t, snap.ID, 10*gib+(1<<20), nil)
	o.Uploads = u
	return e, u, snap, act, o
}

func isSnooze(err error) bool {
	var s *rivertype.JobSnoozeError
	return errors.As(err, &s)
}

// workUntilDone works the job like River does: a snooze runs it again, as the same attempt, until the action finishes.
func (e *env) workUntilDone(t *testing.T, o snapshots.WorkerOptions, actionID int64) actions.Action {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		err := e.work(context.Background(), t, o, actionID, 1)
		if a := e.action(t, actionID); a.Finished != nil {
			return a
		}
		require.True(t, isSnooze(err), "a running job snoozes, got %v", err)
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("action %d never finished", actionID)
	return actions.Action{}
}

func TestImportJobUploadSnoozesThenFinishes(t *testing.T) {
	ctx := context.Background()
	data := uploadImage(3000)
	e, u, snap, act, o := uploadJobEnv(t, int64(len(data)), time.Minute)

	// The pick step runs, then the transfer waits: the upload hasn't started.
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Equal(t, 1, row.Step)
	require.NotNil(t, row.ImportNode)

	_, err := u.Put(ctx, e.Project, snap.ID, 0, bytes.NewReader(data[:1000]), nil)
	require.NoError(t, err)
	// The manager saves the transfer step itself, so the job never runs its own step 2 hook: size the volume here.
	e.App.PVE.SetImportVirtualSize(*e.App.Ent.Snapshot.GetX(ctx, snap.ID).ImportVolid, 10*gib+(1<<20))
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)), "mid-way the job still waits")
	require.Equal(t, 1, e.App.Ent.Snapshot.GetX(ctx, snap.ID).Step)

	_, err = u.Put(ctx, e.Project, snap.ID, 1000, bytes.NewReader(data[1000:]), nil)
	require.NoError(t, err)
	a := e.workUntilDone(t, o, act.ID)
	require.Equal(t, actions.StatusSuccess, a.Status, "%+v", a.Error)
	row = e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Equal(t, snapshot.StatusAvailable, row.Status)
	require.Equal(t, 11, row.SizeGB)
	require.Equal(t, sha256Of(data), row.ImportChecksum)
	e.requireForgotten(t, snap.ID)
	require.Len(t, e.templates(t, snap.ID), 1)
}

func TestImportJobUploadFailureCompensates(t *testing.T) {
	ctx := context.Background()
	iso := make([]byte, 40000)
	copy(iso[32769:], "CD001")
	e, u, snap, act, o := uploadJobEnv(t, 1<<20, time.Minute)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	_, err := u.Put(ctx, e.Project, snap.ID, 0, bytes.NewReader(iso), nil)
	require.Error(t, err)
	a := e.workUntilDone(t, o, act.ID)
	e.requireImportFailed(t, a, snap.ID, actions.CodeImageInvalid)
}

func TestImportJobUploadLostSession(t *testing.T) {
	ctx := context.Background()
	e, _, snap, act, o := uploadJobEnv(t, 3000, snapshots.UploadIdle)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	// A panel restart: the volume was named and uploaded to, the session is gone and nothing arrived for 6 minutes.
	old := time.Now().Add(-6 * time.Minute)
	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	nonce := "LOST"
	volid := "local:import/" + snapshots.ImportVolumeFile(snap.ID, nonce, "qcow2")
	e.App.Ent.Snapshot.UpdateOneID(snap.ID).SetNonce(nonce).SetImportVolid(volid).SetImportUploadSeenAt(old).ExecX(ctx)
	_, err := e.App.SQL.ExecContext(ctx, `UPDATE snapshots SET created_at = $1 WHERE id = $2`, old, snap.ID)
	require.NoError(t, err)
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	require.NoError(t, pc.UploadImport(ctx, *row.ImportNode, "local", snapshots.ImportVolumeFile(snap.ID, nonce, "qcow2"), bytes.NewReader(uploadImage(1000)), 1000))
	require.Len(t, e.importVolumes(t), 1)

	a := e.workUntilDone(t, o, act.ID)
	e.requireImportFailed(t, a, snap.ID, actions.CodeUploadInterrupted)
}

// loseSession has a session take 1000 of data's bytes and then replaces its manager, as a panel restart does.
func loseSession(t *testing.T, idle time.Duration) (*env, *snapshots.Uploads, snapshots.Snapshot, actions.Action, snapshots.WorkerOptions) {
	t.Helper()
	ctx := context.Background()
	e, u, snap, act, o := uploadJobEnv(t, 3000, idle)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	_, err := u.Put(ctx, e.Project, snap.ID, 0, bytes.NewReader(uploadImage(3000)[:1000]), nil)
	require.NoError(t, err)
	u.Close()
	fresh := snapshots.NewUploads(e.opts(nil), idle)
	t.Cleanup(fresh.Close)
	o.Uploads = fresh
	return e, fresh, snap, act, o
}

// The row's last byte is seconds old, so only the lost session can fail it.
func TestImportJobUploadLostSessionFailsAtOnce(t *testing.T) {
	ctx := context.Background()
	for name, hit := range map[string]func(t *testing.T, e *env, u *snapshots.Uploads, id int64){
		"on the job's own wake": func(*testing.T, *env, *snapshots.Uploads, int64) {},
		"after a PUT": func(t *testing.T, e *env, u *snapshots.Uploads, id int64) {
			_, err := u.Put(ctx, e.Project, id, 1000, bytes.NewReader(uploadImage(3000)[1000:]), nil)
			requireAPIErr(t, err, http.StatusGone, "upload_closed")
			_, f, _ := snapshots.UploadOutcome(u, id)
			require.NotNil(t, f, "the job is told")
			require.Equal(t, actions.CodeUploadInterrupted, f.Code)
		},
		"after a GET": func(t *testing.T, e *env, u *snapshots.Uploads, id int64) {
			st, err := u.Status(ctx, e.Project, id)
			require.NoError(t, err)
			require.Equal(t, "closed", st.State)
			_, f, _ := snapshots.UploadOutcome(u, id)
			require.NotNil(t, f, "the job is told")
			require.Equal(t, actions.CodeUploadInterrupted, f.Code)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, u, snap, act, o := loseSession(t, snapshots.UploadIdle)
			hit(t, e, u, snap.ID)
			require.False(t, isSnooze(e.work(ctx, t, o, act.ID, 1)), "one wake is enough")
			e.requireImportFailed(t, e.action(t, act.ID), snap.ID, actions.CodeUploadInterrupted)
		})
	}
}

// A job that wakes after the manager named the volume, while the session is still opening, keeps waiting.
func TestImportJobUploadWaitsWhileOpening(t *testing.T) {
	ctx := context.Background()
	e, _, snap, act, o := uploadJobEnv(t, 3000, snapshots.UploadIdle)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	named, resume := make(chan struct{}), make(chan struct{})
	e.App.Ent.Snapshot.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			v, err := next.Mutate(ctx, m)
			if sm, ok := m.(*ent.SnapshotMutation); ok {
				if _, set := sm.ImportVolid(); set {
					close(named)
					<-resume
				}
			}
			return v, err
		})
	})
	errc := make(chan error, 1)
	go func() {
		_, err := o.Uploads.Put(ctx, e.Project, snap.ID, 0, bytes.NewReader(uploadImage(3000)[:1000]), nil)
		errc <- err
	}()
	<-named
	require.NotNil(t, e.App.Ent.Snapshot.GetX(ctx, snap.ID).ImportVolid)
	err := e.work(ctx, t, o, act.ID, 1)
	close(resume)
	require.True(t, isSnooze(err), "got %v", err)
	require.NoError(t, <-errc)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
}

func TestImportJobUploadNeverStarted(t *testing.T) {
	ctx := context.Background()
	e, _, snap, act, o := uploadJobEnv(t, 3000, snapshots.UploadIdle)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)), "within the idle time the job waits")
	old := time.Now().Add(-6 * time.Minute)
	_, err := e.App.SQL.ExecContext(ctx, `UPDATE snapshots SET created_at = $1, import_upload_seen_at = $1 WHERE id = $2`, old, snap.ID)
	require.NoError(t, err)
	a := e.workUntilDone(t, o, act.ID)
	e.requireImportFailed(t, a, snap.ID, actions.CodeUploadInterrupted)
}

func TestImportJobUploadShortSize(t *testing.T) {
	ctx := context.Background()
	data := uploadImage(3000)
	e, u, snap, act, o := uploadJobEnv(t, int64(len(data)), 2*time.Second)
	require.True(t, isSnooze(e.work(ctx, t, o, act.ID, 1)))
	// The client sends fewer bytes than it announced and stops.
	_, err := u.Put(ctx, e.Project, snap.ID, 0, bytes.NewReader(data[:1000]), nil)
	require.NoError(t, err)
	a := e.workUntilDone(t, o, act.ID)
	e.requireImportFailed(t, a, snap.ID, actions.CodeUploadInterrupted)
}
