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

package reconcile_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/reconcile"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

// moving is a server that is being moved from pve1 to pve2. Its jobs are only queued; work runs them.
type moving struct {
	*testutil.ServerEnv
	r       *reconcile.Reconciler
	logs    *lockedBuffer
	id, act int64
	vmid    int
	iso     string
}

func newMoving(t *testing.T) *moving {
	t.Helper()
	e := queuedEnv(t)
	m := &moving{ServerEnv: e, logs: &lockedBuffer{}}
	m.r = newReconciler(e, slog.New(slog.NewTextHandler(m.logs, nil)))
	m.id = build(t, e, "web")
	row := get(t, e, m.id)
	m.vmid, m.iso = *row.Vmid, *row.IsoVolid
	return m
}

func (m *moving) move(t *testing.T, running string) {
	t.Helper()
	svc := servers.New(servers.Options{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog,
		Projects: projects.New(m.App.Ent, projects.Options{}), Jobs: m.App.Jobs})
	a, err := svc.Move(context.Background(), m.id, servers.MoveInput{Node: "pve2", Running: running})
	require.NoError(t, err)
	m.act = a.ID
}

func (m *moving) row() *ent.ServerMove {
	return m.App.Ent.ServerMove.Query().Where(servermove.ActionID(m.act)).OnlyX(context.Background())
}

// job is the move's present job.
func (m *moving) job(t *testing.T) *rivertype.JobRow {
	t.Helper()
	a, err := actions.GetAny(context.Background(), m.App.Ent, m.act)
	require.NoError(t, err)
	j, err := m.App.Jobs.Client.JobGet(context.Background(), *a.RiverJobID)
	require.NoError(t, err)
	return j
}

func (m *moving) moveJobs(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, m.App.SQL.QueryRow(`select count(*) from river_job where kind = $1`, servers.KindMoveServer).Scan(&n))
	return n
}

// work runs the move's job up to n times, or until the move is finished.
func (m *moving) work(t *testing.T, n int) {
	t.Helper()
	w := servers.NewMoveServerWorker(servers.WorkerOptions{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog, Logger: quiet(),
		PollInterval: 10 * time.Millisecond})
	for i := 0; i < n && m.row().FinishedAt == nil; i++ {
		_ = w.Work(context.Background(), &river.Job[servers.MoveServerArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1},
			Args: servers.MoveServerArgs{ServerID: m.id, ActionID: m.act}})
	}
}

func (m *moving) finish(t *testing.T) {
	t.Helper()
	m.work(t, 20)
	require.NotNil(t, m.row().FinishedAt, m.row().Note)
}

func (m *moving) run(t *testing.T) {
	t.Helper()
	require.NoError(t, m.r.Run(context.Background(), m.Location))
}

func (m *moving) action(t *testing.T) actions.Action {
	t.Helper()
	a, err := actions.GetAny(context.Background(), m.App.Ent, m.act)
	require.NoError(t, err)
	return a
}

func (m *moving) uploads(node string) int {
	n := 0
	for _, c := range m.App.PVE.Calls() {
		if c == "POST /nodes/"+node+"/storage/local/upload" {
			n++
		}
	}
	return n
}

func (m *moving) hasISO(t *testing.T, node string) bool {
	t.Helper()
	pc, err := m.App.Catalog.ProxmoxFor(context.Background(), m.Location)
	require.NoError(t, err)
	items, err := pc.StorageContent(context.Background(), node, "local", 0)
	require.NoError(t, err)
	return slices.ContainsFunc(items, func(i pve.StorageItem) bool { return i.Volid == m.iso })
}

func (m *moving) drive() string {
	vm, _ := m.App.PVE.VM(m.vmid)
	return vm.Config["ide2"]
}

// failUploads has the next n uploads to pve2 fail.
func (m *moving) failUploads(n int) {
	for range n {
		m.App.PVE.FailNext("/nodes/pve2/storage/local/upload", http.StatusInternalServerError)
	}
}

