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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

// moveAPI has a project of a user who isn't a panel admin, and pve1 and pve2 with node-local disks.
type moveAPI struct {
	*testutil.ServerEnv
	pid, pve1, pve2 int64
	pc              pve.Client
}

func newMoveAPI(t *testing.T) *moveAPI {
	t.Helper()
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	e.App.Ent.Location.UpdateOneID(e.Location).SetDiskStorage("local-lvm").ExecX(t.Context())
	e.App.PVE.SetStorageAvail("pve1", "local-lvm", 100<<10)
	e.App.PVE.SetStorageAvail("pve2", "local-lvm", 100<<10)
	e.App.CreateUser("owner@example.com", false)
	owner := e.App.Login("owner@example.com")
	m := &moveAPI{ServerEnv: e, pid: owner.CreateProject("shop")}
	e.Project, e.C = m.pid, owner.WithProject(m.pid)
	for _, n := range e.App.Ent.Node.Query().AllX(t.Context()) {
		switch n.Name {
		case "pve1":
			m.pve1 = n.ID
		case "pve2":
			m.pve2 = n.ID
		}
	}
	var err error
	m.pc, err = e.App.Catalog.ProxmoxFor(t.Context(), e.Location)
	require.NoError(t, err)
	return m
}

// server adds a server running on pve1 with a node-local disk and seed ISO.
func (m *moveAPI) server(t *testing.T, name string) (id int64, vmid int) {
	t.Helper()
	s := m.RunningServer(name)
	vmid = 100 + int(s.ServerID)
	file := "nb-srv-" + itoa(s.ServerID) + "-1.iso"
	require.NoError(t, m.pc.UploadISO(t.Context(), "pve1", "local", file, strings.NewReader("seed")))
	disk := "vm-" + strconv.Itoa(vmid) + "-disk-0"
	_, err := m.pc.AllocVolume(t.Context(), "pve1", "local-lvm", vmid, disk, 20)
	require.NoError(t, err)
	for k, v := range map[string]string{"scsi0": "local-lvm:" + disk + ",size=20G", "ide2": "local:iso/" + file + ",media=cdrom",
		"net0": "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1", "serial0": "socket", "cpu": "x86-64-v2-AES"} {
		m.App.PVE.SetVMConfig(vmid, k, v)
	}
	// Past the last create step: the server is finished.
	m.App.Ent.Server.UpdateOneID(s.ServerID).SetCreateStep(100).SetIsoVolid("local:iso/" + file).ExecX(t.Context())
	return s.ServerID, vmid
}

func (m *moveAPI) nodeServers(node int64) string {
	return "/v1/admin/locations/" + itoa(m.Location) + "/nodes/" + itoa(node) + "/servers"
}

func movePath(id int64) string { return "/v1/admin/servers/" + itoa(id) + "/move" }

type apiMoved struct {
	Action struct {
		ID          int64  `json:"id"`
		ProjectName string `json:"project_name"`
		Command     string `json:"command"`
		Status      string `json:"status"`
	} `json:"action"`
}

func (m *moveAPI) startMove(t *testing.T, id int64, body map[string]any) int64 {
	t.Helper()
	return decodeJSON[apiMoved](t, m.App, m.Admin.Send(http.MethodPost, movePath(id), body), http.StatusCreated).Action.ID
}

// work runs the move job of the action to its end, without waiting between its turns.
func (m *moveAPI) work(t *testing.T, actionID int64) {
	t.Helper()
	ctx := context.Background()
	a := m.App.Ent.Action.GetX(ctx, actionID)
	require.NotNil(t, a.RiverJobID)
	j, err := m.App.Jobs.Client.JobGet(ctx, *a.RiverJobID)
	require.NoError(t, err)
	var args servers.MoveServerArgs
	require.NoError(t, json.Unmarshal(j.EncodedArgs, &args))
	w := servers.NewMoveServerWorker(servers.WorkerOptions{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), PollInterval: 10 * time.Millisecond})
	job := &river.Job[servers.MoveServerArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1, MaxAttempts: 1000}, Args: args}
	for range 60 {
		err := w.Work(ctx, job)
		var snooze *river.JobSnoozeError
		if !errors.As(err, &snooze) {
			require.NoError(t, err)
			return
		}
	}
	t.Fatal("the move didn't end")
}

