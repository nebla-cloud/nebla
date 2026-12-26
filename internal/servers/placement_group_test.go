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

package servers_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const msgGroupFull = "Every host with room already has a server from this placement group."

func groupService(e *testutil.ServerEnv) *placementgroups.Service {
	return placementgroups.New(placementgroups.Options{SQL: e.App.SQL, Ent: e.App.Ent})
}

func newGroup(t *testing.T, e *testutil.ServerEnv, name string) placementgroups.Group {
	t.Helper()
	g, err := groupService(e).Create(context.Background(), e.Project, placementgroups.CreateInput{Name: name})
	require.NoError(t, err)
	return g
}

func createInGroup(e *testutil.ServerEnv, group, name string) (servers.Server, error) {
	s, _, err := serverService(e).Create(context.Background(), e.Project,
		servers.CreateInput{Name: name, ServerType: "small", Image: "ubuntu", Location: "eu-1", PlacementGroup: group})
	return s, err
}

func requireGroupFull(t *testing.T, err error) {
	t.Helper()
	ae := requireAPI(t, err, http.StatusUnprocessableEntity, "placement_group_full")
	require.Equal(t, msgGroupFull, ae.Msg)
}

func TestCreateInPlacementGroup(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := newGroup(t, e, "web")
	a, err := createInGroup(e, "web", "a")
	require.NoError(t, err)
	require.Equal(t, g.ID, *e.App.Ent.Server.GetX(ctx, a.ID).PlacementGroupID)
	b, err := createInGroup(e, sid(g.ID), "b")
	require.NoError(t, err)
	require.NotEqual(t, nodeOf(t, e, a.ID), nodeOf(t, e, b.ID))
	_, err = createInGroup(e, "web", "c")
	requireGroupFull(t, err)

	// Off and missing servers come back, so they keep their host.
	for _, st := range []server.Status{server.StatusOff, server.StatusMissing} {
		e.App.Ent.Server.UpdateOneID(b.ID).SetStatus(st).ExecX(ctx)
		_, err = createInGroup(e, "web", "c")
		requireGroupFull(t, err)
	}
	e.App.Ent.Server.UpdateOneID(b.ID).SetStatus(server.StatusError).ClearVmid().ExecX(ctx)
	c, err := createInGroup(e, "web", "c")
	require.NoError(t, err)
	require.NotEqual(t, nodeOf(t, e, a.ID), nodeOf(t, e, c.ID))

	// Neither another group nor no group is held back.
	newGroup(t, e, "db")
	_, err = createInGroup(e, "db", "d")
	require.NoError(t, err)
	_, err = createInGroup(e, "", "f")
	require.NoError(t, err)
}

func TestCreateInPlacementGroupOtherLocation(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	newGroup(t, e, "web")
	a, err := createInGroup(e, "web", "a")
	require.NoError(t, err)
	_, err = createInGroup(e, "web", "b")
	require.NoError(t, err)
	other := e.C.CreateLocation("us-1")
	_, err = e.App.SQL.ExecContext(ctx, "UPDATE servers SET location_id = $1 WHERE id = $2", other, a.ID)
	require.NoError(t, err)
	_, err = createInGroup(e, "web", "c")
	require.NoError(t, err)
}

func TestCreateInUnknownPlacementGroup(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	foreign, err := groupService(e).Create(ctx, e.C.CreateProject("other"), placementgroups.CreateInput{Name: "theirs"})
	require.NoError(t, err)
	for _, ref := range []string{"nope", "theirs", sid(foreign.ID)} {
		_, err := createInGroup(e, ref, "a")
		requireAPI(t, err, http.StatusNotFound, "not_found")
	}
	require.Zero(t, e.App.Ent.Server.Query().CountX(ctx))
}

func TestCreateInPlacementGroupConcurrent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.App.Ent.Node.Update().Where(node.Name("pve2")).SetEnabled(false).ExecX(ctx)
	newGroup(t, e, "web")
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = createInGroup(e, "web", "s"+sid(int64(i))) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		requireGroupFull(t, err)
	}
	require.Equal(t, 1, ok)
}

func TestCreateWhilePlacementGroupDeleted(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	for i := range 5 {
		g := newGroup(t, e, "web")
		var s servers.Server
		var cerr, derr error
		var wg sync.WaitGroup
		wg.Go(func() { s, cerr = createInGroup(e, "web", "s"+sid(int64(i))) })
		wg.Go(func() { derr = groupService(e).Delete(ctx, e.Project, g.ID) })
		wg.Wait()
		require.NoError(t, derr)
		if cerr != nil {
			requireAPI(t, cerr, http.StatusNotFound, "not_found")
			continue
		}
		require.Nil(t, e.App.Ent.Server.GetX(ctx, s.ID).PlacementGroupID)
	}
}

func TestCreateInPlacementGroupFromLocalSnapshot(t *testing.T) {
	e := newEnv(t)
	addSnapshot(t, e, "gold", "pve1", 10)
	newGroup(t, e, "web")
	a, err := createInGroup(e, "web", "a")
	require.NoError(t, err)
	require.Equal(t, "pve1", nodeOf(t, e, a.ID))
	in := snapIn("gold")
	in.PlacementGroup = "web"
	_, _, err = serverService(e).Create(context.Background(), e.Project, in)
	requireGroupFull(t, err)
	for _, secret := range []string{"pve1", "pve2"} {
		require.NotContains(t, strings.ToLower(err.Error()), secret)
	}
}

func TestPlaceSkipsTakenNodes(t *testing.T) {
	nodes := []servers.NodeLoad{online("a", 64, 10, 0), online("b", 64, 40, 0)}
	place := func(ns []servers.NodeLoad, taken ...string) (string, []servers.Reject, error) {
		req := servers.PlaceRequest{MemoryMB: 2048, Templates: []catalog.Template{{VMID: 9000}}, Taken: map[string]bool{}}
		for _, n := range taken {
			req.Taken[n] = true
		}
		p, rejects, err := servers.Place(ns, req)
		return p.Node, rejects, err
	}
	got, _, err := place(nodes, "a")
	require.NoError(t, err)
	require.Equal(t, "b", got)

	_, rejects, err := place(nodes, "a", "b")
	requireGroupFull(t, err)
	require.Equal(t, []servers.Reject{{Node: "a", Reason: "placement group"}, {Node: "b", Reason: "placement group"}}, rejects)

	// One node is full and the other taken: the group is what stands in the way.
	_, _, err = place([]servers.NodeLoad{online("a", 64, 10, 0), online("b", 64, 64, 0)}, "a")
	requireGroupFull(t, err)
	// Without the group it still wouldn't fit.
	_, _, err = place([]servers.NodeLoad{online("a", 64, 64, 0)}, "a")
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.Equal(t, "resource_unavailable", ae.Code)
}
