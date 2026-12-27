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
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// moveRepairTimeout bounds the repair of one move, so that a node that hangs doesn't use up the time of the others. It
// leaves room for the firewall wait before a start, which begins anew each time.
const moveRepairTimeout = 20 * time.Second

// lostMove is an open move without a job that will still run.
type lostMove struct {
	id, serverID, actionID int64
	jobID                  *int64
	// ended is set when its action is finished.
	ended bool
}

// RepairMoves gives every open move of the location that lost its job a new one, settles those whose action has ended, and
// writes the ISOs that finished moves still owe and deletes those they left behind. A failure is logged and doesn't stop
// the others; the next call tries again.
func RepairMoves(ctx context.Context, opts *WorkerOptions, pc pve.Client, locationID int64) error {
	o := *opts
	o.defaults()
	var errs []error
	repair := func(what string, serverID int64, f func(context.Context) error) {
		tctx, cancel := context.WithTimeout(ctx, moveRepairTimeout)
		defer cancel()
		if err := f(tctx); err != nil {
			o.Logger.Error("repair move: "+what, "server_id", serverID, "err", err)
			errs = append(errs, fmt.Errorf("%s of server %d: %w", what, serverID, err))
		}
	}
	lost, err := o.lostMoves(ctx, locationID)
	if err != nil {
		errs = append(errs, fmt.Errorf("find lost moves: %w", err))
	}
	// In any order, so that the same ones don't always come after one that hangs.
	rand.Shuffle(len(lost), func(i, j int) { lost[i], lost[j] = lost[j], lost[i] })
	for _, m := range lost {
		if ctx.Err() != nil {
			break
		}
		if m.ended {
			repair("settle the move", m.serverID, func(ctx context.Context) error { return o.settleEnded(ctx, m) })
		} else {
			repair("queue the move", m.serverID, func(ctx context.Context) error { return o.requeueMove(ctx, m) })
		}
	}
	owed, err := o.Ent.ServerMove.Query().Where(servermove.LocationID(locationID), servermove.FinishedAtNotNil(),
		servermove.Or(servermove.IsoPending(true), servermove.IsoLeft(true))).All(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("find pending isos: %w", err))
	}
	rand.Shuffle(len(owed), func(i, j int) { owed[i], owed[j] = owed[j], owed[i] })
	for _, m := range owed {
		if ctx.Err() != nil {
			break
		}
		repair("write the iso", m.ServerID, func(ctx context.Context) error { return o.repairISO(ctx, pc, m) })
	}
	return errors.Join(append(errs, ctx.Err())...)
}

func (o *WorkerOptions) lostMoves(ctx context.Context, locationID int64) ([]lostMove, error) {
	rows, err := o.SQL.QueryContext(ctx, `
		select m.id, m.server_id, m.action_id, a.river_job_id, a.finished is not null
		from server_moves m join actions a on a.id = m.action_id
		where m.location_id = $1 and m.finished_at is null and not exists (
			select 1 from river_job j where j.id = a.river_job_id
			and j.state not in ('discarded', 'cancelled', 'completed'))`, locationID)
	if err != nil {
		return nil, err
	}
	var out []lostMove
	for rows.Next() {
		var m lostMove
		if err := rows.Scan(&m.id, &m.serverID, &m.actionID, &m.jobID, &m.ended); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		out = append(out, m)
	}
	return out, errors.Join(rows.Err(), rows.Close())
}

// requeueMove gives the move a new job, which goes on from its saved steps.
func (o *WorkerOptions) requeueMove(ctx context.Context, m lostMove) error {
	if o.Jobs == nil || o.Jobs() == nil {
		return errNoJobs
	}
	errTaken := errors.New("another panel gave it a job, or it has ended")
	err := db.WithTx(ctx, o.SQL, func(tx *sql.Tx, _ *ent.Client) error {
		res, err := o.Jobs().InsertTx(ctx, tx, MoveServerArgs{ServerID: m.serverID, ActionID: m.actionID}, nil)
		if err != nil {
			return err
		}
		// Only for the job that was seen lost. Whoever comes second waits for the row, finds another job and takes this one back.
		done, err := tx.ExecContext(ctx, `update actions set river_job_id = $1
			where id = $2 and finished is null and river_job_id is not distinct from $3::bigint`, res.Job.ID, m.actionID, m.jobID)
		if err != nil {
			return err
		}
		n, err := done.RowsAffected()
		if err == nil && n == 0 {
			return errTaken
		}
		return err
	})
	if errors.Is(err, errTaken) {
		return nil
	}
	if err == nil {
		o.Logger.Warn("move had lost its job, queued a new one", "server_id", m.serverID, "action_id", m.actionID)
	}
	return err
}

