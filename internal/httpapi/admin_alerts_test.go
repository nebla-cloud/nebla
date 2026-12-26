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
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/testutil"
)

// nodeAlert is "node memory above 90% for 10 minutes" on every node, with the given fields changed.
func nodeAlert(edit map[string]any) map[string]any {
	out := alertBody(map[string]any{"name": "Node memory", "metric": "node_memory"})
	for k, v := range edit {
		out[k] = v
	}
	return out
}

func TestAdminAlertAccess(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t))
	app := e.App
	a := decodeJSON[apiAlert](t, app, e.Admin.Send("POST", "/v1/admin/alerts", nodeAlert(nil)), 201)
	theirs := addAlert(t, app, e.C, nil)
	require.NoError(t, app.Ent.AlertIncident.Create().SetAlertID(a.ID).SetAlertName(a.Name).SetMetric(a.Metric).SetLimitValue(90).SetForMinutes(10).
		SetTarget("node:1/pve1").SetTargetName("pve1 (eu-1)").SetValue(97).SetPeak(98).SetStartedAt(a.CreatedAt).Exec(t.Context()))

	app.CreateUser("jo@example.com", false)
	jo := app.Login("jo@example.com")
	token := app.TokenClient(e.Admin.CreateToken(e.Project, "read_write"))
	one := "/v1/admin/alerts/" + itoa(a.ID)
	for _, r := range []struct {
		method, path string
		body         any
		ok           int
	}{
		{"GET", "/v1/admin/alerts", nil, 200},
		{"POST", "/v1/admin/alerts", nodeAlert(nil), 201},
		{"GET", one, nil, 200},
		{"PUT", one, nodeAlert(nil), 200},
		{"GET", "/v1/admin/alert_incidents", nil, 200},
		{"GET", "/v1/admin/alert_targets", nil, 200},
		{"DELETE", one, nil, 204},
	} {
		require.Equal(t, 403, jo.Send(r.method, r.path, r.body).StatusCode, r)
		require.Equal(t, 401, token.Send(r.method, r.path, r.body).StatusCode, r)
		require.Equal(t, r.ok, e.Admin.Send(r.method, r.path, r.body).StatusCode, r)
	}

	// Neither side sees the other's.
	b := decodeJSON[apiAlert](t, app, e.Admin.Send("POST", "/v1/admin/alerts", nodeAlert(nil)), 201)
	requireErr(t, app, e.C.Get("/v1/alerts/"+itoa(b.ID)), 404, "alert_not_found")
	requireErr(t, app, e.C.Send("DELETE", "/v1/alerts/"+itoa(b.ID), nil), 404, "alert_not_found")
	requireErr(t, app, e.Admin.Get("/v1/admin/alerts/"+itoa(theirs.ID)), 404, "alert_not_found")
	require.NotContains(t, app.Body(e.C.Get("/v1/alerts")), "Node memory")
	require.NotContains(t, app.Body(e.C.Get("/v1/alert_incidents")), "pve1")
	require.NotContains(t, app.Body(e.Admin.Get("/v1/admin/alerts")), "High CPU")
	require.Contains(t, app.Body(e.Admin.Get("/v1/admin/alert_incidents")), "pve1 (eu-1)")
}

func TestAdminAlertInput(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t))
	app, loc := e.App, e.Location
	node := fmt.Sprintf("node:%d/pve1", loc)
	for name, edit := range map[string]map[string]any{
		"server metric":        {"metric": "server_cpu"},
		"label scope":          {"scope": "label", "selector": "env=prod"},
		"unknown node":         {"scope": "chosen", "targets": []string{fmt.Sprintf("node:%d/nope", loc)}},
		"unknown location":     {"scope": "chosen", "targets": []string{"node:999/pve1"}},
		"a storage for memory": {"scope": "chosen", "targets": []string{fmt.Sprintf("storage:%d/ceph", loc)}},
		"a server":             {"scope": "chosen", "targets": []string{"server:1"}},
		"nothing chosen":       {"scope": "chosen"},
		"lasting storage":      {"metric": "storage_full"},
	} {
		t.Run(name, func(t *testing.T) {
			requireErr(t, app, e.Admin.Send("POST", "/v1/admin/alerts", nodeAlert(edit)), 422, "invalid_input")
		})
	}
	requireErr(t, app, e.C.Send("POST", "/v1/alerts", nodeAlert(nil)), 422, "invalid_input")

	a := decodeJSON[apiAlert](t, app, e.Admin.Send("POST", "/v1/admin/alerts", nodeAlert(nil)), 201)
	require.Equal(t, 2, a.Covered)
	a = decodeJSON[apiAlert](t, app, e.Admin.Send("POST", "/v1/admin/alerts", nodeAlert(map[string]any{"scope": "chosen", "targets": []string{node}})), 201)
	require.Equal(t, 1, a.Covered)
	require.Equal(t, []string{node}, a.Targets)
	decodeJSON[apiAlert](t, app, e.Admin.Send("POST", "/v1/admin/alerts",
		nodeAlert(map[string]any{"metric": "storage_full", "limit": 85, "for_minutes": 0, "scope": "chosen", "targets": []string{fmt.Sprintf("storage:%d/ceph", loc)}})), 201)

	// Switching the metric can't keep targets of the other kind.
	requireErr(t, app, e.Admin.Send("PUT", "/v1/admin/alerts/"+itoa(a.ID),
		nodeAlert(map[string]any{"metric": "storage_full", "for_minutes": 0, "scope": "chosen", "targets": []string{node}})), 422, "invalid_input")
}