func TestAdminMoveAccess(t *testing.T) {
	m := newMoveAPI(t)
	id, _ := m.server(t, "web")
	jo, _ := member(m.App, m.C, m.pid, "jo@example.com", "member")
	token := m.App.TokenClient(m.C.CreateToken(m.pid, "read_write"))
	for _, r := range []struct {
		method, path string
		body         any
		ok           int
	}{
		{"GET", m.nodeServers(m.pve1), nil, 200},
		{"GET", movePath(id), nil, 200},
		{"POST", movePath(id), map[string]any{}, 201},
	} {
		for _, c := range []*testutil.Client{m.C, jo.WithProject(m.pid)} {
			requireErr(t, m.App, c.Send(r.method, r.path, r.body), 403, "forbidden")
		}
		// As on every admin route, a token isn't a sign-in.
		requireErr(t, m.App, token.Send(r.method, r.path, r.body), 401, "unauthorized")
		require.Equal(t, r.ok, m.Admin.Send(r.method, r.path, r.body).StatusCode, r)
	}
	for _, c := range []*testutil.Client{m.C, token} {
		for _, method := range []string{"GET", "POST"} {
			code := c.Send(method, "/v1/servers/"+itoa(id)+"/move", map[string]any{}).StatusCode
			require.Contains(t, []int{404, 405}, code, method)
		}
	}
}

func TestAdminMoveAPI(t *testing.T) {
	m := newMoveAPI(t)
	id, vmid := m.server(t, "web")
	m.server(t, "db")
	admin := func(res *http.Response, want int) string {
		t.Helper()
		raw := m.App.Body(res)
		require.Equal(t, want, res.StatusCode, raw)
		return raw
	}

	require.JSONEq(t, `{"how":"live","reason":"","restart_reason":"","firewall":false,"pause":"seconds","node":"pve2","notes":[],
		"targets":[{"name":"pve2","ok":true,"needs_override":false,"how":"live","reason":"","restart_reason":"","pause":"seconds","notes":[]}]}`,
		admin(m.Admin.Get(movePath(id)), 200))

	created := m.App.Ent.Server.GetX(t.Context(), id)
	group := m.App.Ent.PlacementGroup.Create().SetProjectID(m.pid).SetName("ha").SetLabels(map[string]string{}).SaveX(t.Context())
	m.App.Ent.Server.UpdateOneID(id).SetPlacementGroupID(group.ID).ExecX(t.Context())
	require.JSONEq(t, `{"servers":[{"id":`+itoa(id)+`,"name":"web","project":{"id":`+itoa(m.pid)+`,"name":"shop"},"status":"running",
		"memory_mb":`+strconv.Itoa(created.MemoryMB)+`,"disk_gb":20,"placement_group":{"id":`+itoa(group.ID)+`,"name":"ha"},"move":null}],
		"meta":{"pagination":{"page":1,"per_page":1,"total_entries":2}}}`, admin(m.Admin.Get(m.nodeServers(m.pve1)+"?per_page=1"), 200))
	require.JSONEq(t, `{"servers":[],"meta":{"pagination":{"page":1,"per_page":25,"total_entries":0}}}`,
		admin(m.Admin.Get(m.nodeServers(m.pve2)), 200))
	requireErr(t, m.App, m.Admin.Get(m.nodeServers(999)), 404, "not_found")
	requireErr(t, m.App, m.Admin.Get("/v1/admin/locations/999/nodes/"+itoa(m.pve1)+"/servers"), 404, "not_found")
	requireErr(t, m.App, m.Admin.Get(movePath(999)), 404, "not_found")
	requireErr(t, m.App, m.Admin.Send("POST", movePath(999), map[string]any{}), 404, "not_found")

	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{"running": "x"}), 422, "invalid_input")
	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{"node": "pve9"}), 422, "move_target_unavailable")
	m.App.Ent.Node.UpdateOneID(m.pve2).SetEnabled(false).ExecX(t.Context())
	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{"node": "pve2"}), 422, "move_override_needed")
	require.JSONEq(t, `[{"name":"pve2","ok":false,"needs_override":true,"how":"live","reason":"switched off for new servers","restart_reason":"","pause":"seconds","notes":[]}]`,
		field(t, admin(m.Admin.Get(movePath(id)), 200), "targets"))
	m.App.Ent.Node.UpdateOneID(m.pve2).SetEnabled(true).ExecX(t.Context())

	// Without VM.Migrate the check says so.
	m.App.Ent.Location.UpdateOneID(m.Location).SetMoveOk(false).ExecX(t.Context())
	require.JSONEq(t, `{"how":"blocked","reason":"The location's token needs VM.Migrate","restart_reason":"","firewall":false,"pause":"","node":"",
		"targets":[],"notes":[]}`, admin(m.Admin.Get(movePath(id)), 200))
	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{}), 409, "move_blocked")
	m.App.Ent.Location.UpdateOneID(m.Location).SetMoveOk(true).ExecX(t.Context())

	res := m.Admin.Send("POST", movePath(id), map[string]any{"node": "pve2", "running": "live"})
	moved := decodeJSON[apiMoved](t, m.App, res, 201).Action
	require.Equal(t, "move_server", moved.Command)
	require.Equal(t, "running", moved.Status)
	require.Equal(t, "shop", moved.ProjectName)
	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{}), 409, "locked")

	type list struct {
		Servers []struct {
			Name string `json:"name"`
			Move *struct {
				ID       int64      `json:"id"`
				ActionID int64      `json:"action_id"`
				Status   string     `json:"status"`
				From     string     `json:"from"`
				To       string     `json:"to"`
				Started  time.Time  `json:"started"`
				Finished *time.Time `json:"finished"`
				Note     string     `json:"note"`
			} `json:"move"`
		} `json:"servers"`
	}
	got := decodeJSON[list](t, m.App, m.Admin.Get(m.nodeServers(m.pve1)), 200)
	require.Len(t, got.Servers, 2)
	mv := got.Servers[0].Move
	require.NotZero(t, mv.ID)
	require.Equal(t, moved.ID, mv.ActionID)
	require.Equal(t, []string{"running", "pve1", "pve2"}, []string{mv.Status, mv.From, mv.To})
	require.False(t, mv.Started.IsZero())
	require.Nil(t, mv.Finished)
	require.Nil(t, got.Servers[1].Move)

	// The list shows the last move, and where the server landed.
	m.work(t, moved.ID)
	got = decodeJSON[list](t, m.App, m.Admin.Get(m.nodeServers(m.pve2)), 200)
	require.Len(t, got.Servers, 1)
	require.Equal(t, "success", got.Servers[0].Move.Status)
	require.NotNil(t, got.Servers[0].Move.Finished)

	m.App.PVE.FailMigrate(vmid, "copy failed")
	m.work(t, m.startMove(t, id, map[string]any{}))
	got = decodeJSON[list](t, m.App, m.Admin.Get(m.nodeServers(m.pve2)), 200)
	last := got.Servers[0].Move
	require.Equal(t, []string{"error", "pve2", "pve1"}, []string{last.Status, last.From, last.To})
	require.Contains(t, last.Note, "copy failed")
}

