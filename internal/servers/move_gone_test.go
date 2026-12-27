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
	"strconv"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

// goneFor has the cluster lack a node for d already.
func (r *moveRig) goneFor(d time.Duration) {
	r.row().Update().SetNodeGoneSince(time.Now().Add(-d)).ExecX(context.Background())
}

// A node that died and was taken out of the cluster never comes back to say what became of the VM.
func TestMoveNodeRemovedFromTheCluster(t *testing.T) {
	copying := func(t *testing.T, restart bool) *moveRig {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		if restart {
			r.restart(t)
		} else {
			r.move(t, servers.MoveInput{})
		}
		r.step(t)
		return r
	}
	// ends checks that the move waits a few minutes for the node, and then ends without the VM.
	ends := func(t *testing.T, r *moveRig) {
		t.Helper()
		for range servers.MaxAttempts + 1 {
			require.NotZero(t, r.step(t))
		}
		since := r.row().NodeGoneSince
		require.NotNil(t, since)
		r.w = servers.NewMoveServerWorker(r.o)
		require.NotZero(t, r.step(t))
		require.Equal(t, since, r.row().NodeGoneSince, "a panel restart doesn't start it over")
		r.goneFor(4 * time.Minute)
		require.NotZero(t, r.step(t))
		require.Nil(t, r.row().FinishedAt)
		r.goneFor(6 * time.Minute)
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeServerMissing, "no longer exists", "in the cluster")
		require.Equal(t, server.StatusMissing, r.srv().Status)
		require.NotNil(t, r.row().FinishedAt)
	}
	for _, restart := range []bool{false, true} {
		t.Run("the source, restart "+strconv.FormatBool(restart), func(t *testing.T) {
			r := copying(t, restart)
			r.App.PVE.SetNodeRemoved("pve1", true)
			ends(t, r)
		})
	}
	t.Run("the source, its tasks don't answer", func(t *testing.T) {
		r := copying(t, false)
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.hideTask(http.StatusServiceUnavailable, 200)
		ends(t, r)
	})
	t.Run("the source, after a lost reply", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.App.PVE.DropMigrateReply(r.vmid)
		r.move(t, servers.MoveInput{})
		r.step(t)
		require.Nil(t, r.row().Upid)
		r.App.PVE.SetNodeRemoved("pve1", true)
		ends(t, r)
	})
	t.Run("the source, while undoing", func(t *testing.T) {
		r := copying(t, true)
		r.App.PVE.ForgetTasks()
		r.row().Update().SetFailure("copy failed").ExecX(context.Background())
		r.App.PVE.SetNodeRemoved("pve1", true)
		ends(t, r)
	})
	t.Run("the target, with the VM", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.App.PVE.ForgetTasks()
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.App.PVE.SetNodeRemoved("pve2", true)
		ends(t, r)
	})
	t.Run("the target, with the task still there", func(t *testing.T) {
		r := newMoveRig(t)
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.App.PVE.SetNodeRemoved("pve2", true)
		ends(t, r)
	})
	t.Run("only offline", func(t *testing.T) {
		r := copying(t, false)
		r.App.PVE.ForgetTasks()
		r.App.PVE.SetNodeOffline("pve1", true)
		r.goneFor(time.Hour)
		for range 3 {
			require.NotZero(t, r.step(t))
			require.Nil(t, r.row().FinishedAt)
			require.Nil(t, r.row().NodeGoneSince)
		}
	})
	t.Run("added again", func(t *testing.T) {
		r := copying(t, false)
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.step(t)
		require.NotNil(t, r.row().NodeGoneSince)
		r.goneFor(4 * time.Minute)
		r.App.PVE.SetNodeRemoved("pve1", false)
		r.App.PVE.HideVM(r.vmid, true)
		r.App.PVE.FailNext("GET /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/config", http.StatusServiceUnavailable)
		r.App.PVE.ForgetTasks()
		r.step(t)
		require.Nil(t, r.row().NodeGoneSince, "the next time counts from its own start")
		r.App.PVE.HideVM(r.vmid, false)
		r.vm("lock", "")
		r.finish(t)
		r.at(t, "pve1", "running")
	})
	t.Run("two short glitches an hour apart", func(t *testing.T) {
		glitch := func(r *moveRig) {
			r.App.PVE.SetNodeRemoved("pve1", true)
			r.step(t)
			require.NotNil(t, r.row().NodeGoneSince)
			require.Nil(t, r.row().FinishedAt, "the copy still runs")
			r.App.PVE.SetNodeRemoved("pve1", false)
		}
		r := copying(t, false)
		r.hideTask(http.StatusServiceUnavailable, 1)
		glitch(r)
		r.goneFor(time.Hour)
		require.NotZero(t, r.step(t))
		require.Nil(t, r.row().NodeGoneSince, "its task was read, so pve1 answered")
		r.hideTask(http.StatusServiceUnavailable, 1)
		glitch(r)
	})
	t.Run("the VM is on the target", func(t *testing.T) {
		r := copying(t, true)
		r.App.PVE.ForgetTasks()
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.vm("lock", "")
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.finish(t)
		require.Equal(t, actions.StatusSuccess, r.result(t).Status)
		r.at(t, "pve2", "running")
		require.True(t, r.hasISO(t, "pve2"))
		require.True(t, r.row().IsoLeft)
	})
	for _, upid := range []bool{true, false} {
		t.Run("the VM is on the target, still locked, task known "+strconv.FormatBool(upid), func(t *testing.T) {
			r := copying(t, false)
			r.App.PVE.ForgetTasks()
			r.App.PVE.MoveVM(r.vmid, "pve2")
			r.App.PVE.SetNodeRemoved("pve1", true)
			if upid {
				r.hideTask(http.StatusServiceUnavailable, 200)
			} else {
				r.row().Update().ClearUpid().SetStep(servers.MoveISOOut).ExecX(context.Background())
			}
			for range 3 {
				require.NotZero(t, r.step(t))
				r.idleFor(time.Minute)
			}
			require.NotContains(t, r.row().Note, "unlock", "it may still be moving")
			r.goneFor(6 * time.Minute)
			r.finish(t)
			require.Contains(t, r.row().Note, "qm unlock")
			require.Equal(t, "pve2", r.srv().Node)
			require.Equal(t, server.StatusRunning, r.srv().Status)
			require.True(t, r.row().IsoPending)
		})
	}
}

