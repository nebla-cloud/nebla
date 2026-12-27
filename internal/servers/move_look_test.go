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
	"bytes"
	"context"
	"io"
	"log/slog"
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
	t.Run("the source, while undoing, long after asking", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.restart(t)
		r.step(t)
		r.silentTasks("pve1")
		require.Equal(t, 5*time.Second, r.step(t), "Proxmox may not have locked it yet")
		require.Zero(t, r.powerCalls("pve1", "start"))
		r.askedAgo(time.Minute)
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

// hideTask has reading the move's task fail with status, whatever else works.
func (r *moveRig) hideTask(status, times int) {
	for range times {
		r.App.PVE.FailNext("/tasks/"+*r.row().Upid+"/status", status)
	}
}

func (r *moveRig) lockWaited(d time.Duration) {
	r.row().Update().SetLockWaitSince(time.Now().Add(-d)).ExecX(context.Background())
}

func (r *moveRig) askedAgo(d time.Duration) {
	r.row().Update().SetAskedAt(time.Now().Add(-d)).ExecX(context.Background())
}

// Only the task can't be read. Where the VM is, and its lock, still say what became of the copy.
func TestMoveTaskCantBeRead(t *testing.T) {
	asked := func(t *testing.T, restart bool) *moveRig {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		if restart {
			r.restart(t)
		} else {
			r.move(t, servers.MoveInput{})
		}
		r.step(t)
		require.NotNil(t, r.row().Upid)
		return r
	}
	for _, status := range []int{http.StatusForbidden, http.StatusServiceUnavailable} {
		name := strconv.Itoa(status)
		t.Run(name+", unlocked on the source", func(t *testing.T) {
			r := asked(t, true)
			r.App.PVE.FailMigrate(r.vmid, "copy cancelled")
			r.hideTask(status, 200)
			r.App.PVE.ReleaseTasks("qmigrate")
			for range 3 {
				require.Equal(t, 5*time.Second, r.step(t))
				require.Empty(t, r.row().Failure, "Proxmox may not have locked it yet")
			}
			r.askedAgo(time.Minute)
			r.finish(t)
			r.stayed(t, "running", "read the task")
			require.Equal(t, 1, r.powerCalls("pve1", "start"))
			require.Equal(t, 1, r.migrations())
		})
		t.Run(name+", but listed as running", func(t *testing.T) {
			r := asked(t, true)
			r.hideTask(status, 200)
			r.askedAgo(3 * time.Hour)
			for range 4 {
				require.Equal(t, 10*time.Second, r.step(t))
				require.Empty(t, r.row().Failure)
				require.Nil(t, r.row().LockWaitSince)
				r.lockWaited(5 * time.Hour)
			}
			r.App.PVE.ReleaseTasks("qmigrate")
			r.finish(t)
			r.landed(t, "pve2", "running")
			require.Equal(t, 1, r.powerCalls("pve2", "start"))
		})
		for _, runs := range []bool{true, false} {
			t.Run(name+", locked, list silent "+strconv.FormatBool(runs), func(t *testing.T) {
				r := asked(t, true)
				if runs {
					r.silentTasks("pve1")
				} else {
					r.App.PVE.ForgetTasks()
				}
				r.hideTask(status, 200)
				r.askedAgo(3 * time.Hour)
				for range 3 {
					require.Equal(t, 5*time.Second, r.step(t))
				}
				r.lockWaited(29 * time.Minute)
				require.Equal(t, 5*time.Second, r.step(t))
				require.Empty(t, r.row().Failure)
				r.lockWaited(31 * time.Minute)
				require.Zero(t, r.step(t))
				r.failed(t, actions.CodeMoveFailedOff, "is off", "read the task")
				require.NotContains(t, r.row().Note, "unlock")
				require.True(t, r.row().IsoPending)
				require.Equal(t, server.StatusOff, r.srv().Status)
				require.Zero(t, r.powerCalls("pve1", "start"))
			})
		}
		t.Run(name+", landed", func(t *testing.T) {
			r := asked(t, true)
			r.hideTask(status, 200)
			r.App.PVE.ReleaseTasks("qmigrate")
			r.finish(t)
			r.landed(t, "pve2", "running")
		})
		t.Run(name+", running and unlocked on the source", func(t *testing.T) {
			r := asked(t, false)
			r.App.PVE.FailMigrate(r.vmid, "copy cancelled")
			r.hideTask(status, 200)
			r.App.PVE.ReleaseTasks("qmigrate")
			for range 3 {
				require.Equal(t, 5*time.Second, r.step(t))
				require.Empty(t, r.row().Failure, "Proxmox may not have locked it yet")
			}
			r.askedAgo(time.Minute)
			r.finish(t)
			r.stayed(t, "running", "read the task")
			require.Equal(t, 1, r.migrations())
		})
		t.Run(name+", running", func(t *testing.T) {
			r := asked(t, false)
			r.hideTask(status, 200)
			r.askedAgo(7 * time.Hour)
			for range 3 {
				require.Equal(t, 5*time.Second, r.step(t))
				require.Nil(t, r.row().LockWaitSince)
				require.Empty(t, r.row().Failure)
			}
			r.App.PVE.ReleaseTasks("qmigrate")
			r.finish(t)
			r.landed(t, "pve2", "running")
		})
	}
	// A failed read that found no lock left its mark, and then the lock shows or the server lands.
	t.Run("the mark goes when the lock shows", func(t *testing.T) {
		r := asked(t, false)
		r.hideTask(http.StatusServiceUnavailable, 200)
		r.lockWaited(time.Minute)
		require.Equal(t, 5*time.Second, r.step(t))
		require.Nil(t, r.row().LockWaitSince, "the next wait gets its full time")
	})
	t.Run("the mark goes when the server lands", func(t *testing.T) {
		r := asked(t, false)
		r.hideTask(http.StatusServiceUnavailable, 200)
		r.lockWaited(time.Minute)
		r.App.PVE.ReleaseTasks("qmigrate")
		landed := false
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n == servers.MoveMoved {
				landed = true
				require.Nil(t, r.row().LockWaitSince, "the next wait gets its full time")
			}
		})
		r.finish(t)
		require.True(t, landed)
		r.landed(t, "pve2", "running")
	})
	// Right after a copy failed, one failed read mustn't lose what Proxmox says about it.
	for _, status := range []int{http.StatusForbidden, http.StatusServiceUnavailable} {
		t.Run(strconv.Itoa(status)+" for a moment after the copy failed", func(t *testing.T) {
			r := asked(t, false)
			r.App.PVE.FailMigrate(r.vmid, "copy cancelled")
			r.App.PVE.ReleaseTasks("qmigrate")
			r.askedAgo(time.Minute)
			r.hideTask(status, 1)
			require.Equal(t, 5*time.Second, r.step(t))
			require.Empty(t, r.row().Failure)
			r.w = servers.NewMoveServerWorker(r.o)
			r.finish(t)
			r.stayed(t, "running", "copy cancelled")
		})
	}
	// It was off before, so its owner only wants it unlocked again.
	off := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.off()
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.hideTask(http.StatusForbidden, 200)
		return r
	}
	for _, listed := range []bool{true, false} {
		t.Run("already off, unlocked, list answers "+strconv.FormatBool(listed), func(t *testing.T) {
			r := off(t)
			r.App.PVE.FailMigrate(r.vmid, "copy cancelled")
			r.App.PVE.ReleaseTasks("qmigrate")
			if !listed {
				r.silentTasks("pve1")
			}
			require.Equal(t, 5*time.Second, r.step(t))
			require.Empty(t, r.row().Failure)
			r.askedAgo(time.Minute)
			require.Zero(t, r.step(t))
			r.stayed(t, "off", "read the task")
			require.Zero(t, r.powerCalls("pve1", "start"))
		})
	}
	t.Run("already off, locked", func(t *testing.T) {
		r := off(t)
		r.silentTasks("pve1")
		for range 3 {
			require.Equal(t, 5*time.Second, r.step(t))
		}
		r.lockWaited(29 * time.Minute)
		require.Equal(t, 5*time.Second, r.step(t))
		require.Empty(t, r.row().Failure)
		r.lockWaited(31 * time.Minute)
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveFailed, "read the task")
		require.NotContains(t, r.row().Note, "unlock")
		require.True(t, r.row().IsoPending)
		require.Equal(t, server.StatusOff, r.srv().Status)
		require.Zero(t, r.powerCalls("pve1", "start"))
	})
	t.Run("already off, a node never answers before asking", func(t *testing.T) {
		r := newMoveRig(t)
		r.off()
		r.move(t, servers.MoveInput{})
		r.vm("lock", "migrate")
		r.App.PVE.SetNodeUnknown("pve2", true)
		require.Equal(t, 5*time.Second, r.step(t))
		r.lockWaited(31 * time.Minute)
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveFailed, "pve2")
		require.NotContains(t, r.row().Note, "unlock")
		require.Zero(t, r.migrations())
	})
	t.Run("only for a moment", func(t *testing.T) {
		r := asked(t, true)
		r.silentTasks("pve1")
		r.hideTask(http.StatusForbidden, 1)
		require.Equal(t, 5*time.Second, r.step(t))
		require.NotNil(t, r.row().LockWaitSince)
		require.Equal(t, 2*time.Second, r.step(t))
		require.Nil(t, r.row().LockWaitSince, "the next time gets its own 30 minutes")
	})
}

