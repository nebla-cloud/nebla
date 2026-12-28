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
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

var testPub, testPriv = func() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return pub, priv
}()

// listEntry is a usable list entry; newEnv's built-in keys are debian-13 and alma-10.
func listEntry(key string, kv ...any) map[string]any {
	m := map[string]any{"key": key, "system": "Linux", "summary": "s", "description": "listed " + key,
		"os_flavor": "debian", "os_version": "13", "dirs": []string{"https://example.org/d/"}, "checksum_name": "SUMS",
		"file": `^x\.qcow2$`, "algorithm": "sha512", "format": "qcow2"}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

// successor is a list that keeps newEnv's built-in keys and adds extra.
func successor(t *testing.T, serial int64, extra ...map[string]any) []byte {
	t.Helper()
	return rawList(t, serial, append([]map[string]any{listEntry("debian-13"), listEntry("alma-10")}, extra...)...)
}

func rawList(t *testing.T, serial int64, entries ...map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"schema": 1, "serial": serial, "published_at": "2026-12-28T10:00:00Z", "entries": entries})
	require.NoError(t, err)
	return b
}

func (e *env) save(body []byte) bool {
	e.t.Helper()
	saved, err := osimages.SaveList(e.svc, context.Background(), body, osimages.Sign(testPriv, body))
	require.NoError(e.t, err)
	return saved
}

func (e *env) store() *settings.Store { return settings.New(e.ent) }

func (e *env) storeList(body []byte, sig string) {
	e.t.Helper()
	v, err := json.Marshal(map[string]string{"list": string(body), "sig": sig})
	require.NoError(e.t, err)
	require.NoError(e.t, e.store().SetString(context.Background(), osimages.KeyList, string(v)))
}

func (e *env) stored() string {
	e.t.Helper()
	v, _, err := e.store().Lookup(context.Background(), osimages.KeyList)
	require.NoError(e.t, err)
	return v
}

func (e *env) offline() {
	e.t.Helper()
	require.NoError(e.t, e.store().SetBool(context.Background(), osimages.KeyOnline, false))
}

func keysOf(t *testing.T, s *osimages.Service) []string {
	t.Helper()
	es, err := osimages.CurrentEntries(s, context.Background())
	require.NoError(t, err)
	var out []string
	for _, e := range es {
		out = append(out, e.Key)
	}
	return out
}

func listed(t *testing.T, e *env, key string) *osimages.EntryState {
	t.Helper()
	list, err := e.svc.List(context.Background())
	require.NoError(t, err)
	for _, es := range list {
		if es.Key == key {
			return &es
		}
	}
	return nil
}

func TestEntriesPicksNewest(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	svc := osimages.New(osimages.Options{SQL: e.sql, Ent: e.ent, Catalog: e.cat, Keys: []ed25519.PublicKey{testPub}})
	builtin := osimages.Builtin()
	raw, err := os.ReadFile("catalog/os.json")
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	doc["entries"] = append(doc["entries"].([]any), listEntry("new-1"))
	at := func(serial int64) []byte {
		doc["serial"] = serial
		b, err := json.Marshal(doc)
		require.NoError(t, err)
		return b
	}

	same := at(builtin.Serial)
	e.storeList(same, osimages.Sign(testPriv, same))
	require.NotContains(t, keysOf(t, svc), "new-1")
	src, err := svc.Source(ctx)
	require.NoError(t, err)
	require.Equal(t, osimages.Source{Online: true, BuiltIn: true, Serial: builtin.Serial, PublishedAt: builtin.PublishedAt}, src)

	newer := at(builtin.Serial + 1)
	e.storeList(newer, osimages.Sign(testPriv, newer))
	require.Contains(t, keysOf(t, svc), "new-1")
	require.Len(t, keysOf(t, svc), len(builtin.Entries)+1)
	checked := time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)
	require.NoError(t, e.store().SetString(ctx, osimages.KeyCheck, `{"checked_at":"2026-12-28T11:00:00Z","error":"boom"}`))
	src, err = svc.Source(ctx)
	require.NoError(t, err)
	require.False(t, src.BuiltIn)
	require.Equal(t, builtin.Serial+1, src.Serial)
	require.Equal(t, "boom", src.Error)
	require.NotNil(t, src.CheckedAt)
	require.True(t, checked.Equal(*src.CheckedAt))
}

