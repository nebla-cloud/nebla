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

package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const apiSnapVMID = 9100

type apiSnap struct {
	ID                   int64             `json:"id"`
	Name                 string            `json:"name"`
	Description          string            `json:"description"`
	Labels               map[string]string `json:"labels"`
	Size                 int               `json:"size"`
	Server               *int64            `json:"server"`
	ServerName           string            `json:"server_name"`
	OSFlavor             string            `json:"os_flavor"`
	OSVersion            string            `json:"os_version"`
	Status               string            `json:"status"`
	RestoreKeepsIdentity *bool             `json:"restore_keeps_identity"`
	Location             struct {
		Name string `json:"name"`
	} `json:"location"`
}

func newSnapEnv(t *testing.T) *testutil.ServerEnv {
	t.Helper()
	return testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
}

// addAPISnapshot inserts an available snapshot on shared storage whose template exists on pve1.
func addAPISnapshot(t *testing.T, e *testutil.ServerEnv, name string, sizeGB int, mod ...func(*ent.SnapshotCreate)) *ent.Snapshot {
	t.Helper()
	e.App.PVE.AddTemplate("pve1", apiSnapVMID, "ceph")
	c := e.App.Ent.Snapshot.Create().SetProjectID(e.Project).SetLocationID(e.Location).SetName(name).SetLabels(map[string]string{}).
		SetSizeGB(sizeGB).SetVmid(apiSnapVMID).SetNode("").SetStatus(snapshot.StatusAvailable).SetImageID(e.Image).
		SetOsFlavor("ubuntu").SetOsVersion("24.04")
	for _, m := range mod {
		m(c)
	}
	return c.SaveX(context.Background())
}

func TestSnapshotsCRUD(t *testing.T) {
	e := newSnapEnv(t)
	web := e.RunningServer("web1")
	raw := decodeJSON[map[string]any](t, e.App, e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{
		"server": "web1", "name": "before", "description": "d", "labels": map[string]string{"env": "prod"}}), http.StatusCreated)
	snapRaw := raw["snapshot"].(map[string]any)
	for _, k := range []string{"vmid", "node", "storage", "template"} {
		require.NotContains(t, snapRaw, k)
	}
	s := decodeJSON[apiSnap](t, e.App, e.C.Get("/v1/snapshots/"+itoa(int64(snapRaw["id"].(float64)))), http.StatusOK)
	require.Equal(t, "before", s.Name)
	require.Equal(t, "d", s.Description)
	require.Equal(t, map[string]string{"env": "prod"}, s.Labels)
	require.Equal(t, "creating", s.Status)
	require.Equal(t, web.ServerID, *s.Server)
	require.Equal(t, "web1", s.ServerName)
	require.Equal(t, "eu-1", s.Location.Name)
	require.NotNil(t, s.RestoreKeepsIdentity)
	require.Equal(t, "create_snapshot", raw["action"].(map[string]any)["command"])

	e.App.Ent.Snapshot.UpdateOneID(s.ID).SetStatus(snapshot.StatusAvailable).SetVmid(apiSnapVMID).ExecX(context.Background())
	list := func(q string) []string {
		out := decodeJSON[struct {
			Snapshots []apiSnap `json:"snapshots"`
			Meta      struct {
				Pagination struct {
					TotalEntries int `json:"total_entries"`
				} `json:"pagination"`
			} `json:"meta"`
		}](t, e.App, e.C.Get("/v1/snapshots?"+q), http.StatusOK)
		names := []string{}
		for _, x := range out.Snapshots {
			names = append(names, x.Name)
		}
		require.Equal(t, len(names), out.Meta.Pagination.TotalEntries)
		return names
	}
	require.Equal(t, []string{"before"}, list(""))
	require.Equal(t, []string{"before"}, list("server=web1&location=eu-1&status=available&name=before"))
	require.Equal(t, []string{"before"}, list("label_selector="+url.QueryEscape("env=prod")))
	require.Empty(t, list("server=nope"))
	require.Empty(t, list("name=other"))
	res := e.C.Get("/v1/snapshots?status=bogus")
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, e.App.Body(res))

	acts := decodeJSON[struct {
		Actions []apiAct `json:"actions"`
	}](t, e.App, e.C.Get("/v1/snapshots/"+itoa(s.ID)+"/actions"), http.StatusOK)
	require.Len(t, acts.Actions, 1)
	require.Equal(t, "create_snapshot", acts.Actions[0].Command)
	require.NoError(t, actions.Succeed(context.Background(), e.App.Ent, acts.Actions[0].ID))

	up := decodeJSON[apiSnap](t, e.App, e.C.Send(http.MethodPut, "/v1/snapshots/"+itoa(s.ID),
		map[string]any{"name": "renamed", "description": "new", "labels": map[string]string{}}), http.StatusOK)
	require.Equal(t, "renamed", up.Name)
	require.Equal(t, "new", up.Description)
	require.Empty(t, up.Labels)

	del := decodeJSON[struct {
		Action apiAct `json:"action"`
	}](t, e.App, e.C.Send(http.MethodDelete, "/v1/snapshots/"+itoa(s.ID), nil), http.StatusOK)
	require.Equal(t, "delete_snapshot", del.Action.Command)
	res = e.C.Get("/v1/snapshots/99999")
	require.Equal(t, http.StatusNotFound, res.StatusCode)
}