// onLog calls fn once, at the first log line that says msg.
type onLog struct {
	slog.Handler
	msg string
	fn  *func()
}

func (h onLog) Handle(_ context.Context, rec slog.Record) error {
	if fn := *h.fn; fn != nil && rec.Message == h.msg {
		*h.fn = nil
		fn()
	}
	return nil
}

func (h onLog) WithAttrs([]slog.Attr) slog.Handler { return h }

// whenFailed calls fn once, just before the move saves why it failed.
func (r *moveRig) whenFailed(fn func()) {
	r.o.Logger = slog.New(onLog{slog.NewTextHandler(io.Discard, nil), "move failed", &fn})
	r.w = servers.NewMoveServerWorker(r.o)
}

// That the task can't be read has to outlast the run that found it: an empty task list doesn't prove that the copy ended.
func TestMoveUnreadTaskIsNeverCalledStuck(t *testing.T) {
	// setup has the copy run on, with its task unreadable and unlisted for more than 30 minutes.
	setup := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.restart(t)
		r.step(t)
		r.App.PVE.ForgetTasks()
		r.hideTask(http.StatusForbidden, 200)
		r.askedAgo(3 * time.Hour)
		require.Equal(t, 5*time.Second, r.step(t))
		r.lockWaited(31 * time.Minute)
		return r
	}
	check := func(t *testing.T, r *moveRig) {
		t.Helper()
		require.NotEmpty(t, r.row().Failure)
		require.Nil(t, r.row().FinishedAt)
		r.finish(t)
		r.failed(t, actions.CodeMoveFailedOff, "is off", "read the task")
		require.NotContains(t, r.row().Note, "unlock")
		require.True(t, r.row().IsoPending)
		require.Zero(t, r.powerCalls("pve1", "start"))
	}
	t.Run("one failed read", func(t *testing.T) {
		r := setup(t)
		r.whenFailed(func() {
			r.App.PVE.FailNext("GET /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/config", http.StatusServiceUnavailable)
		})
		require.Equal(t, 5*time.Second, r.step(t))
		check(t, r)
	})
	t.Run("a restart", func(t *testing.T) {
		r := setup(t)
		ctx, crash := context.WithCancel(context.Background())
		r.whenFailed(crash)
		require.Error(t, r.w.Work(ctx, r.job))
		r.w = servers.NewMoveServerWorker(r.o)
		check(t, r)
	})
	t.Run("the copy is seen again after it", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.restart(t)
		r.step(t)
		r.row().Update().SetFailure("not known").SetLockWaitSince(time.Now().Add(-time.Hour)).ExecX(context.Background())
		r.step(t)
		require.Empty(t, r.row().Failure)
		// One silence after that is a new one.
		r.hideTask(http.StatusForbidden, 1)
		r.App.PVE.FailNext("GET /nodes/pve1/tasks", http.StatusServiceUnavailable)
		require.Equal(t, 5*time.Second, r.step(t))
		require.Empty(t, r.row().Failure)
		r.App.PVE.ReleaseTasks("qmigrate")
		r.finish(t)
		r.landed(t, "pve2", "running")
	})
	t.Run("only the list is empty", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.restart(t)
		r.step(t)
		r.row().Update().SetFailure("not known").ExecX(context.Background())
		r.App.PVE.HideTasks(true)
		for range 3 {
			r.step(t)
			r.idleFor(time.Minute)
			require.Nil(t, r.row().FinishedAt)
			require.Nil(t, r.row().MigrateIdleSince)
			require.Contains(t, r.row().Note, "still moving")
		}
		r.App.PVE.ReleaseTasks("qmigrate")
		r.finish(t)
		r.landed(t, "pve2", "running")
	})
}

