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
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/riverqueue/river"
)

// land finishes a move whose VM left the source: its ISO, then its start if the move shut it down.
func (r *moveRun) land(ctx context.Context) error {
	err := r.look(ctx, false)
	if errors.Is(err, errVMGone) {
		return r.settleGone(ctx)
	}
	if err != nil {
		return err
	}
	if _, err := r.migrating(ctx); err != nil {
		return err
	}
	why, err := r.bringUp(ctx, r.mv.Step < moveISOIn && r.mv.IsoVolid != nil, func(skip bool) error {
		if r.mv.Step >= moveISOIn {
			return nil
		}
		return r.isoIn(ctx, skip)
	})
	if err != nil {
		return err
	}
	if why != "" {
		return r.settle(ctx, moveEnd{node: r.vm.node, status: server.StatusOff, code: actions.CodeMoveNotStarted,
			note: join(why, r.note()), isoPending: r.mv.IsoPending})
	}
	if r.mv.Step < moveStarted {
		if err := r.done(ctx, moveStarted, r.mv.Update()); err != nil {
			return err
		}
	}
	return r.settle(ctx, moveEnd{node: r.vm.node, status: r.powerStatus(), note: r.note(), isoPending: r.mv.IsoPending})
}

// bringUp puts the ISO in with iso and starts the server if Nebla shut it down; why is set when it won't start. iso is told
// to skip the ISO when Proxmox won't let go of the VM.
//
// The ISO comes first unless something holds the VM, which can take as long as a backup. Then the server goes first: only a
// server that ran is started here, so it has booted before and doesn't need its ISO for this boot. Attaching the ISO works
// while it runs.
func (r *moveRun) bringUp(ctx context.Context, needISO bool, iso func(skip bool) error) (why string, err error) {
	if r.vm.held() == "" {
		if err := r.lockGone(ctx); err != nil {
			return "", err
		}
		if err = iso(false); foundLocked(err) {
			// Locked since it was read; the next run sees that.
			limit := moveISOLockLimit
			if r.mv.ShutdownSentAt != nil {
				limit = moveStartLockLimit
			}
			if _, err = r.heldUp(ctx, err.Error(), limit); err == nil {
				err = iso(true)
			}
		}
		if err != nil {
			return "", err
		}
		return r.startAgain(ctx)
	}
	if why, err = r.startAgain(ctx); err != nil {
		return "", err
	}
	// If it won't start for good, somebody has to know now.
	skip := r.vm.stuck || r.vm.blind != "" || needISO && why != ""
	if held := r.vm.held(); needISO && !skip && held != "" {
		if err := r.setStatus(ctx, r.powerStatus()); err != nil {
			return "", err
		}
		if skip, err = r.heldUp(ctx, held, moveISOLockLimit); err != nil {
			return "", err
		}
	}
	return why, iso(skip)
}

func (r *moveRun) powerStatus() server.Status {
	if r.vm.running {
		return server.StatusRunning
	}
	return server.StatusOff
}

// isoIn writes the ISO to the new node. One that can't be written is left to the normal repair.
func (r *moveRun) isoIn(ctx context.Context, skip bool) error {
	u, why := r.mv.Update(), ""
	if skip {
		why = r.lockedNote()
	}
	if r.mv.IsoVolid != nil {
		if !skip {
			err := r.tries(ctx, func() error { return r.o.placeISO(ctx, r.pc, r.row.ID, r.mv.Source) })
			if err != nil && !refused(err) {
				return err
			}
			if err != nil {
				why = "Its ISO couldn't be written on " + r.vm.node + " yet: " + err.Error()
			}
		}
		if why != "" {
			u.SetIsoPending(true)
		}
	}
	r.mv.Note = join(r.note(), why)
	return r.done(ctx, moveISOIn, u)
}

// tries runs f until it works, up to moveTries times while Proxmox refuses it.
func (r *moveRun) tries(ctx context.Context, f func() error) error {
	for i := 1; ; i++ {
		err := f()
		if err == nil || !refused(err) || i == moveTries {
			return err
		}
		if err := r.pause(ctx); err != nil {
			return err
		}
	}
}

