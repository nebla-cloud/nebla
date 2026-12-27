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
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

// openMove inserts an unfinished move of server id from pve1 to pve2; the action id is made up.
func openMove(t *testing.T, e *testutil.ServerEnv, id int64, set func(*ent.ServerMoveCreate)) *ent.ServerMove {
	t.Helper()
	ctx := context.Background()
	row := e.App.Ent.Server.GetX(ctx, id)
	n := e.App.Ent.ServerMove.Query().CountX(ctx)
	c := e.App.Ent.ServerMove.Create().SetServerID(id).SetLocationID(row.LocationID).SetActionID(int64(1_000_000 + n)).
		SetSource("pve1").SetTarget("pve2").SetMode(servermove.ModeOff).SetMemoryMB(row.MemoryMB).SetDiskGB(row.DiskGB)
	if set != nil {
		set(c)
	}
	return c.SaveX(ctx)
}

func finishMove(e *testutil.ServerEnv, m *ent.ServerMove) {
	m.Update().SetFinishedAt(time.Now()).ExecX(context.Background())
}

func nodeLoads(t *testing.T, e *testutil.ServerEnv, during func()) map[string]servers.NodeLoad {
	t.Helper()
	out, err := serverService(e).NodeLoads(context.Background(), e.Location, during)
	require.NoError(t, err)
	return out
}

func TestMoveOnePerServer(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := onNode(t, e, "a", "pve1")
	m := openMove(t, e, a, nil)
	again := e.App.Ent.ServerMove.Create().SetServerID(a).SetLocationID(e.Location).SetActionID(5).SetSource("pve1").SetTarget("pve2").
		SetMode(servermove.ModeLive).SetMemoryMB(1).SetDiskGB(1)
	require.True(t, ent.IsConstraintError(again.Exec(ctx)))
	open, err := servers.OpenMoves(ctx, e.App.Ent, e.Location)
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.Equal(t, m.ID, open[0].ID)
	other, err := servers.OpenMoves(ctx, e.App.Ent, e.Location+1)
	require.NoError(t, err)
	require.Empty(t, other)

	finishMove(e, m)
	open, err = servers.OpenMoves(ctx, e.App.Ent, e.Location)
	require.NoError(t, err)
	require.Empty(t, open)
	openMove(t, e, a, nil)
	e.App.Ent.Server.DeleteOneID(a).ExecX(ctx)
	require.Zero(t, e.App.Ent.ServerMove.Query().CountX(ctx))
}

func TestMoveMemory(t *testing.T) {
	const gb2 = int64(2 << 30)
	for _, tc := range []struct {
		name               string
		node               string
		status             server.Status
		finished           bool
		promised, reserved [2]int64 // pve1, pve2
	}{
		{"running on the source", "pve1", server.StatusRunning, false, [2]int64{gb2, gb2}, [2]int64{0, gb2}},
		{"off on the source", "pve1", server.StatusOff, false, [2]int64{gb2, gb2}, [2]int64{gb2, gb2}},
		{"missing on the source", "pve1", server.StatusMissing, false, [2]int64{gb2, gb2}, [2]int64{gb2, gb2}},
		// The target's measured memory has it.
		{"running on the target", "pve2", server.StatusRunning, false, [2]int64{gb2, gb2}, [2]int64{gb2, 0}},
		{"off on the target", "pve2", server.StatusOff, false, [2]int64{gb2, gb2}, [2]int64{gb2, gb2}},
		{"missing on the target", "pve2", server.StatusMissing, false, [2]int64{gb2, gb2}, [2]int64{gb2, gb2}},
		{"finished on the target", "pve2", server.StatusOff, true, [2]int64{0, gb2}, [2]int64{0, gb2}},
		{"finished on the source", "pve1", server.StatusRunning, true, [2]int64{gb2, 0}, [2]int64{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			a := onNode(t, e, "a", tc.node)
			e.App.Ent.Server.UpdateOneID(a).SetStatus(tc.status).ExecX(ctx)
			m := openMove(t, e, a, nil)
			if tc.finished {
				finishMove(e, m)
			}
			loads := nodeLoads(t, e, nil)
			require.Equal(t, tc.promised, [2]int64{loads["pve1"].Promised, loads["pve2"].Promised}, "promised")
			require.Equal(t, tc.reserved, [2]int64{loads["pve1"].Reserved, loads["pve2"].Reserved}, "reserved")
			promised, err := servers.PromisedMemory(ctx, e.App.Ent, e.Location)
			require.NoError(t, err)
			require.Equal(t, tc.promised, [2]int64{promised["pve1"], promised["pve2"]})
		})
	}
}

