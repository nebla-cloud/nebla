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
	"net/http"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type apiGroupMember struct {
	Server int64  `json:"server"`
	Name   string `json:"name"`
}

type apiGroup struct {
	ID        int64              `json:"id"`
	Name      string             `json:"name"`
	Labels    map[string]string  `json:"labels"`
	Servers   []apiGroupMember   `json:"servers"`
	Separated bool               `json:"separated"`
	Conflicts [][]apiGroupMember `json:"conflicts"`
}

type apiSrvGroup struct {
	ID    int64 `json:"id"`
	Group *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"placement_group"`
}

func createGroup(t *testing.T, e *testutil.ServerEnv, c *testutil.Client, body map[string]any) apiGroup {
	t.Helper()
	return decodeJSON[struct {
		Group apiGroup `json:"placement_group"`
	}](t, e.App, c.Send(http.MethodPost, "/v1/placement_groups", body), http.StatusCreated).Group
}

func groupEnv(t *testing.T) *testutil.ServerEnv {
	t.Helper()
	return testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
}

func TestPlacementGroupsAPI(t *testing.T) {
	e := groupEnv(t)
	g := createGroup(t, e, e.C, map[string]any{"name": "web", "labels": map[string]string{"env": "prod"}})
	require.Equal(t, apiGroup{ID: g.ID, Name: "web", Labels: map[string]string{"env": "prod"}, Servers: []apiGroupMember{}, Separated: true,
		Conflicts: [][]apiGroupMember{}}, g)
	createGroup(t, e, e.C, map[string]any{"name": "db"})
	gp := "/v1/placement_groups/" + itoa(g.ID)

	type page struct {
		Groups []apiGroup `json:"placement_groups"`
		Meta   struct {
			Pagination struct {
				Total int `json:"total_entries"`
			} `json:"pagination"`
		} `json:"meta"`
	}
	for q, want := range map[string][]string{"": {"web", "db"}, "?name=db": {"db"}, "?label_selector=env%3Dprod": {"web"}, "?per_page=1&page=2": {"db"}} {
		names := []string{}
		for _, x := range decodeJSON[page](t, e.App, e.C.Get("/v1/placement_groups"+q), http.StatusOK).Groups {
			names = append(names, x.Name)
		}
		require.Equal(t, want, names, q)
	}

	a := e.RunningServer("a")
	srv := "/v1/servers/" + itoa(a.ServerID)
	require.Nil(t, decodeJSON[apiSrvGroup](t, e.App, e.C.Get(srv), http.StatusOK).Group)
	require.Equal(t, "web", decodeJSON[apiSrvGroup](t, e.App, e.C.Send(http.MethodPut, srv, map[string]any{"placement_group": "web"}), http.StatusOK).Group.Name)
	require.Equal(t, g.ID, decodeJSON[apiSrvGroup](t, e.App, e.C.Send(http.MethodPut, srv, map[string]any{"labels": map[string]string{}}), http.StatusOK).Group.ID)
	require.Equal(t, []apiGroupMember{{a.ServerID, "a"}}, decodeJSON[apiGroup](t, e.App, e.C.Get(gp), http.StatusOK).Servers)

	b := e.RunningServer("b")
	res := e.C.Send(http.MethodPut, "/v1/servers/"+itoa(b.ServerID), map[string]any{"placement_group": "web"})
	require.Equal(t, http.StatusConflict, res.StatusCode)
	require.Equal(t, "placement_group_conflict", errCode(t, e.App, res))
	c := e.CreateServer("c", map[string]any{"placement_group": "web"})
	require.Equal(t, "pve2", e.App.Ent.Server.GetX(context.Background(), c.ServerID).Node)
	res = e.C.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "d", "server_type": "small", "image": "ubuntu", "location": "eu-1", "placement_group": itoa(g.ID)})
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Equal(t, "placement_group_full", errCode(t, e.App, res))

	require.Nil(t, decodeJSON[apiSrvGroup](t, e.App, e.C.Send(http.MethodPut, srv, map[string]any{"placement_group": ""}), http.StatusOK).Group)
	require.Equal(t, "api", decodeJSON[apiGroup](t, e.App, e.C.Send(http.MethodPut, gp, map[string]any{"name": "api"}), http.StatusOK).Name)
	res = e.C.Send(http.MethodDelete, gp, nil)
	require.Equal(t, http.StatusNoContent, res.StatusCode, e.App.Body(res))
	require.Nil(t, decodeJSON[apiSrvGroup](t, e.App, e.C.Get("/v1/servers/"+itoa(c.ServerID)), http.StatusOK).Group)
}

func TestPlacementGroupNotSeparated(t *testing.T) {
	e := groupEnv(t)
	g := createGroup(t, e, e.C, map[string]any{"name": "db"})
	a, b := e.RunningServer("db-1"), e.RunningServer("db-2")
	// Both are on pve1 now, as after a move in Proxmox.
	e.App.Ent.Server.Update().Where(server.IDIn(a.ServerID, b.ServerID)).SetPlacementGroupID(g.ID).ExecX(context.Background())
	gp := "/v1/placement_groups/" + itoa(g.ID)
	got := decodeJSON[apiGroup](t, e.App, e.C.Get(gp), http.StatusOK)
	require.False(t, got.Separated)
	require.Equal(t, [][]apiGroupMember{{{a.ServerID, "db-1"}, {b.ServerID, "db-2"}}}, got.Conflicts)

	join := e.CreateServer("db-3", nil)
	e.App.Ent.Server.UpdateOneID(join.ServerID).SetNode("pve1").ExecX(context.Background())
	bodies := []string{e.App.Body(e.C.Get(gp)), e.App.Body(e.C.Get("/v1/placement_groups")), e.App.Body(e.C.Get("/v1/servers")),
		e.App.Body(e.C.Send(http.MethodPut, "/v1/servers/"+itoa(join.ServerID), map[string]any{"placement_group": "db"})),
		e.App.Body(e.C.Send(http.MethodPut, gp, map[string]any{"name": "db"}))}
	for i, body := range bodies {
		for _, word := range []string{"pve1", "pve2", `"node"`} {
			require.NotContains(t, strings.ToLower(body), word, "response %d", i)
		}
	}
}

func TestPlacementGroupsAccess(t *testing.T) {
	e := groupEnv(t)
	g := createGroup(t, e, e.C, map[string]any{"name": "web"})
	gp := "/v1/placement_groups/" + itoa(g.ID)
	writes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/v1/placement_groups", map[string]any{"name": "x"}},
		{http.MethodPut, gp, map[string]any{"name": "x"}},
		{http.MethodDelete, gp, nil},
	}
	roUser, _ := member(e.App, e.Admin, e.Project, "ro@example.org", "read_only")
	for name, c := range map[string]*testutil.Client{
		"token": e.App.TokenClient(e.Admin.CreateToken(e.Project, "read")), "member": roUser.WithProject(e.Project)} {
		for _, path := range []string{"/v1/placement_groups", gp} {
			res := c.Get(path)
			require.Equal(t, http.StatusOK, res.StatusCode, "%s %s: %s", name, path, e.App.Body(res))
		}
		for _, r := range writes {
			res := c.Send(r.method, r.path, r.body)
			require.Equal(t, http.StatusForbidden, res.StatusCode, "%s %s %s", name, r.method, r.path)
			require.Equal(t, "forbidden", errCode(t, e.App, res))
		}
	}

	other := e.App.TokenClient(e.Admin.CreateToken(e.Admin.CreateProject("a"), "read_write"))
	for _, r := range append(writes[1:], struct {
		method, path string
		body         any
	}{http.MethodGet, gp, nil}) {
		res := other.Send(r.method, r.path, r.body)
		require.Equal(t, http.StatusNotFound, res.StatusCode, "%s %s", r.method, r.path)
		require.Equal(t, "not_found", errCode(t, e.App, res))
	}
	for _, ref := range []string{"web", itoa(g.ID)} {
		s := e.RunningServer("s" + ref)
		require.Equal(t, http.StatusOK, e.C.Send(http.MethodPut, "/v1/servers/"+itoa(s.ServerID), map[string]any{"placement_group": ref}).StatusCode)
		require.Equal(t, http.StatusOK, e.C.Send(http.MethodPut, "/v1/servers/"+itoa(s.ServerID), map[string]any{"placement_group": ""}).StatusCode)
		res := other.Send(http.MethodPost, "/v1/servers", map[string]any{"name": "x", "server_type": "small", "image": "ubuntu", "location": "eu-1", "placement_group": ref})
		require.Equal(t, http.StatusNotFound, res.StatusCode)
	}
}

func TestPlacementGroupReachesWebhook(t *testing.T) {
	e := groupEnv(t)
	res := e.C.Send(http.MethodPost, "/v1/projects/"+itoa(e.Project)+"/webhooks", hookBody(hookURL, "placement_group"))
	require.Equal(t, http.StatusCreated, res.StatusCode, e.App.Body(res))
	createGroup(t, e, e.C, map[string]any{"name": "web"})
	require.Equal(t, "placement_group.create", e.App.Ent.WebhookDelivery.Query().OnlyX(context.Background()).Event)
}