// startAgain starts a server that is off because Nebla shut it down, also when its guest does so late. One its owner
// switched off stays off. Once it runs, the shutdown is dealt with.
func (r *moveRun) startAgain(ctx context.Context) (why string, err error) {
	if r.mv.ShutdownSentAt == nil {
		return "", nil
	}
	if err := r.watchLateShutdown(ctx); err != nil {
		return "", err
	}
	if !r.vm.running {
		if why, err = r.startHere(ctx); err != nil || why != "" {
			return why, err
		}
	}
	r.lockSince = nil
	return "", r.save(ctx, r.mv.Update().ClearShutdownSentAt().ClearLockWaitSince())
}

// watchLateShutdown watches a guest that hasn't obeyed the shutdown, as it still may long after it was sent. The deadline
// counts from then, so an interrupted watch goes on.
func (r *moveRun) watchLateShutdown(ctx context.Context) error {
	// Off or starting means it did obey, and runs again since.
	if r.mv.ShutdownSentAt == nil || !r.vm.running || r.row.Status == server.StatusOff || r.row.Status == server.StatusStarting {
		return nil
	}
	if err := r.setStatus(ctx, server.StatusRunning); err != nil {
		return err
	}
	off, err := r.waitPower(ctx, false, time.Until(r.mv.ShutdownSentAt.Add(r.o.ShutdownTimeout+r.o.ShutdownGrace)))
	if err != nil || !off {
		return err
	}
	if err := r.setStatus(ctx, server.StatusOff); err != nil {
		return err
	}
	// A lock may have come or gone during the watch.
	return r.reread(ctx)
}

// startHere starts the server where it is. While Proxmox holds the VM in a way that a start can't work, it waits, and tries
// once more when the wait is over.
func (r *moveRun) startHere(ctx context.Context) (why string, err error) {
	if r.vm.stuck || r.vm.blind != "" {
		return join("It is off, and can't be started while Proxmox has it locked: "+r.vm.lock(), r.vm.blind), nil
	}
	if !r.vm.startable() {
		if err := r.setStatus(ctx, server.StatusOff); err != nil {
			return "", err
		}
		if _, err := r.heldUp(ctx, r.vm.held(), moveStartLockLimit); err != nil {
			return "", err
		}
	}
	if r.vm.node != r.mv.Source {
		fws, err := firewalls.Effective(ctx, r.o.Ent, r.row.ID)
		if err != nil {
			return "", err
		}
		if len(fws) > 0 {
			if err := settleWait(ctx, FirewallSettle); err != nil {
				return "", err
			}
		}
	}
	return r.start(ctx)
}

// start starts the VM where it is. why is set when Proxmox refuses for good. The caller holds the boot lock.
func (r *moveRun) start(ctx context.Context) (why string, err error) {
	row, err := r.o.Ent.Server.Get(ctx, r.row.ID)
	if err != nil {
		return "", err
	}
	if row.RescueState != rescuemode.Inactive || row.RescueSession != nil {
		// The move's action keeps rescue out, unless it was ended early.
		return "", transient("server %d is in rescue mode", row.ID)
	}
	if err := r.setStatus(ctx, server.StatusStarting); err != nil {
		return "", err
	}
	var held error
	err = r.tries(ctx, func() error {
		// An earlier try may have worked after all.
		if err := r.readPower(ctx); err != nil || r.vm.running {
			return err
		}
		up, err := r.pc.Power(ctx, r.vm.node, *r.row.Vmid, pve.PowerStart)
		if err == nil {
			err = r.pc.WaitTask(ctx, r.vm.node, up)
		}
		if foundLocked(err) || foundRunning(err) {
			held = err
			return transient("%s", err)
		}
		if err != nil {
			return err
		}
		on, err := r.waitPower(ctx, true, startWait)
		if err == nil && !on {
			err = timedOut("vm %d did not start within %s", *r.row.Vmid, startWait)
		}
		return err
	})
	if err == nil {
		return "", nil
	}
	if held != nil {
		// Something locked it after it was read, or a backup ended and QEMU hasn't yet. That isn't a failed try.
		if err := r.reread(ctx); err != nil || r.vm.running {
			return "", err
		}
		if err := r.setStatus(ctx, server.StatusOff); err != nil {
			return "", err
		}
		if _, err := r.heldUp(ctx, "Proxmox can't start its VM yet: "+held.Error(), moveStartLockLimit); err != nil {
			return "", err
		}
		return "It couldn't be started: " + held.Error(), nil
	}
	if !refused(err) {
		return "", &stepError{"start", err}
	}
	if perr := r.readPower(ctx); perr != nil || r.vm.running {
		return "", perr
	}
	return "It couldn't be started: " + err.Error(), nil
}