// Another run settles the move while this one finds that it failed. The server is its owner's again.
func TestMoveFailedStopsOnceSettled(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.restart(t)
	r.step(t)
	config := "PUT /nodes/pve1/qemu/" + strconv.Itoa(r.vmid) + "/config"
	before, writes := "", 0
	r.whenFailed(func() {
		first := r.w
		r.w = r.loseLock(t)
		r.finish(t)
		r.w = first
		before, writes = r.row().String(), countCalls(r.ServerEnv, config)
	})
	require.NotZero(t, r.step(t))
	require.NotZero(t, writes)
	require.Equal(t, writes, countCalls(r.ServerEnv, config))
	require.Equal(t, before, r.row().String())
	require.Equal(t, 1, r.powerCalls("pve1", "start"))
	r.stayed(t, "running", "copy failed")
}

// The panel stopped before the request went out, and then the action ended: nobody wants the move any more.
func TestMoveAsksNothingForAnEndedAction(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run("restart "+strconv.FormatBool(restart), func(t *testing.T) {
			r := newMoveRig(t)
			if restart {
				r.restart(t)
			} else {
				r.move(t, servers.MoveInput{})
			}
			ctx, crash := context.WithCancel(context.Background())
			servers.SetMoveAfterAsked(r.w, crash)
			require.Error(t, r.w.Work(ctx, r.job))
			require.NotNil(t, r.row().AskedAt)
			require.NoError(t, actions.Fail(context.Background(), r.App.Ent, r.act, actions.CodeOrphaned, "lost"))
			r.askedAgo(time.Minute)
			r.w = servers.NewMoveServerWorker(r.o)
			r.finish(t)
			require.Zero(t, r.migrations())
			r.at(t, "pve1", "running")
		})
	}
}