func TestSnapshotsReadOnlyToken(t *testing.T) {
	e := newSnapEnv(t)
	e.RunningServer("web1")
	tok := e.App.TokenClient(e.C.CreateToken(e.Project, "read"))
	res := tok.Get("/v1/snapshots")
	require.Equal(t, http.StatusOK, res.StatusCode, e.App.Body(res))
	res = tok.Send(http.MethodPost, "/v1/snapshots", map[string]any{"server": "web1"})
	require.Equal(t, http.StatusForbidden, res.StatusCode, e.App.Body(res))
}

func TestCreateServerWithSnapshot(t *testing.T) {
	e := newSnapEnv(t)
	snap := addAPISnapshot(t, e, "gold", 10)
	body := map[string]any{"name": "from-snap", "server_type": "small", "snapshot": "gold", "location": "eu-1"}
	out := decodeJSON[struct {
		Server struct {
			Snapshot *struct {
				ID   int64
				Name string
			} `json:"snapshot"`
			OSFlavor  string `json:"os_flavor"`
			OSVersion string `json:"os_version"`
		} `json:"server"`
	}](t, e.App, e.C.Send(http.MethodPost, "/v1/servers", body), http.StatusCreated)
	require.NotNil(t, out.Server.Snapshot)
	require.Equal(t, snap.ID, out.Server.Snapshot.ID)
	require.Equal(t, "gold", out.Server.Snapshot.Name)
	require.Equal(t, "ubuntu", out.Server.OSFlavor)
	require.Equal(t, "24.04", out.Server.OSVersion)

	res := e.C.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "no-loc", "server_type": "small", "snapshot": "gold"})
	require.Equal(t, http.StatusCreated, res.StatusCode, e.App.Body(res))
	res.Body.Close()
	require.Equal(t, snap.LocationID, e.App.Ent.Server.Query().Where(server.Name("no-loc")).OnlyX(context.Background()).LocationID,
		"the snapshot's location")
	res = e.C.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "img-no-loc", "server_type": "small", "image": "ubuntu"})
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Equal(t, "invalid_input", errCode(t, e.App, res))

	body["name"] = "both"
	body["image"] = "ubuntu"
	res = e.C.Send(http.MethodPost, "/v1/servers", body)
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Equal(t, "invalid_input", errCode(t, e.App, res))
}

func TestRebuildWithSnapshot(t *testing.T) {
	e := newSnapEnv(t)
	web := e.RunningServer("web1")
	addAPISnapshot(t, e, "gold", 10)
	res := e.C.Send(http.MethodPost, "/v1/servers/"+itoa(web.ServerID)+"/actions/rebuild", map[string]any{"snapshot": "gold"})
	require.Equal(t, http.StatusCreated, res.StatusCode, e.App.Body(res))
	res.Body.Close()
	require.Equal(t, server.StatusRebuilding, e.App.Ent.Server.GetX(context.Background(), web.ServerID).Status)
}

