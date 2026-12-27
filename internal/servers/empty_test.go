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
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
	"github.com/nebla-cloud/nebla/internal/ent/nodeempty"
	"github.com/nebla-cloud/nebla/internal/ent/nodeemptyitem"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

var emptyAdmin = audit.Actor{Kind: audit.KindUser, ID: 7, Name: "ops@example.com", IP: "192.0.2.7"}

// emptyRig empties pve1, which has server web, and works the moves that the run starts.
type emptyRig struct {
	*moveRig
	eo   servers.WorkerOptions
	run  servers.EmptyRun
	rigs map[int64]*moveRig
	// order is every server whose move was started.
	order []string
}

func newEmptyRig(t *testing.T) *emptyRig {
	t.Helper()
	r := &emptyRig{moveRig: newMoveRig(t)}
	localDisks(t, r.ServerEnv, 500, 500)
	r.eo = r.o
	r.eo.Jobs = func() *jobs.Jobs { return r.App.Jobs }
	r.rigs = map[int64]*moveRig{r.id: r.moveRig}
	return r
}

func (r *emptyRig) add(t *testing.T, name string, memoryMB int) *moveRig {
	t.Helper()
	m := r.more(name, memoryMB).rig(t)
	r.rigs[m.id] = m
	return m
}

func (r *emptyRig) start(t *testing.T, in servers.EmptyInput) {
	t.Helper()
	var err error
	r.run, err = serverService(r.ServerEnv).StartEmpty(audit.WithActor(context.Background(), emptyAdmin), r.Location, r.nodeID("pve1"), in)
	require.NoError(t, err)
}

func (r *emptyRig) stop(t *testing.T) servers.EmptyRun {
	t.Helper()
	got, err := serverService(r.ServerEnv).StopEmpty(audit.WithActor(context.Background(), emptyAdmin), r.Location, r.nodeID("pve1"))
	require.NoError(t, err)
	return got
}

func (r *emptyRig) last(t *testing.T) servers.EmptyRun {
	t.Helper()
	got, err := serverService(r.ServerEnv).LastEmpty(context.Background(), r.Location, r.nodeID("pve1"))
	require.NoError(t, err)
	require.NotNil(t, got)
	return *got
}

// step runs the empty_node job once, with a new worker as after a panel restart. It returns 0 at the end of the run.
func (r *emptyRig) stepRun(t *testing.T) time.Duration {
	t.Helper()
	err := servers.NewEmptyNodeWorker(r.eo).Work(context.Background(), &river.Job[servers.EmptyNodeArgs]{
		JobRow: &rivertype.JobRow{ID: 1, Attempt: 1}, Args: servers.EmptyNodeArgs{EmptyID: r.run.ID}})
	var snooze *river.JobSnoozeError
	if errors.As(err, &snooze) {
		require.LessOrEqual(t, r.openMoves(), 1)
		return snooze.Duration
	}
	require.NoError(t, err)
	return 0
}

func (r *emptyRig) openMoves() int {
	return r.App.Ent.ServerMove.Query().Where(servermove.FinishedAtIsNil()).CountX(context.Background())
}

// workMove finishes the open move, if there is one.
func (r *emptyRig) workMove(t *testing.T) {
	t.Helper()
	m, err := r.App.Ent.ServerMove.Query().Where(servermove.FinishedAtIsNil()).Only(context.Background())
	if ent.IsNotFound(err) {
		return
	}
	require.NoError(t, err)
	mr := r.rigs[m.ServerID]
	mr.act = m.ActionID
	mr.job = jobOf(queuedArgs[servers.MoveServerArgs](t, r.ServerEnv, m.ActionID), 1)
	r.order = append(r.order, mr.srv().Name)
	mr.finish(t)
}

// drive works the run and its moves until the run ends; before each step it calls at with the step's number.
func (r *emptyRig) drive(t *testing.T, at func(i int)) servers.EmptyRun {
	t.Helper()
	for i := range 60 {
		if at != nil {
			at(i)
		}
		if r.stepRun(t) == 0 {
			return r.last(t)
		}
		r.workMove(t)
	}
	t.Fatalf("still running: %+v", r.last(t))
	return servers.EmptyRun{}
}

