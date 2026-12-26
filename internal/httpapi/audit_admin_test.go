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
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func fields(en *ent.AuditEntry) []string {
	out := []string{}
	for _, c := range en.Changes {
		out = append(out, c.Field)
	}
	return out
}

// panelWide checks what every admin entry shares, its first resource and which fields changed.
func panelWide(t *testing.T, en *ent.AuditEntry, first audit.Resource, changed ...string) {
	t.Helper()
	require.NotNil(t, en)
	require.Equal(t, "admin@example.com", en.ActorName)
	require.True(t, en.PanelAdmin)
	require.Nil(t, en.ProjectID)
	require.NotEmpty(t, en.Resources)
	require.Equal(t, first, en.Resources[0])
	require.ElementsMatch(t, append([]string{}, changed...), fields(en))
}

func TestAdminRoutesRecord(t *testing.T) {
	app := testutil.NewApp(t)
	app.SeedPVE()
	admin := app.LoginAdmin()
	p := newAuditProbe(t, app)
	conn := app.PVE.Conn()
	res := func(typ string, id int64, name string) audit.Resource {
		return audit.Resource{Type: typ, ID: id, Name: name}
	}

	// Locations and nodes
	loc := func(name string, over map[string]any) map[string]any {
		b := map[string]any{"name": name, "disk_storage": "ceph", "iso_storage": "local",
			"pve": map[string]any{"url": conn.BaseURL, "token_id": conn.TokenID, "token_secret": conn.Secret, "ca_fingerprint": conn.CAFingerprint}}
		for k, v := range over {
			b[k] = v
		}
		return b
	}
	out, en := p.do(admin, "location.create", "POST", "/admin/locations", loc("eu-1", nil))
	lid := num(t, out, "id")
	panelWide(t, en, res("location", lid, "eu-1"), "url", "token_id", "token_secret", "ca_fingerprint", "disk_storage", "iso_storage",
		"backup_window_start", "backup_window_end")
	require.Nil(t, change(en, "url").Old)
	path := "/admin/locations/" + itoa(lid)
	same := map[string]any{"url": conn.BaseURL, "token_id": conn.TokenID, "ca_fingerprint": conn.CAFingerprint}
	_, en = p.do(admin, "location.update", "PUT", path, loc("eu-2", map[string]any{"disk_storage": "local-lvm", "pve": same}))
	panelWide(t, en, res("location", lid, "eu-2"), "name", "disk_storage")
	require.Equal(t, "ceph", change(en, "disk_storage").Old)
	_, en = p.do(admin, "location.update", "PUT", path, loc("eu-2", map[string]any{"disk_storage": "local-lvm"}))
	panelWide(t, en, res("location", lid, "eu-2"), "token_secret")
	require.True(t, change(en, "token_secret").Secret)
	_, en = p.do(admin, "location.sync_nodes", "POST", path+"/sync_nodes", nil)
	panelWide(t, en, res("location", lid, "eu-2"))
	_, en = p.do(admin, "location.update", "PUT", path+"/placement", map[string]any{"strategy": "fill"})
	panelWide(t, en, res("location", lid, "eu-2"), "placement_strategy")
	node := app.Ent.Node.Query().FirstX(t.Context())
	_, en = p.do(admin, "node.update", "PUT", path+"/nodes/"+itoa(node.ID), map[string]any{"enabled": false})
	panelWide(t, en, res("node", node.ID, node.Name), "enabled")
	require.Equal(t, res("location", lid, "eu-2"), en.Resources[1])

	// Server types
	st := map[string]any{"name": "small", "cores": 1, "memory_mb": 1024, "disk_gb": 10}
	out, en = p.do(admin, "server_type.create", "POST", "/admin/server_types", st)
	tid := num(t, out, "id")
	panelWide(t, en, res("server_type", tid, "small"), "cores", "memory_mb", "disk_gb")
	st["cores"], st["locations"], st["deprecated"] = 2, []int64{lid}, true
	_, en = p.do(admin, "server_type.update", "PUT", "/admin/server_types/"+itoa(tid), st)
	panelWide(t, en, res("server_type", tid, "small"), "cores", "locations", "deprecated")
	require.Equal(t, []any{"eu-2"}, change(en, "locations").New)
	_, en = p.do(admin, "server_type.delete", "DELETE", "/admin/server_types/"+itoa(tid), nil)
	panelWide(t, en, res("server_type", tid, "small"))

	// Images
	img := map[string]any{"name": "ubuntu", "os_flavor": "ubuntu", "os_version": "24.04", "templates": []map[string]any{{"location_id": lid, "vmid": testutil.TemplateVMID}}}
	out, en = p.do(admin, "image.create", "POST", "/admin/images", img)
	iid := num(t, out, "id")
	panelWide(t, en, res("image", iid, "ubuntu"), "os_flavor", "os_version", "templates")
	require.Equal(t, []any{"eu-2: 9000"}, change(en, "templates").New)
	img["description"] = "LTS"
	_, en = p.do(admin, "image.update", "PUT", "/admin/images/"+itoa(iid), img)
	panelWide(t, en, res("image", iid, "ubuntu"), "description")
	_, en = p.do(admin, "image.delete", "DELETE", "/admin/images/"+itoa(iid), nil)
	panelWide(t, en, res("image", iid, "ubuntu"))

	// IP pools
	pool := map[string]any{"location_id": lid, "family": "ipv4", "bridge": "vmbr0", "vlan_tag": 20, "cidr": "10.0.0.0/24",
		"gateway": "10.0.0.1", "dns": []string{"1.1.1.1"}, "range_start": "10.0.0.10", "range_end": "10.0.0.20"}
	out, en = p.do(admin, "ip_pool.create", "POST", "/admin/ip_pools", pool)
	pid := num(t, out, "id")
	panelWide(t, en, res("ip_pool", pid, "10.0.0.0/24"), "family", "bridge", "vlan_tag", "cidr", "gateway", "dns", "range_start", "range_end")
	require.Equal(t, res("location", lid, "eu-2"), en.Resources[1])
	pool["range_end"] = "10.0.0.30"
	delete(pool, "vlan_tag")
	_, en = p.do(admin, "ip_pool.update", "PUT", "/admin/ip_pools/"+itoa(pid), pool)
	panelWide(t, en, res("ip_pool", pid, "10.0.0.0/24"), "range_end", "vlan_tag")
	require.EqualValues(t, 20, change(en, "vlan_tag").Old)
	require.Nil(t, change(en, "vlan_tag").New)
	_, en = p.do(admin, "ip_pool.delete", "DELETE", "/admin/ip_pools/"+itoa(pid), nil)
	panelWide(t, en, res("ip_pool", pid, "10.0.0.0/24"))

	_, en = p.do(admin, "location.delete", "DELETE", path, nil)
	panelWide(t, en, res("location", lid, "eu-2"))

	// Connecting a node with the setup command
	c := createEnrollment(t, app, admin, "home")
	en = p.one("location_enrollment.create")
	covered.add(t, "POST", "/admin/location_enrollments", "location_enrollment.create")
	panelWide(t, en, res("location_enrollment", c.Enrollment.ID, "home"))
	epath := "/admin/location_enrollments/" + itoa(c.Enrollment.ID)
	_, en = p.do(admin, "location_enrollment.token_create", "POST", epath+"/token", nil)
	panelWide(t, en, res("location_enrollment", c.Enrollment.ID, "home"))
	_, en = p.do(admin, "location_enrollment.delete", "DELETE", epath, nil)
	panelWide(t, en, res("location_enrollment", c.Enrollment.ID, "home"))

	// A quota change and a project delete carry the project.
	prj := admin.CreateProject("lab")
	_, en = p.do(admin, "project.quota_update", "PUT", "/admin/projects/"+itoa(prj)+"/quota", map[string]any{
		"max_servers": 1, "max_vcpu": 0, "max_memory_mb": 0, "max_disk_gb": 0, "max_ips": 0})
	require.Equal(t, prj, *en.ProjectID)
	_, en = p.do(admin, "project.delete", "DELETE", "/admin/projects/"+itoa(prj), nil)
	require.Equal(t, prj, *en.ProjectID)
}