func TestSnapshotErrorCodes(t *testing.T) {
	e := newSnapEnv(t)
	web := e.RunningServer("web1")
	rebuild := func(snap string) *http.Response {
		return e.C.Send(http.MethodPost, "/v1/servers/"+itoa(web.ServerID)+"/actions/rebuild", map[string]any{"snapshot": snap})
	}
	requireCode := func(res *http.Response, status int, code string) {
		t.Helper()
		require.Equal(t, status, res.StatusCode)
		require.Equal(t, code, errCode(t, e.App, res))
	}

	addAPISnapshot(t, e, "big", 30)
	requireCode(rebuild("big"), http.StatusUnprocessableEntity, "snapshot_too_large")
	addAPISnapshot(t, e, "pinned", 10, func(c *ent.SnapshotCreate) { c.SetNode("pve2").SetVmid(apiSnapVMID + 1) })
	requireCode(rebuild("pinned"), http.StatusUnprocessableEntity, "snapshot_server_mismatch")

	gold := addAPISnapshot(t, e, "gold", 10, func(c *ent.SnapshotCreate) { c.SetVmid(apiSnapVMID + 2) })
	res := e.C.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "from-snap", "server_type": "small", "snapshot": "gold", "location": "eu-1"})
	require.Equal(t, http.StatusCreated, res.StatusCode, e.App.Body(res))
	res.Body.Close()
	requireCode(e.C.Send(http.MethodDelete, "/v1/snapshots/"+itoa(gold.ID), nil), http.StatusConflict, "snapshot_in_use")

	e.App.Ent.Node.Update().SetEnabled(false).ExecX(context.Background())
	requireCode(e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"server": "web1", "name": "x"}), http.StatusUnprocessableEntity, "snapshots_unavailable")
}

func TestServerJSONImageNull(t *testing.T) {
	e := newSnapEnv(t)
	web := e.RunningServer("web1")
	e.App.Ent.Server.UpdateOneID(web.ServerID).ClearImageID().SetOsFlavor("debian").SetOsVersion("13").ExecX(context.Background())
	got := decodeJSON[map[string]any](t, e.App, e.C.Get("/v1/servers/"+itoa(web.ServerID)), http.StatusOK)
	require.Contains(t, got, "image")
	require.Nil(t, got["image"])
	require.Equal(t, "debian", got["os_flavor"])
	require.Equal(t, "13", got["os_version"])
	require.Contains(t, got, "snapshot")
	require.Nil(t, got["snapshot"])
}

func TestLocationSnapshotsAvailable(t *testing.T) {
	e := newSnapEnv(t)
	avail := func() bool {
		t.Helper()
		out := decodeJSON[struct {
			Locations []struct {
				SnapshotsAvailable bool `json:"snapshots_available"`
			} `json:"locations"`
		}](t, e.App, e.C.Get("/v1/locations"), http.StatusOK)
		one := decodeJSON[struct {
			SnapshotsAvailable bool `json:"snapshots_available"`
		}](t, e.App, e.C.Get("/v1/locations/"+itoa(e.Location)), http.StatusOK)
		require.Equal(t, out.Locations[0].SnapshotsAvailable, one.SnapshotsAvailable)
		return one.SnapshotsAvailable
	}
	require.True(t, avail())
	before := len(e.App.PVE.Calls())
	e.App.PVE.SetDown(true)
	require.True(t, avail(), "location reads never call Proxmox")
	e.App.PVE.SetDown(false)
	require.Len(t, e.App.PVE.Calls(), before)
	e.App.Ent.Node.Update().SetEnabled(false).ExecX(context.Background())
	require.False(t, avail(), "no enabled online node")
}

func TestAdminLocationSnapshotStorage(t *testing.T) {
	app := testutil.NewApp(t)
	app.SeedPVE()
	admin := app.LoginAdmin()
	conn := app.PVE.Conn()
	body := func(snap *string) map[string]any {
		b := map[string]any{"name": "eu-1", "disk_storage": "ceph", "iso_storage": "local", "pve": map[string]any{
			"url": conn.BaseURL, "token_id": conn.TokenID, "token_secret": conn.Secret, "ca_fingerprint": conn.CAFingerprint}}
		if snap != nil {
			b["snapshot_storage"] = *snap
		}
		return b
	}
	type loc struct {
		ID              int64  `json:"id"`
		SnapshotStorage string `json:"snapshot_storage"`
	}
	res := admin.Send(http.MethodPost, "/v1/admin/locations", body(new("local")))
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Equal(t, "invalid_input", errCode(t, app, res))
	l := decodeJSON[loc](t, app, admin.Send(http.MethodPost, "/v1/admin/locations", body(new("local-lvm"))), http.StatusCreated)
	require.Equal(t, "local-lvm", l.SnapshotStorage)
	// Omitted on update keeps it.
	l = decodeJSON[loc](t, app, admin.Send(http.MethodPut, "/v1/admin/locations/"+itoa(l.ID), body(nil)), http.StatusOK)
	require.Equal(t, "local-lvm", l.SnapshotStorage)
	l = decodeJSON[loc](t, app, admin.Send(http.MethodPut, "/v1/admin/locations/"+itoa(l.ID), body(new(""))), http.StatusOK)
	require.Empty(t, l.SnapshotStorage)
}