// untouched checks that nothing was done to web.
func (r *emptyRig) untouched(t *testing.T) {
	t.Helper()
	v, ok := r.App.PVE.VM(r.vmid)
	require.True(t, ok)
	require.Equal(t, []string{"pve1", "running"}, []string{v.Node, v.Status})
	require.Equal(t, "pve1", r.srv().Node)
	require.Zero(t, r.powerCalls("pve1", "shutdown"))
}

// states is name and state of each item, in order.
func states(run servers.EmptyRun) []string {
	out := []string{}
	for _, it := range run.Items {
		out = append(out, it.Name+" "+it.State)
	}
	return out
}

func (r *emptyRig) item(name string) *ent.NodeEmptyItem {
	return r.App.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.ServerName(name)).Order(ent.Desc(nodeemptyitem.FieldID)).FirstX(context.Background())
}

func (r *emptyRig) reason(name string) string { return r.item(name).Reason }

// waited has name wait for d already.
func (r *emptyRig) waited(name string, d time.Duration) {
	r.item(name).Update().SetWaitingSince(time.Now().Add(-d)).ExecX(context.Background())
}

func (r *emptyRig) entries(ev audit.Event) []*ent.AuditEntry {
	return r.App.Ent.AuditEntry.Query().Where(auditentry.Event(string(ev))).Order(auditentry.ByID()).AllX(context.Background())
}

func TestEmptyNode(t *testing.T) {
	ctx := context.Background()
	r := newEmptyRig(t)
	r.server(func(u *ent.ServerUpdateOne) { u.SetMemoryMB(4096) })
	r.add(t, "small", 1024)
	restart := r.add(t, "restart", 512)
	r.add(t, "off", 8192).off()
	restart.vm("cpu", "host")
	r.otherCPU(t, "pve2")

	r.start(t, servers.EmptyInput{Restart: true})
	require.Equal(t, "running", r.run.Status)
	require.Equal(t, []string{"off queued", "small queued", "web queued", "restart queued"}, states(r.run))
	require.False(t, r.App.Ent.Node.GetX(ctx, r.nodeID("pve1")).Enabled)

	got := r.drive(t, nil)
	require.Equal(t, []string{"off", "small", "web", "restart"}, r.order)
	require.Equal(t, []string{"off moved", "small moved", "web moved", "restart moved"}, states(got))
	require.Equal(t, []any{"done", "", "ops@example.com", true}, []any{got.Status, got.Reason, got.StartedBy, got.Finished != nil})
	require.Equal(t, "pve2", got.Items[0].To)
	require.Equal(t, "p", got.Items[0].Project)
	require.Zero(t, r.App.Ent.Server.Query().Where(server.Node("pve1")).CountX(ctx))
	require.False(t, r.App.Ent.Node.GetX(ctx, r.nodeID("pve1")).Enabled, "it stays off")

	runs := r.entries(audit.NodeEmpty)
	require.Len(t, runs, 2)
	require.Equal(t, []string{"started", "succeeded"}, []string{string(runs[0].Outcome), string(runs[1].Outcome)})
	moves := r.entries(audit.NodeMoveServer)
	require.Len(t, moves, 8)
	for _, e := range append(runs, moves...) {
		require.Equal(t, "ops@example.com", e.ActorName, e.Event)
		require.Nil(t, e.ProjectID, e.Event)
	}
	require.Equal(t, "enabled", runs[0].Changes[0].Field)
	require.Zero(t, r.stepRun(t), "an ended run's job does nothing")
	require.Len(t, r.entries(audit.NodeEmpty), 2)
}

// What nobody allowed isn't done, whatever the preview said.
func TestEmptyNodeAsksForRestarts(t *testing.T) {
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	r.needsRestart()
	got := r.drive(t, nil)
	require.Equal(t, []string{"web skipped"}, states(got))
	require.Contains(t, r.reason("web"), "has to restart")
	require.Equal(t, "done", got.Status)
	r.untouched(t)
	require.Zero(t, r.powerCalls("pve1", "shutdown"))
}