// settleEnded runs the job's own code for a move whose action has ended, as an ended action gets no job. What it can't
// finish now goes on in the next call.
func (o *WorkerOptions) settleEnded(ctx context.Context, m lostMove) error {
	row, err := o.Ent.Server.Get(ctx, m.serverID)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Nothing has kept other actions out since.
	if busy, err := HasRunningAction(ctx, o.Ent, row.ProjectID, row.ID); err != nil || busy {
		return err
	}
	switched, err := o.Ent.Action.Query().Where(ActionsOf(row.ProjectID, row.ID), action.CommandIn(PowerCommands()...), action.IDGT(m.actionID)).Exist(ctx)
	if err != nil {
		return err
	}
	if switched {
		// Its owner has decided since whether it runs, so it isn't off because of the move.
		if err := o.Ent.ServerMove.UpdateOneID(m.id).ClearShutdownSentAt().Exec(ctx); err != nil {
			return err
		}
	}
	err = NewMoveServerWorker(*o).Work(ctx, &river.Job[MoveServerArgs]{JobRow: &rivertype.JobRow{Attempt: 1},
		Args: MoveServerArgs{ServerID: m.serverID, ActionID: m.actionID}})
	if snoozed(err) {
		return nil
	}
	return err
}

// repairISO writes and attaches the ISO that a finished move still owes, or deletes the one it left on its source, unless
// something else has the server now.
func (o *WorkerOptions) repairISO(ctx context.Context, pc pve.Client, m *ent.ServerMove) error {
	if ok, err := o.isoFree(ctx, m.ServerID); err != nil || !ok {
		return err
	}
	// A lock isn't a failure, and may stay until an admin removes it.
	held := func(why string) {
		if o.WaitLog.due(m.ID) {
			o.Logger.Warn("iso of a moved server is waiting", "server_id", m.ServerID, "err", why)
		}
	}
	err := o.underISOLease(ctx, m.ServerID, func(l *isoLeaseHeld) error {
		// Again, now that a move or build that begins waits for the lease.
		ok, err := o.isoFree(ctx, m.ServerID)
		if err != nil || !ok {
			return err
		}
		row, err := o.Ent.Server.Get(ctx, m.ServerID)
		if err != nil {
			return err
		}
		v, err := OwnedVM(ctx, pc, row.ID, *row.Vmid)
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err != nil {
			return &stepError{"find vm", err}
		}
		cfg, err := pc.CurrentConfig(ctx, v.Node, v.VMID)
		if err != nil {
			return &stepError{"read vm config", err}
		}
		if lock := cfg["lock"]; lock != "" {
			// The drive couldn't be changed, so the file isn't written either.
			held("Proxmox has locked its VM: " + lock)
			return nil
		}
		if !m.IsoPending {
			if again, err := o.repairOldISO(ctx, pc, m, v.Node, row.IsoVolid, held); err != nil || !again {
				return err
			}
		}
		err = o.writeISO(ctx, pc, l, m)
		if foundLocked(err) {
			held(err.Error())
			return nil
		}
		if err != nil {
			return err
		}
		return o.Ent.ServerMove.UpdateOneID(m.ID).SetIsoPending(false).Exec(ctx)
	})
	if err == nil {
		return nil
	}
	if ok, ferr := o.isoFree(ctx, m.ServerID); ferr == nil && !ok {
		// Deleted or taken meanwhile, which isn't a failure.
		return nil
	}
	return err
}

// repairOldISO deletes the ISO that m left on its source. again is set when the server's own, on node, has to be written
// again: it has the same name, and may have been the same file.
func (o *WorkerOptions) repairOldISO(ctx context.Context, pc pve.Client, m *ent.ServerMove, node string, volid *string, held func(string)) (again bool, err error) {
	nodes, err := clusterNodes(ctx, pc)
	if err != nil {
		return false, err
	}
	status := nodes[m.Source]
	if u := markGone(m, status == ""); u != nil {
		if m, err = u.Save(ctx); err != nil {
			return false, err
		}
	}
	switch {
	case status == "" && time.Since(*m.NodeGoneSince) >= moveGoneAfter:
		// It went with its node.
		return false, m.Update().SetIsoLeft(false).Exec(ctx)
	case status != "online":
		held(m.Source + " is not online, and has the old ISO")
		return false, nil
	}
	now := ""
	if volid != nil {
		now = *volid
	}
	if err := o.dropOldISO(ctx, pc, m, node, now); err != nil {
		held("the old ISO on " + m.Source + " couldn't be deleted: " + err.Error())
		return false, nil
	}
	again = node != m.Source && m.IsoVolid != nil && *m.IsoVolid == now
	return again, m.Update().SetIsoLeft(false).SetIsoPending(again).Exec(ctx)
}

// isoFree reports whether the server's ISO may be repaired: it has its VM, and no action, move or rescue has the server.
func (o *WorkerOptions) isoFree(ctx context.Context, serverID int64) (bool, error) {
	row, err := o.Ent.Server.Query().Where(server.ID(serverID)).Only(ctx)
	if ent.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !isoSteady(row) || Building(row) || row.RescueState != rescuemode.Inactive {
		return false, nil
	}
	if busy, err := HasRunningAction(ctx, o.Ent, row.ProjectID, row.ID); err != nil || busy {
		return false, err
	}
	moving, err := o.Ent.ServerMove.Query().Where(servermove.ServerID(row.ID), servermove.FinishedAtIsNil()).Exist(ctx)
	return !moving, err
}