// failDelete has the next n deletes of the ISO on pve1 fail.
func (r *moveRig) failDelete(n int) {
	for range n {
		r.App.PVE.FailNext("DELETE /nodes/pve1/storage/local/content/"+r.iso, http.StatusInternalServerError)
	}
}

func (r *moveRig) repair(t *testing.T) {
	t.Helper()
	require.NoError(t, servers.RepairMoves(context.Background(), &r.o, r.pc, r.Location))
}

// leftISO is a finished move whose old ISO couldn't be deleted.
func leftISO(t *testing.T) *moveRig {
	t.Helper()
	r := newMoveRig(t)
	r.failDelete(1)
	r.move(t, servers.MoveInput{})
	r.finish(t)
	require.Equal(t, actions.StatusSuccess, r.result(t).Status)
	require.True(t, r.row().IsoLeft)
	require.False(t, r.row().IsoPending)
	require.True(t, r.hasISO(t, "pve1"))
	r.at(t, "pve2", "running")
	return r
}

// The old ISO holds the owner's user data, so it isn't forgotten.
func TestMoveOldISOIsDeletedLater(t *testing.T) {
	t.Run("the next time", func(t *testing.T) {
		r := leftISO(t)
		r.failDelete(1)
		r.repair(t)
		require.True(t, r.row().IsoLeft)
		r.repair(t)
		require.False(t, r.row().IsoLeft)
		require.False(t, r.row().IsoPending)
		require.False(t, r.hasISO(t, "pve1"))
		require.True(t, r.hasISO(t, "pve2"))
		r.at(t, "pve2", "running")
	})
	t.Run("once its node is back", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.SetNodeOffline("pve1", true)
		uploads := len(r.App.PVE.Uploads())
		r.repair(t)
		require.True(t, r.row().IsoLeft)
		require.Len(t, r.App.PVE.Uploads(), uploads)
		r.App.PVE.SetNodeOffline("pve1", false)
		r.repair(t)
		require.False(t, r.row().IsoLeft)
		require.False(t, r.hasISO(t, "pve1"))
	})
	t.Run("not for ever", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.repair(t)
		require.True(t, r.row().IsoLeft, "the list can be wrong for a moment")
		r.goneFor(4 * time.Minute)
		r.repair(t)
		require.True(t, r.row().IsoLeft)
		r.goneFor(6 * time.Minute)
		r.repair(t)
		require.False(t, r.row().IsoLeft)
	})
	t.Run("not once the server is back there", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.MoveVM(r.vmid, "pve1")
		r.server(func(u *ent.ServerUpdateOne) { u.SetNode("pve1") })
		r.repair(t)
		require.False(t, r.row().IsoLeft)
		require.True(t, r.hasISO(t, "pve1"), "it is in use again")
	})
	t.Run("under another name since", func(t *testing.T) {
		r := leftISO(t)
		r.server(func(u *ent.ServerUpdateOne) { u.SetIsoVolid("local:iso/new.iso") })
		uploads := len(r.App.PVE.Uploads())
		r.repair(t)
		require.False(t, r.row().IsoLeft)
		require.False(t, r.hasISO(t, "pve1"))
		require.Len(t, r.App.PVE.Uploads(), uploads)
	})
}