func TestEmptyNodeFirewall(t *testing.T) {
	for _, choice := range []string{"live", "restart"} {
		t.Run(choice, func(t *testing.T) {
			r := newEmptyRig(t)
			r.add(t, "open", 4096)
			r.firewall(t)
			_, err := serverService(r.ServerEnv).StartEmpty(context.Background(), r.Location, r.nodeID("pve1"), servers.EmptyInput{Restart: true})
			isAPIErr(t, err, http.StatusConflict, "move_choice_needed")
			require.True(t, r.App.Ent.Node.GetX(context.Background(), r.nodeID("pve1")).Enabled)
			r.start(t, servers.EmptyInput{Firewall: choice})
			require.Equal(t, choice, r.run.Firewall)
			require.Equal(t, []string{"web moved", "open moved"}, states(r.drive(t, nil)))
			modes := []string{}
			for _, m := range r.App.Ent.ServerMove.Query().Order(servermove.ByID()).AllX(context.Background()) {
				modes = append(modes, string(m.Mode))
			}
			require.Equal(t, []string{choice, "live"}, modes)
		})
	}
	t.Run("the first one comes later", func(t *testing.T) {
		r := newEmptyRig(t)
		r.start(t, servers.EmptyInput{})
		r.firewall(t)
		require.Equal(t, []string{"web skipped"}, states(r.drive(t, nil)))
		require.Contains(t, r.reason("web"), "firewall")
		r.untouched(t)
	})
	t.Run("it can move live by now", func(t *testing.T) {
		r := newEmptyRig(t)
		r.vm("cpu", "host")
		r.otherCPU(t, "pve2")
		r.start(t, servers.EmptyInput{Restart: true})
		r.vm("cpu", "x86-64-v2-AES")
		require.Equal(t, []string{"web moved"}, states(r.drive(t, nil)))
		require.Equal(t, servermove.ModeLive, r.App.Ent.ServerMove.Query().OnlyX(context.Background()).Mode)
	})
}

func TestEmptyNodeWaitsForBusyServers(t *testing.T) {
	r := newEmptyRig(t)
	r.add(t, "other", 4096)
	r.vm("lock", "backup")
	r.start(t, servers.EmptyInput{})
	got := r.drive(t, func(i int) {
		switch i {
		case 2:
			require.Equal(t, []string{"other"}, r.order, "the others go on")
			require.Equal(t, "waiting", r.item("web").State.String())
			require.Contains(t, r.reason("web"), "backup")
			require.NotNil(t, r.last(t).Items[slices.IndexFunc(r.last(t).Items, func(i servers.EmptyItem) bool { return i.Name == "web" })].Since)
		case 4:
			r.waited("web", 59*time.Minute)
		case 5:
			r.vm("lock", "")
		}
	})
	require.Equal(t, []string{"other", "web"}, r.order)
	require.ElementsMatch(t, []string{"web moved", "other moved"}, states(got))

	t.Run("not for ever", func(t *testing.T) {
		r := newEmptyRig(t)
		res := act(r.ServerEnv, r.id, "poweroff", nil)
		require.Equal(t, http.StatusCreated, res.StatusCode)
		res.Body.Close()
		r.start(t, servers.EmptyInput{})
		require.Equal(t, 15*time.Second, r.stepRun(t))
		r.waited("web", 61*time.Minute)
		got := r.drive(t, nil)
		require.Equal(t, []string{"web skipped"}, states(got))
		require.Contains(t, r.reason("web"), "Waited an hour")
		require.Equal(t, "done", got.Status)
	})
}