// undo puts back what the move changed and fails it. The VM is on the source, or turns out not to be.
func (r *moveRun) undo(ctx context.Context) error {
	asked := r.mv.AskedAt != nil
	if asked {
		adopted, err := r.adopt(ctx)
		if adopted || snoozed(err) {
			return err
		}
		if err != nil {
			if over, err := r.sourceSilent(ctx, err); !over {
				return err
			}
		}
	}
	err := r.look(ctx, false)
	switch {
	case errors.Is(err, errVMGone):
		return r.settleGone(ctx)
	case err != nil && ctx.Err() == nil && !asked && r.mv.IsoVolid == nil && r.mv.Mode != servermove.ModeRestart:
		// Nothing was touched, so nothing has to be known.
		return r.settle(ctx, moveEnd{node: r.row.Node, status: r.row.Status, code: actions.CodeMoveFailed, note: r.mv.Failure})
	case err != nil:
		return err
	case r.vm.node != r.mv.Source:
		return r.landed(ctx, r.mv.Failure)
	}
	if _, err := r.migrating(ctx); err != nil {
		return err
	}
	end := moveEnd{node: r.vm.node, code: actions.CodeMoveFailed, note: r.mv.Failure}
	why, err := r.bringUp(ctx, r.mv.IsoVolid != nil, func(skip bool) error {
		if skip {
			end.isoPending = r.mv.IsoVolid != nil
			end.note = join(end.note, r.lockedNote())
			return nil
		}
		if r.mv.IsoVolid == nil {
			return nil
		}
		err := r.isoBack(ctx)
		if err == nil || !refused(err) {
			return err
		}
		end.isoPending = true
		end.note = join(end.note, "Its ISO couldn't be attached again yet: "+err.Error())
		return nil
	})
	if err != nil {
		return err
	}
	switch {
	case why != "":
		end.code, end.note = actions.CodeMoveFailedOff, join(end.note, why)
	case r.mv.WasRunning && !r.vm.running:
		// Not Nebla's doing, so it stays off. But its members can't be told that nothing has changed.
		end.code, end.note = actions.CodeMoveFailedOff, join(end.note, "It was switched off during the move")
	}
	if asked {
		end.note = join(end.note, r.leftNote(ctx, r.vm.stuck))
		if r.vm.stuck && r.mv.Mode == servermove.ModeLive {
			// Proxmox runs the VM on the target too while it moves live. Nebla can't see whether that is still there.
			end.note = join(end.note, "A leftover copy of the VM may still be running on "+r.mv.Target+
				". Before you stop it, check that no migration of the VM runs.")
		}
	}
	end.status = r.powerStatus()
	return r.settle(ctx, end)
}

// heldUp snoozes a move that Proxmox keeps from going on, until limit has passed since the first time. That time is saved.
func (r *moveRun) heldUp(ctx context.Context, why string, limit time.Duration) (over bool, err error) {
	if r.mv.LockWaitSince == nil {
		since := time.Now()
		if r.lockSince != nil {
			since = *r.lockSince
		}
		if err := r.save(ctx, r.mv.Update().SetLockWaitSince(since)); err != nil {
			return false, err
		}
	}
	if time.Since(*r.mv.LockWaitSince) >= limit {
		return true, nil
	}
	r.waiting(ctx, errors.New(why))
	if r.vm.idle && r.vm.lock() == "" {
		return false, river.JobSnooze(movePollFast)
	}
	return false, river.JobSnooze(moveLockWait)
}

// lockGone ends the wait for a lock, so that the next one gets its own time. Only when this attempt finds that next one does
// the wait go on: a start that meets a lock every time has to end too.
func (r *moveRun) lockGone(ctx context.Context) error {
	if r.mv.LockWaitSince == nil {
		return nil
	}
	r.lockSince = r.mv.LockWaitSince
	return r.save(ctx, r.mv.Update().ClearLockWaitSince())
}