// pending finishes a move whose ISO couldn't be written.
func pending(t *testing.T) *moving {
	t.Helper()
	m := newMoving(t)
	m.move(t, "live")
	m.work(t, 1)
	m.failUploads(3)
	m.finish(t)
	require.True(t, m.row().IsoPending)
	require.Equal(t, actions.StatusSuccess, m.action(t).Status)
	require.Equal(t, "none,media=cdrom", m.drive())
	return m
}

func (m *moving) repaired(t *testing.T) {
	t.Helper()
	require.False(t, m.row().IsoPending)
	require.Equal(t, m.iso+",media=cdrom", m.drive())
	require.True(t, m.hasISO(t, "pve2"))
	require.False(t, m.hasISO(t, "pve1"), "the old file is deleted")
}

func TestMoveISORepaired(t *testing.T) {
	m := pending(t)
	m.run(t)
	m.repaired(t)
	n := m.uploads("pve2")
	m.run(t)
	require.Equal(t, n, m.uploads("pve2"), "once is enough")
}

// One ISO that can't be written holds up neither the next one nor the rest of the pass.
func TestMoveISORepairFails(t *testing.T) {
	ctx := context.Background()
	m := pending(t)
	other := build(t, m.ServerEnv, "other")
	row := get(t, m.ServerEnv, other)
	pc, err := m.App.Catalog.ProxmoxFor(ctx, m.Location)
	require.NoError(t, err)
	require.NoError(t, pc.SetConfig(ctx, row.Node, *row.Vmid, map[string]string{"ide2": "none,media=cdrom"}))
	second := m.App.Ent.ServerMove.Create().SetServerID(other).SetLocationID(m.Location).SetActionID(1_000_000).SetSource(row.Node).
		SetTarget("pve2").SetMode(servermove.ModeLive).SetMemoryMB(1).SetDiskGB(1).SetIsoPending(true).SetFinishedAt(time.Now()).SaveX(ctx)
	m.App.PVE.SetVMStatus(m.vmid, "stopped")
	m.row().Update().SetFinishedAt(time.Now().Add(-time.Minute)).ExecX(ctx)

	m.failUploads(1)
	require.ErrorContains(t, m.r.Run(ctx, m.Location), "write iso")
	require.Contains(t, m.logs.String(), "write iso")
	require.True(t, m.row().IsoPending)
	require.False(t, m.App.Ent.ServerMove.GetX(ctx, second.ID).IsoPending)
	vm, _ := m.App.PVE.VM(*row.Vmid)
	require.Equal(t, *row.IsoVolid+",media=cdrom", vm.Config["ide2"])
	require.Equal(t, server.StatusOff, get(t, m.ServerEnv, m.id).Status, "the rest of the pass ran")

	m.run(t)
	m.repaired(t)
}