func TestEnrollmentFinishRecorded(t *testing.T) {
	app := testutil.NewApp(t)
	c := enrollFlow(t, app)
	byEvent := map[string]*ent.AuditEntry{}
	for _, en := range auditEntries(app) {
		byEvent[en.Event] = en
	}
	panelWide(t, byEvent["location_enrollment.finish"], audit.Resource{Type: "location_enrollment", ID: c.Enrollment.ID, Name: "home"})
	require.Equal(t, "home", byEvent["location.create"].Resources[0].Name)
	covered.add(t, "POST", "/admin/location_enrollments/1/finish", "location_enrollment.finish")
	require.Equal(t, byEvent["location.create"].Resources[0], byEvent["location_enrollment.finish"].Resources[1])
	requireNotLogged(t, app, c.Token, enrollSecret)
}

func TestOSTemplatesRecorded(t *testing.T) {
	app := catalogApp(t)
	app.SeedPVE()
	for _, n := range []string{"pve1", "pve2"} {
		app.PVE.AddStorage(n, "imp", []string{"import", "iso"}, false)
	}
	admin := app.LoginAdmin()
	conn := app.PVE.Conn()
	lid := decode[struct{ ID int64 }](t, app, admin.Send(http.MethodPost, "/v1/admin/locations", map[string]any{
		"name": "eu-1", "disk_storage": "ceph", "iso_storage": "local", "import_storage": "imp",
		"pve": map[string]any{"url": conn.BaseURL, "token_id": conn.TokenID, "token_secret": conn.Secret, "ca_fingerprint": conn.CAFingerprint}})).ID
	p := newAuditProbe(t, app)
	base := "/admin/catalog/debian-13/locations/" + itoa(lid)
	check := func(en *ent.AuditEntry) {
		t.Helper()
		panelWide(t, en, audit.Resource{Type: "os_template", Name: "debian-13"})
		require.Equal(t, audit.Resource{Type: "location", ID: lid, Name: "eu-1"}, en.Resources[1])
	}
	built := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			rows := app.Ent.CatalogBuild.Query().AllX(t.Context())
			return !slices.ContainsFunc(rows, func(b *ent.CatalogBuild) bool { return b.Status != "ready" })
		}, 30*time.Second, 50*time.Millisecond)
	}
	_, en := p.do(admin, "os_template.enable", "POST", base+"/enable", nil)
	check(en)
	built()
	require.Equal(t, 200, admin.Send("POST", "/v1"+base+"/enable", nil).StatusCode)
	require.Empty(t, p.drain(), "it was already on")
	_, en = p.do(admin, "os_template.refresh", "POST", base+"/refresh", nil)
	check(en)
	built()
	_, en = p.do(admin, "os_template.disable", "POST", base+"/disable", nil)
	check(en)
	require.Equal(t, 200, admin.Send("POST", "/v1"+base+"/disable", nil).StatusCode)
	require.Empty(t, p.drain(), "it was already off")
}