// foundLocked reports a task or request that failed because the VM is locked.
func foundLocked(err error) bool {
	var task *pve.TaskError
	var pe *pve.Error
	return (errors.As(err, &task) || errors.As(err, &pe)) && strings.Contains(err.Error(), "is locked")
}

// foundRunning reports a start that failed because Proxmox still runs the VM, with or without its guest.
func foundRunning(err error) bool {
	var task *pve.TaskError
	var pe *pve.Error
	return (errors.As(err, &task) || errors.As(err, &pe)) && strings.Contains(err.Error(), "already running")
}

func (r *moveRun) lockedNote() string {
	if !r.vm.stuck {
		return fmt.Sprintf("Proxmox didn't let go of its VM on %s. %s. Check what holds it.", r.vm.node,
			cmp.Or(r.vm.held(), "It was locked again and again"))
	}
	return fmt.Sprintf("Proxmox left its VM locked. Check it, then run `qm unlock %d` on %s. "+
		"It must be fully stopped and started before its next live move.", *r.row.Vmid, r.vm.node)
}

// leftNote names what a failed copy left on the target. Nebla never deletes it.
func (r *moveRun) leftNote(ctx context.Context, stuck bool) string {
	if r.mv.DiskStorage == "" {
		return ""
	}
	maybe := "A copy of its disk may be left on " + r.mv.Target
	now, err := r.volumesThere(ctx)
	if err != nil {
		return maybe + ", which couldn't be checked."
	}
	left := slices.DeleteFunc(now, func(v string) bool { return slices.Contains(r.mv.TargetHad, v) })
	switch {
	case len(left) > 0:
		return maybe + ": " + strings.Join(left, ", ")
	case stuck:
		return maybe + "."
	}
	return ""
}

func (r *moveRun) settleGone(ctx context.Context) error {
	return r.settle(ctx, moveEnd{node: r.row.Node, status: server.StatusMissing, code: actions.CodeServerMissing,
		note: join(r.mv.Failure, errVMGone.Error()), isoPending: r.mv.IsoVolid != nil})
}

// moveEnd is how a move ends; code is "" when it worked.
type moveEnd struct {
	node       string
	status     server.Status
	code, note string
	isoPending bool
}

// settle saves how the move ended together with its action's end. Running it again changes nothing.
func (r *moveRun) settle(ctx context.Context, end moveEnd) error {
	err := db.WithTx(ctx, r.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		// Nodes before the server, as everywhere.
		n, err := etx.Node.Query().Where(node.LocationID(r.mv.LocationID), node.Name(end.node)).ForUpdate().Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		row, err := LockServerRow(ctx, etx, r.row.ProjectID, r.row.ID)
		if err != nil {
			return err
		}
		done, err := etx.ServerMove.Update().Where(servermove.ID(r.mv.ID), servermove.FinishedAtIsNil()).
			SetFinishedAt(time.Now()).SetNote(end.note).SetIsoPending(end.isoPending).Save(ctx)
		if err != nil || done == 0 {
			return err
		}
		if n != nil && end.node != r.mv.Source && end.status == server.StatusRunning {
			// A running server counts through the node's measured memory, which was read before it landed.
			if err := etx.Node.UpdateOne(n).AddMem(int64(r.mv.MemoryMB) << 20).Exec(ctx); err != nil {
				return err
			}
		}
		if err := etx.Server.UpdateOne(row).SetNode(end.node).SetStatus(end.status).Exec(ctx); err != nil {
			return err
		}
		actx, err := actions.WithStarter(ctx, etx, r.mv.ActionID)
		if err != nil {
			return err
		}
		e := audit.Entry{Outcome: audit.Succeeded}
		m := *r.mv
		if end.code != "" {
			e.Outcome, e.ErrorCode = audit.Failed, end.code
		} else {
			m.Target = end.node
		}
		if err := recordMove(actx, etx, &m, row, e); err != nil {
			return err
		}
		if end.code != "" {
			return actions.Fail(ctx, etx, r.mv.ActionID, end.code, end.note)
		}
		return actions.Succeed(ctx, etx, r.mv.ActionID)
	})
	if err != nil {
		return &stepError{"save the end of the move", err}
	}
	return nil
}
