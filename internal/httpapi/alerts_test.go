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
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/ent/alertstate"
	"github.com/nebla-cloud/nebla/internal/ent/serverdiskreading"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type apiAlert struct {
	ID          int64          `json:"id"`
	CreatedAt   time.Time      `json:"created_at"`
	Name        string         `json:"name"`
	Metric      string         `json:"metric"`
	Limit       int            `json:"limit"`
	ForMinutes  int            `json:"for_minutes"`
	Scope       string         `json:"scope"`
	Selector    string         `json:"selector"`
	Targets     []string       `json:"targets"`
	Remind      string         `json:"remind"`
	Enabled     bool           `json:"enabled"`
	Recipients  []apiRecipient `json:"recipients"`
	Covered     int            `json:"covered"`
	ActiveCount int            `json:"active_count"`
	Unreadable  []struct {
		ServerID     int64 `json:"server_id"`
		Name, Reason string
	} `json:"unreadable"`
}

type apiRecipient struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email *string `json:"email"`
}

type apiIncident struct {
	ID         int64   `json:"id"`
	AlertID    int64   `json:"alert_id"`
	AlertName  string  `json:"alert_name"`
	Target     string  `json:"target"`
	TargetName string  `json:"target_name"`
	Value      float64 `json:"value"`
	EndedAt    *string `json:"ended_at"`
	EndReason  *string `json:"end_reason"`
}

type apiIncidents struct {
	Incidents  []apiIncident `json:"incidents"`
	NextBefore *int64        `json:"next_before"`
}

// alertBody is "CPU above 90% for 10 minutes" on all servers, with the given fields changed.
func alertBody(edit map[string]any) map[string]any {
	out := map[string]any{"name": "High CPU", "metric": "server_cpu", "limit": 90, "for_minutes": 10, "scope": "all", "selector": "",
		"targets": []string{}, "remind": "never", "recipients": []int64{}, "enabled": true}
	maps.Copy(out, edit)
	return out
}

func addAlert(t *testing.T, app *testutil.App, c *testutil.Client, edit map[string]any) apiAlert {
	t.Helper()
	return decodeJSON[apiAlert](t, app, c.Send("POST", "/v1/alerts", alertBody(edit)), 201)
}

func requireErr(t *testing.T, app *testutil.App, res *http.Response, status int, code string) {
	t.Helper()
	require.Equal(t, code, decodeJSON[struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}](t, app, res, status).Error.Code)
}

// member adds a user to a project of owner and returns their client and id.
func member(app *testutil.App, owner *testutil.Client, pid int64, email, role string) (*testutil.Client, int64) {
	u := app.CreateUser(email, false)
	c := app.Login(email)
	c.Send("POST", "/v1/invites/"+owner.Invite(pid, email, role)+"/accept", map[string]any{}).Body.Close()
	return c.WithProject(pid), u.ID
}

// openIncident makes a server active under an alert.
func openIncident(t *testing.T, e *testutil.ServerEnv, a apiAlert, server int64, name string) *ent.AlertIncident {
	t.Helper()
	ctx, now, target := context.Background(), time.Now(), fmt.Sprintf("server:%d", server)
	i, err := e.App.Ent.AlertIncident.Create().SetAlertID(a.ID).SetProjectID(e.Project).SetAlertName(a.Name).SetMetric(a.Metric).SetLimitValue(a.Limit).
		SetForMinutes(a.ForMinutes).SetTarget(target).SetTargetName(name).SetValue(97).SetPeak(98).SetStartedAt(now).Save(ctx)
	require.NoError(t, err)
	require.NoError(t, e.App.Ent.AlertState.Create().SetAlertID(a.ID).SetTarget(target).SetLocationID(e.Location).SetPhase(alertstate.PhaseActive).
		SetSince(now).SetLastSeen(now).SetValue(97).SetIncidentID(i.ID).Exec(ctx))
	return i
}