func TestAdminRecipients(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	two, plain := app.CreateUser("two@example.com", true), app.CreateUser("plain@example.com", false)
	requireErr(t, app, admin.Send("POST", "/v1/admin/alerts", nodeAlert(map[string]any{"recipients": []int64{plain.ID}})), 422, "alert_recipient_invalid")
	a := decodeJSON[apiAlert](t, app, admin.Send("POST", "/v1/admin/alerts", nodeAlert(map[string]any{"recipients": []int64{two.ID}})), 201)
	require.Equal(t, "two@example.com", *a.Recipients[0].Email)
	require.NoError(t, app.Ent.User.UpdateOneID(two.ID).SetIsAdmin(false).Exec(t.Context()))
	require.Empty(t, decodeJSON[apiAlert](t, app, admin.Get("/v1/admin/alerts/"+itoa(a.ID)), 200).Recipients)
}

type apiTargets struct {
	Targets []struct {
		Target   string `json:"target"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		Location string `json:"location"`
	} `json:"targets"`
	Unreachable []string `json:"unreachable"`
}

func TestAlertTargets(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t))
	got := decodeJSON[apiTargets](t, e.App, e.Admin.Get("/v1/admin/alert_targets"), 200)
	require.Empty(t, got.Unreachable)
	names := map[string]string{}
	for _, x := range got.Targets {
		require.Equal(t, "eu-1", x.Location)
		names[x.Target] = x.Kind + " " + x.Name
	}
	require.Equal(t, "node pve1", names[fmt.Sprintf("node:%d/pve1", e.Location)])
	require.Equal(t, "storage ceph", names[fmt.Sprintf("storage:%d/ceph", e.Location)])
	require.Equal(t, "storage pve1/local", names[fmt.Sprintf("storage:%d/pve1/local", e.Location)])
}

// A chosen node in a location that can't be read still counts as covered, and the picker names the location.
func TestAlertTargetsUnreachable(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t))
	node := fmt.Sprintf("node:%d/pve1", e.Location)
	require.NoError(t, e.App.Ent.Alert.Create().SetName("n").SetMetric("node_cpu").SetLimitValue(90).SetForMinutes(5).SetScope("chosen").
		SetTargets([]string{node}).Exec(t.Context()))
	e.App.PVE.SetDown(true)
	require.Equal(t, []string{"eu-1"}, decodeJSON[apiTargets](t, e.App, e.Admin.Get("/v1/admin/alert_targets"), 200).Unreachable)
	list := decodeJSON[struct {
		Alerts      []apiAlert
		Unreachable []string
	}](t, e.App, e.Admin.Get("/v1/admin/alerts"), 200)
	require.Equal(t, 1, list.Alerts[0].Covered)
	require.Equal(t, []string{"eu-1"}, list.Unreachable)
}

func TestAdminAlertRoutesAreAudited(t *testing.T) {
	app := testutil.NewApp(t)
	c := app.LoginAdmin()
	p := newAuditProbe(t, app)
	out, en := p.do(c, "alert.create", "POST", "/admin/alerts", nodeAlert(nil))
	require.Nil(t, en.ProjectID)
	path := "/admin/alerts/" + itoa(num(t, out, "id"))
	p.do(c, "alert.update", "PUT", path, nodeAlert(map[string]any{"limit": 80}))
	p.do(c, "alert.delete", "DELETE", path, nil)
}