func TestAdminQuotaSnapshots(t *testing.T) {
	e := newSnapEnv(t)
	q := map[string]any{"max_servers": 5, "max_vcpu": 10, "max_memory_mb": 8192, "max_disk_gb": 100, "max_ips": 5, "max_snapshots": 3, "max_snapshot_gb": 50}
	got := decodeJSON[map[string]any](t, e.App, e.Admin.Send(http.MethodPut, "/v1/admin/projects/"+itoa(e.Project)+"/quota", q), http.StatusOK)
	require.EqualValues(t, 3, got["max_snapshots"])
	require.EqualValues(t, 50, got["max_snapshot_gb"])
	p := decodeJSON[struct {
		Quota map[string]any `json:"quota"`
		Usage map[string]any `json:"usage"`
	}](t, e.App, e.C.Get("/v1/projects/"+itoa(e.Project)), http.StatusOK)
	require.EqualValues(t, 3, p.Quota["max_snapshots"])
	require.EqualValues(t, 50, p.Quota["max_snapshot_gb"])
	require.EqualValues(t, 0, p.Usage["snapshots"])
	require.EqualValues(t, 0, p.Usage["snapshot_gb"])
}

const importURL = "https://user:pw@93.184.216.34/ubuntu-24.04.qcow2?sig=secret-token"

type importFacts struct {
	File     string `json:"file"`
	Format   string `json:"format"`
	Checksum string `json:"checksum"`
}

// importEnvHTTP is an env whose location has import storage.
func importEnvHTTP(t *testing.T) *testutil.ServerEnv {
	t.Helper()
	e := newSnapEnv(t)
	e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("local").ExecX(context.Background())
	return e
}