func TestAlertAccess(t *testing.T) {
	app := testutil.NewApp(t)
	app.CreateUser("owner@example.com", false)
	owner := app.Login("owner@example.com")
	pid := owner.CreateProject("shop")
	mine := owner.WithProject(pid)
	a := addAlert(t, app, mine, nil)

	try := func(c *testutil.Client) (reads, writes []int) {
		for _, p := range []string{"/v1/alerts", "/v1/alerts/" + itoa(a.ID), "/v1/alert_incidents"} {
			reads = append(reads, c.Get(p).StatusCode)
		}
		res := c.Send("POST", "/v1/alerts", alertBody(nil))
		writes = append(writes, res.StatusCode)
		writes = append(writes, c.Send("PUT", "/v1/alerts/"+itoa(a.ID), alertBody(nil)).StatusCode)
		if res.StatusCode == 201 {
			made := decodeJSON[apiAlert](t, app, res, 201)
			return reads, append(writes, c.Send("DELETE", "/v1/alerts/"+itoa(made.ID), nil).StatusCode)
		}
		return reads, append(writes, c.Send("DELETE", "/v1/alerts/"+itoa(a.ID), nil).StatusCode)
	}
	admin, _ := member(app, owner, pid, "admin@example.org", "admin")
	mem, _ := member(app, owner, pid, "member@example.org", "member")
	ro, _ := member(app, owner, pid, "ro@example.org", "read_only")
	app.CreateUser("stranger@example.com", false)
	stranger := app.Login("stranger@example.com")
	for name, c := range map[string]*testutil.Client{"owner": mine, "admin": admin, "member": mem, "token": app.TokenClient(owner.CreateToken(pid, "read_write"))} {
		reads, writes := try(c)
		require.Equal(t, []int{200, 200, 200}, reads, name)
		require.Equal(t, []int{201, 200, 204}, writes, name)
	}
	for name, c := range map[string]*testutil.Client{"read-only": ro, "read token": app.TokenClient(owner.CreateToken(pid, "read"))} {
		reads, writes := try(c)
		require.Equal(t, []int{200, 200, 200}, reads, name)
		require.Equal(t, []int{403, 403, 403}, writes, name)
	}
	reads, writes := try(stranger.WithProject(pid))
	require.Equal(t, []int{404, 404, 404}, reads)
	require.Equal(t, []int{404, 404, 404}, writes)

	// Another project can't reach it either.
	other := stranger.WithProject(stranger.CreateProject("theirs"))
	for method, body := range map[string]any{"GET": nil, "PUT": alertBody(nil), "DELETE": nil} {
		requireErr(t, app, other.Send(method, "/v1/alerts/"+itoa(a.ID), body), 404, "alert_not_found")
	}
}

func TestAlertLimit(t *testing.T) {
	app := testutil.NewApp(t)
	c := app.LoginAdmin()
	c = c.WithProject(c.CreateProject("shop"))
	for range 19 {
		addAlert(t, app, c, nil)
	}
	codes := make([]int, 2)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = c.Send("POST", "/v1/alerts", alertBody(nil)).StatusCode })
	}
	wg.Wait()
	require.ElementsMatch(t, []int{201, 422}, codes)
	requireErr(t, app, c.Send("POST", "/v1/alerts", alertBody(nil)), 422, "alert_limit")
}

