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

package servers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/nodeempty"
	"github.com/nebla-cloud/nebla/internal/ent/nodeemptyitem"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/riverqueue/river"
)

// KindEmptyNode is the job that empties a node.
const KindEmptyNode = "empty_node"

const (
	emptyMovePoll = 3 * time.Second
	emptyWaitPoll = 15 * time.Second
	// emptyPatience is how long a run waits for a busy server, and for a node or Proxmox that doesn't answer.
	emptyPatience = time.Hour
	// emptyMemoryPatience is how long a server waits for free memory: Proxmox counts too much for a while after a copy.
	emptyMemoryPatience = 5 * time.Minute
	// emptyMaxFailed moves that fail one after the other probably have the same cause.
	emptyMaxFailed = 3
	// emptyTimeout bounds one attempt, which may try every waiting server.
	emptyTimeout = 10 * time.Minute
)

// EmptyNodeArgs is the empty_node job; everything else is in the run's rows.
type EmptyNodeArgs struct {
	EmptyID int64 `json:"empty_id"`
}

func (EmptyNodeArgs) Kind() string { return KindEmptyNode }

// InsertOpts leaves room for panel restarts.
func (EmptyNodeArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1000} }

// EmptyNodeWorker moves a node's servers away, one after the other. Each attempt does a small step and saves it.
type EmptyNodeWorker struct {
	river.WorkerDefaults[EmptyNodeArgs]
	o WorkerOptions
}

func NewEmptyNodeWorker(o WorkerOptions) *EmptyNodeWorker {
	o.defaults()
	return &EmptyNodeWorker{o: o}
}

func (*EmptyNodeWorker) Timeout(*river.Job[EmptyNodeArgs]) time.Duration { return emptyTimeout }

// Work tries again soon after an error; River would wait longer after each one, and a stop with it.
func (w *EmptyNodeWorker) Work(ctx context.Context, job *river.Job[EmptyNodeArgs]) error {
	err := w.work(ctx, job)
	var snooze *river.JobSnoozeError
	var cancel *river.JobCancelError
	if err == nil || errors.As(err, &snooze) || errors.As(err, &cancel) || errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	w.o.Logger.ErrorContext(ctx, "emptying a node: try again", "empty_id", job.Args.EmptyID, "err", err)
	return river.JobSnooze(emptyWaitPoll)
}

func (w *EmptyNodeWorker) work(ctx context.Context, job *river.Job[EmptyNodeArgs]) error {
	unlock, ok, err := db.TryAdvisoryLock(ctx, w.o.BootLocks, "empty-node", strconv.FormatInt(job.Args.EmptyID, 10))
	if err != nil {
		return err
	}
	if !ok {
		return river.JobSnooze(emptyMovePoll)
	}
	defer unlock()
	run, err := w.o.Ent.NodeEmpty.Get(ctx, job.Args.EmptyID)
	if ent.IsNotFound(err) {
		return river.JobCancel(err)
	}
	if err != nil {
		return err
	}
	if run.FinishedAt != nil {
		return nil
	}
	// Every move is the admin's who started the run.
	ctx = audit.WithActor(ctx, audit.Actor{Kind: string(run.ActorKind), ID: run.ActorID, Name: run.ActorName, IP: run.ActorIP, PanelAdmin: true})
	e := &emptyStep{o: &w.o, run: run, log: w.o.Logger.With("empty_id", run.ID, "location_id", run.LocationID, "node", run.Node)}
	return e.work(ctx)
}

// emptyStep is one attempt's state.
type emptyStep struct {
	o   *WorkerOptions
	run *ent.NodeEmpty
	log *slog.Logger
}

var errEmptyStopped = errors.New("the run was stopped")