func TestMoveISORepairWaits(t *testing.T) {
	ctx := context.Background()
	set := func(m *moving, f func(*ent.ServerUpdateOne)) {
		u := m.App.Ent.Server.UpdateOneID(m.id)
		f(u)
		u.ExecX(ctx)
	}
	for name, hold := range map[string]func(t *testing.T, m *moving) (release func()){
		"another action": func(t *testing.T, m *moving) func() {
			a, err := actions.Create(ctx, m.App.Ent, m.Project, "create_backup", []actions.Resource{{ID: m.id, Type: servers.ResourceType}})
			require.NoError(t, err)
			return func() { require.NoError(t, actions.Succeed(ctx, m.App.Ent, a.ID)) }
		},
		"rescue": func(_ *testing.T, m *moving) func() {
			set(m, func(u *ent.ServerUpdateOne) { u.SetRescueState("recovery_required") })
			return func() { set(m, func(u *ent.ServerUpdateOne) { u.SetRescueState("inactive") }) }
		},
		"the next move": func(_ *testing.T, m *moving) func() {
			next := m.App.Ent.ServerMove.Create().SetServerID(m.id).SetLocationID(m.Location).SetActionID(1_000_000).SetSource("pve2").
				SetTarget("pve1").SetMode(servermove.ModeLive).SetMemoryMB(1).SetDiskGB(1).SaveX(ctx)
			return func() { next.Update().SetFinishedAt(time.Now()).ExecX(ctx) }
		},
		"its VM is gone": func(_ *testing.T, m *moving) func() {
			set(m, func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusMissing) })
			m.App.PVE.HideVM(m.vmid, true)
			return func() {
				m.App.PVE.HideVM(m.vmid, false)
				set(m, func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusRunning) })
			}
		},
		"its VM is gone, unseen until now": func(_ *testing.T, m *moving) func() {
			m.App.PVE.HideVM(m.vmid, true)
			return func() { m.App.PVE.HideVM(m.vmid, false) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := pending(t)
			release := hold(t, m)
			n := m.uploads("pve2")
			m.run(t)
			require.True(t, m.row().IsoPending)
			require.Equal(t, n, m.uploads("pve2"))
			require.Equal(t, "none,media=cdrom", m.drive())
			release()
			m.run(t)
			m.run(t)
			m.repaired(t)
		})
	}
	t.Run("Proxmox has it locked", func(t *testing.T) {
		m := pending(t)
		m.App.PVE.SetVMConfig(m.vmid, "lock", "migrate")
		n := m.uploads("pve2")
		for range 3 {
			m.run(t)
		}
		require.Equal(t, 1, strings.Count(m.logs.String(), "Proxmox has locked its VM: migrate"), "said once in a while")
		require.True(t, m.row().IsoPending)
		require.Equal(t, n, m.uploads("pve2"), "no file is written for nothing")
		m.App.PVE.SetVMConfig(m.vmid, "lock", "")
		m.run(t)
		m.repaired(t)
	})
	t.Run("the server was deleted", func(t *testing.T) {
		m := pending(t)
		m.App.Ent.Server.DeleteOneID(m.id).ExecX(ctx)
		m.run(t)
		require.Zero(t, m.App.Ent.ServerMove.Query().CountX(ctx))
	})
}

// lose ends the move's job for good, or deletes it.
func (m *moving) lose(t *testing.T, how string) {
	t.Helper()
	id, q := m.job(t).ID, `delete from river_job where id = $1`
	if how != "deleted" {
		q = `update river_job set state = '` + how + `', finalized_at = now() where id = $1`
	}
	_, err := m.App.SQL.Exec(q, id)
	require.NoError(t, err)
}

func TestMoveWithoutAJobGetsANewOne(t *testing.T) {
	for _, how := range []string{"discarded", "cancelled", "completed", "deleted"} {
		t.Run(how, func(t *testing.T) {
			m := newMoving(t)
			m.App.PVE.HoldTasks("qmigrate")
			m.move(t, "live")
			m.work(t, 1)
			m.lose(t, how)
			before := get(t, m.ServerEnv, m.id)

			// At its start the panel can't ask Proxmox, and must not end the action either.
			require.NoError(t, m.r.RescueAll(context.Background()))
			require.Equal(t, actions.StatusRunning, m.action(t).Status)
			for range 2 {
				m.run(t)
			}
			require.Equal(t, actions.StatusRunning, m.action(t).Status)
			j := m.job(t)
			require.Equal(t, rivertype.JobStateAvailable, j.State)
			require.JSONEq(t, `{"server_id":`+strconv.FormatInt(m.id, 10)+`,"action_id":`+strconv.FormatInt(m.act, 10)+`}`, string(j.EncodedArgs))
			require.Equal(t, map[bool]int{true: 1, false: 2}[how == "deleted"], m.moveJobs(t), "one new job")
			require.Nil(t, m.row().FinishedAt)
			require.Equal(t, before.Status, get(t, m.ServerEnv, m.id).Status)

			m.App.PVE.ReleaseTasks("qmigrate")
			m.finish(t)
			require.Equal(t, actions.StatusSuccess, m.action(t).Status)
			require.Equal(t, "pve2", get(t, m.ServerEnv, m.id).Node)
			m.repaired(t)
		})
	}
}