func TestAlertInput(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	s := e.CreateServer("web-1", map[string]any{"labels": map[string]string{"env": "prod"}})
	gone := e.CreateServer("gone", nil)
	other := e.Admin.CreateProject("other")
	theirs := decodeJSON[struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
	}](t, e.App, e.Admin.WithProject(other).Send("POST", "/v1/servers", map[string]any{"name": "x", "server_type": "small", "image": "ubuntu", "location": "eu-1"}), 201).Server.ID
	outsider := e.App.CreateUser("outsider@example.com", false).ID
	server := func(ids ...int64) []string {
		out := []string{}
		for _, id := range ids {
			out = append(out, "server:"+itoa(id))
		}
		return out
	}

	long := strings.Repeat("名", 100) // characters count, not bytes
	require.Equal(t, long, decodeJSON[apiAlert](t, e.App, e.C.Send("POST", "/v1/alerts", alertBody(map[string]any{"name": long})), 201).Name)
	for name, bad := range map[string]map[string]any{
		"no name":               {"name": "  "},
		"long name":             {"name": string(make([]byte, 101))},
		"panel metric":          {"metric": "node_cpu"},
		"unknown metric":        {"metric": "vibes"},
		"over 100%":             {"limit": 101},
		"zero":                  {"limit": 0},
		"rate too high":         {"metric": "server_network_in", "limit": 1000001},
		"7 minutes":             {"for_minutes": 7},
		"no time":               {"for_minutes": 0},
		"scope":                 {"scope": "some"},
		"bad selector":          {"scope": "label", "selector": "=x"},
		"no selector":           {"scope": "label"},
		"none chosen":           {"scope": "chosen"},
		"malformed target":      {"scope": "chosen", "targets": []string{"12"}},
		"someone else's":        {"scope": "chosen", "targets": server(theirs)},
		"remind":                {"remind": "weekly"},
		"disk full with a time": {"metric": "server_disk_full", "limit": 85, "for_minutes": 10},
	} {
		t.Run(name, func(t *testing.T) {
			requireErr(t, e.App, e.C.Send("POST", "/v1/alerts", alertBody(bad)), 422, "invalid_input")
		})
	}
	requireErr(t, e.App, e.C.Send("POST", "/v1/alerts", alertBody(map[string]any{"recipients": []int64{outsider}})), 422, "alert_recipient_invalid")

	a := addAlert(t, e.App, e.C, map[string]any{"scope": "chosen", "targets": server(gone.ServerID, s.ServerID, s.ServerID), "selector": "ignored=1"})
	require.Equal(t, server(gone.ServerID, s.ServerID), a.Targets)
	require.Empty(t, a.Selector)
	require.Equal(t, 2, a.Covered)
	byLabel := addAlert(t, e.App, e.C, map[string]any{"scope": "label", "selector": " env = prod "})
	require.Equal(t, "env=prod", byLabel.Selector)
	require.Equal(t, 1, byLabel.Covered)
	rate := addAlert(t, e.App, e.C, map[string]any{"metric": "server_disk_write", "limit": 1000000, "for_minutes": 60})
	require.Equal(t, 2, rate.Covered)

	// A server deleted later doesn't block an edit, but can't be chosen anew.
	require.NoError(t, e.App.Ent.Server.DeleteOneID(gone.ServerID).Exec(context.Background()))
	edited := decodeJSON[apiAlert](t, e.App, e.C.Send("PUT", "/v1/alerts/"+itoa(a.ID), alertBody(map[string]any{"name": "Busy", "scope": "chosen", "targets": a.Targets})), 200)
	require.Equal(t, "Busy", edited.Name)
	require.Equal(t, 1, edited.Covered)
	requireErr(t, e.App, e.C.Send("PUT", "/v1/alerts/"+itoa(byLabel.ID), alertBody(map[string]any{"scope": "chosen", "targets": server(gone.ServerID)})), 422, "invalid_input")
}

func TestAlertRecipients(t *testing.T) {
	app := testutil.NewApp(t)
	owner := app.LoginAdmin()
	pid := owner.CreateProject("shop")
	mine := owner.WithProject(pid)
	mem, jo := member(app, owner, pid, "jo@example.com", "member")
	ro, sam := member(app, owner, pid, "sam@example.com", "read_only")
	a := addAlert(t, app, mem, map[string]any{"recipients": []int64{sam, jo, jo}})
	require.Equal(t, []apiRecipient{{ID: jo, Name: "jo@example.com", Email: new("jo@example.com")}, {ID: sam, Name: "sam@example.com", Email: new("sam@example.com")}}, a.Recipients)

	// Read-only members see who is emailed, not their addresses.
	list := decodeJSON[struct {
		Alerts []apiAlert `json:"alerts"`
	}](t, app, ro.Get("/v1/alerts"), 200)
	require.Equal(t, []apiRecipient{{ID: jo, Name: "jo@example.com"}, {ID: sam, Name: "sam@example.com"}}, list.Alerts[0].Recipients)
	require.Nil(t, decodeJSON[apiAlert](t, app, ro.Get("/v1/alerts/"+itoa(a.ID)), 200).Recipients[0].Email)

	// Someone who left is no longer listed, and saving what was read still works.
	require.Equal(t, 204, owner.Send("DELETE", "/v1/projects/"+itoa(pid)+"/members/"+itoa(sam), nil).StatusCode)
	left := decodeJSON[apiAlert](t, app, mine.Get("/v1/alerts/"+itoa(a.ID)), 200)
	require.Len(t, left.Recipients, 1)
	require.Equal(t, 200, mine.Send("PUT", "/v1/alerts/"+itoa(a.ID), alertBody(map[string]any{"recipients": []int64{jo}})).StatusCode)
}