// loseLock breaks the connection that holds the move's advisory lock, and returns the worker of another panel.
func (r *moveRig) loseLock(t *testing.T) *servers.MoveServerWorker {
	t.Helper()
	res, err := r.App.SQL.Exec(`select pg_terminate_backend(pid) from pg_locks where locktype = 'advisory'
		and database = (select oid from pg_database where datname = current_database())`)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Eventually(t, func() bool {
		var held int
		require.NoError(t, r.App.SQL.QueryRow(`select count(*) from pg_locks where locktype = 'advisory'
			and database = (select oid from pg_database where datname = current_database())`).Scan(&held))
		return held == 0
	}, 5*time.Second, 5*time.Millisecond)
	return servers.NewMoveServerWorker(r.o)
}

// A worker that lost its lock goes on beside another one, which settles the move.
func TestMoveSecondRunStopsOnceSettled(t *testing.T) {
	other := func(t *testing.T, r *moveRig) {
		t.Helper()
		first := r.w
		r.w = r.loseLock(t)
		r.finish(t)
		r.w = first
	}
	check := func(t *testing.T, r *moveRig, before string) {
		t.Helper()
		require.Equal(t, before, r.row().String())
		r.landed(t, "pve2", "running")
		require.Equal(t, 1, r.powerCalls("pve2", "start"))
		require.Equal(t, 1, r.migrations())
		require.Zero(t, r.step(t))
	}
	t.Run("about to start it", func(t *testing.T) {
		r := newMoveRig(t)
		r.firewall(t)
		r.move(t, servers.MoveInput{Running: "restart"})
		r.step(t)
		before := ""
		servers.SetSettleWait(t, func(context.Context, time.Duration) error {
			servers.SetSettleWait(t, func(context.Context, time.Duration) error { return nil })
			other(t, r)
			before = r.row().String()
			return nil
		})
		require.NotZero(t, r.step(t))
		check(t, r, before)
	})
	t.Run("about to empty the drive", func(t *testing.T) {
		r := newMoveRig(t)
		r.restart(t)
		before := ""
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n == servers.MoveShutdown {
				other(t, r)
				before = r.row().String()
			}
		})
		require.NotZero(t, r.step(t))
		check(t, r, before)
	})
	t.Run("about to empty the drive again, back on the source", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.move(t, servers.MoveInput{})
		r.row().Update().SetIsoVolid(r.iso).ExecX(context.Background())
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n == servers.MoveShutdown {
				other(t, r)
			}
		})
		require.NotZero(t, r.step(t))
		r.stayed(t, "running", "copy failed")
	})
}