func TestEmptyNodeStopsAfterThreeFailures(t *testing.T) {
	setup := func(t *testing.T, fails ...int) *emptyRig {
		r := newEmptyRig(t)
		all := []*moveRig{r.moveRig}
		for i := range 4 {
			all = append(all, r.add(t, "s"+strconv.Itoa(i+1), 4096+i))
		}
		for _, i := range fails {
			r.App.PVE.FailMigrate(all[i].vmid, "copy failed")
		}
		r.start(t, servers.EmptyInput{})
		return r
	}
	t.Run("in a row", func(t *testing.T) {
		r := setup(t, 1, 2, 3)
		got := r.drive(t, nil)
		require.Equal(t, []string{"web moved", "s1 failed", "s2 failed", "s3 failed", "s4 queued"}, states(got))
		require.Equal(t, "failed", got.Status)
		require.NotEmpty(t, got.Reason)
		require.Contains(t, r.reason("s1"), "copy failed")
		runs := r.entries(audit.NodeEmpty)
		require.Equal(t, auditentry.OutcomeFailed, runs[len(runs)-1].Outcome)
	})
	t.Run("with one that worked between them", func(t *testing.T) {
		r := setup(t, 0, 1, 3, 4)
		got := r.drive(t, nil)
		require.Equal(t, []string{"web failed", "s1 failed", "s2 moved", "s3 failed", "s4 failed"}, states(got))
		require.Equal(t, "done", got.Status)
	})
}

func TestEmptyNodeStop(t *testing.T) {
	r := newEmptyRig(t)
	r.add(t, "next", 4096)
	r.start(t, servers.EmptyInput{})
	require.Equal(t, 3*time.Second, r.stepRun(t))
	require.Equal(t, "stopping", r.stop(t).Status)
	require.Equal(t, "stopping", r.stop(t).Status, "a second stop changes nothing")
	require.Len(t, r.entries(audit.NodeEmptyStop), 1)
	for range 3 {
		require.NotZero(t, r.stepRun(t), "the open move may take as long as it needs")
		require.Equal(t, []string{"web moving", "next queued"}, states(r.last(t)))
		require.NotNil(t, r.last(t).Items[0].Since)
	}
	got := r.drive(t, func(i int) {
		if i == 0 {
			r.workMove(t)
		}
	})
	require.Equal(t, []string{"web moved", "next queued"}, states(got))
	require.Equal(t, "stopped", got.Status)
	require.Equal(t, "stopped", r.stop(t).Status, "too late is no error")
	// Try again.
	r.start(t, servers.EmptyInput{})
	require.Equal(t, []string{"next moved"}, states(r.drive(t, nil)))
}

// A stop between the look at a server and the start of its move wins.
func TestEmptyNodeStopWhileStarting(t *testing.T) {
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	servers.SetEmptyBeforeMove(t, func() { r.stop(t) })
	require.Zero(t, r.stepRun(t))
	require.Equal(t, "stopped", r.last(t).Status)
	require.Zero(t, r.App.Ent.ServerMove.Query().CountX(context.Background()))
	r.untouched(t)
}

func TestEmptyNodeGone(t *testing.T) {
	ctx := context.Background()
	r := newEmptyRig(t)
	deleted, byHand := r.add(t, "deleted", 4096), r.add(t, "by-hand", 8192)
	r.start(t, servers.EmptyInput{})
	r.App.Ent.Server.DeleteOneID(deleted.id).ExecX(ctx)
	r.App.PVE.MoveVM(byHand.vmid, "pve2")
	got := r.drive(t, func(i int) {
		if i == 3 {
			// The reconciler notices only now.
			require.Equal(t, "waiting", r.item("by-hand").State.String())
			byHand.server(func(u *ent.ServerUpdateOne) { u.SetNode("pve2") })
		}
	})
	require.Equal(t, []string{"web moved", "deleted gone", "by-hand gone"}, states(got))
	require.Zero(t, got.Items[1].ServerID)
	require.Equal(t, []string{"web"}, r.order)
}

// A server that was being created when the run started isn't forgotten.
func TestEmptyNodeFindsMissedServers(t *testing.T) {
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	got := r.drive(t, func(i int) {
		if i == 1 {
			r.add(t, "late", 1024)
		}
	})
	require.Equal(t, []string{"web moved", "late moved"}, states(got))
}