func TestUpdateClosesIncidents(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	s := e.CreateServer("web-1", nil)
	reason := func(i *ent.AlertIncident) string {
		row := e.App.Ent.AlertIncident.GetX(context.Background(), i.ID)
		require.Equal(t, row.EndedAt == nil, row.EndReason == nil)
		require.Equal(t, row.EndedAt == nil, e.App.Ent.AlertState.Query().Where(alertstate.IncidentID(i.ID)).ExistX(context.Background()))
		if row.EndReason == nil {
			return ""
		}
		return string(*row.EndReason)
	}
	for name, c := range map[string]struct {
		edit map[string]any
		want alertincident.EndReason
	}{
		"name":     {map[string]any{"name": "Busy"}, ""},
		"reminder": {map[string]any{"remind": "daily"}, ""},
		"limit":    {map[string]any{"limit": 80}, "alert_changed"},
		"time":     {map[string]any{"for_minutes": 5}, "alert_changed"},
		"metric":   {map[string]any{"metric": "server_memory"}, "alert_changed"},
		"scope":    {map[string]any{"scope": "label", "selector": "a=b"}, "alert_changed"},
		"paused":   {map[string]any{"enabled": false}, "alert_paused"},
	} {
		t.Run(name, func(t *testing.T) {
			a := addAlert(t, e.App, e.C, nil)
			i := openIncident(t, e, a, s.ServerID, "web-1")
			require.Equal(t, 1, decodeJSON[apiAlert](t, e.App, e.C.Get("/v1/alerts/"+itoa(a.ID)), 200).ActiveCount)
			require.Equal(t, 200, e.C.Send("PUT", "/v1/alerts/"+itoa(a.ID), alertBody(c.edit)).StatusCode)
			require.Equal(t, string(c.want), reason(i))
		})
	}
	a := addAlert(t, e.App, e.C, map[string]any{"name": "Short lived"})
	i := openIncident(t, e, a, s.ServerID, "web-1")
	require.Equal(t, 204, e.C.Send("DELETE", "/v1/alerts/"+itoa(a.ID), nil).StatusCode)
	require.Equal(t, "alert_deleted", reason(i))
	past := decodeJSON[apiIncidents](t, e.App, e.C.Get("/v1/alert_incidents?active=false&limit=1"), 200)
	require.Equal(t, "Short lived", past.Incidents[0].AlertName)
}

func TestAlertRoutesAreAudited(t *testing.T) {
	app := testutil.NewApp(t)
	c := app.LoginAdmin()
	pid := c.CreateProject("shop")
	_, jo := member(app, c, pid, "jo@example.com", "member")
	c = c.WithProject(pid)
	p := newAuditProbe(t, app)
	out, en := p.do(c, "alert.create", "POST", "/alerts", alertBody(map[string]any{"recipients": []int64{jo}}))
	require.Equal(t, pid, *en.ProjectID)
	require.Equal(t, "High CPU", en.Resources[0].Name)
	require.Equal(t, []any{"jo@example.com"}, change(en, "recipients").New)
	path := "/alerts/" + itoa(num(t, out, "id"))
	_, en = p.do(c, "alert.update", "PUT", path, alertBody(map[string]any{"limit": 80}))
	require.EqualValues(t, 90, change(en, "limit").Old)
	require.EqualValues(t, 80, change(en, "limit").New)
	require.Equal(t, []any{"jo@example.com"}, change(en, "recipients").Old)
	require.Len(t, en.Changes, 2)
	p.do(c, "alert.delete", "DELETE", path, nil)
}