func TestImportSnapshot(t *testing.T) {
	e := importEnvHTTP(t)
	e.RunningServer("web1")
	res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"url": importURL, "location": "eu-1", "name": "imp", "protection": map[string]any{"delete": true}})
	body := e.App.Body(res)
	require.Equal(t, http.StatusCreated, res.StatusCode, body)
	require.NotContains(t, body, "secret-token")
	require.NotContains(t, body, "93.184.216.34")
	var out struct {
		Snapshot struct {
			apiSnap
			Source     string       `json:"source"`
			Import     *importFacts `json:"import"`
			Protection struct {
				Delete bool `json:"delete"`
			} `json:"protection"`
		} `json:"snapshot"`
		Action apiAct `json:"action"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	require.Equal(t, "import", out.Snapshot.Source)
	require.Equal(t, &importFacts{File: "ubuntu-24.04.qcow2", Format: "qcow2", Checksum: ""}, out.Snapshot.Import)
	require.Nil(t, out.Snapshot.Server)
	require.Equal(t, "creating", out.Snapshot.Status)
	require.True(t, out.Snapshot.Protection.Delete)
	require.Equal(t, "import_snapshot", out.Action.Command)
	raw := decodeJSON[map[string]any](t, e.App, e.C.Get("/v1/snapshots/"+itoa(out.Snapshot.ID)), http.StatusOK)
	require.Contains(t, raw, "server")
	require.Nil(t, raw["server"])

	// Server snapshots say so.
	sres := decodeJSON[map[string]any](t, e.App, e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"server": "web1", "name": "srv"}), http.StatusCreated)
	ss := sres["snapshot"].(map[string]any)
	require.Equal(t, "server", ss["source"])
	require.Contains(t, ss, "import")
	require.Nil(t, ss["import"])

	list := func(q string) []string {
		l := decodeJSON[struct {
			Snapshots []apiSnap `json:"snapshots"`
		}](t, e.App, e.C.Get("/v1/snapshots?"+q), http.StatusOK)
		names := []string{}
		for _, x := range l.Snapshots {
			names = append(names, x.Name)
		}
		return names
	}
	require.Equal(t, []string{"imp"}, list("source=import"))
	require.Equal(t, []string{"srv"}, list("source=server"))
	require.Equal(t, []string{"imp", "srv"}, list(""))
	res = e.C.Get("/v1/snapshots?source=bogus")
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, e.App.Body(res))
	require.NotContains(t, e.App.Body(e.C.Get("/v1/snapshots")), "secret-token")

	// A creating import can be renamed but not deleted.
	up := decodeJSON[apiSnap](t, e.App, e.C.Send(http.MethodPut, "/v1/snapshots/"+itoa(out.Snapshot.ID),
		map[string]any{"name": "renamed", "labels": map[string]string{"a": "b"}}), http.StatusOK)
	require.Equal(t, "renamed", up.Name)
	require.Equal(t, map[string]string{"a": "b"}, up.Labels)
	e.App.Ent.Snapshot.UpdateOneID(out.Snapshot.ID).SetDeleteProtected(false).ExecX(context.Background())
	res = e.C.Send(http.MethodDelete, "/v1/snapshots/"+itoa(out.Snapshot.ID), nil)
	require.Equal(t, http.StatusConflict, res.StatusCode)
	require.Equal(t, "locked", errCode(t, e.App, res))
}

func TestImportSnapshotInputErrors(t *testing.T) {
	e := importEnvHTTP(t)
	e.RunningServer("web1")
	for name, body := range map[string]map[string]any{
		"both":        {"server": "web1", "url": importURL, "location": "eu-1"},
		"neither":     {"name": "x"},
		"force stop":  {"url": importURL, "location": "eu-1", "force_stop": true},
		"no location": {"url": importURL},
	} {
		res := e.C.Send(http.MethodPost, "/v1/snapshots", body)
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		require.Equal(t, "invalid_input", errCode(t, e.App, res), name)
	}
	res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"name": "x"})
	require.Contains(t, e.App.Body(res), "give exactly one of server, url and upload")
}

// A snapshot of a server doesn't take the import-only fields; they are refused, not ignored.
func TestSnapshotOfServerRefusesImportFields(t *testing.T) {
	e := importEnvHTTP(t)
	e.RunningServer("web1")
	for field, value := range map[string]any{"location": "eu-1", "format": "qcow2", "checksum": "sha256:" + strings.Repeat("a", 64),
		"os_flavor": "ubuntu", "os_version": "24.04"} {
		res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"server": "web1", field: value})
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, field)
		body := e.App.Body(res)
		require.Contains(t, body, `"invalid_input"`, field)
		require.Contains(t, body, field+" is only for imports")
	}
}

func TestLocationImageImport(t *testing.T) {
	e := newSnapEnv(t)
	ctx := context.Background()
	get := func() (bool, string) {
		t.Helper()
		type ii struct {
			ImageImport struct {
				Available bool   `json:"available"`
				Reason    string `json:"reason"`
			} `json:"image_import"`
		}
		list := decodeJSON[struct {
			Locations []ii `json:"locations"`
		}](t, e.App, e.C.Get("/v1/locations"), http.StatusOK)
		one := decodeJSON[ii](t, e.App, e.C.Get("/v1/locations/"+itoa(e.Location)), http.StatusOK)
		require.Equal(t, list.Locations[0], one)
		return one.ImageImport.Available, one.ImageImport.Reason
	}
	ok, reason := get()
	require.False(t, ok)
	require.Equal(t, "This location has no import storage.", reason)

	e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("local").ExecX(ctx)
	ok, reason = get()
	require.True(t, ok)
	require.Empty(t, reason)

	e.App.Ent.Node.Update().SetEnabled(false).ExecX(ctx)
	ok, reason = get()
	require.False(t, ok)
	require.Equal(t, "No host in this location is online.", reason)

	e.App.Ent.Node.Update().SetEnabled(true).ExecX(ctx)
	require.NoError(t, settings.New(e.App.Ent).SetString(ctx, settings.KeyImageImports, "off"))
	ok, reason = get()
	require.False(t, ok)
	require.Equal(t, "Your admin has turned off image imports.", reason)
}

// withUploads gives the app an upload manager over its own catalog.
func withUploads(t *testing.T) func(*httpapi.Deps) {
	return func(d *httpapi.Deps) {
		_, hooks := httpapi.ServerHooks(d.ProjectHooks, d.CatalogHooks)
		d.CatalogHooks = hooks
		d.Catalog = catalog.New(d.SQL, d.Ent, testutil.CatalogOptions(hooks))
		u := snapshots.NewUploads(snapshots.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog}, time.Minute)
		t.Cleanup(u.Close)
		d.Uploads = u
	}
}

func uploadEnvHTTP(t *testing.T, opts ...func(*httpapi.Deps)) *testutil.ServerEnv {
	t.Helper()
	opts = append([]func(*httpapi.Deps){testutil.QueueOnlyJobs(t), withUploads(t)}, opts...)
	e := testutil.NewServerEnv(testutil.NewApp(t, opts...))
	e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("local").ExecX(context.Background())
	for _, n := range []string{"pve1", "pve2"} {
		e.App.PVE.AddStorage(n, "local", []string{"iso", "import"}, false)
	}
	return e
}

type uploadAnswer struct {
	Snapshot struct {
		apiSnap
		Import *importFacts `json:"import"`
	} `json:"snapshot"`
	Action apiAct `json:"action"`
	Upload *struct {
		Offset   int64 `json:"offset"`
		Size     int64 `json:"size"`
		ChunkMax int64 `json:"chunk_max"`
	} `json:"upload"`
}

type uploadState struct {
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	State  string `json:"state"`
}

// postUpload queues an upload of size bytes and, when ready, marks the import job's pick step as done.
func postUpload(t *testing.T, e *testutil.ServerEnv, size int64, ready bool) uploadAnswer {
	t.Helper()
	res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"upload": map[string]any{"file_name": "disk.qcow2", "size": size},
		"location": "eu-1", "name": "up"})
	out := decodeJSON[uploadAnswer](t, e.App, res, http.StatusCreated)
	if ready {
		e.App.Ent.Snapshot.UpdateOneID(out.Snapshot.ID).SetImportNode("pve1").SetStorage("local-lvm").SetStep(1).ExecX(context.Background())
	}
	return out
}

func putChunk(e *testutil.ServerEnv, c *testutil.Client, id int64, offset string, body []byte) *http.Response {
	hdr := map[string]string{"Content-Type": "application/octet-stream"}
	if offset != "" {
		hdr["Upload-Offset"] = offset
	}
	return c.SendRaw(http.MethodPut, "/v1/snapshots/"+itoa(id)+"/upload", bytes.NewReader(body), hdr)
}

func TestPostSnapshotUpload(t *testing.T) {
	e := uploadEnvHTTP(t)
	res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"upload": map[string]any{"file_name": "disk.qcow2", "size": 4 << 20},
		"location": "eu-1", "name": "up"})
	out := decodeJSON[uploadAnswer](t, e.App, res, http.StatusCreated)
	require.NotNil(t, out.Upload)
	require.Equal(t, int64(0), out.Upload.Offset)
	require.Equal(t, int64(4<<20), out.Upload.Size)
	require.Equal(t, int64(67108864), out.Upload.ChunkMax)
	require.Equal(t, "creating", out.Snapshot.Status)
	require.Equal(t, &importFacts{File: "disk.qcow2", Format: "qcow2"}, out.Snapshot.Import)
	require.Equal(t, "import_snapshot", out.Action.Command)

	// Server and URL creates leave upload out.
	e.RunningServer("web1")
	for name, body := range map[string]map[string]any{"server": {"server": "web1"}, "url": {"url": importURL, "location": "eu-1"}} {
		raw := decodeJSON[map[string]any](t, e.App, e.C.Send(http.MethodPost, "/v1/snapshots", body), http.StatusCreated)
		require.NotContains(t, raw, "upload", name)
	}
}

func TestPostSnapshotUploadExactlyOne(t *testing.T) {
	e := uploadEnvHTTP(t)
	up := map[string]any{"file_name": "disk.qcow2", "size": 1024}
	for name, body := range map[string]map[string]any{
		"url+upload":  {"url": importURL, "upload": up, "location": "eu-1"},
		"none":        {"name": "x"},
		"force stop":  {"upload": up, "location": "eu-1", "force_stop": true},
		"no location": {"upload": up},
	} {
		res := e.C.Send(http.MethodPost, "/v1/snapshots", body)
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		require.Equal(t, "invalid_input", errCode(t, e.App, res), name)
	}
	res := e.C.Send(http.MethodPost, "/v1/snapshots", map[string]any{"url": importURL, "upload": up, "location": "eu-1"})
	require.Contains(t, e.App.Body(res), "give exactly one of server, url and upload")
}

func TestSnapshotUploadChunks(t *testing.T) {
	e := uploadEnvHTTP(t)
	const chunk = 2 << 20
	snap := postUpload(t, e, 2*chunk, true).Snapshot
	img := make([]byte, 2*chunk)
	copy(img, "QFI\xfb")
	for i := 80; i < len(img); i++ {
		img[i] = byte(i * 7)
	}
	path := "/v1/snapshots/" + itoa(snap.ID) + "/upload"
	require.Equal(t, uploadState{Offset: 0, Size: 2 * chunk, State: "waiting"}, decodeJSON[uploadState](t, e.App, e.C.Get(path), http.StatusOK))

	got := decodeJSON[uploadState](t, e.App, putChunk(e, e.C, snap.ID, "0", img[:chunk]), http.StatusOK)
	require.Equal(t, int64(chunk), got.Offset)
	require.Equal(t, int64(2*chunk), got.Size)
	require.Equal(t, uploadState{Offset: chunk, Size: 2 * chunk, State: "receiving"}, decodeJSON[uploadState](t, e.App, e.C.Get(path), http.StatusOK))

	// A chunk from the wrong offset is refused, and says where the upload is.
	res := putChunk(e, e.C, snap.ID, "0", img[:chunk])
	require.Equal(t, http.StatusConflict, res.StatusCode)
	require.Equal(t, "upload_offset_mismatch", errCode(t, e.App, res))

	got = decodeJSON[uploadState](t, e.App, putChunk(e, e.C, snap.ID, itoa(chunk), img[chunk:]), http.StatusOK)
	require.Equal(t, int64(2*chunk), got.Offset)
	require.Equal(t, uploadState{Offset: 2 * chunk, Size: 2 * chunk, State: "processing"}, decodeJSON[uploadState](t, e.App, e.C.Get(path), http.StatusOK))
}

func TestSnapshotUploadMissingOffset(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	for name, off := range map[string]string{"missing": "", "text": "abc", "negative": "-1"} {
		res := putChunk(e, e.C, snap.ID, off, []byte("x"))
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		require.Equal(t, "invalid_input", errCode(t, e.App, res), name)
	}
}

func TestSnapshotUploadChunkTooLarge(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 128<<20, true).Snapshot
	res := putChunk(e, e.C, snap.ID, "0", make([]byte, snapshots.MaxChunk+1))
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, e.App.Body(res))
}

func TestSnapshotUploadNotReadyRetryAfter(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, false).Snapshot
	res := putChunk(e, e.C, snap.ID, "0", []byte("x"))
	require.Equal(t, http.StatusConflict, res.StatusCode)
	require.Equal(t, "upload_not_ready", errCode(t, e.App, res))
	require.Equal(t, "2", res.Header.Get("Retry-After"))
}

func TestSnapshotUploadOtherProject(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	other := e.Admin.CreateProject("other")
	oc := e.Admin.WithProject(other)
	path := "/v1/snapshots/" + itoa(snap.ID) + "/upload"
	for name, res := range map[string]*http.Response{
		"get": oc.Get(path), "put": putChunk(e, oc, snap.ID, "0", []byte("x")), "delete": oc.Send(http.MethodDelete, path, nil),
	} {
		require.Equal(t, http.StatusNotFound, res.StatusCode, name)
	}
	for _, en := range auditEntries(e.App) {
		require.NotEqual(t, "snapshot.cancel_upload", en.Event)
	}
}

func TestSnapshotUploadCancel(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	path := "/v1/snapshots/" + itoa(snap.ID) + "/upload"
	_, en := newAuditProbe(t, e.App).do(e.C, "snapshot.cancel_upload", http.MethodDelete, "/snapshots/"+itoa(snap.ID)+"/upload", nil)
	require.Equal(t, "admin@example.com", en.ActorName)
	require.Equal(t, snap.ID, en.Resources[0].ID)
	require.NotEmpty(t, en.Resources[0].Name)
	res := e.C.Send(http.MethodDelete, path, nil)
	require.Equal(t, http.StatusNoContent, res.StatusCode)
	res = putChunk(e, e.C, snap.ID, "0", []byte("x"))
	require.Equal(t, http.StatusGone, res.StatusCode)
	require.Equal(t, "upload_closed", errCode(t, e.App, res))
}

func TestSnapshotUploadCrossOrigin(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	res := e.C.SendRaw(http.MethodPut, "/v1/snapshots/"+itoa(snap.ID)+"/upload", strings.NewReader("x"),
		map[string]string{"Upload-Offset": "0", "Origin": "https://evil.example", "Content-Type": "application/octet-stream"})
	require.Equal(t, http.StatusForbidden, res.StatusCode, e.App.Body(res))
}

func TestSnapshotUploadNeedsAuth(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	res := e.App.NewClient().SendRaw(http.MethodPut, "/v1/snapshots/"+itoa(snap.ID)+"/upload", strings.NewReader("x"), map[string]string{"Upload-Offset": "0"})
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	// A read-only token can't send chunks.
	ro := e.App.TokenClient(e.Admin.CreateToken(e.Project, "read"))
	res = putChunk(e, ro, snap.ID, "0", []byte("x"))
	require.Equal(t, http.StatusForbidden, res.StatusCode, e.App.Body(res))
}

// A failure on the panel's side while the upload opens is a 500, not a client fault.
func TestSnapshotUploadServerFailureIs500(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	// Without its action the manager can't open the session; that is a database miss, not an apierr.
	e.App.Ent.Action.Delete().ExecX(context.Background())
	res := putChunk(e, e.C, snap.ID, "0", []byte("x"))
	require.Equal(t, http.StatusInternalServerError, res.StatusCode)
	require.Equal(t, "internal_error", errCode(t, e.App, res))
}

// The exemption is for PUT /snapshots/{id}/upload only.
func TestSnapshotUploadExemptionScope(t *testing.T) {
	e := uploadEnvHTTP(t)
	snap := postUpload(t, e, 1024, true).Snapshot
	big := []byte(`{"description":"` + strings.Repeat("a", 1<<20+10) + `"}`)
	for name, path := range map[string]string{
		"json update":    "/v1/snapshots/" + itoa(snap.ID),
		"trailing slash": "/v1/snapshots/" + itoa(snap.ID) + "/upload/",
	} {
		res := e.C.SendRaw(http.MethodPut, path, bytes.NewReader(big), map[string]string{"Content-Type": "application/json", "Upload-Offset": "0"})
		require.NotEqual(t, http.StatusOK, res.StatusCode, name)
		require.NotEqual(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		if name == "json update" {
			require.Equal(t, http.StatusRequestEntityTooLarge, res.StatusCode, name)
		}
		require.NotEmpty(t, res.Header.Get("RateLimit-Limit"), name+" takes rate-limit tokens")
	}
}

// A client's connection dies mid-chunk without closing: its PUT blocks reading the body until a resend frees it.
func TestSnapshotUploadResendAfterDeadConnection(t *testing.T) {
	e := uploadEnvHTTP(t)
	data := make([]byte, 4096)
	copy(data, "QFI\xfb\x00\x00\x00\x03")
	for i := 200; i < len(data); i++ {
		data[i] = byte(i * 7)
	}
	id := postUpload(t, e, int64(len(data)), true).Snapshot.ID
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	first := make(chan int, 1)
	go func() {
		first <- e.C.SendRaw(http.MethodPut, "/v1/snapshots/"+itoa(id)+"/upload", pr,
			map[string]string{"Content-Type": "application/octet-stream", "Upload-Offset": "0"}).StatusCode
	}()
	_, err := pw.Write(data[:1000])
	require.NoError(t, err)
	state := func() uploadState {
		return decodeJSON[uploadState](t, e.App, e.C.Send(http.MethodGet, "/v1/snapshots/"+itoa(id)+"/upload", nil), http.StatusOK)
	}
	require.Eventually(t, func() bool { return state().Offset == 1000 }, 5*time.Second, 10*time.Millisecond)

	st := decodeJSON[uploadState](t, e.App, putChunk(e, e.C, id, "1000", data[1000:]), http.StatusOK)
	require.Equal(t, uploadState{Offset: 4096, Size: 4096, State: "processing"}, st)
	select {
	case code := <-first:
		require.Equal(t, http.StatusConflict, code)
	case <-time.After(5 * time.Second):
		t.Fatal("the dead PUT didn't return")
	}
	row := e.App.Ent.Snapshot.GetX(context.Background(), id)
	stored, ok := e.App.PVE.Volume(*row.ImportVolid)
	require.True(t, ok)
	require.Equal(t, data, stored)
}