func TestMoveDisk(t *testing.T) {
	setup := func(t *testing.T) (*testutil.ServerEnv, int64, func(during func()) [2]int64) {
		e := newEnv(t)
		localDisks(t, e, 100, 100)
		a := onNode(t, e, "a", "pve1")
		return e, a, func(during func()) [2]int64 {
			t.Helper()
			loads := nodeLoads(t, e, during)
			return [2]int64{*loads["pve1"].DiskFree >> 30, *loads["pve2"].DiskFree >> 30}
		}
	}
	to := func(storage string) func(*ent.ServerMoveCreate) {
		return func(c *ent.ServerMoveCreate) { c.SetDiskStorage(storage) }
	}
	shared := func(e *testutil.ServerEnv) {
		e.App.Ent.Location.UpdateOneID(e.Location).SetDiskStorage("ceph").ExecX(context.Background())
		for _, n := range []string{"pve1", "pve2"} {
			e.App.PVE.SetStorageAvail(n, "ceph", 100<<10)
		}
	}
	t.Run("node-local", func(t *testing.T) {
		e, a, free := setup(t)
		m := openMove(t, e, a, to("local-lvm"))
		require.Equal(t, [2]int64{100, 80}, free(nil))
		finishMove(e, m)
		require.Equal(t, [2]int64{100, 100}, free(nil))
	})
	t.Run("stays on shared storage", func(t *testing.T) {
		e, a, free := setup(t)
		shared(e)
		openMove(t, e, a, nil)
		require.Equal(t, [2]int64{100, 100}, free(nil))
	})
	t.Run("onto shared storage", func(t *testing.T) {
		e, a, free := setup(t)
		shared(e)
		openMove(t, e, a, to("ceph"))
		require.Equal(t, [2]int64{80, 80}, free(nil))
	})
	t.Run("onto a storage new servers don't use", func(t *testing.T) {
		e, a, free := setup(t)
		openMove(t, e, a, to("other"))
		require.Equal(t, [2]int64{100, 100}, free(nil))
	})
	t.Run("finished during the read", func(t *testing.T) {
		e, a, free := setup(t)
		m := openMove(t, e, a, to("local-lvm"))
		require.Equal(t, [2]int64{100, 80}, free(func() { finishMove(e, m) }))
	})
	t.Run("started and finished during the read", func(t *testing.T) {
		e, a, free := setup(t)
		finishMove(e, openMove(t, e, a, nil))
		require.Equal(t, [2]int64{100, 80}, free(func() { finishMove(e, openMove(t, e, a, to("local-lvm"))) }))
	})
	t.Run("counts once with a server that was being created", func(t *testing.T) {
		ctx := context.Background()
		e, a, free := setup(t)
		e.App.Ent.Server.UpdateOneID(a).SetStatus(server.StatusInitializing).ExecX(ctx)
		require.Equal(t, [2]int64{100, 80}, free(func() {
			e.App.Ent.Server.UpdateOneID(a).SetStatus(server.StatusOff).SetNode("pve2").ExecX(ctx)
			openMove(t, e, a, to("local-lvm"))
		}))
	})
}

func TestMoveTakesGroupNodes(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	web, db := newGroup(t, e, "web"), newGroup(t, e, "db")
	a := onNode(t, e, "a", "pve1")
	_, err := setGroup(e, a, "web")
	require.NoError(t, err)
	taken := func(group int64) map[string]bool {
		t.Helper()
		got, err := servers.TakenNodes(ctx, e.App.Ent, group, e.Location)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, map[string]bool{"pve1": true}, taken(web.ID))
	m := openMove(t, e, a, nil)
	both := map[string]bool{"pve1": true, "pve2": true}
	require.Equal(t, both, taken(web.ID))
	require.Empty(t, taken(db.ID))
	_, err = createInGroup(e, "web", "b")
	requireGroupFull(t, err)

	e.App.Ent.Server.UpdateOneID(a).SetNode("pve2").ExecX(ctx)
	require.Equal(t, both, taken(web.ID), "moved, but the move is still open")
	finishMove(e, m)
	require.Equal(t, map[string]bool{"pve2": true}, taken(web.ID))
}

func TestMoveBlocksJoiningGroup(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := newGroup(t, e, "web")
	a, b := onNode(t, e, "a", "pve1"), onNode(t, e, "b", "pve2")
	_, err := setGroup(e, a, "web")
	require.NoError(t, err)
	m := openMove(t, e, a, nil)
	refused := func(id int64) {
		t.Helper()
		_, err := setGroup(e, id, "web")
		ae := requireAPI(t, err, http.StatusConflict, "placement_group_conflict")
		require.Equal(t, "a from this placement group is moving to or from this server's host.", ae.Msg)
	}
	refused(b)

	// Moved, but the source is still held.
	e.App.Ent.Server.UpdateOneID(a).SetNode("pve2").ExecX(ctx)
	e.App.Ent.Server.UpdateOneID(b).SetNode("pve1").ExecX(ctx)
	refused(b)
	finishMove(e, m)
	_, err = setGroup(e, b, "web")
	require.NoError(t, err)

	// Conflicts show where servers are, not where they are going.
	openMove(t, e, b, nil)
	got, err := groupService(e).Get(ctx, e.Project, g.ID)
	require.NoError(t, err)
	require.Empty(t, got.Conflicts)
}

