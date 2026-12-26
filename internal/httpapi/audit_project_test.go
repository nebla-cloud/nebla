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
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/volume"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEitjHs2CVYuPRJOo7j82cP3igjHJ0mw8PdzbkSu+IJr test"

// auditProbe sends requests and hands back the entries each one saved.
type auditProbe struct {
	t    *testing.T
	app  *testutil.App
	last int64
}

func newAuditProbe(t *testing.T, app *testutil.App) *auditProbe {
	p := &auditProbe{t: t, app: app}
	p.drain()
	return p
}

func (p *auditProbe) drain() []*ent.AuditEntry {
	var out []*ent.AuditEntry
	for _, e := range auditEntries(p.app) {
		if e.ID > p.last {
			out = append(out, e)
		}
	}
	if len(out) > 0 {
		p.last = out[len(out)-1].ID
	}
	return out
}

// do sends the request, expects a 2xx, and returns the response and the one entry named event.
func (p *auditProbe) do(c *testutil.Client, event, method, path string, body any) (map[string]any, *ent.AuditEntry) {
	p.t.Helper()
	p.drain()
	res := c.Send(method, "/v1"+path, body)
	raw := p.app.Body(res)
	require.Less(p.t, res.StatusCode, 300, "%s %s: %s", method, path, raw)
	var out map[string]any
	_ = json.Unmarshal([]byte(raw), &out)
	var found *ent.AuditEntry
	var got []string
	for _, e := range p.drain() {
		got = append(got, e.Event)
		if e.Event == event {
			require.Nil(p.t, found, "%s recorded twice", event)
			found = e
		}
	}
	require.NotNil(p.t, found, "%s %s recorded %v, want %s", method, path, got, event)
	covered.add(p.t, method, path, event)
	return out, found
}

func num(t *testing.T, m map[string]any, path ...string) int64 {
	t.Helper()
	var v any = m
	for _, k := range path {
		o, _ := v.(map[string]any)
		v = o[k]
	}
	f, ok := v.(float64)
	require.True(t, ok, "%v in %v", path, m)
	return int64(f)
}

func change(e *ent.AuditEntry, field string) *audit.Change {
	for i := range e.Changes {
		if e.Changes[i].Field == field {
			return &e.Changes[i]
		}
	}
	return nil
}