func TestIncidentsPaging(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	one, two := e.CreateServer("one", nil), e.CreateServer("two", nil)
	a := addAlert(t, e.App, e.C, nil)
	var ids []int64
	for range 5 {
		i := openIncident(t, e, a, one.ServerID, "one")
		ids = append(ids, i.ID)
		e.App.Ent.AlertState.Delete().ExecX(context.Background())
		e.App.Ent.AlertIncident.UpdateOne(i).SetEndedAt(time.Now()).SetEndReason(alertincident.EndReasonRecovered).ExecX(context.Background())
	}
	open := openIncident(t, e, a, two.ServerID, "two")
	get := func(query string) apiIncidents {
		return decodeJSON[apiIncidents](t, e.App, e.C.Get("/v1/alert_incidents"+query), 200)
	}
	list := func(p apiIncidents) []int64 {
		out := []int64{}
		for _, i := range p.Incidents {
			out = append(out, i.ID)
		}
		return out
	}
	require.Equal(t, []int64{open.ID, ids[4], ids[3], ids[2], ids[1], ids[0]}, list(get("")))
	require.Equal(t, []int64{open.ID}, list(get("?active=true")))
	first := get("?active=false&limit=3")
	require.Equal(t, []int64{ids[4], ids[3], ids[2]}, list(first))
	rest := get(fmt.Sprintf("?active=false&limit=3&before=%d", *first.NextBefore))
	require.Equal(t, []int64{ids[1], ids[0]}, list(rest))
	require.Nil(t, rest.NextBefore)
	require.Equal(t, []int64{open.ID}, list(get(fmt.Sprintf("?server_id=%d", two.ServerID))))
	require.Empty(t, get("?active=true&server_id="+itoa(one.ServerID)).Incidents)
	require.Equal(t, http.StatusUnprocessableEntity, e.C.Get("/v1/alert_incidents?limit=101").StatusCode)

	other := e.Admin.WithProject(e.Admin.CreateProject("other"))
	require.JSONEq(t, `{"incidents":[],"next_before":null}`, e.App.Body(other.Get("/v1/alert_incidents")))
}

// A disk alert says which of the servers it covers can't be read; it must not look as if they were fine.
func TestDiskAlertListsUnreadable(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t))
	app, now := e.App, time.Now()
	add := func(name, reason string, at time.Time, labels map[string]string) int64 {
		s := e.CreateServer(strings.ReplaceAll(name, " ", "-"), map[string]any{"labels": labels}).ServerID
		require.NoError(t, app.Ent.Server.UpdateOneID(s).SetStatus("running").Exec(t.Context()))
		c := app.Ent.ServerDiskReading.Create().SetServerID(s).SetCheckedAt(at)
		if reason == "" {
			c.SetPercent(50).SetMount("/")
		} else {
			c.SetReason(serverdiskreading.Reason(reason))
		}
		require.NoError(t, c.Exec(t.Context()))
		return s
	}
	prod := map[string]string{"env": "prod"}
	add("fine", "", now, prod)
	off := add("off", "agent_off", now, prod)
	add("long ago", "agent_off", now.Add(-time.Hour), prod)
	add("not covered", "not_allowed", now, map[string]string{})
	stopped := add("stopped", "agent_not_answering", now, prod)
	require.NoError(t, app.Ent.Server.UpdateOneID(stopped).SetStatus("off").Exec(t.Context()))

	disk := map[string]any{"metric": "server_disk_full", "limit": 85, "for_minutes": 0, "scope": "label", "selector": "env=prod"}
	a := addAlert(t, app, e.C, disk)
	require.Len(t, a.Unreadable, 1)
	require.Equal(t, off, a.Unreadable[0].ServerID)
	require.Equal(t, "off", a.Unreadable[0].Name)
	require.Equal(t, "agent_off", a.Unreadable[0].Reason)
	require.Empty(t, addAlert(t, app, e.C, nil).Unreadable, "only disk alerts need the agent")
}