func field(t *testing.T, raw, key string) string {
	t.Helper()
	var v map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(raw), &v))
	return string(v[key])
}

func TestAdminMoveFirewallAfterPreview(t *testing.T) {
	m := newMoveAPI(t)
	id, vmid := m.server(t, "web")
	require.Equal(t, "false", field(t, m.App.Body(m.Admin.Get(movePath(id))), "firewall"))
	res := m.C.Send("POST", "/v1/firewalls", map[string]any{"name": "fw", "rules": []any{sshRule()},
		"apply_to": []any{serverRes(id)}})
	require.Equal(t, 201, res.StatusCode, m.App.Body(res))
	for _, a := range m.App.Ent.Action.Query().AllX(t.Context()) {
		if a.Status == "running" {
			a.Update().SetStatus("success").ExecX(t.Context())
		}
	}

	before := m.App.Ent.Action.Query().CountX(t.Context())
	requireErr(t, m.App, m.Admin.Send("POST", movePath(id), map[string]any{}), 409, "move_choice_needed")
	require.Equal(t, before, m.App.Ent.Action.Query().CountX(t.Context()))
	require.Zero(t, m.App.Ent.ServerMove.Query().CountX(t.Context()))
	row := m.App.Ent.Server.GetX(t.Context(), id)
	require.Equal(t, "pve1", row.Node)
	require.Equal(t, server.StatusRunning, row.Status)
	vm, _ := m.App.PVE.VM(vmid)
	require.Equal(t, "pve1", vm.Node)
	require.Equal(t, "true", field(t, m.App.Body(m.Admin.Get(movePath(id))), "firewall"))
	m.startMove(t, id, map[string]any{"running": "restart"})
}

// Proxmox not answering isn't a fault of the panel, and the admin is told which node didn't.
func TestAdminMoveProxmoxUnreadable(t *testing.T) {
	m := newMoveAPI(t)
	id, vmid := m.server(t, "web")
	vm := "/nodes/pve1/qemu/" + strconv.Itoa(vmid)
	for _, path := range []string{"/nodes/pve1/storage", "/cluster/resources", vm + "/config", vm + "/snapshot"} {
		for _, method := range []string{"GET", "POST"} {
			m.App.PVE.FailNext(path, http.StatusServiceUnavailable)
			raw := m.App.Body(m.Admin.Send(method, movePath(id), map[string]any{}))
			require.Contains(t, raw, `"pve_unreachable"`, "%s %s", method, path)
			require.Contains(t, raw, "503", "%s %s", method, path)
		}
	}
	require.Zero(t, m.App.Ent.ServerMove.Query().CountX(t.Context()))
	m.App.PVE.FailNext(vm+"/config", http.StatusInternalServerError)
	requireErr(t, m.App, m.Admin.Get(movePath(id)), 503, "pve_unreachable")
}