// Two panels, or a pass that runs twice, agree on one job.
func TestMoveGetsOneNewJob(t *testing.T) {
	m := newMoving(t)
	m.move(t, "live")
	m.lose(t, "discarded")
	pc, err := m.App.Catalog.ProxmoxFor(context.Background(), m.Location)
	require.NoError(t, err)
	errs := make(chan error)
	for range 8 {
		go func() {
			errs <- servers.RepairMoves(context.Background(), &servers.WorkerOptions{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog,
				Logger: quiet(), Jobs: func() *jobs.Jobs { return m.App.Jobs }}, pc, m.Location)
		}()
	}
	for range 8 {
		require.NoError(t, <-errs)
	}
	require.Equal(t, 2, m.moveJobs(t))
}

func TestMoveWithALiveJobIsLeftAlone(t *testing.T) {
	for _, state := range []string{"available", "scheduled", "retryable"} {
		m := newMoving(t)
		m.App.PVE.HoldTasks("qmigrate")
		m.move(t, "live")
		m.work(t, 1)
		_, err := m.App.SQL.Exec(`update river_job set state = $1::river_job_state where id = $2`, state, m.job(t).ID)
		require.NoError(t, err)
		before := m.row()
		m.run(t)
		require.Equal(t, 1, m.moveJobs(t))
		require.Equal(t, before.String(), m.row().String())
		require.Equal(t, actions.StatusRunning, m.action(t).Status)
	}
}

// An action that ended without its move: nobody else gives the room on the target back.
func TestMoveOfAnEndedActionIsSettled(t *testing.T) {
	ctx := context.Background()
	end := func(t *testing.T, m *moving) {
		t.Helper()
		require.NoError(t, actions.Fail(ctx, m.App.Ent, m.act, actions.CodeOrphaned, "lost"))
		m.lose(t, "discarded")
	}
	settled := func(t *testing.T, m *moving, node string) {
		t.Helper()
		require.NotNil(t, m.row().FinishedAt)
		require.False(t, m.row().IsoPending)
		require.Equal(t, node, get(t, m.ServerEnv, m.id).Node)
		require.Equal(t, server.StatusRunning, get(t, m.ServerEnv, m.id).Status)
		require.Equal(t, m.iso+",media=cdrom", m.drive())
		require.Equal(t, actions.CodeOrphaned, m.action(t).Error.Code)
		require.Equal(t, 1, m.moveJobs(t), "a finished action gets no job")
	}
	t.Run("not asked", func(t *testing.T) {
		m := newMoving(t)
		m.move(t, "live")
		end(t, m)
		m.run(t)
		settled(t, m, "pve1")
	})
	t.Run("landed", func(t *testing.T) {
		m := newMoving(t)
		m.move(t, "live")
		m.work(t, 1)
		end(t, m)
		m.run(t)
		settled(t, m, "pve2")
	})
	t.Run("its Proxmox task still runs", func(t *testing.T) {
		m := newMoving(t)
		m.App.PVE.HoldTasks("qmigrate")
		m.move(t, "live")
		m.work(t, 1)
		end(t, m)
		for range 3 {
			m.run(t)
			require.Nil(t, m.row().FinishedAt)
			require.Equal(t, "none,media=cdrom", m.drive())
		}
		m.App.PVE.ReleaseTasks("qmigrate")
		m.run(t)
		settled(t, m, "pve2")
	})
	t.Run("not while another action runs", func(t *testing.T) {
		m := newMoving(t)
		m.move(t, "live")
		end(t, m)
		a, err := actions.Create(ctx, m.App.Ent, m.Project, "rebuild_server", []actions.Resource{{ID: m.id, Type: servers.ResourceType}})
		require.NoError(t, err)
		m.run(t)
		require.Nil(t, m.row().FinishedAt)
		require.NoError(t, actions.Succeed(ctx, m.App.Ent, a.ID))
		m.run(t)
		settled(t, m, "pve1")
	})
	for _, switched := range []bool{false, true} {
		t.Run("shut down by Nebla, switched off since "+strconv.FormatBool(switched), func(t *testing.T) {
			m := newMoving(t)
			m.move(t, "live")
			end(t, m)
			m.App.PVE.SetVMStatus(m.vmid, "stopped")
			m.App.Ent.Server.UpdateOneID(m.id).SetStatus(server.StatusOff).ExecX(ctx)
			m.row().Update().SetMode(servermove.ModeRestart).SetShutdownSentAt(time.Now()).SetStep(2).ExecX(ctx)
			if switched {
				a, err := actions.Create(ctx, m.App.Ent, m.Project, "stop_server", []actions.Resource{{ID: m.id, Type: servers.ResourceType}})
				require.NoError(t, err)
				require.NoError(t, actions.Succeed(ctx, m.App.Ent, a.ID))
			}
			m.run(t)
			require.NotNil(t, m.row().FinishedAt)
			vm, _ := m.App.PVE.VM(m.vmid)
			require.Equal(t, map[bool]string{false: "running", true: "stopped"}[switched], vm.Status)
		})
	}
}