// A move can outlive its action, so the joining server may be the one that is moving.
func TestMovingServerJoinsGroup(t *testing.T) {
	e := newEnv(t)
	newGroup(t, e, "web")
	a, b := onNode(t, e, "a", "pve1"), onNode(t, e, "b", "pve2")
	_, err := setGroup(e, b, "web")
	require.NoError(t, err)
	m := openMove(t, e, a, nil)
	_, err = setGroup(e, a, "web")
	requireAPI(t, err, http.StatusConflict, "placement_group_conflict")
	finishMove(e, m)
	_, err = setGroup(e, a, "web")
	require.NoError(t, err)
}

func TestMoveConcurrentInGroup(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	g := newGroup(t, e, "web")
	// Both on pve1, as after a move in Proxmox, so pve2 is the only place for either.
	var ids []int64
	for _, name := range []string{"a", "b"} {
		s := e.RunningServer(name)
		e.App.PVE.SetVMConfig(100+int(s.ServerID), "scsi0", "ceph:vm-"+sid(100+s.ServerID)+"-disk-0,size=20G")
		ids = append(ids, s.ServerID)
	}
	e.App.Ent.Server.Update().Where(server.IDIn(ids...)).SetPlacementGroupID(g.ID).SetCreateStep(servers.StepDone).ExecX(ctx)
	for range 5 {
		errs := make([]error, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Go(func() { _, errs[i] = serverService(e).Move(ctx, id, servers.MoveInput{}) })
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
				continue
			}
			require.Equal(t, "Every node with room already has a server from its placement group",
				requireAPI(t, err, http.StatusConflict, "move_blocked").Msg)
		}
		require.Equal(t, 1, ok)
		require.Equal(t, "pve2", e.App.Ent.ServerMove.Query().OnlyX(ctx).Target)
		e.App.Ent.ServerMove.Delete().ExecX(ctx)
		e.App.Ent.Action.Update().Where(action.Command(servers.KindMoveServer)).SetStatus(action.StatusError).ExecX(ctx)
	}
}

func TestMoveMemoryStopsCreate(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	a := onNode(t, e, "a", "pve1")
	// pve2 has room for one server of 2 GB, and pve1 is off.
	e.App.Ent.Node.Update().Where(node.Name("pve2")).SetMem(61 << 30).ExecX(ctx)
	e.App.Ent.Node.Update().Where(node.Name("pve1")).SetEnabled(false).ExecX(ctx)
	m := openMove(t, e, a, nil)
	refusedForRoom(t, post(e, map[string]any{"name": "b", "public_net": noIP}))
	finishMove(e, m)
	e.CreateServer("b", map[string]any{"public_net": noIP})
}

func TestPlaceExcludesSource(t *testing.T) {
	off := online("a", 64, 0, 0)
	off.Enabled = false
	req := servers.PlaceRequest{MemoryMB: 1024, NoClone: true, Exclude: "a"}
	got, rejects, err := servers.Place([]servers.NodeLoad{off, online("b", 64, 30, 0)}, req)
	require.NoError(t, err)
	require.Equal(t, servers.Placement{Node: "b"}, got)
	require.Equal(t, []servers.Reject{{Node: "a", Reason: "source"}}, rejects)
	req.AnyNode = true
	_, rejects, err = servers.Place([]servers.NodeLoad{off}, req)
	require.Error(t, err)
	require.Equal(t, []servers.Reject{{Node: "a", Reason: "source"}}, rejects)
}

func TestPlaceNoClone(t *testing.T) {
	got, _, err := servers.Place([]servers.NodeLoad{online("a", 64, 0, 0)},
		servers.PlaceRequest{MemoryMB: 1024, NoClone: true, Templates: []catalog.Template{{VMID: 9000}}})
	require.NoError(t, err)
	require.Equal(t, servers.Placement{Node: "a"}, got)
}

func TestPlaceAnyNode(t *testing.T) {
	with := func(change func(*servers.NodeLoad)) servers.NodeLoad {
		n := online("a", 64, 10, 0)
		change(&n)
		return n
	}
	for _, tc := range []struct {
		name string
		node servers.NodeLoad
		why  string // "" means it fits
	}{
		{"disabled", with(func(n *servers.NodeLoad) { n.Enabled = false }), ""},
		{"over its limit", with(func(n *servers.NodeLoad) { n.Promised, n.MemoryLimit = 64*gib, 50 }), ""},
		{"offline", with(func(n *servers.NodeLoad) { n.Status = "offline" }), "offline"},
		{"no measured memory", with(func(n *servers.NodeLoad) { n.Mem = 63 * gib }), "not enough memory"},
		{"no disk", with(func(n *servers.NodeLoad) { n.DiskFree = new(19 * gib) }), "not enough disk"},
		{"group", with(func(n *servers.NodeLoad) { n.Name = "taken" }), "placement group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := servers.PlaceRequest{MemoryMB: 2048, DiskGB: 20, NoClone: true, AnyNode: true, Taken: map[string]bool{"taken": true}}
			got, rejects, err := servers.Place([]servers.NodeLoad{tc.node}, req)
			if tc.why == "" {
				require.NoError(t, err)
				require.Equal(t, tc.node.Name, got.Node)
				return
			}
			require.Error(t, err)
			require.Equal(t, []servers.Reject{{Node: tc.node.Name, Reason: tc.why}}, rejects)
		})
	}
}
