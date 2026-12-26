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

package placementgroups_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type env struct {
	*testutil.ServerEnv
	svc *placementgroups.Service
	n   int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	return &env{ServerEnv: e, svc: placementgroups.New(placementgroups.Options{SQL: e.App.SQL, Ent: e.App.Ent})}
}

func requireAPI(t *testing.T, err error, status int, code string) apierr.E {
	t.Helper()
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.Equal(t, status, ae.Status, ae.Msg)
	require.Equal(t, code, ae.Code)
	return ae
}

func (e *env) group(t *testing.T, name string) placementgroups.Group {
	t.Helper()
	g, err := e.svc.Create(context.Background(), e.Project, placementgroups.CreateInput{Name: name})
	require.NoError(t, err)
	return g
}

// member makes a running server on node and puts it in the group, whatever the rule says.
func (e *env) member(t *testing.T, group int64, name, node string) int64 {
	t.Helper()
	e.n++
	id := e.CreateServer(name, map[string]any{"public_net": map[string]any{"ipv4": false}}).ServerID
	e.App.Ent.Server.UpdateOneID(id).SetNode(node).SetVmid(600 + e.n).SetStatus(server.StatusRunning).SetPlacementGroupID(group).ExecX(context.Background())
	return id
}

func names(ms []placementgroups.Member) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func TestLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g, err := e.svc.Create(ctx, e.Project, placementgroups.CreateInput{Name: "web", Labels: map[string]string{"env": "prod"}})
	require.NoError(t, err)
	require.Equal(t, "web", g.Name)
	require.Equal(t, map[string]string{"env": "prod"}, g.Labels)
	require.NotNil(t, g.Servers)
	require.Empty(t, g.Servers)
	require.Empty(t, g.Conflicts)

	_, err = e.svc.Create(ctx, e.Project, placementgroups.CreateInput{Name: "web"})
	requireAPI(t, err, http.StatusConflict, "uniqueness_error")
	for _, bad := range []placementgroups.CreateInput{{}, {Name: "Web"}, {Name: "ok", Labels: map[string]string{"!": "x"}}} {
		_, err = e.svc.Create(ctx, e.Project, bad)
		requireAPI(t, err, http.StatusUnprocessableEntity, "invalid_input")
	}

	g, err = e.svc.Update(ctx, e.Project, g.ID, placementgroups.UpdateInput{Name: ptr("api")})
	require.NoError(t, err)
	require.Equal(t, "api", g.Name)
	require.Equal(t, map[string]string{"env": "prod"}, g.Labels)
	g, err = e.svc.Update(ctx, e.Project, g.ID, placementgroups.UpdateInput{Labels: &map[string]string{}})
	require.NoError(t, err)
	require.Empty(t, g.Labels)
	e.group(t, "db")
	_, err = e.svc.Update(ctx, e.Project, g.ID, placementgroups.UpdateInput{Name: ptr("db")})
	requireAPI(t, err, http.StatusConflict, "uniqueness_error")

	require.NoError(t, e.svc.Delete(ctx, e.Project, g.ID))
	_, err = e.svc.Get(ctx, e.Project, g.ID)
	requireAPI(t, err, http.StatusNotFound, "not_found")
}

func TestOtherProject(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := e.group(t, "web")
	other := e.C.CreateProject("other")
	_, err := e.svc.Get(ctx, other, g.ID)
	requireAPI(t, err, http.StatusNotFound, "not_found")
	_, err = e.svc.Update(ctx, other, g.ID, placementgroups.UpdateInput{Name: ptr("x")})
	requireAPI(t, err, http.StatusNotFound, "not_found")
	requireAPI(t, e.svc.Delete(ctx, other, g.ID), http.StatusNotFound, "not_found")
	for _, ref := range []string{"web", fmt.Sprint(g.ID)} {
		_, err = placementgroups.Lock(ctx, e.App.Ent, other, ref)
		requireAPI(t, err, http.StatusNotFound, "not_found")
		row, err := placementgroups.Lock(ctx, e.App.Ent, e.Project, ref)
		require.NoError(t, err)
		require.Equal(t, g.ID, row.ID)
	}
	list, total, err := e.svc.List(ctx, other, placementgroups.ListFilter{}, 1, 50)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, list)
}

func TestLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rows := make([]*ent.PlacementGroupCreate, placementgroups.MaxPerProject-1)
	for i := range rows {
		rows[i] = e.App.Ent.PlacementGroup.Create().SetProjectID(e.Project).SetName(fmt.Sprintf("g%d", i)).SetLabels(map[string]string{})
	}
	e.App.Ent.PlacementGroup.CreateBulk(rows...).ExecX(ctx)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = e.svc.Create(ctx, e.Project, placementgroups.CreateInput{Name: fmt.Sprintf("last%d", i)})
		})
	}
	wg.Wait()
	i := slices.IndexFunc(errs, func(err error) bool { return err != nil })
	require.GreaterOrEqual(t, i, 0, "both got the last place")
	require.NoError(t, errs[1-i])
	ae := requireAPI(t, errs[i], http.StatusUnprocessableEntity, "limit_exceeded")
	require.Equal(t, "A project can have at most 50 placement groups.", ae.Msg)
}

func TestListFilters(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	for name, env := range map[string]string{"web": "prod", "db": "prod", "lab": "dev"} {
		_, err := e.svc.Create(ctx, e.Project, placementgroups.CreateInput{Name: name, Labels: map[string]string{"env": env}})
		require.NoError(t, err)
	}
	for _, c := range []struct {
		f    placementgroups.ListFilter
		want []string
	}{
		{placementgroups.ListFilter{}, []string{"db", "lab", "web"}},
		{placementgroups.ListFilter{Name: "db"}, []string{"db"}},
		{placementgroups.ListFilter{LabelSelector: "env=prod"}, []string{"db", "web"}},
		{placementgroups.ListFilter{LabelSelector: "env!=prod"}, []string{"lab"}},
		{placementgroups.ListFilter{LabelSelector: "!env"}, []string{}},
	} {
		list, total, err := e.svc.List(ctx, e.Project, c.f, 1, 50)
		require.NoError(t, err)
		got := []string{}
		for _, g := range list {
			got = append(got, g.Name)
		}
		slices.Sort(got)
		require.Equal(t, c.want, got)
		require.Equal(t, len(c.want), total)
	}
	list, total, err := e.svc.List(ctx, e.Project, placementgroups.ListFilter{}, 2, 2)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, 3, total)
	_, _, err = e.svc.List(ctx, e.Project, placementgroups.ListFilter{LabelSelector: "=,="}, 1, 50)
	require.True(t, errors.As(err, new(apierr.E)))
}

func TestConflicts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := e.group(t, "db")
	a := e.member(t, g.ID, "db-1", "pve1")
	e.member(t, g.ID, "db-2", "pve2")
	b := e.member(t, g.ID, "db-3", "pve1")
	conflicts := func() [][]placementgroups.Member {
		t.Helper()
		got, err := e.svc.Get(ctx, e.Project, g.ID)
		require.NoError(t, err)
		require.Equal(t, []string{"db-1", "db-2", "db-3"}, names(got.Servers))
		return got.Conflicts
	}
	c := conflicts()
	require.Len(t, c, 1)
	require.Equal(t, []string{"db-1", "db-3"}, names(c[0]))

	for _, st := range []server.Status{server.StatusOff, server.StatusMissing} {
		e.App.Ent.Server.UpdateOneID(b).SetStatus(st).ExecX(ctx)
		require.Len(t, conflicts(), 1, "%s servers come back", st)
	}
	e.App.Ent.Server.UpdateOneID(b).SetStatus(server.StatusError).ExecX(ctx)
	require.Len(t, conflicts(), 1, "an error server with a VM still takes up its host")
	e.App.Ent.Server.UpdateOneID(b).ClearVmid().ExecX(ctx)
	require.Empty(t, conflicts())

	// The same node name in another location is another host.
	e.App.Ent.Server.UpdateOneID(b).SetStatus(server.StatusRunning).SetVmid(699).ExecX(ctx)
	require.Len(t, conflicts(), 1)
	other := e.C.CreateLocation("us-1")
	_, err := e.App.SQL.ExecContext(ctx, "UPDATE servers SET location_id = $1 WHERE id = $2", other, a)
	require.NoError(t, err)
	require.Empty(t, conflicts())
}

func TestDeleteKeepsServers(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := e.group(t, "web")
	id := e.member(t, g.ID, "web-1", "pve1")
	require.NoError(t, e.svc.Delete(ctx, e.Project, g.ID))
	require.Nil(t, e.App.Ent.Server.GetX(ctx, id).PlacementGroupID)
}

func TestProjectDeleteTakesGroups(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := e.C.CreateProject("gone")
	g, err := e.svc.Create(ctx, p, placementgroups.CreateInput{Name: "web"})
	require.NoError(t, err)
	res := e.C.Send(http.MethodDelete, fmt.Sprintf("/v1/projects/%d", p), nil)
	defer res.Body.Close()
	require.Equal(t, http.StatusNoContent, res.StatusCode)
	_, err = e.App.Ent.PlacementGroup.Get(ctx, g.ID)
	require.True(t, ent.IsNotFound(err))
}