func TestProjectRoutesRecord(t *testing.T) {
	ctx := context.Background()
	e := newNetEnv(t)
	p := newAuditProbe(t, e.App)
	pid := e.Project
	proj := fmt.Sprintf("/projects/%d", pid)
	// check covers what every project entry shares, then the named changes.
	check := func(en *ent.AuditEntry, typ string, id int64, name string, changed ...string) {
		t.Helper()
		require.Equal(t, "admin@example.com", en.ActorName)
		require.Equal(t, "user", string(en.ActorKind))
		require.NotNil(t, en.IP)
		require.Equal(t, pid, *en.ProjectID)
		require.NotEmpty(t, en.Resources)
		require.Equal(t, audit.Resource{Type: typ, ID: id, Name: name}, en.Resources[0])
		got := []string{}
		for _, c := range en.Changes {
			got = append(got, c.Field)
		}
		require.ElementsMatch(t, append([]string{}, changed...), got)
	}

	// SSH keys
	out, en := p.do(e.C, "ssh_key.create", "POST", "/ssh_keys", map[string]any{"name": "laptop", "public_key": testKey})
	key := num(t, out, "id")
	check(en, "ssh_key", key, "laptop", "fingerprint")
	_, en = p.do(e.C, "ssh_key.update", "PUT", fmt.Sprintf("/ssh_keys/%d", key), map[string]any{"name": "desk"})
	check(en, "ssh_key", key, "desk", "name")
	require.Equal(t, "laptop", change(en, "name").Old)
	_, en = p.do(e.C, "ssh_key.update", "PUT", fmt.Sprintf("/ssh_keys/%d", key), map[string]any{"name": "desk"})
	check(en, "ssh_key", key, "desk")
	_, en = p.do(e.C, "ssh_key.delete", "DELETE", fmt.Sprintf("/ssh_keys/%d", key), nil)
	check(en, "ssh_key", key, "desk")

	// Firewalls
	web := e.RunningServer("web")
	ssh := map[string]any{"direction": "in", "protocol": "tcp", "port": "22", "source_ips": []string{"0.0.0.0/0"}}
	out, en = p.do(e.C, "firewall.create", "POST", "/firewalls", map[string]any{"name": "fw", "rules": []any{ssh}})
	fw := num(t, out, "firewall", "id")
	fwp := fmt.Sprintf("/firewalls/%d", fw)
	check(en, "firewall", fw, "fw", "rules")
	require.Equal(t, []any{"in tcp 22 0.0.0.0/0"}, change(en, "rules").New)
	_, en = p.do(e.C, "firewall.update", "PUT", fwp, map[string]any{"name": "edge", "labels": map[string]string{"a": "b"}})
	check(en, "firewall", fw, "edge", "name", "labels")
	_, en = p.do(e.C, "firewall.apply", "POST", fwp+"/actions/apply_to_resources", map[string]any{"apply_to": []any{serverRes(web.ServerID)}})
	check(en, "firewall", fw, "edge")
	require.Equal(t, audit.Resource{Type: "server", ID: web.ServerID, Name: "web"}, en.Resources[1])
	// Applying it again or removing it from a server it isn't on changes nothing.
	other := e.RunningServer("other")
	p.drain()
	require.Equal(t, 201, e.C.Send("POST", "/v1"+fwp+"/actions/apply_to_resources", map[string]any{"apply_to": []any{serverRes(web.ServerID)}}).StatusCode)
	require.Equal(t, 201, e.C.Send("POST", "/v1"+fwp+"/actions/remove_from_resources", map[string]any{"remove_from": []any{serverRes(other.ServerID)}}).StatusCode)
	require.Empty(t, p.drain())
	_, en = p.do(e.C, "firewall.set_rules", "POST", fwp+"/actions/set_rules", map[string]any{"rules": []any{}})
	check(en, "firewall", fw, "edge", "rules")
	_, en = p.do(e.C, "firewall.remove", "POST", fwp+"/actions/remove_from_resources", map[string]any{"remove_from": []any{serverRes(web.ServerID), serverRes(other.ServerID)}})
	check(en, "firewall", fw, "edge")
	require.Len(t, en.Resources, 2, "only the server it was on")
	_, en = p.do(e.C, "firewall.apply", "POST", fwp+"/actions/apply_to_resources", map[string]any{"apply_to": []any{selectorRes("role=db")}})
	check(en, "firewall", fw, "edge", "label_selectors")
	_, en = p.do(e.C, "firewall.delete", "DELETE", fwp, nil)
	check(en, "firewall", fw, "edge")

	// Networks
	out, en = p.do(e.C, "network.create", "POST", "/networks", map[string]any{"name": "lan", "location": "eu-1"})
	nid := num(t, out, "network", "id")
	check(en, "network", nid, "lan", "ip_range")
	_, en = p.do(e.C, "network.update", "PUT", fmt.Sprintf("/networks/%d", nid), map[string]any{"name": "lan2"})
	check(en, "network", nid, "lan2", "name")
	_, en = p.do(e.C, "network.delete", "DELETE", fmt.Sprintf("/networks/%d", nid), nil)
	check(en, "network", nid, "lan2")

	// Placement groups
	out, en = p.do(e.C, "placement_group.create", "POST", "/placement_groups", map[string]any{"name": "ha"})
	gid := num(t, out, "placement_group", "id")
	check(en, "placement_group", gid, "ha")
	_, en = p.do(e.C, "placement_group.update", "PUT", fmt.Sprintf("/placement_groups/%d", gid), map[string]any{"name": "ha2"})
	check(en, "placement_group", gid, "ha2", "name")
	_, en = p.do(e.C, "server.update", "PUT", fmt.Sprintf("/servers/%d", web.ServerID), map[string]any{"placement_group": "ha2"})
	check(en, "server", web.ServerID, "web", "placement_group")
	_, en = p.do(e.C, "placement_group.delete", "DELETE", fmt.Sprintf("/placement_groups/%d", gid), nil)
	check(en, "placement_group", gid, "ha2")

	// Primary and floating IPs
	out, en = p.do(e.C, "primary_ip.create", "POST", "/primary_ips", map[string]any{"name": "pip", "type": "ipv4", "location": "eu-1"})
	ip := num(t, out, "primary_ip", "id")
	check(en, "primary_ip", ip, "pip", "ip")
	_, en = p.do(e.C, "primary_ip.update", "PUT", fmt.Sprintf("/primary_ips/%d", ip), map[string]any{"name": "pip2", "auto_delete": false, "description": "d"})
	check(en, "primary_ip", ip, "pip2", "name", "auto_delete", "description")
	_, en = p.do(e.C, "primary_ip.delete", "DELETE", fmt.Sprintf("/primary_ips/%d", ip), nil)
	check(en, "primary_ip", ip, "pip2")
	out, en = p.do(e.C, "floating_ip.create", "POST", "/floating_ips", map[string]any{"name": "vip", "type": "ipv4", "location": "eu-1"})
	ip = num(t, out, "floating_ip", "id")
	check(en, "floating_ip", ip, "vip", "ip")
	_, en = p.do(e.C, "floating_ip.update", "PUT", fmt.Sprintf("/floating_ips/%d", ip), map[string]any{"protection": map[string]any{"delete": true}})
	check(en, "floating_ip", ip, "vip", "delete_protected")
	require.Equal(t, false, change(en, "delete_protected").Old)

	// Servers, volumes, snapshots
	_, en = p.do(e.C, "server.update", "PUT", fmt.Sprintf("/servers/%d", web.ServerID), map[string]any{"name": "web2", "protection": map[string]any{"rebuild": true}})
	check(en, "server", web.ServerID, "web2", "name", "rebuild_protected")
	_, en = p.do(e.C, "server.console_open", "POST", fmt.Sprintf("/servers/%d/actions/request_console", web.ServerID), nil)
	check(en, "server", web.ServerID, "web2")
	vol := e.App.Ent.Volume.Create().SetProjectID(pid).SetLocationID(e.Location).SetName("data").
		SetLabels(map[string]string{}).SetSizeGB(10).SetStorage("ceph").SetStatus(volume.StatusAvailable).SaveX(ctx)
	_, en = p.do(e.C, "volume.update", "PUT", fmt.Sprintf("/volumes/%d", vol.ID), map[string]any{"name": "data2"})
	check(en, "volume", vol.ID, "data2", "name")
	snap := e.App.Ent.Snapshot.Create().SetProjectID(pid).SetLocationID(e.Location).SetName("s").SetLabels(map[string]string{}).
		SetSizeGB(10).SetVmid(9001).SetNode("").SetStatus("available").SetImageID(e.Image).SetOsFlavor("ubuntu").SetOsVersion("24.04").SaveX(ctx)
	_, en = p.do(e.C, "snapshot.update", "PUT", fmt.Sprintf("/snapshots/%d", snap.ID), map[string]any{"description": "before upgrade"})
	check(en, "snapshot", snap.ID, "s", "description")

	// Tokens
	out, en = p.do(e.Admin, "api_token.create", "POST", proj+"/tokens", map[string]any{"name": "ci", "permission": "read_write"})
	tok := e.App.Ent.APIToken.Query().OnlyX(ctx)
	check(en, "api_token", tok.ID, "ci", "permission")
	for _, x := range auditEntries(e.App) {
		b, err := json.Marshal(x)
		require.NoError(t, err)
		require.NotContains(t, string(b), out["token"])
	}
	_, en = p.do(e.Admin, "api_token.delete", "DELETE", fmt.Sprintf("%s/tokens/%d", proj, tok.ID), nil)
	check(en, "api_token", tok.ID, "ci")

	// Members and invites
	bob := e.App.CreateUser("bob@example.com", false)
	_, en = p.do(e.Admin, "invite.create", "POST", proj+"/invites", map[string]any{"email": "gone@example.com", "role": "member"})
	inv := e.App.Ent.Invite.Query().OnlyX(ctx)
	check(en, "invite", inv.ID, "gone@example.com", "role")
	_, en = p.do(e.Admin, "invite.revoke", "DELETE", fmt.Sprintf("%s/invites/%d", proj, inv.ID), nil)
	check(en, "invite", inv.ID, "gone@example.com")
	raw := e.Admin.Invite(pid, "bob@example.com", "admin")
	_, en = p.do(e.App.Login("bob@example.com"), "invite.accept", "POST", "/invites/"+raw+"/accept", map[string]any{})
	require.Equal(t, "bob@example.com", en.ActorName)
	require.Equal(t, audit.Resource{Type: "user", ID: bob.ID, Name: "bob@example.com"}, en.Resources[0])
	require.Equal(t, "admin", change(en, "role").New)
	b, err := json.Marshal(en)
	require.NoError(t, err)
	require.NotContains(t, string(b), raw)
	bobs := e.App.Login("bob@example.com")
	bobs.CreateToken(pid, "read")
	bobs.Invite(pid, "carl@example.com", "member")
	member := fmt.Sprintf("%s/members/%d", proj, bob.ID)
	_, en = p.do(e.Admin, "member.update", "PUT", member, map[string]any{"role": "member"})
	check(en, "user", bob.ID, "bob@example.com", "role", "api_tokens_revoked", "invites_revoked")
	require.Equal(t, "admin", change(en, "role").Old)
	require.EqualValues(t, 1, change(en, "api_tokens_revoked").New)
	require.EqualValues(t, 1, change(en, "invites_revoked").New)
	_, en = p.do(e.Admin, "member.remove", "DELETE", member, nil)
	check(en, "user", bob.ID, "bob@example.com", "role")

	// Projects
	_, en = p.do(e.Admin, "project.update", "PUT", proj, map[string]any{"name": "shop"})
	check(en, "project", pid, "shop", "name")
	_, en = p.do(e.Admin, "project.quota_update", "PUT", fmt.Sprintf("/admin/projects/%d/quota", pid), map[string]any{
		"max_servers": 3, "max_vcpu": 0, "max_memory_mb": 0, "max_disk_gb": 0, "max_ips": 0})
	check(en, "project", pid, "shop", "max_servers")
	require.True(t, en.PanelAdmin)
}

