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
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

// lostTask is a live move whose task is gone and whose VM Proxmox still has locked for it.
func lostTask(t *testing.T) *moveRig {
	t.Helper()
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.ForgetTasks()
	return r
}

// silentTasks has node's task list fail for as long as a test asks.
func (r *moveRig) silentTasks(node string) {
	for range 40 {
		r.App.PVE.FailNext("GET /nodes/"+node+"/tasks", http.StatusServiceUnavailable)
	}
}

// Proxmox can list a new task late, so one look without a task proves nothing.
func TestMoveMigrateLockIsStuckOnlyAfterAWhile(t *testing.T) {
	r := lostTask(t)
	require.Equal(t, 5*time.Second, r.step(t))
	since := r.row().MigrateIdleSince
	require.NotNil(t, since)
	r.w = servers.NewMoveServerWorker(r.o)
	require.Equal(t, 5*time.Second, r.step(t))
	require.Equal(t, since, r.row().MigrateIdleSince, "a panel restart doesn't start it over")

	// An admin's migration, seen late.
	r.idleFor(25 * time.Second)
	r.vm("lock", "")
	r.vm("ide2", "none,media=cdrom")
	r.migrateByHand(t, "pve1", "pve2")
	require.Equal(t, 2*time.Second, r.step(t))
	require.Nil(t, r.row().MigrateIdleSince)

	r.App.PVE.ForgetTasks()
	for range 2 {
		require.Equal(t, 5*time.Second, r.step(t))
		require.NotContains(t, r.row().Note, "unlock")
		r.idleFor(14 * time.Second)
	}
	r.idleFor(5 * time.Second)
	require.Zero(t, r.step(t))
	r.failed(t, actions.CodeMoveFailed, "qm unlock")
}

// Each lock gets its own 30 seconds.
func TestMoveMigrateLockStartsOver(t *testing.T) {
	r := lostTask(t)
	r.step(t)
	r.idleFor(time.Minute)
	r.vm("lock", "backup")
	require.Equal(t, 10*time.Second, r.step(t))
	require.Nil(t, r.row().MigrateIdleSince)
	r.vm("lock", "migrate")
	require.Equal(t, 5*time.Second, r.step(t))
	require.NotContains(t, r.row().Note, "unlock")

	// The one it arrives with on another node.
	r.addPVE3()
	r.idleFor(time.Minute)
	r.App.PVE.MoveVM(r.vmid, "pve2")
	require.Equal(t, 5*time.Second, r.step(t))
	require.NotContains(t, r.row().Note, "unlock")

	// An admin moves it on from there.
	r.vm("lock", "")
	r.vm("ide2", "none,media=cdrom")
	r.migrateByHand(t, "pve2", "pve3")
	r.row().Update().SetMigrateIdleSince(time.Now().Add(-time.Minute)).ExecX(context.Background())
	require.Equal(t, 2*time.Second, r.step(t))
	require.Nil(t, r.row().MigrateIdleSince)
}

func TestMoveAsksEveryNodeForTheMigration(t *testing.T) {
	t.Run("unknown isn't an answer", func(t *testing.T) {
		r := lostTask(t)
		r.step(t)
		r.App.PVE.SetNodeUnknown("pve2", true)
		for range 3 {
			r.idleFor(time.Minute)
			require.Equal(t, 5*time.Second, r.step(t))
			require.Contains(t, r.row().Note, "pve2")
			require.Nil(t, r.row().MigrateIdleSince)
			require.NotContains(t, r.row().Note, "unlock")
		}
		// It runs, so there is no hurry.
		require.Nil(t, r.row().LockWaitSince)
		r.App.PVE.SetNodeUnknown("pve2", false)
		r.finish(t)
		r.failed(t, actions.CodeMoveFailed, "qm unlock")
	})
	t.Run("one node is silent, the next has it", func(t *testing.T) {
		r := newMoveRig(t)
		r.addPVE3()
		r.move(t, servers.MoveInput{Node: "pve2"})
		r.step(t)
		r.migrateByHand(t, "pve2", "pve3")
		r.silentTasks("pve1")
		require.Equal(t, 2*time.Second, r.step(t))
		require.Contains(t, r.row().Note, "still moving")
	})
}