func TestEmptyNodeWhileTheNodeIsAway(t *testing.T) {
	for name, away := range map[string]func(r *emptyRig, on bool){
		"offline":      func(r *emptyRig, on bool) { r.App.PVE.SetNodeOffline("pve1", on) },
		"removed":      func(r *emptyRig, on bool) { r.App.PVE.SetNodeRemoved("pve1", on) },
		"proxmox down": func(r *emptyRig, on bool) { r.App.PVE.SetDown(on) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newEmptyRig(t)
			for i := range 3 {
				r.add(t, "s"+strconv.Itoa(i), 4096+i)
			}
			r.start(t, servers.EmptyInput{})
			require.NotZero(t, r.stepRun(t))
			r.workMove(t)
			away(r, true)
			for range 5 {
				require.Equal(t, 15*time.Second, r.stepRun(t))
			}
			run := r.last(t)
			require.Equal(t, []string{"web moved", "s0 queued", "s1 queued", "s2 queued"}, states(run))
			require.Equal(t, "running", run.Status)
			require.NotEmpty(t, run.Reason)
			away(r, false)
			got := r.drive(t, nil)
			require.Equal(t, []string{"web moved", "s0 moved", "s1 moved", "s2 moved"}, states(got))
			require.Equal(t, []string{"done", ""}, []string{got.Status, got.Reason})
		})
	}
	t.Run("just as a move starts", func(t *testing.T) {
		r := newEmptyRig(t)
		r.start(t, servers.EmptyInput{})
		servers.SetEmptyBeforeMove(t, func() { r.App.PVE.SetNodeOffline("pve1", true) })
		for range 3 {
			require.NotZero(t, r.stepRun(t))
			require.Equal(t, []string{"web queued"}, states(r.last(t)), "not its fault")
		}
	})
	t.Run("for an hour", func(t *testing.T) {
		r := newEmptyRig(t)
		r.start(t, servers.EmptyInput{})
		r.App.PVE.SetNodeOffline("pve1", true)
		require.NotZero(t, r.stepRun(t))
		r.App.Ent.NodeEmpty.Update().SetStuckSince(time.Now().Add(-61 * time.Minute)).ExecX(context.Background())
		got := r.drive(t, nil)
		require.Equal(t, "failed", got.Status)
		require.Contains(t, got.Reason, "pve1 is not online")
	})
}

func TestEmptyNodeRefused(t *testing.T) {
	ctx := context.Background()
	r := newEmptyRig(t)
	svc := serverService(r.ServerEnv)
	_, err := svc.StartEmpty(ctx, r.Location, r.nodeID("pve1"), servers.EmptyInput{Firewall: "maybe"})
	isAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	_, err = svc.StopEmpty(ctx, r.Location, r.nodeID("pve1"))
	isAPIErr(t, err, http.StatusNotFound, "not_found")
	last, err := svc.LastEmpty(ctx, r.Location, r.nodeID("pve1"))
	require.NoError(t, err)
	require.Nil(t, last)
	r.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
	_, err = svc.StartEmpty(ctx, r.Location, r.nodeID("pve1"), servers.EmptyInput{})
	isAPIErr(t, err, http.StatusConflict, "empty_blocked")
	r.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(true) })

	// Two admins at once.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, errs[i] = svc.StartEmpty(ctx, r.Location, r.nodeID("pve1"), servers.EmptyInput{}) })
	}
	wg.Wait()
	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	require.NoError(t, errs[0])
	isAPIErr(t, errs[1], http.StatusConflict, "empty_running")
	require.Equal(t, 1, r.App.Ent.NodeEmpty.Query().CountX(ctx))
	require.Equal(t, "Nebla is already emptying pve1", r.checkEmpty(t).Reason)
	_, err = svc.StartEmpty(ctx, r.Location, r.nodeID("pve2"), servers.EmptyInput{})
	isAPIErr(t, err, http.StatusConflict, "empty_running")
}

func TestEmptyNodeLostJob(t *testing.T) {
	ctx := context.Background()
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	jobID := func() int64 { return *r.App.Ent.NodeEmpty.Query().Where(nodeempty.ID(r.run.ID)).OnlyX(ctx).RiverJobID }
	first := jobID()
	require.NoError(t, servers.RepairEmpties(ctx, &r.eo, r.Location))
	require.Equal(t, first, jobID(), "it still has one")
	_, err := r.App.SQL.ExecContext(ctx, `delete from river_job where id = $1`, first)
	require.NoError(t, err)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { errs[i] = servers.RepairEmpties(ctx, &r.eo, r.Location) })
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs...))
	require.NotEqual(t, first, jobID())
	var n int
	require.NoError(t, r.App.SQL.QueryRowContext(ctx, `select count(*) from river_job where kind = 'empty_node'`).Scan(&n))
	require.Equal(t, 1, n)
	require.Equal(t, "done", r.drive(t, nil).Status)
	runs := r.entries(audit.NodeEmpty)
	require.Equal(t, audit.Diff("status", "running", "done"), runs[len(runs)-1].Changes)
	require.NoError(t, servers.RepairEmpties(ctx, &r.eo, r.Location))
	require.Equal(t, actions.StatusSuccess, r.result(t).Status)
}