func TestMoveKeepsNodeAndStatus(t *testing.T) {
	m := newMoving(t)
	m.App.PVE.HoldTasks("qmigrate")
	m.move(t, "live")
	m.work(t, 1)
	m.App.PVE.MoveVM(m.vmid, "pve2")
	m.App.PVE.SetVMStatus(m.vmid, "stopped")
	unchanged := func() {
		t.Helper()
		row := get(t, m.ServerEnv, m.id)
		require.Equal(t, "pve1", row.Node)
		require.Equal(t, server.StatusRunning, row.Status)
		require.Nil(t, m.row().FinishedAt)
	}
	m.run(t)
	unchanged()

	// Also when only the move is open.
	require.NoError(t, actions.Fail(context.Background(), m.App.Ent, m.act, actions.CodeOrphaned, "lost"))
	m.App.Ent.Action.UpdateOneID(m.act).SetFinished(time.Now().Add(-time.Hour)).ExecX(context.Background())
	m.run(t)
	unchanged()

	// The list may be older than the move's end.
	reconcile.SetAfterList(m.r, func() {
		m.App.Ent.Server.UpdateOneID(m.id).SetNode("pve3").ExecX(context.Background())
		m.row().Update().SetFinishedAt(time.Now()).ExecX(context.Background())
	})
	m.run(t)
	require.Equal(t, "pve3", get(t, m.ServerEnv, m.id).Node)
	reconcile.SetAfterList(m.r, nil)

	// Proxmox's list shows the status from before the move's end for some seconds.
	m.row().Update().SetFinishedAt(time.Now().Add(-10 * time.Second)).ExecX(context.Background())
	m.run(t)
	require.Equal(t, server.StatusRunning, get(t, m.ServerEnv, m.id).Status)

	m.row().Update().SetFinishedAt(time.Now().Add(-time.Minute)).ExecX(context.Background())
	m.run(t)
	require.Equal(t, "pve2", get(t, m.ServerEnv, m.id).Node)
	require.Equal(t, server.StatusOff, get(t, m.ServerEnv, m.id).Status)
}

// A killed panel leaves its job running. The advisory lock tells it from one that still works.
func TestMoveJobOfAKilledPanelRunsAgain(t *testing.T) {
	ctx := context.Background()
	m := newMoving(t)
	m.move(t, "live")
	id := m.job(t).ID
	state := func() rivertype.JobState { return m.job(t).State }
	began := func(ago string) {
		_, err := m.App.SQL.Exec(`update river_job set state = 'running', attempt = 1, attempted_at = now() - $2::interval where id = $1`, id, ago)
		require.NoError(t, err)
	}
	began("10 seconds")
	require.NoError(t, m.r.RescueAll(ctx))
	require.Equal(t, rivertype.JobStateRunning, state(), "too soon to tell")

	began("2 minutes")
	release, ok, err := db.TryAdvisoryLock(ctx, m.App.SQL, "rescue-server", strconv.FormatInt(m.id, 10))
	require.NoError(t, err)
	require.True(t, ok)
	func() {
		defer release()
		require.NoError(t, m.r.RescueAll(ctx))
		require.Equal(t, rivertype.JobStateRunning, state(), "its worker lives")
	}()

	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go m.r.RunBootRecovery(run, 10*time.Millisecond)
	require.Eventually(t, func() bool { return state() == rivertype.JobStateAvailable }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, 1, m.moveJobs(t))
	require.Equal(t, actions.StatusRunning, m.action(t).Status)
	m.finish(t)
	require.Equal(t, actions.StatusSuccess, m.action(t).Status)
}