// Nebla shut the server down, and then a node doesn't say whether it is migrating it. Somebody has to know in the end.
func TestMoveNodeNeverAnswersWhileOff(t *testing.T) {
	// setup stops a panel at step n of a restart move, with the VM locked for a migration.
	setup := func(t *testing.T, n int) *moveRig {
		r := newMoveRig(t)
		r.restart(t)
		ctx, crash := context.WithCancel(context.Background())
		servers.SetMoveAfterStep(r.w, func(s int) {
			if s == n {
				crash()
			}
		})
		for ctx.Err() == nil {
			require.Error(t, r.w.Work(ctx, r.job))
		}
		r.w = servers.NewMoveServerWorker(r.o)
		return r
	}
	// waits checks that the wait is bounded, and lets it pass.
	waits := func(t *testing.T, r *moveRig) {
		t.Helper()
		for range servers.MaxAttempts + 1 {
			require.Equal(t, 5*time.Second, r.step(t))
			require.NotNil(t, r.row().LockWaitSince)
			require.NotContains(t, r.row().Note, "unlock")
		}
		r.row().Update().SetLockWaitSince(time.Now().Add(-29 * time.Minute)).ExecX(context.Background())
		require.Equal(t, 5*time.Second, r.step(t))
		r.row().Update().SetLockWaitSince(time.Now().Add(-31 * time.Minute)).ExecX(context.Background())
	}
	for name, tc := range map[string]struct {
		step int
		node string
		code string
	}{
		"before asking": {servers.MoveISOOut, "pve1", actions.CodeMoveFailedOff},
		"landed":        {servers.MoveMoved, "pve2", actions.CodeMoveNotStarted},
	} {
		t.Run(name, func(t *testing.T) {
			r := setup(t, tc.step)
			r.vm("lock", "migrate")
			r.addPVE3()
			r.App.PVE.SetNodeUnknown("pve3", true)
			waits(t, r)
			require.Zero(t, r.step(t))
			r.failed(t, tc.code, "is off", "pve3")
			require.NotContains(t, r.row().Note, "unlock")
			require.True(t, r.row().IsoPending)
			require.Equal(t, tc.node, r.srv().Node)
			require.Equal(t, server.StatusOff, r.srv().Status)
			require.Zero(t, r.powerCalls(tc.node, "start"))
		})
	}
	t.Run("the source, while undoing", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.restart(t)
		r.step(t)
		r.silentTasks("pve1")
		waits(t, r)
		require.Zero(t, r.step(t))
		r.stayed(t, "running", "copy failed")
		require.Equal(t, 1, r.powerCalls("pve1", "start"))
	})
	t.Run("the source, after a lost reply", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.App.PVE.DropMigrateReply(r.vmid)
		r.restart(t)
		r.step(t)
		r.silentTasks("pve1")
		waits(t, r)
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveFailedOff, "is off", "pve1")
		require.NotContains(t, r.row().Note, "unlock")
		require.Equal(t, 1, r.migrations())
	})
}

// A backup ends just before the start, and QEMU is still there: that isn't a start that failed.
func TestMoveStartFindsTheVMStillEnding(t *testing.T) {
	r := newMoveRig(t)
	r.firewall(t)
	r.move(t, servers.MoveInput{Running: "restart"})
	r.step(t)
	r.App.PVE.BeginBackup(r.vmid)
	servers.SetSettleWait(t, func(context.Context, time.Duration) error {
		r.App.PVE.EndBackup(r.vmid)
		r.App.PVE.SetIdle(r.vmid, "prelaunch")
		return nil
	})
	for range 5 {
		require.Equal(t, 2*time.Second, r.step(t))
		require.Equal(t, 1, r.powerCalls("pve2", "start"))
		require.Equal(t, server.StatusOff, r.srv().Status)
	}
	servers.SetSettleWait(t, func(context.Context, time.Duration) error { return nil })
	r.App.PVE.SetIdle(r.vmid, "")
	r.finish(t)
	r.landed(t, "pve2", "running")
}

// The lock goes while a late shutdown is watched, so the server can be started after all.
func TestMoveStuckLockIsRemovedDuringTheWatch(t *testing.T) {
	r := newMoveRig(t)
	r.o.ShutdownGrace = 20 * time.Second
	r.w = servers.NewMoveServerWorker(r.o)
	r.restart(t)
	r.vm("lock", "migrate")
	r.row().Update().SetFailure("given up").SetShutdownSentAt(time.Now()).SetMigrateIdleSince(time.Now().Add(-time.Minute)).
		ExecX(context.Background())
	r.server(func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusStopping) })
	done := r.watching(t, context.Background())
	r.vm("lock", "")
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	require.NoError(t, <-done)
	r.stayed(t, "running", "given up")
	require.Equal(t, 1, r.powerCalls("pve1", "start"))
	require.NotContains(t, r.row().Note, "unlock")
}

// "Nothing has changed" would be untrue for a server that ran and is off now.
func TestMoveFailedSaysTheServerIsOff(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.at(t, "pve1", "off")
	r.failed(t, actions.CodeMoveFailedOff, "copy failed", "switched off")
	require.Zero(t, r.powerCalls("pve1", "start"))

	// One that was off before has not changed.
	r = newMoveRig(t)
	r.off()
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.move(t, servers.MoveInput{})
	r.finish(t)
	r.at(t, "pve1", "off")
	r.failed(t, actions.CodeMoveFailed, "copy failed")
}