// The database learns of a node's return later than Proxmox does.
func TestEmptyNodeWaitsForTheSync(t *testing.T) {
	r := newEmptyRig(t)
	r.add(t, "other", 4096)
	r.start(t, servers.EmptyInput{})
	r.node("pve1", func(u *ent.NodeUpdate) { u.SetStatus("offline") })
	require.Equal(t, 15*time.Second, r.stepRun(t))
	require.Equal(t, []string{"web queued", "other queued"}, states(r.last(t)))
	require.Contains(t, r.last(t).Reason, "pve1 is not online")
	r.node("pve1", func(u *ent.NodeUpdate) { u.SetStatus("online") })
	require.Equal(t, []string{"web moved", "other moved"}, states(r.drive(t, nil)))
}

func TestEmptyNodeWhileTheTargetIsAway(t *testing.T) {
	for name, away := range map[string]func(r *emptyRig){
		"offline": func(r *emptyRig) { r.node("pve2", func(u *ent.NodeUpdate) { u.SetStatus("offline") }) },
		"unchecked": func(r *emptyRig) {
			// A step tries a server twice: once as a new one, then with those that wait.
			for range 2 {
				r.App.PVE.FailNext("GET /nodes/pve2/network", http.StatusInternalServerError)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEmptyRig(t)
			r.start(t, servers.EmptyInput{})
			away(r)
			require.Equal(t, 15*time.Second, r.stepRun(t))
			require.Equal(t, []string{"web waiting"}, states(r.last(t)))
			require.Contains(t, r.reason("web"), "No other node")
			r.node("pve2", func(u *ent.NodeUpdate) { u.SetStatus("online") })
			require.Equal(t, []string{"web moved"}, states(r.drive(t, nil)))
		})
	}
	t.Run("switched off", func(t *testing.T) {
		r := newEmptyRig(t)
		r.start(t, servers.EmptyInput{})
		r.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
		require.Equal(t, []string{"web skipped"}, states(r.drive(t, nil)))
	})
}

// A server that has to wait is asked about like the others.
func TestEmptyNodeAsksForWaitingServers(t *testing.T) {
	r := newEmptyRig(t)
	r.firewall(t)
	r.vm("lock", "backup")
	_, err := serverService(r.ServerEnv).StartEmpty(context.Background(), r.Location, r.nodeID("pve1"), servers.EmptyInput{})
	isAPIErr(t, err, http.StatusConflict, "move_choice_needed")
	r.start(t, servers.EmptyInput{Firewall: "restart"})
	require.Equal(t, 15*time.Second, r.stepRun(t))
	r.vm("lock", "")
	require.Equal(t, []string{"web moved"}, states(r.drive(t, nil)))
	require.Equal(t, servermove.ModeRestart, r.App.Ent.ServerMove.Query().OnlyX(context.Background()).Mode)
}

func TestEmptyNodeServerDoesNotStart(t *testing.T) {
	r := newEmptyRig(t)
	r.firewall(t)
	r.start(t, servers.EmptyInput{Firewall: "restart"})
	for range 3 {
		r.App.PVE.FailNext("/nodes/pve2/qemu/"+strconv.Itoa(r.vmid)+"/status/start", http.StatusInternalServerError)
	}
	got := r.drive(t, nil)
	r.at(t, "pve2", "off")
	require.Equal(t, []string{"web not_started"}, states(got))
	require.Equal(t, "pve2", got.Items[0].To)
	require.Contains(t, got.Items[0].Reason, "injected failure")
	require.Equal(t, 1, r.App.Ent.NodeEmpty.Query().OnlyX(context.Background()).FailedInRow)
}