// What was on the target is only known before the first request.
func TestMoveKeepsWhatTheTargetHad(t *testing.T) {
	t.Run("asked again", func(t *testing.T) {
		r := newMoveRig(t)
		r.move(t, servers.MoveInput{})
		ctx, crash := context.WithCancel(context.Background())
		servers.SetMoveAfterAsked(r.w, crash)
		require.Error(t, r.w.Work(ctx, r.job))
		r.alloc(t, "pve2")
		r.askedAgo(time.Minute)
		r.w = servers.NewMoveServerWorker(r.o)
		r.step(t)
		require.Equal(t, 1, r.migrations())
		require.Empty(t, r.row().TargetHad)
	})
	t.Run("two runs", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		before := ""
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n != servers.MoveISOOut {
				return
			}
			w := r.loseLock(t)
			require.Error(t, w.Work(context.Background(), r.job))
			require.NotNil(t, r.row().Upid)
			r.alloc(t, "pve2")
			before = r.row().String()
		})
		require.Equal(t, 2*time.Second, r.step(t))
		require.Equal(t, before, r.row().String())
		require.Equal(t, 1, r.migrations(), "the second run doesn't ask too")
	})
}

// Nothing can be done while its node is away, but an admin has to see what that means.
func TestMoveSaysTheServerIsOffWhileItsNodeIsAway(t *testing.T) {
	r := newMoveRig(t)
	var logs bytes.Buffer
	r.o.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	r.w = servers.NewMoveServerWorker(r.o)
	r.App.PVE.HoldTasks("qmigrate")
	r.restart(t)
	r.step(t)
	r.App.PVE.ForgetTasks()
	r.App.PVE.SetNodeOffline("pve1", true)
	require.Equal(t, 5*time.Second, r.step(t))
	require.NotContains(t, r.row().Note, "is off")
	r.row().Update().SetShutdownSentAt(time.Now().Add(-31 * time.Minute)).ExecX(context.Background())
	r.w = servers.NewMoveServerWorker(r.o)
	require.Equal(t, 5*time.Second, r.step(t))
	for _, s := range []string{r.row().Note, logs.String()} {
		require.Contains(t, s, "server is off because of this move, and pve1 doesn't answer")
	}
	r.App.PVE.SetNodeOffline("pve1", false)
	r.vm("lock", "")
	r.finish(t)
	r.stayed(t, "running")
}

func TestMoveAttemptsLostWithThePanel(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.job.Attempt = servers.MaxAttempts + 1
	r.finish(t)
	r.stayed(t, "running", "after 3 attempts: the panel was interrupted")
}
