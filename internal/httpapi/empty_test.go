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
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

func (m *moveAPI) emptyPath(node int64) string {
	return "/v1/admin/locations/" + itoa(m.Location) + "/nodes/" + itoa(node) + "/empty"
}

type apiEmptyRun struct {
	Run *struct {
		ID        int64  `json:"id"`
		Node      string `json:"node"`
		Status    string `json:"status"`
		StartedBy string `json:"started_by"`
		Finished  *string
		Items     []struct {
			ServerID *int64 `json:"server_id"`
			Name     string `json:"name"`
			Project  string `json:"project"`
			State    string `json:"state"`
			Reason   string `json:"reason"`
			To       string `json:"to"`
		} `json:"items"`
	} `json:"run"`
}

// workEmpty runs the open run and its moves to the end.
func (m *moveAPI) workEmpty(t *testing.T, id int64, each func()) {
	t.Helper()
	ctx := context.Background()
	w := servers.NewEmptyNodeWorker(servers.WorkerOptions{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Jobs: func() *jobs.Jobs { return m.App.Jobs }})
	for range 40 {
		err := w.Work(ctx, &river.Job[servers.EmptyNodeArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1}, Args: servers.EmptyNodeArgs{EmptyID: id}})
		each()
		var snooze *river.JobSnoozeError
		if !errors.As(err, &snooze) {
			require.NoError(t, err)
			return
		}
		for _, mv := range m.App.Ent.ServerMove.Query().Where(servermove.FinishedAtIsNil()).AllX(ctx) {
			m.work(t, mv.ActionID)
		}
	}
	t.Fatal("the run doesn't end")
}

func TestEmptyNodeAPI(t *testing.T) {
	m := newMoveAPI(t)
	id, _ := m.server(t, "web")
	path := m.emptyPath(m.pve1)
	require.Nil(t, decodeJSON[apiEmptyRun](t, m.App, m.Admin.Get(path+"/run"), 200).Run)
	requireErr(t, m.App, m.Admin.Send("POST", path+"/stop", nil), 404, "not_found")

	raw := m.App.Body(m.Admin.Get(path))
	require.JSONEq(t, `{"servers":[{"id":`+itoa(id)+`,"name":"web","project":{"id":`+itoa(m.pid)+`,"name":"shop"},"memory_mb":2048,"how":"live",
		"firewall":false,"wait":false,"node":"pve2","reason":"","notes":[]}],"targets":["pve2"],"snapshots":0,"volumes":0,"templates":0,
		"other_guests":0,"reason":""}`, raw)

	requireErr(t, m.App, m.Admin.Send("POST", path, map[string]any{"firewall": "x"}), 422, "invalid_input")
	requireErr(t, m.App, m.Admin.Send("POST", m.emptyPath(m.pve2), map[string]any{}), 409, "empty_blocked")
	log := newAuditProbe(t, m.App)
	_, started := log.do(m.Admin, "node.empty", "POST", strings.TrimPrefix(path, "/v1"), map[string]any{})
	require.Equal(t, "started", string(started.Outcome))
	run := decodeJSON[apiEmptyRun](t, m.App, m.Admin.Get(path+"/run"), 200).Run
	require.Equal(t, []string{"pve1", "running", "web", "shop", "queued"}, []string{run.Node, run.Status, run.Items[0].Name, run.Items[0].Project, run.Items[0].State})
	require.Equal(t, id, *run.Items[0].ServerID)
	require.NotEmpty(t, run.StartedBy)
	require.False(t, m.App.Ent.Node.Query().Where(node.ID(m.pve1)).OnlyX(t.Context()).Enabled)
	requireErr(t, m.App, m.Admin.Send("POST", path, map[string]any{}), 409, "empty_running")
	log.do(m.Admin, "node.empty_stop", "POST", strings.TrimPrefix(path, "/v1")+"/stop", nil)
	require.Equal(t, "stopping", decodeJSON[apiEmptyRun](t, m.App, m.Admin.Get(path+"/run"), 200).Run.Status)
	m.workEmpty(t, run.ID, func() {})
	run = decodeJSON[apiEmptyRun](t, m.App, m.Admin.Get(path+"/run"), 200).Run
	require.Equal(t, "stopped", run.Status)
	require.NotNil(t, run.Finished)

	m.App.PVE.SetDown(true)
	requireErr(t, m.App, m.Admin.Get(path), 503, "pve_unreachable")
}