// A server can't be tried while another one moves, so that time doesn't count.
func TestEmptyNodeWaitingStartsAgainAfterAMove(t *testing.T) {
	r := newEmptyRig(t)
	r.add(t, "other", 4096)
	r.vm("lock", "backup")
	r.start(t, servers.EmptyInput{})
	for r.openMoves() == 0 {
		require.NotZero(t, r.stepRun(t))
	}
	r.item("web").Update().SetState(nodeemptyitem.StateWaiting).SetWaitingSince(time.Now().Add(-2 * time.Hour)).ExecX(context.Background())
	r.workMove(t)
	require.NotZero(t, r.stepRun(t))
	require.Equal(t, "waiting", r.item("web").State.String())
	require.WithinDuration(t, time.Now(), *r.item("web").WaitingSince, time.Minute)
}

// River would wait longer after every error, up to hours.
func TestEmptyNodeDatabaseError(t *testing.T) {
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	closed, err := sql.Open("pgx", "postgres://127.0.0.1:1/none")
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	good := r.eo.BootLocks
	r.eo.BootLocks = closed
	require.Equal(t, 15*time.Second, r.stepRun(t))
	r.eo.BootLocks = good
	require.Equal(t, "done", r.drive(t, nil).Status)
}

// New servers would keep coming to the node, and the run would never end.
func TestEmptyNodeStaysSwitchedOff(t *testing.T) {
	ctx := context.Background()
	r := newEmptyRig(t)
	r.start(t, servers.EmptyInput{})
	on, limit := true, 80
	_, err := r.App.Catalog.UpdateNode(ctx, r.Location, r.nodeID("pve1"), catalog.NodeUpdate{Enabled: &on})
	isAPIErr(t, err, http.StatusConflict, "empty_running")
	require.False(t, r.App.Ent.Node.GetX(ctx, r.nodeID("pve1")).Enabled)
	_, err = r.App.Catalog.UpdateNode(ctx, r.Location, r.nodeID("pve1"), catalog.NodeUpdate{MemoryLimitPercent: &limit})
	require.NoError(t, err)
	r.drive(t, nil)
	_, err = r.App.Catalog.UpdateNode(ctx, r.Location, r.nodeID("pve1"), catalog.NodeUpdate{Enabled: &on})
	require.NoError(t, err)
}

// Proxmox counts more memory than a node really uses for a while after a copy.
func TestEmptyNodeShortOfMemory(t *testing.T) {
	setup := func(t *testing.T) *emptyRig {
		r := newEmptyRig(t)
		r.start(t, servers.EmptyInput{})
		r.node("pve2", func(u *ent.NodeUpdate) { u.SetMem(r.App.Ent.Node.GetX(context.Background(), r.nodeID("pve2")).Maxmem) })
		require.Equal(t, 15*time.Second, r.stepRun(t))
		require.Equal(t, []string{"web waiting"}, states(r.last(t)))
		require.Equal(t, "No node has room", r.reason("web"))
		return r
	}
	t.Run("for a moment", func(t *testing.T) {
		r := setup(t)
		r.node("pve2", func(u *ent.NodeUpdate) { u.SetMem(0) })
		require.Equal(t, []string{"web moved"}, states(r.drive(t, nil)))
	})
	t.Run("after a wait for something else", func(t *testing.T) {
		r := setup(t)
		r.waited("web", 20*time.Minute)
		r.item("web").Update().SetReason("A backup is running").ExecX(context.Background())
		require.Equal(t, 15*time.Second, r.stepRun(t))
		require.Equal(t, []string{"web waiting"}, states(r.last(t)))
		r.waited("web", 6*time.Minute)
		require.Equal(t, []string{"web skipped"}, states(r.drive(t, nil)))
	})
	t.Run("for longer", func(t *testing.T) {
		r := setup(t)
		r.waited("web", 4*time.Minute)
		require.Equal(t, 15*time.Second, r.stepRun(t))
		r.waited("web", 6*time.Minute)
		require.Equal(t, []string{"web skipped"}, states(r.drive(t, nil)))
		require.Equal(t, "No node has room", r.reason("web"))
	})
}
