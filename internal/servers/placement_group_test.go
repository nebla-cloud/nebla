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
	"github.com/nebla-cloud/nebla/internal/ent/action"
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

func setGroup(e *testutil.ServerEnv, id int64, ref string) (servers.Server, error) {
	return serverService(e).Update(context.Background(), e.Project, id, servers.UpdateInput{PlacementGroup: &ref})
}

// onNode makes a running server on node.
func onNode(t *testing.T, e *testutil.ServerEnv, name, node string) int64 {
	t.Helper()
	id := e.CreateServer(name, map[string]any{"public_net": noIP}).ServerID
	ctx := context.Background()
	e.App.Ent.Server.UpdateOneID(id).SetNode(node).SetVmid(int(600 + id)).SetStatus(server.StatusRunning).ExecX(ctx)
	e.App.Ent.Action.Update().Where(servers.ActionsOf(e.Project, id)).SetStatus(action.StatusSuccess).ExecX(ctx)
	return id
}

func TestJoinAndLeavePlacementGroup(t *testing.T) {
	e := newEnv(t)
	web, db := newGroup(t, e, "web"), newGroup(t, e, "db")
	a := onNode(t, e, "a", "pve1")
	s, err := setGroup(e, a, "web")
	require.NoError(t, err)
	require.Equal(t, &servers.PlacementGroupRef{ID: web.ID, Name: "web"}, s.PlacementGroup)
	s, err = setGroup(e, a, sid(db.ID))
	require.NoError(t, err)
	require.Equal(t, &servers.PlacementGroupRef{ID: db.ID, Name: "db"}, s.PlacementGroup)
	list, _, err := serverService(e).List(context.Background(), e.Project, servers.ListFilter{}, 1, 50)
	require.NoError(t, err)
	require.Equal(t, "db", list[0].PlacementGroup.Name)

	name := "renamed"
	s, err = serverService(e).Update(context.Background(), e.Project, a, servers.UpdateInput{Name: &name})
	require.NoError(t, err)
	require.Equal(t, "db", s.PlacementGroup.Name, "an update without the field keeps the group")
	s, err = setGroup(e, a, "")
	require.NoError(t, err)
	require.Nil(t, s.PlacementGroup)
	_, err = setGroup(e, a, "")
	require.NoError(t, err)
}

func TestJoinPlacementGroupConflict(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := newGroup(t, e, "web")
	a, b, c := onNode(t, e, "a", "pve1"), onNode(t, e, "b", "pve1"), onNode(t, e, "c", "pve2")
	_, err := setGroup(e, a, "web")
	require.NoError(t, err)
	_, err = setGroup(e, b, "web")
	ae := requireAPI(t, err, http.StatusConflict, "placement_group_conflict")
	require.Equal(t, "This server shares a host with a from this placement group.", ae.Msg)
	require.Nil(t, e.App.Ent.Server.GetX(ctx, b).PlacementGroupID)
	_, err = setGroup(e, c, "web")
	require.NoError(t, err)

	// Someone moves c next to a in Proxmox: nothing but joining is held back.
	e.App.Ent.Server.UpdateOneID(c).SetNode("pve1").ExecX(ctx)
	_, err = setGroup(e, c, "web")
	require.NoError(t, err, "it is already in this group")
	name := "c2"
	_, err = serverService(e).Update(ctx, e.Project, c, servers.UpdateInput{Name: &name})
	require.NoError(t, err)
	got, err := groupService(e).Get(ctx, e.Project, g.ID)
	require.NoError(t, err)
	require.Len(t, got.Conflicts, 1)
	_, err = setGroup(e, c, "")
	require.NoError(t, err)
}

func TestJoinPlacementGroupConcurrent(t *testing.T) {
	e := newEnv(t)
	newGroup(t, e, "web")
	ids := []int64{onNode(t, e, "a", "pve1"), onNode(t, e, "b", "pve1"), onNode(t, e, "c", "pve1")}
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() { _, errs[i] = setGroup(e, id, "web") })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		requireAPI(t, err, http.StatusConflict, "placement_group_conflict")
	}
	require.Equal(t, 1, ok)
}

func TestJoinPlacementGroupWhileBusy(t *testing.T) {
	e := newEnv(t)
	newGroup(t, e, "web")
	id := e.CreateServer("a", map[string]any{"public_net": noIP}).ServerID // its create action is still queued
	group, off := "web", false
	for _, in := range []servers.UpdateInput{{PlacementGroup: &group}, {PlacementGroup: &group, DeleteProtected: &off}} {
		_, err := serverService(e).Update(context.Background(), e.Project, id, in)
		requireAPI(t, err, http.StatusConflict, "locked")
	}
}

func TestJoinForeignPlacementGroup(t *testing.T) {
	e := newEnv(t)
	foreign, err := groupService(e).Create(context.Background(), e.C.CreateProject("other"), placementgroups.CreateInput{Name: "theirs"})
	require.NoError(t, err)
	a := onNode(t, e, "a", "pve1")
	for _, ref := range []string{"theirs", sid(foreign.ID)} {
		_, err = setGroup(e, a, ref)
		requireAPI(t, err, http.StatusNotFound, "not_found")
	}
}

func TestJoinPlacementGroupAudit(t *testing.T) {
	e := newEnv(t)
	newGroup(t, e, "web")
	newGroup(t, e, "db")
	a := onNode(t, e, "a", "pve1")
	changes := func() string {
		t.Helper()
		var raw string
		require.NoError(t, e.App.SQL.QueryRow("SELECT changes::text FROM audit_entries WHERE event = 'server.update' ORDER BY id DESC LIMIT 1").Scan(&raw))
		return raw
	}
	for _, c := range []struct{ to, want string }{
		{"web", `[{"field":"placement_group","new":"web"}]`},
		{"db", `[{"field":"placement_group","old":"web","new":"db"}]`},
		{"", `[{"field":"placement_group","old":"db"}]`},
	} {
		_, err := setGroup(e, a, c.to)
		require.NoError(t, err)
		require.JSONEq(t, c.want, changes())
	}
}