func (e *emptyStep) work(ctx context.Context) error {
	if moving, err := e.settleMoving(ctx); err != nil {
		return err
	} else if moving {
		return river.JobSnooze(emptyMovePoll)
	}
	switch {
	case e.run.Status == nodeempty.StatusStopping:
		return e.finish(ctx, nodeempty.StatusStopped, "")
	case e.run.FailedInRow >= emptyMaxFailed:
		return e.finish(ctx, nodeempty.StatusFailed, "Three moves in a row failed, so there may be one cause for all of them")
	}
	if stuck := e.stuck(ctx); stuck != "" {
		return e.wait(ctx, stuck)
	}
	if e.run.StuckSince != nil || e.run.Reason != "" {
		var err error
		if e.run, err = e.run.Update().ClearStuckSince().SetReason("").Save(ctx); err != nil {
			return err
		}
		if err := e.waitAnew(ctx, e.o.Ent); err != nil {
			return err
		}
	}
	if err := e.addMissed(ctx); err != nil {
		return err
	}
	// Those never tried first, then the waiting ones.
	for _, state := range []nodeemptyitem.State{nodeemptyitem.StateQueued, nodeemptyitem.StateWaiting} {
		items, err := e.items(ctx, state)
		if err != nil {
			return err
		}
		for _, it := range items {
			started, err := e.try(ctx, it)
			switch {
			case errors.Is(err, errEmptyStopped):
				return e.finish(ctx, nodeempty.StatusStopped, "")
			case errors.Is(err, errEmptyStuck):
				// The next attempt finds out more.
				return river.JobSnooze(emptyMovePoll)
			case err != nil:
				return err
			case started:
				return river.JobSnooze(emptyMovePoll)
			}
		}
	}
	left, err := e.o.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.EmptyID(e.run.ID),
		nodeemptyitem.StateIn(nodeemptyitem.StateQueued, nodeemptyitem.StateWaiting)).Exist(ctx)
	if err != nil {
		return err
	}
	if left {
		return river.JobSnooze(emptyWaitPoll)
	}
	// One may have been finished on the node while the others were tried.
	added, err := e.missed(ctx)
	if err != nil {
		return err
	}
	if len(added) > 0 {
		return river.JobSnooze(emptyMovePoll)
	}
	return e.finish(ctx, nodeempty.StatusDone, "")
}

func (e *emptyStep) items(ctx context.Context, state nodeemptyitem.State) ([]*ent.NodeEmptyItem, error) {
	return e.o.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.EmptyID(e.run.ID), nodeemptyitem.StateEQ(state)).
		Order(nodeemptyitem.ByPosition()).WithMove().All(ctx)
}

// settleMoving saves how the open item's move ended; moving is set while it hasn't.
func (e *emptyStep) settleMoving(ctx context.Context) (moving bool, err error) {
	items, err := e.items(ctx, nodeemptyitem.StateMoving)
	if err != nil {
		return false, err
	}
	for _, it := range items {
		m := it.Edges.Move
		if m == nil {
			// Its server was deleted, and the move with it.
			if err := e.save(ctx, it, nodeemptyitem.StateGone, emptyDeleted); err != nil {
				return false, err
			}
			continue
		}
		if m.FinishedAt == nil {
			moving = true
			continue
		}
		act, err := e.o.Ent.Action.Get(ctx, m.ActionID)
		if err != nil && !ent.IsNotFound(err) {
			return false, err
		}
		state, failed := nodeemptyitem.StateMoved, 0
		if act == nil || string(act.Status) != actions.StatusSuccess {
			state, failed = nodeemptyitem.StateFailed, e.run.FailedInRow+1
			if act != nil && act.ErrorCode != nil && *act.ErrorCode == actions.CodeMoveNotStarted {
				state = nodeemptyitem.StateNotStarted
			}
		}
		// Both at once, or a crash in between would count it twice or never.
		err = db.WithTx(ctx, e.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
			if err := etx.NodeEmptyItem.UpdateOneID(it.ID).SetState(state).SetReason(m.Note).Exec(ctx); err != nil {
				return err
			}
			if err := e.waitAnew(ctx, etx); err != nil {
				return err
			}
			return etx.NodeEmpty.UpdateOneID(e.run.ID).SetFailedInRow(failed).Exec(ctx)
		})
		if err != nil {
			return false, err
		}
		e.run.FailedInRow = failed
	}
	return moving, nil
}

// waitAnew restarts the hour of the waiting servers, which couldn't be tried until now.
func (e *emptyStep) waitAnew(ctx context.Context, c *ent.Client) error {
	return c.NodeEmptyItem.Update().Where(nodeemptyitem.EmptyID(e.run.ID), nodeemptyitem.StateEQ(nodeemptyitem.StateWaiting)).
		ClearWaitingSince().Exec(ctx)
}

const (
	emptyDeleted = "It was deleted"
	emptyLeft    = "It is on another node already"
	// Nobody was asked, as no server had one in the preview.
	emptyFirewall = "It has a firewall, and it wasn't chosen how such servers move"
)

func (e *emptyStep) save(ctx context.Context, it *ent.NodeEmptyItem, state nodeemptyitem.State, reason string) error {
	return e.o.Ent.NodeEmptyItem.UpdateOneID(it.ID).SetState(state).SetReason(reason).Exec(ctx)
}