func TestSettingsDiff(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	enableTOTP(t, app, admin)
	p := newAuditProbe(t, app)
	body := map[string]any{"self_signup": false, "require_two_factor": "admins"}
	_, en := p.do(admin, "settings.update", "PUT", "/admin/settings", body)
	require.Empty(t, en.Resources)
	require.True(t, en.PanelAdmin)
	require.Equal(t, []string{"require_two_factor"}, fields(en))
	require.Equal(t, "off", change(en, "require_two_factor").Old)
	require.Equal(t, "admins", change(en, "require_two_factor").New)
	body["require_two_factor"], body["signup_domains"], body["self_signup"], body["image_imports"] = "off", []string{"example.com"}, true, "off"
	_, en = p.do(admin, "settings.update", "PUT", "/admin/settings", body)
	require.ElementsMatch(t, []string{"require_two_factor", "signup_domains", "self_signup", "image_imports"}, fields(en))
	_, en = p.do(admin, "settings.update", "PUT", "/admin/settings", body)
	require.Empty(t, en.Changes)
}

func TestAdminSecretsNotRecorded(t *testing.T) {
	e := newSSO(t)
	app, admin := e.App, e.admin
	p := newAuditProbe(t, app)
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	in := emailInput(srv)
	_, en := p.do(admin, "email_settings.update", "PUT", "/admin/settings/email", in)
	require.ElementsMatch(t, []string{"host", "port", "security", "username", "from", "password"}, fields(en))
	require.True(t, change(en, "password").Secret)
	// Some mail services use an API token as the username.
	require.True(t, change(en, "username").Secret)
	require.Nil(t, change(en, "username").New)
	delete(in, "password")
	in["from"] = "nebla@example.test"
	_, en = p.do(admin, "email_settings.update", "PUT", "/admin/settings/email", in)
	require.Equal(t, []string{"from"}, fields(en))
	in["password"] = "marker-smtp-password"
	_, en = p.do(admin, "email_settings.update", "PUT", "/admin/settings/email", in)
	require.Equal(t, []string{"password"}, fields(en))
	p.do(admin, "email_settings.delete", "DELETE", "/admin/settings/email", nil)
	require.Equal(t, 204, admin.Send("DELETE", "/v1/admin/settings/email", nil).StatusCode)
	require.Empty(t, p.drain(), "nothing was saved")

	s := e.settings(map[string]any{"name": "Company"})
	delete(s, "client_secret")
	_, en = p.do(admin, "sso_settings.update", "PUT", "/admin/settings/sso", s)
	require.Equal(t, []string{"name"}, fields(en))
	require.Equal(t, "Authentik", change(en, "name").Old)
	_, en = p.do(admin, "sso_settings.update", "PUT", "/admin/settings/sso", e.settings(map[string]any{"name": "Company"}))
	require.Equal(t, []string{"client_secret"}, fields(en))
	require.True(t, change(en, "client_secret").Secret)
	p.do(admin, "sso_settings.delete", "DELETE", "/admin/settings/sso", nil)
	require.Equal(t, 204, admin.Send("DELETE", "/v1/admin/settings/sso", nil).StatusCode)
	require.Empty(t, p.drain())

	// A password inside the Proxmox address isn't shown either.
	app.SeedPVE()
	conn := app.PVE.Conn()
	res := admin.Send("POST", "/v1/admin/locations", map[string]any{"name": "eu-1", "disk_storage": "ceph", "iso_storage": "local",
		"pve": map[string]any{"url": "https://root:marker-url-password@" + conn.BaseURL[len("https://"):], "token_id": conn.TokenID,
			"token_secret": conn.Secret, "ca_fingerprint": conn.CAFingerprint}})
	require.Equal(t, 201, res.StatusCode, app.Body(res))
	requireNotLogged(t, app, "s3cret-value", "marker-smtp-password", e.idp.Secret, conn.Secret, "marker-url-password")
}