func TestTokenActorRecorded(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	pid := admin.CreateProject("p")
	c := app.TokenClient(admin.CreateToken(pid, "read_write"))
	_, en := newAuditProbe(t, app).do(c, "ssh_key.create", "POST", "/ssh_keys", map[string]any{"name": "k", "public_key": testKey})
	require.Equal(t, "token", string(en.ActorKind))
	require.Equal(t, "test", en.ActorName)
}

func TestCreateAndDeleteProjectKeepsEntries(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	p := newAuditProbe(t, app)
	out, en := p.do(admin, "project.create", "POST", "/projects", map[string]any{"name": "lab"})
	pid := num(t, out, "id")
	require.Equal(t, "lab", en.ProjectName)
	n := len(auditEntries(app))
	_, en = p.do(admin, "project.delete", "DELETE", fmt.Sprintf("/projects/%d", pid), nil)
	require.Equal(t, "lab", en.ProjectName)
	require.Equal(t, "lab", en.Resources[0].Name)
	require.False(t, en.PanelAdmin)
	require.Len(t, auditEntries(app), n+1)

	out, _ = p.do(admin, "project.create", "POST", "/projects", map[string]any{"name": "lab2"})
	_, en = p.do(admin, "project.delete", "DELETE", fmt.Sprintf("/admin/projects/%d", num(t, out, "id")), nil)
	require.True(t, en.PanelAdmin)
}