// stuck is why no server of the node can move right now, whatever its own state, or "".
func (e *emptyStep) stuck(ctx context.Context) string {
	pc, err := e.o.Catalog.ProxmoxFor(ctx, e.run.LocationID)
	if err != nil {
		return "Proxmox couldn't be reached: " + err.Error()
	}
	nodes, err := clusterNodes(ctx, pc)
	switch {
	case err != nil:
		return "Proxmox couldn't be reached: " + err.Error()
	case nodes[e.run.Node] == "":
		return e.run.Node + " is not in the cluster"
	case nodes[e.run.Node] != "online":
		return e.run.Node + " is not online"
	}
	// A move goes by what the last sync saved, which can be older.
	saved, err := e.o.Ent.Node.Query().Where(node.LocationID(e.run.LocationID), node.Name(e.run.Node)).Only(ctx)
	switch {
	case ent.IsNotFound(err):
		return e.run.Node + " is not in the cluster"
	case err != nil:
		return "Nebla's database couldn't be read"
	case saved.Status != "online":
		return e.run.Node + " is not online"
	}
	return ""
}

// wait notes why the run is held up, and gives up after emptyPatience.
func (e *emptyStep) wait(ctx context.Context, why string) error {
	if since := e.run.StuckSince; since != nil && time.Since(*since) >= emptyPatience {
		return e.finish(ctx, nodeempty.StatusFailed, "Waited an hour: "+why)
	}
	u := e.run.Update().SetReason(why)
	if e.run.StuckSince == nil {
		u.SetStuckSince(time.Now())
		e.log.WarnContext(ctx, "emptying a node is held up", "why", why)
	}
	if err := u.Exec(ctx); err != nil {
		return err
	}
	return river.JobSnooze(emptyWaitPoll)
}

// missed are the servers on the node that the run doesn't know, such as one that was being created when it began.
func (e *emptyStep) missed(ctx context.Context) ([]*ent.Server, error) {
	known, err := e.o.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.EmptyID(e.run.ID), nodeemptyitem.ServerIDNotNil()).All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(known))
	for i, it := range known {
		ids[i] = *it.ServerID
	}
	return e.o.Ent.Server.Query().Where(server.LocationID(e.run.LocationID), server.Node(e.run.Node), server.IDNotIn(ids...)).
		Order(server.ByID()).All(ctx)
}

func (e *emptyStep) addMissed(ctx context.Context) error {
	rows, err := e.missed(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	last, err := e.o.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.EmptyID(e.run.ID)).Count(ctx)
	if err != nil {
		return err
	}
	for i, r := range rows {
		err := e.o.Ent.NodeEmptyItem.Create().SetEmptyID(e.run.ID).SetServerID(r.ID).SetServerName(r.Name).SetPosition(last + i).Exec(ctx)
		// It may have been deleted just now.
		if err != nil && !ent.IsConstraintError(err) {
			return err
		}
	}
	return nil
}

var errEmptyStuck = errors.New("the node stopped answering")

// emptyBeforeMove is replaced in tests.
var emptyBeforeMove = func() {}

// try starts the move of one server, or saves why it can't.
func (e *emptyStep) try(ctx context.Context, it *ent.NodeEmptyItem) (started bool, err error) {
	if it.ServerID == nil {
		return false, e.save(ctx, it, nodeemptyitem.StateGone, emptyDeleted)
	}
	run, err := e.o.Ent.NodeEmpty.Get(ctx, e.run.ID)
	if err != nil {
		return false, err
	}
	if run.Status != nodeempty.StatusRunning {
		return false, errEmptyStopped
	}
	row, err := e.o.Ent.Server.Get(ctx, *it.ServerID)
	if ent.IsNotFound(err) {
		return false, e.save(ctx, it, nodeemptyitem.StateGone, emptyDeleted)
	}
	if err != nil {
		return false, err
	}
	if row.Node != e.run.Node {
		return false, e.save(ctx, it, nodeemptyitem.StateGone, emptyLeft)
	}
	policy := &MovePolicy{From: e.run.Node, Restart: e.run.Restart, Started: func(ctx context.Context, tx *ent.Client, m *ent.ServerMove) error {
		// A stop waits for this, or is seen here.
		run, err := tx.NodeEmpty.Query().Where(nodeempty.ID(e.run.ID)).ForShare().Only(ctx)
		if err != nil {
			return err
		}
		if run.Status != nodeempty.StatusRunning {
			return errEmptyStopped
		}
		return tx.NodeEmptyItem.UpdateOneID(it.ID).SetState(nodeemptyitem.StateMoving).SetReason("").SetMoveID(m.ID).Exec(ctx)
	}}
	if e.run.Firewall != nodeempty.FirewallNone {
		policy.Firewall = MoveHow(e.run.Firewall)
	}
	emptyBeforeMove()
	_, err = e.service().Move(ctx, row.ID, MoveInput{Policy: policy})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, errEmptyStopped) || ctx.Err() != nil {
		return false, err
	}
	var ae apierr.E
	if !errors.As(err, &ae) {
		// Not about this server, as far as Nebla knows; it is tried again like a busy one.
		e.log.ErrorContext(ctx, "emptying a node: start a move", "server_id", row.ID, "err", err)
		return false, e.busy(ctx, it, "Nebla couldn't start its move")
	}
	switch {
	case ae.Status == http.StatusNotFound:
		return false, e.save(ctx, it, nodeemptyitem.StateGone, emptyDeleted)
	case ae.Code == errLocked.Code || ae.Status >= http.StatusInternalServerError:
		return false, e.busy(ctx, it, ae.Msg)
	case e.stuck(ctx) != "":
		// It was refused because the node or Proxmox went away, which isn't the server's fault.
		return false, errEmptyStuck
	case ae.Msg == moveFirewallChoice:
		return false, e.save(ctx, it, nodeemptyitem.StateSkipped, emptyFirewall)
	case errors.As(err, &moveShort{}):
		if it.Reason != ae.Msg {
			// It waited for something else until now.
			it.WaitingSince = nil
		}
		if it.WaitingSince != nil && time.Since(*it.WaitingSince) >= emptyMemoryPatience {
			break
		}
		return false, e.busy(ctx, it, ae.Msg)
	}
	return false, e.save(ctx, it, nodeemptyitem.StateSkipped, ae.Msg)
}