// Members see a move and its result, and never where the server was or went.
func TestMoveLeaksNoNode(t *testing.T) {
	m := newMoveAPI(t)
	type moveCase struct {
		name, code string
		arm        func(vmid int)
		id         int64
		vmid       int
	}
	failStart := func(node string, vmid int) {
		for range 3 {
			m.App.PVE.FailNext("/nodes/"+node+"/qemu/"+strconv.Itoa(vmid)+"/status/start", http.StatusInternalServerError)
		}
	}
	hostCPU := func(vmid int) {
		m.App.PVE.SetVMConfig(vmid, "cpu", "host")
		m.App.PVE.SetCPU("pve2", pve.CPU{Vendor: "GenuineIntel", Model: "Xeon", Flags: strings.Fields("pni ssse3 cx16 sse4_1 sse4_2 popcnt aes lahf_lm")})
	}
	cases := []*moveCase{
		{name: "good", arm: func(int) {}},
		{name: "failed", code: "move_failed", arm: func(vmid int) { m.App.PVE.FailMigrate(vmid, "copy failed") }},
		{name: "off", code: "move_failed_off", arm: func(vmid int) {
			hostCPU(vmid)
			m.App.PVE.FailMigrate(vmid, "copy failed")
			failStart("pve1", vmid)
		}},
		{name: "stopped", code: "move_not_started", arm: func(vmid int) {
			hostCPU(vmid)
			failStart("pve2", vmid)
		}},
	}
	for _, c := range cases {
		c.id, c.vmid = m.server(t, c.name)
	}
	jo, _ := member(m.App, m.C, m.pid, "jo@example.com", "member")
	jo = jo.WithProject(m.pid)

	// Nothing sends here: the saved bodies are what would be sent.
	wh, _ := addHook(t, m.App, m.C, "/v1/projects/"+itoa(m.pid)+"/webhooks", "https://93.184.215.14", "server")

	var seen []string
	keep := func(c *testutil.Client, path string) string {
		t.Helper()
		res := c.Get(path)
		raw := m.App.Body(res)
		require.Equal(t, 200, res.StatusCode, "%s: %s", path, raw)
		seen = append(seen, raw)
		return raw
	}
	for _, c := range cases {
		c.arm(c.vmid)
		body := map[string]any{"node": "pve2"}
		if c.code == "move_failed_off" || c.code == "move_not_started" {
			body["running"] = "restart"
		}
		act := m.startMove(t, c.id, body)
		keep(jo, "/v1/actions/"+itoa(act))
		m.work(t, act)

		one := keep(jo, "/v1/actions/"+itoa(act))
		var got struct {
			Status string
			Error  *struct{ Code string }
		}
		require.NoError(t, json.Unmarshal([]byte(one), &got))
		if c.code == "" {
			require.Equal(t, "success", got.Status, one)
		} else {
			require.NotNil(t, got.Error, one)
			require.Equal(t, c.code, got.Error.Code, one)
		}
		keep(jo, "/v1/servers/"+itoa(c.id))
		keep(jo, "/v1/servers/"+itoa(c.id)+"/actions")
	}
	keep(jo, "/v1/actions?per_page=50")
	keep(jo, "/v1/servers")
	log := "/v1/projects/" + itoa(m.pid) + "/audit_log"
	require.Contains(t, keep(m.C, log+"?per_page=50"), `"server.move"`)
	for _, format := range []string{"csv", "jsonl"} {
		require.Contains(t, keep(m.C, log+"/export?format="+format), "server.move")
	}

	// Each move is told when it starts and when it ends. There is no live event stream to check.
	sent := 0
	for _, d := range m.App.Ent.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(wh.ID)).AllX(t.Context()) {
		seen = append(seen, d.Body)
		if d.Event == "server.move" {
			sent++
		}
	}
	require.Equal(t, 2*len(cases), sent)

	// The admin's side has the names, so the search would find them.
	require.Contains(t, m.App.Body(m.Admin.Get("/v1/admin/actions?per_page=50")), "pve2")
	for _, raw := range seen {
		for _, secret := range []string{"pve1", "pve2", "local-lvm", "local:", `"local"`, "ceph", "Proxmox", "proxmox"} {
			require.NotContains(t, raw, secret)
		}
	}
}
