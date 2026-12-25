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
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const adminLog = "/v1/admin/audit_log"

func projectLog(id int64) string { return "/v1/projects/" + itoa(id) + "/audit_log" }

type logEntry struct {
	ID    int64  `json:"id"`
	Event string `json:"event"`
	Actor struct {
		Kind string `json:"kind"`
		ID   *int64 `json:"id"`
		Name string `json:"name"`
	} `json:"actor"`
	IP         *string `json:"ip"`
	PanelAdmin bool    `json:"panel_admin"`
	Project    *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"project"`
}

type logPage struct {
	Entries    []json.RawMessage `json:"entries"`
	NextBefore *int64            `json:"next_before"`
}

func (p logPage) parsed(t *testing.T) []logEntry {
	t.Helper()
	out := make([]logEntry, len(p.Entries))
	for i, r := range p.Entries {
		require.NoError(t, json.Unmarshal(r, &out[i]))
	}
	return out
}

func readLog(t *testing.T, app *testutil.App, c *testutil.Client, path string) logPage {
	t.Helper()
	return decodeJSON[logPage](t, app, c.Get(path), 200)
}

func exportLog(t *testing.T, app *testutil.App, c *testutil.Client, path string) string {
	t.Helper()
	res := c.Get(path)
	body := app.Body(res)
	require.Equal(t, 200, res.StatusCode, body)
	return body
}

// seedLog inserts n entries without going through a route.
func seedLog(t *testing.T, app *testutil.App, n int, projectID int64) {
	t.Helper()
	_, err := app.SQL.ExecContext(t.Context(), `insert into audit_entries (created_at, event, outcome, actor_kind, actor_name, panel_admin,
		project_id, project_name, resources, changes)
		select now(), 'server.create', 'succeeded', 'system', 'Nebla', false, nullif($2::bigint, 0), 'p', '[]', '[]' from generate_series(1, $1)`, n, projectID)
	require.NoError(t, err)
}

func TestAuditEventsMatchSpec(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	require.NoError(t, err)
	var got []string
	for _, v := range doc.Components.Schemas["AuditEvent"].Value.Enum {
		got = append(got, v.(string))
	}
	var want []string
	for _, e := range audit.Events() {
		want = append(want, string(e))
	}
	require.ElementsMatch(t, want, got)
}

func TestAuditLogAccess(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	app.CreateUser("owner@example.com", false)
	owner := app.Login("owner@example.com")
	pid := owner.CreateProject("shop")
	clients := map[string]*testutil.Client{"owner": owner}
	for _, role := range []string{"admin", "member", "read_only"} {
		email := role + "@example.org"
		app.CreateUser(email, false)
		c := app.Login(email)
		raw := owner.Invite(pid, email, role)
		require.Equal(t, 200, c.Send("POST", "/v1/invites/"+raw+"/accept", map[string]any{}).StatusCode)
		clients[role] = c
	}
	app.CreateUser("stranger@example.com", false)
	clients["stranger"] = app.Login("stranger@example.com")
	clients["token"] = app.TokenClient(owner.CreateToken(pid, "read_write"))
	clients["nobody"] = app.NewClient()
	clients["panel admin"] = admin
	for name, want := range map[string][2]int{ // on the project's log and on the panel's
		"owner": {200, 403}, "admin": {403, 403}, "member": {403, 403}, "read_only": {403, 403}, "stranger": {404, 403},
		"token": {401, 401}, "nobody": {401, 401}, "panel admin": {404, 200}} {
		for _, suffix := range []string{"", "/export?format=csv", "/export?format=jsonl"} {
			require.Equal(t, want[0], clients[name].Get(projectLog(pid)+suffix).StatusCode, "%s project%s", name, suffix)
			require.Equal(t, want[1], clients[name].Get(adminLog+suffix).StatusCode, "%s panel%s", name, suffix)
		}
	}
}

func TestOwnerNeverSeesOtherProjects(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	ownerID := app.CreateUser("owner@example.com", false).ID
	owner := app.Login("owner@example.com")
	mine, other := owner.CreateProject("mine"), owner.CreateProject("other")
	admin.CreateProject("theirs")
	require.Equal(t, 201, owner.WithProject(other).Send("POST", "/v1/ssh_keys", map[string]any{"name": "k", "public_key": testKey}).StatusCode)
	since, until := url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339)), url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))
	for _, q := range []string{"", "event=project.create", "event=ssh_key.create", "event=session.login", "actor_kind=user", "actor_id=" + itoa(ownerID),
		"outcome=succeeded", "since=" + since, "until=" + until, "before=100000",
		"event=project.create&event=ssh_key.create&actor_kind=user&actor_id=" + itoa(ownerID) + "&outcome=succeeded&since=" + since + "&until=" + until} {
		for _, e := range readLog(t, app, owner, projectLog(mine)+"?"+q).parsed(t) {
			require.Equal(t, mine, e.Project.ID, q)
		}
		if strings.HasPrefix(q, "before") {
			continue
		}
		for line := range strings.Lines(exportLog(t, app, owner, projectLog(mine)+"/export?format=jsonl&"+q)) {
			require.Contains(t, line, fmt.Sprintf(`"project":{"id":%d,`, mine), q)
		}
		rows, err := csv.NewReader(strings.NewReader(exportLog(t, app, owner, projectLog(mine)+"/export?format=csv&"+q))).ReadAll()
		require.NoError(t, err)
		col := slices.Index(rows[0], "project_id")
		for _, r := range rows[1:] {
			require.Equal(t, itoa(mine), r[col], q)
		}
	}
	require.Len(t, readLog(t, app, owner, projectLog(mine)+"?event=project.create").Entries, 1)
	require.Len(t, readLog(t, app, admin, adminLog+"?event=project.create").Entries, 3)
}

func TestAuditFilters(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	app.PostJSON(loginPath, creds("nobody@example.com", "x"))
	events := func(q string) []string {
		out := []string{}
		for _, e := range readLog(t, app, admin, adminLog+"?"+q).parsed(t) {
			out = append(out, e.Event)
		}
		return out
	}
	require.Equal(t, []string{"session.login"}, events("outcome=failed"))
	require.Equal(t, []string{"user.create"}, events("actor_kind=system"))
	require.Equal(t, []string{"session.login", "session.login", "user.create"}, events("event=session.login&event=user.create"))
	require.Equal(t, []string{"session.login"}, events("actor_id="+itoa(app.Ent.User.Query().OnlyIDX(t.Context()))))
	require.Empty(t, events("until="+url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))))
	require.Empty(t, events("since="+url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))))
	for _, q := range []string{"event=nope", "actor_kind=nope", "outcome=nope", "limit=0", "limit=101"} {
		res := admin.Get(adminLog + "?" + q)
		require.Equal(t, 422, res.StatusCode, q)
		require.Equal(t, "invalid_input", errCode(t, app, res))
	}
	require.Equal(t, 422, admin.Get(adminLog+"/export?format=xml").StatusCode)
	require.Equal(t, 422, admin.Get(adminLog+"/export?format=csv&event=nope").StatusCode)
}

func TestOwnerDoesNotSeePanelAdminIP(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	app.CreateUser("owner@example.com", false)
	owner := app.Login("owner@example.com")
	pid := owner.CreateProject("shop")
	admin.SetQuota(pid, 1, 0, 0, 0, 0)
	const q = "event=project.quota_update&event=project.create"

	es := readLog(t, app, owner, projectLog(pid)+"?"+q).parsed(t)
	require.Len(t, es, 2)
	require.Equal(t, "admin@example.com", es[0].Actor.Name)
	require.True(t, es[0].PanelAdmin)
	require.Nil(t, es[0].IP)
	require.NotNil(t, es[1].IP, "members' own addresses are shown")
	for _, e := range readLog(t, app, admin, adminLog+"?"+q).parsed(t) {
		require.NotNil(t, e.IP)
	}
	lines := strings.Split(exportLog(t, app, owner, projectLog(pid)+"/export?format=jsonl&"+q), "\n")
	require.Contains(t, lines[0], `"ip":null`)
	require.NotContains(t, lines[1], `"ip":null`)
	ips := func(c *testutil.Client, path string) []string {
		rows, err := csv.NewReader(strings.NewReader(exportLog(t, app, c, path+"/export?format=csv&"+q))).ReadAll()
		require.NoError(t, err)
		col := slices.Index(rows[0], "ip")
		return []string{rows[1][col], rows[2][col]}
	}
	require.Equal(t, []string{"", "127.0.0.1"}, ips(owner, projectLog(pid)))
	require.Equal(t, []string{"127.0.0.1", "127.0.0.1"}, ips(admin, adminLog))
}

func TestAuditPaging(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	pid := admin.CreateProject("p")
	app.Ent.AuditEntry.Delete().ExecX(t.Context())
	seedLog(t, app, 120, pid)
	var want []int64
	for _, e := range auditEntries(app) {
		want = append(want, e.ID)
	}
	slices.Reverse(want)
	for _, base := range []string{adminLog, projectLog(pid)} {
		var got []int64
		path, pages := base, 0
		for {
			p := readLog(t, app, admin, path)
			for _, e := range p.parsed(t) {
				got = append(got, e.ID)
			}
			pages++
			seedLog(t, app, 7, pid) // arrives while someone is reading
			if p.NextBefore == nil {
				break
			}
			path = base + "?before=" + itoa(*p.NextBefore)
		}
		require.Equal(t, 3, pages)
		require.Equal(t, want, got)
		_, err := app.SQL.ExecContext(t.Context(), `delete from audit_entries where id > $1`, want[0])
		require.NoError(t, err)
	}
	require.Len(t, readLog(t, app, admin, adminLog+"?limit=5").Entries, 5)
	p := readLog(t, app, admin, adminLog+"?limit=60&before="+itoa(want[59]))
	require.Len(t, p.Entries, 60)
	require.Nil(t, p.NextBefore, "a full last page is still the last")
}

func TestExportFormats(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	evil := []string{"=1+1", "+1", "-1", "@SUM(A1)", "\ttab", "\rcr"}
	for _, n := range evil {
		app.Ent.AuditEntry.Create().SetEvent("server.update").SetActorKind("user").SetActorID(9).SetActorName(n).SetProjectID(77).SetProjectName(n).
			SetResources([]audit.Resource{{Type: "server", ID: 3, Name: n}}).
			SetChanges([]audit.Change{{Field: "name", Old: "a,\"b\"\nc", New: n}}).ExecX(t.Context())
	}
	const q = "/export?event=server.update&format="
	res := admin.Get(adminLog + q + "csv")
	require.Equal(t, "text/csv; charset=utf-8", res.Header.Get("Content-Type"))
	require.Equal(t, `attachment; filename="nebla-audit-`+time.Now().UTC().Format("2006-01-02")+`.csv"`, res.Header.Get("Content-Disposition"))
	require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	rows, err := csv.NewReader(strings.NewReader(app.Body(res))).ReadAll()
	require.NoError(t, err)
	require.Equal(t, []string{"id", "created_at", "event", "outcome", "actor_kind", "actor_id", "actor_name", "ip", "panel_admin",
		"project_id", "project_name", "resources", "changes", "action_id", "error_code"}, rows[0])
	require.Len(t, rows, len(evil)+1)
	for i, r := range rows[1:] {
		n := evil[len(evil)-1-i]
		require.Equal(t, "'"+n, r[6])
		require.Equal(t, "'"+n, r[10])
		for _, cell := range r {
			require.False(t, cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])), "%q", cell)
		}
	}

	res = admin.Get(adminLog + q + "jsonl")
	require.Equal(t, "application/jsonl", res.Header.Get("Content-Type"))
	require.Contains(t, res.Header.Get("Content-Disposition"), ".jsonl")
	lines := strings.Split(strings.TrimSuffix(app.Body(res), "\n"), "\n")
	list := readLog(t, app, admin, adminLog+"?event=server.update").Entries
	require.Len(t, lines, len(evil))
	for i, l := range lines {
		require.JSONEq(t, string(list[i]), l, "a line is the API's entry")
		require.NotContains(t, l, "'")
	}
}

func TestExportIsRecorded(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	pid := admin.CreateProject("shop")
	p := newAuditProbe(t, app)
	require.Contains(t, exportLog(t, app, admin, projectLog(pid)+"/export?format=jsonl&event=project.create&event=audit_log.export&outcome=succeeded"),
		`"event":"audit_log.export"`, "saved before the file starts")
	en := p.one("audit_log.export")
	require.Equal(t, pid, *en.ProjectID)
	require.False(t, en.PanelAdmin)
	require.Equal(t, "jsonl", change(en, "format").New)
	require.Equal(t, []any{"project.create", "audit_log.export"}, change(en, "event").New)
	require.Equal(t, "succeeded", change(en, "outcome").New)
	require.Len(t, en.Changes, 3)
	exportLog(t, app, admin, adminLog+"/export?format=csv")
	en = p.one("audit_log.export")
	require.Nil(t, en.ProjectID)
	require.True(t, en.PanelAdmin)
	require.Equal(t, 422, admin.Get(adminLog+"/export?format=csv&event=nope").StatusCode)
	require.Empty(t, p.drain())
}

// The panel's ReadTimeout must not end a download that takes longer than it.
func TestExportOutlivesReadTimeout(t *testing.T) {
	var deps httpapi.Deps
	app := testutil.NewApp(t, func(d *httpapi.Deps) { deps = *d })
	app.LoginAdmin()
	const n = 60_000
	seedLog(t, app, n, 0)
	srv := httptest.NewUnstartedServer(httpapi.New(deps))
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	login := app.PostJSON(loginPath, creds("admin@example.com", testutil.Password))
	req, _ := http.NewRequest("GET", srv.URL+adminLog+"/export?format=jsonl&event=server.create", nil)
	req.AddCookie(login.Cookies()[0])
	res := app.Do(req)
	defer res.Body.Close()
	require.Equal(t, 200, res.StatusCode)
	time.Sleep(700 * time.Millisecond)
	lines := 0
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		lines++
	}
	require.NoError(t, sc.Err())
	require.Equal(t, n, lines)
}

// A file that broke off must look broken, not finished.
func TestExportFailureCutsTheDownload(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	seedLog(t, app, 3000, 0)
	// An entry on the second page that can't be read.
	_, err := app.SQL.ExecContext(t.Context(), `update audit_entries set changes = '{"not":"a list"}' where id = (select max(id) - 1500 from audit_entries)`)
	require.NoError(t, err)
	res := admin.Get(adminLog + "/export?format=jsonl")
	require.Equal(t, 200, res.StatusCode)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.Error(t, err)
	require.NotContains(t, string(body), "internal_error")
}

func TestRetentionSetting(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	const path = "/v1/admin/settings"
	get := func() int {
		return decodeJSON[struct {
			Days int `json:"audit_retention_days"`
		}](t, app, admin.Get(path), 200).Days
	}
	put := func(days int) *http.Response {
		return admin.Send("PUT", path, map[string]any{"self_signup": false, "audit_retention_days": days})
	}
	require.Equal(t, 365, get())
	for _, bad := range []int{-1, 1, 29, 3651} {
		res := put(bad)
		require.Equal(t, 422, res.StatusCode, bad)
		require.Equal(t, "invalid_input", errCode(t, app, res))
	}
	for _, ok := range []int{30, 3650, 0} {
		require.Equal(t, 200, put(ok).StatusCode, ok)
		require.Equal(t, ok, get())
	}
	p := newAuditProbe(t, app)
	require.Equal(t, 200, put(90).StatusCode)
	en := p.one("settings.update")
	require.Equal(t, []string{"audit_retention_days"}, fields(en))
	require.EqualValues(t, 0, change(en, "audit_retention_days").Old)
	require.Equal(t, 200, admin.Send("PUT", path, map[string]any{"self_signup": false}).StatusCode)
	require.Equal(t, 90, get(), "left out keeps it")

	// A value that can't be read is an error, but saving a good one repairs it.
	require.NoError(t, settings.New(app.Ent).SetString(t.Context(), settings.KeyAuditRetentionDays, "soon"))
	require.Equal(t, 500, admin.Get(path).StatusCode)
	p.drain()
	require.Equal(t, 200, put(60).StatusCode)
	require.Equal(t, 60, get())
	en = p.one("settings.update")
	require.Equal(t, []string{"audit_retention_days"}, fields(en), "the readable settings didn't change")
	require.Nil(t, change(en, "audit_retention_days").Old)
}