func TestEmptyJobOfAKilledPanelRunsAgain(t *testing.T) {
	ctx := context.Background()
	m := newMoving(t)
	svc := servers.New(servers.Options{SQL: m.App.SQL, Ent: m.App.Ent, Catalog: m.App.Catalog,
		Projects: projects.New(m.App.Ent, projects.Options{}), Jobs: m.App.Jobs})
	node := m.App.Ent.Node.Query().Where(node.Name("pve1")).OnlyX(ctx)
	run, err := svc.StartEmpty(ctx, node.LocationID, node.ID, servers.EmptyInput{})
	require.NoError(t, err)
	state := func() (out string) {
		require.NoError(t, m.App.SQL.QueryRow(`select state from river_job where kind = 'empty_node'`).Scan(&out))
		return out
	}
	began := func(ago string) {
		_, err := m.App.SQL.Exec(`update river_job set state = 'running', attempt = 1, attempted_at = now() - $1::interval where kind = 'empty_node'`, ago)
		require.NoError(t, err)
	}
	began("10 seconds")
	require.NoError(t, m.r.RescueAll(ctx))
	require.Equal(t, "running", state(), "too soon to tell")
	began("2 minutes")
	release, ok, err := db.TryAdvisoryLock(ctx, m.App.SQL, "empty-node", strconv.FormatInt(run.ID, 10))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, m.r.RescueAll(ctx))
	require.Equal(t, "running", state(), "its worker lives")
	release()
	require.NoError(t, m.r.RescueAll(ctx))
	require.Equal(t, "available", state())
}

// Members read their project's log and actions, not Nebla's own.
func TestMoveRepairTellsMembersNothing(t *testing.T) {
	m := newMoving(t)
	m.move(t, "live")
	m.lose(t, "discarded")
	m.run(t)
	m.App.PVE.FailMigrate(m.vmid, "copy to pve2 failed on local-lvm")
	m.finish(t)
	res := m.C.Send(http.MethodGet, "/v1/actions/"+strconv.FormatInt(m.act, 10), nil)
	defer res.Body.Close()
	var b bytes.Buffer
	_, err := b.ReadFrom(res.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, b.String())
	for _, secret := range []string{"pve1", "pve2", "local-lvm", "ceph"} {
		require.False(t, strings.Contains(b.String(), secret), b.String())
	}
}

// Its node was taken out of the cluster and the move ended without the VM. Should it turn up again, the server goes on.
func TestMoveLostServerComesBack(t *testing.T) {
	for _, node := range []string{"pve1", "pve2"} {
		t.Run(node, func(t *testing.T) {
			m := newMoving(t)
			// A cluster without any VM looks like an error.
			m.App.PVE.AddVM("pve2", 900, "other")
			m.App.PVE.HoldTasks("qmigrate")
			m.move(t, "live")
			m.work(t, 1)
			m.App.PVE.ForgetTasks()
			m.App.PVE.SetNodeRemoved("pve1", true)
			m.work(t, 1)
			m.row().Update().SetNodeGoneSince(time.Now().Add(-6 * time.Minute)).ExecX(context.Background())
			m.finish(t)
			m.run(t)
			require.Equal(t, server.StatusMissing, get(t, m.ServerEnv, m.id).Status)
			require.True(t, m.row().IsoPending)

			m.App.PVE.SetNodeRemoved("pve1", false)
			m.App.PVE.SetVMConfig(m.vmid, "lock", "")
			m.App.PVE.MoveVM(m.vmid, node)
			m.run(t)
			m.run(t)
			row := get(t, m.ServerEnv, m.id)
			require.Equal(t, server.StatusRunning, row.Status)
			require.Equal(t, node, row.Node)
			require.False(t, m.row().IsoPending)
			require.Equal(t, m.iso+",media=cdrom", m.drive())
			require.True(t, m.hasISO(t, node))
		})
	}
}