// A refused change must leave nothing behind, even when it got as far as recording.
func TestRefusedChangeLeavesNoEntry(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	e.Admin.SetQuota(e.Project, 1, 0, 0, 0, 0)
	e.CreateServer("one", nil)
	n := len(auditEntries(e.App))
	res := e.C.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "two", "server_type": "small", "image": "ubuntu", "location": "eu-1"})
	require.Equal(t, 422, res.StatusCode)
	require.True(t, strings.Contains(e.App.Body(res), "quota_exceeded"))
	require.Len(t, auditEntries(e.App), n)
}

// Deleting an account takes its API tokens and invites with it, which the project's owner has to be able to see.
func TestDeletedUserTokensRecorded(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	pid := admin.CreateProject("p")
	bob := app.CreateUser("bob@example.com", false)
	raw := admin.Invite(pid, "bob@example.com", "admin")
	c := app.Login("bob@example.com")
	require.Less(t, c.Send("POST", "/v1/invites/"+raw+"/accept", map[string]any{}).StatusCode, 300)
	c.CreateToken(pid, "read")
	c.Invite(pid, "carl@example.com", "member")
	_, en := newAuditProbe(t, app).do(admin, "member.remove", "DELETE", fmt.Sprintf("/admin/users/%d", bob.ID), nil)
	require.ElementsMatch(t, []string{"role", "api_tokens_revoked", "invites_revoked"}, fields(en))
	require.EqualValues(t, 1, change(en, "api_tokens_revoked").New)
}