// Its owner can delete a server whatever is wrong with a node it once was on.
func TestDeleteDespiteOldNodesStorage(t *testing.T) {
	for _, left := range []bool{false, true} {
		t.Run("iso left "+strconv.FormatBool(left), func(t *testing.T) {
			r := newMoveRig(t)
			if left {
				r = leftISO(t)
			} else {
				r.move(t, servers.MoveInput{})
				r.finish(t)
			}
			for range 10 {
				r.App.PVE.FailNext("DELETE /nodes/pve1/storage/local/content/"+r.iso, http.StatusServiceUnavailable)
			}
			del, _ := expect[actionBody](t, r.C.Send(http.MethodDelete, spath(r.id), nil), http.StatusOK)
			w, args := servers.NewDeleteServerWorker(r.o), queuedArgs[servers.DeleteServerArgs](t, r.ServerEnv, del.Action.ID)
			err := w.Work(context.Background(), jobOf(args, 1))
			if left {
				require.Error(t, err, "it holds the owner's user data, so it is worth another try")
				err = w.Work(context.Background(), jobOf(args, servers.MaxAttempts))
			}
			require.NoError(t, err)
			require.False(t, r.App.Ent.Server.Query().Where(server.ID(r.id)).ExistX(context.Background()))
			require.False(t, r.hasISO(t, "pve2"))
		})
	}
}

// A directory on an NFS mount is the same on every node, whether Proxmox was told so or not.
func TestMoveISOOnStorageSharedUnmarked(t *testing.T) {
	check := func(t *testing.T, r *moveRig) {
		t.Helper()
		require.True(t, r.hasISO(t, "pve2"), "the start needs it")
		require.False(t, r.row().IsoPending)
		require.False(t, r.row().IsoLeft)
	}
	t.Run("move", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.ShareStorage("local")
		r.restart(t)
		r.finish(t)
		require.Equal(t, actions.StatusSuccess, r.result(t).Status)
		r.at(t, "pve2", "running")
		check(t, r)
	})
	t.Run("deleted later", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.ShareStorage("local")
		r.failDelete(1)
		r.move(t, servers.MoveInput{})
		r.finish(t)
		require.True(t, r.row().IsoLeft)
		r.repair(t)
		check(t, r)
	})
	t.Run("deleted later, and the upload fails", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.ShareStorage("local")
		r.failDelete(1)
		r.move(t, servers.MoveInput{})
		r.finish(t)
		r.App.PVE.FailNext("/nodes/pve2/storage/local/upload", http.StatusInternalServerError)
		require.Error(t, servers.RepairMoves(context.Background(), &r.o, r.pc, r.Location))
		require.True(t, r.row().IsoPending)
		r.repair(t)
		check(t, r)
	})
}

// remove works the server's delete job up to n times.
func (r *moveRig) remove(t *testing.T, n int) {
	t.Helper()
	ctx := context.Background()
	a, err := actions.Create(ctx, r.App.Ent, r.Project, "delete_server", []actions.Resource{{ID: r.id, Type: servers.ResourceType}})
	require.NoError(t, err)
	r.server(func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusDeleting) })
	w := servers.NewDeleteServerWorker(r.o)
	for i := 1; i <= n; i++ {
		if err = w.Work(ctx, jobOf(servers.DeleteServerArgs{ServerID: r.id, ActionID: a.ID}, i)); err == nil {
			break
		}
	}
	require.NoError(t, err)
	require.False(t, r.App.Ent.Server.Query().Where(server.ID(r.id)).ExistX(ctx))
}

func TestDeleteMovedServer(t *testing.T) {
	t.Run("its old ISO goes too", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.FailNext("DELETE /nodes/pve1/storage/local/content/"+r.iso, http.StatusServiceUnavailable)
		r.remove(t, 2)
		require.False(t, r.hasISO(t, "pve1"))
		require.False(t, r.hasISO(t, "pve2"))
	})
	t.Run("its old node is off", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.SetNodeOffline("pve1", true)
		r.failDelete(1)
		r.remove(t, 1)
		require.False(t, r.hasISO(t, "pve2"))
	})
	t.Run("its old node is gone", func(t *testing.T) {
		r := leftISO(t)
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.remove(t, 1)
	})
	t.Run("lost with its node", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.App.PVE.SetNodeRemoved("pve1", true)
		r.goneFor(6 * time.Minute)
		r.finish(t)
		require.Equal(t, server.StatusMissing, r.srv().Status)
		r.remove(t, 1)
	})
}