func TestEntriesKeepsBuiltInKeys(t *testing.T) {
	e := newEnv(t)
	body := rawList(t, 10, listEntry("debian-13", "algorithm", "crc32"), listEntry("new-1"))
	e.storeList(body, osimages.Sign(testPriv, body))
	require.ElementsMatch(t, []string{"debian-13", "alma-10", "new-1"}, keysOf(t, e.svc))
}

func TestEntriesOffline(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	require.True(t, e.save(successor(t, 10, listEntry("new-1"), listEntry("new-2"))))
	_, err := e.svc.Enable(ctx, "new-1", loc)
	require.NoError(t, err)
	e.markReady(e.rows("new-1", loc)[0].ID, 7000, "aa")
	e.offline()

	require.Equal(t, []string{"debian-13", "alma-10", "new-1"}, keysOf(t, e.svc))
	es := listed(t, e, "new-1")
	require.NotNil(t, es)
	require.False(t, es.Retired)
	require.Nil(t, listed(t, e, "new-2"))
	require.Equal(t, "Debian 13", listed(t, e, "debian-13").Description)
	_, err = e.svc.Enable(ctx, "new-2", loc)
	requireCode(t, err, 404, "not_found")
	ls, err := e.svc.Refresh(ctx, "new-1", loc)
	require.NoError(t, err)
	require.Equal(t, "building", ls.State)
	src, err := e.svc.Source(ctx)
	require.NoError(t, err)
	require.False(t, src.Online)
	require.True(t, src.BuiltIn)
	require.Zero(t, src.Serial)
}

func TestEntriesIgnoresTamperedSetting(t *testing.T) {
	e := newEnv(t)
	require.True(t, e.save(successor(t, 10, listEntry("new-1"))))
	require.Contains(t, keysOf(t, e.svc), "new-1")
	v := []byte(e.stored())
	i := len(`{"list":"{\"`)
	require.Equal(t, byte('e'), v[i])
	v[i] = 'E'
	require.NoError(t, e.store().SetString(context.Background(), osimages.KeyList, string(v)))
	require.Equal(t, []string{"debian-13", "alma-10"}, keysOf(t, e.svc))
}

func TestSaveList(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	require.True(t, e.save(successor(t, 10, listEntry("new-1"))))
	require.True(t, e.save(successor(t, 20, listEntry("new-1"))))
	before := e.stored()
	require.False(t, e.save(successor(t, 20, listEntry("new-1"))))
	require.False(t, e.save(successor(t, 15, listEntry("new-1"))))

	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	newer := successor(t, 30, listEntry("new-1"))
	for name, c := range map[string]struct {
		body []byte
		sig  string
	}{
		"ahead of the clock":   {body: successor(t, time.Now().Add(25*time.Hour).Unix(), listEntry("new-1"))},
		"foreign signature":    {body: newer, sig: osimages.Sign(otherPriv, newer)},
		"unreadable":           {body: []byte("{")},
		"drops a saved key":    {body: successor(t, 30)},
		"drops a built-in key": {body: rawList(t, 30, listEntry("debian-13"), listEntry("new-1"))},
		"changes a format": {body: rawList(t, 30, listEntry("debian-13", "format", "raw"), listEntry("alma-10"),
			listEntry("new-1"))},
	} {
		if c.sig == "" {
			c.sig = osimages.Sign(testPriv, c.body)
		}
		saved, err := osimages.SaveList(e.svc, ctx, c.body, c.sig)
		require.Error(t, err, name)
		require.False(t, saved, name)
		require.Equal(t, before, e.stored(), name)
	}
	require.Equal(t, before, e.stored())
}