// busy has a server wait for another try, up to emptyPatience.
func (e *emptyStep) busy(ctx context.Context, it *ent.NodeEmptyItem, why string) error {
	if it.WaitingSince != nil && time.Since(*it.WaitingSince) >= emptyPatience {
		return e.save(ctx, it, nodeemptyitem.StateSkipped, "Waited an hour: "+why)
	}
	u := e.o.Ent.NodeEmptyItem.UpdateOneID(it.ID).SetState(nodeemptyitem.StateWaiting).SetReason(why)
	if it.WaitingSince == nil {
		u.SetWaitingSince(time.Now())
	}
	return u.Exec(ctx)
}

func (e *emptyStep) service() *Service {
	o := Options{SQL: e.o.SQL, Ent: e.o.Ent, Catalog: e.o.Catalog, Bus: e.o.Bus, Logger: e.o.Logger}
	if e.o.Jobs != nil {
		o.Jobs = e.o.Jobs()
	}
	return New(o)
}

// finish ends the run. The node stays switched off for new servers.
func (e *emptyStep) finish(ctx context.Context, status nodeempty.Status, reason string) error {
	return db.WithTx(ctx, e.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		run, err := etx.NodeEmpty.Query().Where(nodeempty.ID(e.run.ID)).ForUpdate().Only(ctx)
		if err != nil || run.FinishedAt != nil {
			return err
		}
		if err := run.Update().SetStatus(status).SetReason(reason).SetFinishedAt(time.Now()).ClearStuckSince().Exec(ctx); err != nil {
			return err
		}
		out := audit.Entry{Event: audit.NodeEmpty, Changes: audit.Diff("status", string(run.Status), string(status))}
		if status == nodeempty.StatusFailed {
			out.Outcome = audit.Failed
		}
		return recordEmpty(ctx, etx, run, out)
	})
}

// RepairEmpties gives an open run of the location that lost its job a new one, which goes on from the saved rows.
func RepairEmpties(ctx context.Context, opts *WorkerOptions, locationID int64) error {
	o := *opts
	o.defaults()
	if o.Jobs == nil || o.Jobs() == nil {
		return nil
	}
	return db.WithTx(ctx, o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		// The second panel waits here, and then finds the new job.
		run, err := etx.NodeEmpty.Query().Where(nodeempty.LocationID(locationID), nodeempty.FinishedAtIsNil()).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var alive bool
		if err := tx.QueryRowContext(ctx, `select exists (select 1 from river_job where id = $1
			and state not in ('discarded', 'cancelled', 'completed'))`, run.RiverJobID).Scan(&alive); err != nil || alive {
			return err
		}
		res, err := o.Jobs().InsertTx(ctx, tx, EmptyNodeArgs{EmptyID: run.ID}, nil)
		if err != nil {
			return err
		}
		o.Logger.WarnContext(ctx, "emptying a node had lost its job, queued a new one", "empty_id", run.ID, "node", run.Node)
		return run.Update().SetRiverJobID(res.Job.ID).Exec(ctx)
	})
}