func TestEmptyNodeAPIIsForAdmins(t *testing.T) {
	m := newMoveAPI(t)
	path := m.emptyPath(m.pve1)
	calls := func(c *testutil.Client, status int, code string) {
		t.Helper()
		requireErr(t, m.App, c.Get(path), status, code)
		requireErr(t, m.App, c.Get(path+"/run"), status, code)
		requireErr(t, m.App, c.Send("POST", path, map[string]any{}), status, code)
		requireErr(t, m.App, c.Send("POST", path+"/stop", nil), status, code)
	}
	calls(m.C, 403, "forbidden")
	calls(m.App.TokenClient(m.Admin.CreateToken(m.Admin.CreateProject("ops"), "read_write")), 401, "unauthorized")
	require.Zero(t, m.App.Ent.NodeEmpty.Query().CountX(t.Context()))
}

// Members learn of a move, but not that a node is being emptied, nor its name.
func TestEmptyLeaksNoNode(t *testing.T) {
	m := newMoveAPI(t)
	good, _ := m.server(t, "good")
	skipped, skippedVM := m.server(t, "skipped")
	failed, failedVM := m.server(t, "failed")
	m.App.PVE.SetHAManaged(skippedVM, true)
	m.App.PVE.FailMigrate(failedVM, "copy failed")
	jo, _ := member(m.App, m.C, m.pid, "jo@example.com", "member")
	jo = jo.WithProject(m.pid)
	wh, _ := addHook(t, m.App, m.C, "/v1/projects/"+itoa(m.pid)+"/webhooks", "https://93.184.215.14", "server")

	seen := map[string]string{}
	keep := func(c *testutil.Client, path string) string {
		t.Helper()
		res := c.Get(path)
		raw := m.App.Body(res)
		require.Equal(t, 200, res.StatusCode, "%s: %s", path, raw)
		seen[path+" "+raw] = raw
		return raw
	}
	log := "/v1/projects/" + itoa(m.pid) + "/audit_log"
	look := func() {
		for _, id := range []int64{good, skipped, failed} {
			keep(jo, "/v1/servers/"+itoa(id))
			keep(jo, "/v1/servers/"+itoa(id)+"/actions")
		}
		keep(jo, "/v1/actions?per_page=50")
		keep(m.C, log+"?per_page=50")
	}
	run := decodeJSON[apiEmptyRun](t, m.App, m.Admin.Send("POST", m.emptyPath(m.pve1), map[string]any{"restart": true}), http.StatusCreated).Run
	m.workEmpty(t, run.ID, look)
	look()
	run = decodeJSON[apiEmptyRun](t, m.App, m.Admin.Get(m.emptyPath(m.pve1)+"/run"), 200).Run
	states := map[string]string{}
	for _, it := range run.Items {
		states[it.Name] = it.State
	}
	require.Equal(t, map[string]string{"good": "moved", "skipped": "skipped", "failed": "failed"}, states)

	for _, format := range []string{"csv", "jsonl"} {
		require.Contains(t, keep(m.C, log+"/export?format="+format), "server.move")
	}
	for _, d := range m.App.Ent.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(wh.ID)).AllX(t.Context()) {
		seen[d.Body] = d.Body
	}
	admin := m.App.Body(m.Admin.Get("/v1/admin/audit_log?per_page=50"))
	require.Contains(t, admin, "node.empty")
	require.True(t, json.Valid([]byte(admin)))
	for _, raw := range seen {
		for _, secret := range []string{"pve1", "pve2", "local-lvm", "local:", `"local"`, "ceph", "node.empty", "roxmox"} {
			require.False(t, strings.Contains(raw, secret), "%s in %s", secret, raw)
		}
	}
}