func TestSaveListConcurrentKeepsNewest(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for serial := int64(10); serial < 30; serial++ {
		body := successor(t, serial)
		wg.Go(func() {
			_, err := osimages.SaveList(e.svc, context.Background(), body, osimages.Sign(testPriv, body))
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	src, err := e.svc.Source(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 29, src.Serial)
}

func TestRetiredInList(t *testing.T) {
	ctx := context.Background()
	retired := func(t *testing.T) []byte {
		return rawList(t, 10, listEntry("debian-13", "retired", true), listEntry("alma-10"), listEntry("gone-1", "retired", true))
	}

	t.Run("actions", func(t *testing.T) {
		e := newEnv(t)
		loc := e.location("eu-1", "local-lvm", "imp")
		row, vol := e.failedHalfBuilt(loc)
		require.True(t, e.save(retired(t)))
		_, err := e.svc.Enable(ctx, "debian-13", loc)
		requireCode(t, err, 409, "catalog_retired")
		_, err = e.svc.Refresh(ctx, "debian-13", loc)
		requireCode(t, err, 409, "catalog_retired")
		es := listed(t, e, "debian-13")
		require.NotNil(t, es)
		require.True(t, es.Retired)
		require.Equal(t, "listed debian-13", es.Description)
		require.Equal(t, "retired", es.Locations[0].State)
		require.Nil(t, listed(t, e, "gone-1"))

		ls, err := e.svc.Disable(ctx, "debian-13", loc)
		require.NoError(t, err)
		require.Equal(t, "off", ls.State)
		require.Equal(t, []osimages.CleanupArgs{{BuildID: row.ID, LocationID: loc, Node: "pve1", VMID: 7000,
			Tag: osimages.TemplateTag(row.ID, "aa"), Volume: vol}}, e.cleanupJobs())
		require.Nil(t, listed(t, e, "debian-13"))
	})

	t.Run("running build", func(t *testing.T) {
		e := newEnv(t)
		loc := e.location("eu-1", "ceph", "imp")
		_, err := e.svc.Enable(ctx, "debian-13", loc)
		require.NoError(t, err)
		row := e.rows("debian-13", loc)[0]
		require.NoError(t, row.Update().SetStep(osimages.StepCreate).SetNewVmid(7000).SetNewNonce("aa").SetBuildNode("pve1").
			SetNewFile("debian.qcow2").SetNewChecksum(debianSum).Exec(ctx))
		e.pve.AddVM("pve1", 7000, "nebla-debian-13")
		e.pve.SetVMConfig(7000, "tags", "nebla-tpl;"+osimages.TemplateTag(row.ID, "aa"))
		vol := fmt.Sprintf("imp:import/nebla-debian-13-%s-%d.qcow2", debianSum[:12], row.ID)
		e.pve.PutVolume(vol, []byte("img"))
		require.True(t, e.save(retired(t)))

		job := &river.Job[osimages.BuildArgs]{JobRow: &rivertype.JobRow{ID: *row.RiverJobID, Attempt: 1, MaxAttempts: 7},
			Args: osimages.BuildArgs{BuildID: row.ID}}
		require.Error(t, osimages.NewBuildWorker(e.svc).Work(ctx, job))
		got, err := e.ent.CatalogBuild.Get(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, catalogbuild.StatusFailed, got.Status)
		require.Contains(t, *got.ErrorMessage, "this catalog entry was removed")
		require.False(t, e.vmExists(7000))
		require.False(t, e.volExists(vol))
	})
}

func TestRetiredInListUnusableEntry(t *testing.T) {
	ctx := context.Background()
	usable := func(t *testing.T) []byte { return successor(t, 10, listEntry("new-1")) }
	unusable := func(t *testing.T) []byte {
		return successor(t, 20, listEntry("new-1", "algorithm", "sha3"), listEntry("new-2", "algorithm", "sha3"))
	}
	// halfBuilt gives new-1 one row with a half-built VM and an import file.
	halfBuilt := func(t *testing.T, e *env) (int64, *ent.CatalogBuild, string) {
		loc := e.location("eu-1", "ceph", "imp")
		require.True(t, e.save(usable(t)))
		_, err := e.svc.Enable(ctx, "new-1", loc)
		require.NoError(t, err)
		row := e.rows("new-1", loc)[0]
		require.NoError(t, row.Update().SetStep(osimages.StepCreate).SetNewVmid(7000).SetNewNonce("aa").SetBuildNode("pve1").
			SetNewFile("x.qcow2").SetNewChecksum(debianSum).Exec(ctx))
		e.pve.AddVM("pve1", 7000, "nebla-new-1")
		e.pve.SetVMConfig(7000, "tags", "nebla-tpl;"+osimages.TemplateTag(row.ID, "aa"))
		vol := fmt.Sprintf("imp:import/nebla-new-1-%s-%d.qcow2", debianSum[:12], row.ID)
		e.pve.PutVolume(vol, []byte("img"))
		return loc, row, vol
	}

	t.Run("actions", func(t *testing.T) {
		e := newEnv(t)
		loc, row, vol := halfBuilt(t, e)
		require.NoError(t, e.ent.CatalogBuild.UpdateOneID(row.ID).SetStatus(catalogbuild.StatusFailed).Exec(ctx))
		require.True(t, e.save(unusable(t)))
		_, err := e.svc.Enable(ctx, "new-1", loc)
		requireCode(t, err, 409, "catalog_retired")
		es := listed(t, e, "new-1")
		require.NotNil(t, es)
		require.True(t, es.Retired)
		require.Equal(t, "new-1", es.Description)
		require.Nil(t, listed(t, e, "new-2"))

		_, err = e.svc.Disable(ctx, "new-1", loc)
		require.NoError(t, err)
		require.Equal(t, []osimages.CleanupArgs{{BuildID: row.ID, LocationID: loc, Node: "pve1", VMID: 7000,
			Tag: osimages.TemplateTag(row.ID, "aa"), Volume: vol}}, e.cleanupJobs())
		require.Nil(t, listed(t, e, "new-1"))
	})

	t.Run("running build", func(t *testing.T) {
		e := newEnv(t)
		_, row, vol := halfBuilt(t, e)
		require.True(t, e.save(unusable(t)))
		job := &river.Job[osimages.BuildArgs]{JobRow: &rivertype.JobRow{ID: *row.RiverJobID, Attempt: 1, MaxAttempts: 7},
			Args: osimages.BuildArgs{BuildID: row.ID}}
		require.Error(t, osimages.NewBuildWorker(e.svc).Work(ctx, job))
		got, err := e.ent.CatalogBuild.Get(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, catalogbuild.StatusFailed, got.Status)
		require.Contains(t, *got.ErrorMessage, "this catalog entry was removed")
		require.False(t, e.vmExists(7000))
		require.False(t, e.volExists(vol))
	})

	t.Run("offline", func(t *testing.T) {
		e := newEnv(t)
		halfBuilt(t, e)
		require.True(t, e.save(unusable(t)))
		e.offline()
		require.Equal(t, []string{"debian-13", "alma-10", "new-1"}, keysOf(t, e.svc))
	})

	t.Run("bad key or format", func(t *testing.T) {
		e := newEnv(t)
		require.True(t, e.save(successor(t, 10, listEntry("Bad Key"), listEntry("new-3", "format", "iso"))))
		require.Equal(t, []string{"debian-13", "alma-10"}, keysOf(t, e.svc))
	})
}

func TestSavedListKeepsEntriesWithRows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	require.True(t, e.save(successor(t, 10, listEntry("new-1"), listEntry("new-2"))))
	_, err := e.svc.Enable(ctx, "new-1", loc)
	require.NoError(t, err)
	// A panel upgrade can ship a built-in list newer than the saved one.
	osimages.SetBuiltinSerial(e.svc, 11)

	require.Equal(t, []string{"debian-13", "alma-10", "new-1"}, keysOf(t, e.svc))
	es := listed(t, e, "new-1")
	require.NotNil(t, es)
	require.False(t, es.Retired)
}

func TestRetiredUnusableBuiltInKey(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	loc := e.location("eu-1", "ceph", "imp")
	require.True(t, e.save(rawList(t, 10, listEntry("debian-13", "retired", true, "algorithm", "sha3"),
		listEntry("alma-10", "algorithm", "sha3"))))

	_, err := e.svc.Enable(ctx, "debian-13", loc)
	requireCode(t, err, 409, "catalog_retired")
	require.Nil(t, listed(t, e, "debian-13"))
	// An unusable entry that isn't retired leaves the built-in one as it was.
	es := listed(t, e, "alma-10")
	require.NotNil(t, es)
	require.False(t, es.Retired)
	require.Equal(t, []string{"debian-13", "alma-10"}, keysOf(t, e.svc))
}

func TestSaveListLimits(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	raw, err := os.ReadFile("catalog/os.json")
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	doc["entries"] = append(doc["entries"].([]any), listEntry("new-1"))
	at := func(serial int64) []byte {
		doc["serial"] = serial
		b, err := json.Marshal(doc)
		require.NoError(t, err)
		return b
	}
	// The shipped list's serial is 1, so stand in a stamped one to have serials below it.
	const builtin = int64(1_800_000_000)
	now := time.Unix(builtin, 0).Add(30 * 24 * time.Hour)
	svc := osimages.New(osimages.Options{SQL: e.sql, Ent: e.ent, Catalog: e.cat, Keys: []ed25519.PublicKey{testPub},
		Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	osimages.SetBuiltinSerial(svc, builtin)
	save := func(serial int64) (bool, error) {
		b := at(serial)
		return osimages.SaveList(svc, ctx, b, osimages.Sign(testPriv, b))
	}

	below := at(builtin - 1)
	e.storeList(below, osimages.Sign(testPriv, below))
	require.NotContains(t, keysOf(t, svc), "new-1")
	src, err := svc.Source(ctx)
	require.NoError(t, err)
	require.True(t, src.BuiltIn)
	require.Equal(t, builtin, src.Serial)
	require.NoError(t, e.store().Delete(ctx, osimages.KeyList))

	for _, serial := range []int64{builtin - 1, builtin} {
		saved, err := save(serial)
		require.NoError(t, err)
		require.False(t, saved, serial)
		require.Empty(t, e.stored())
	}
	saved, err := save(builtin + 1)
	require.NoError(t, err)
	require.True(t, saved)

	limit := now.Add(24 * time.Hour).Unix()
	saved, err = save(limit + 1)
	require.ErrorContains(t, err, "ahead of the clock")
	require.False(t, saved)
	saved, err = save(limit - 1)
	require.NoError(t, err)
	require.True(t, saved)
}

func TestListWithSourceReadsOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	body := successor(t, 10)
	e.storeList(body, "bm90IGl0")
	var log bytes.Buffer
	osimages.SetLogger(e.svc, slog.New(slog.NewTextHandler(&log, nil)))

	entries, src, err := e.svc.ListWithSource(ctx)
	require.NoError(t, err)
	// Each reading of the unsigned saved list logs one warning.
	require.Equal(t, 1, strings.Count(log.String(), "ignoring the saved OS list"), log.String())
	list, err := e.svc.List(ctx)
	require.NoError(t, err)
	require.Equal(t, list, entries)
	want, err := e.svc.Source(ctx)
	require.NoError(t, err)
	require.Equal(t, want, src)
}
