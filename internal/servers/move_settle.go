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
	stuck := false
	if r.vm.lock() == "migrate" {
		// Proxmox unlocks it as the last thing, so only a lock without a running task stays.
		// An admin may be moving it on already, which runs on the node it is on now.
		on := r.vm.node
		for _, n := range []string{r.mv.Source, on} {
			_, busy, err := r.pc.ActiveMigration(ctx, n, *r.row.Vmid)
			if err != nil {
				return &stepError{"list tasks of " + n, err}
			}
			if busy {
				if err := r.setWaiting(ctx, "Proxmox is still moving its VM"); err != nil {
					return err
				}
				return r.snoozePoll()
			}
		}
		if err := r.look(ctx, false); err != nil {
			return err
		}
		if stuck = r.vm.lock() == "migrate"; stuck && r.vm.node != on {
			return r.snoozePoll()
		}
	}
	// A locked VM's power state isn't trusted: a backup runs a stopped VM paused and stops it again.
	if r.mv.Step < moveISOIn && r.mv.IsoVolid != nil || r.mv.Step < moveStarted && r.mv.ShutdownSentAt != nil {
		if stuck, err = r.waitLock(ctx); err != nil {
			return err
		}
	}
	if r.mv.Step < moveISOIn {
		if err := r.isoIn(ctx, stuck); err != nil {
			return err
		}
	}
	if r.mv.Step < moveStarted {
		if err := r.watchLateShutdown(ctx); err != nil {
			return err
		}
		if r.stoppedByMove() {
			why, err := r.startThere(ctx, stuck)
			if err != nil {
				return err
			}
			if why != "" {
				return r.settle(ctx, moveEnd{node: r.vm.node, status: server.StatusOff, code: actions.CodeMoveNotStarted,
					note: join(why, r.note()), isoPending: r.mv.IsoPending})
			}
		}
		if err := r.done(ctx, moveStarted, r.mv.Update()); err != nil {
			return err
		}
	}
	return r.settle(ctx, moveEnd{node: r.vm.node, status: r.powerStatus(), note: r.note(), isoPending: r.mv.IsoPending})
}

func (r *moveRun) powerStatus() server.Status {
	if r.vm.running {
		return server.StatusRunning
	}
	return server.StatusOff
}

// isoIn writes the ISO to the new node. One that can't be written is left to the normal repair.
func (r *moveRun) isoIn(ctx context.Context, stuck bool) error {
	u, why := r.mv.Update(), ""
	if stuck {
		why = r.lockedNote()
	}
	if r.mv.IsoVolid != nil {
		if !stuck {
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

// stoppedByMove reports a server that is off because Nebla shut it down. One its owner switched off stays off.
func (r *moveRun) stoppedByMove() bool { return !r.vm.running && r.mv.ShutdownSentAt != nil }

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
	return r.setStatus(ctx, server.StatusOff)
}

// startThere starts the server on its new node; why is set when it won't start.
func (r *moveRun) startThere(ctx context.Context, stuck bool) (why string, err error) {
	if stuck {
		return r.offLocked(), nil
	}
	fws, err := firewalls.Effective(ctx, r.o.Ent, r.row.ID)
	if err != nil {
		return "", err
	}
	if len(fws) > 0 {
		if err := settleWait(ctx, FirewallSettle); err != nil {
			return "", err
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
	var locked error
	err = r.tries(ctx, func() error {
		// An earlier try may have worked after all.
		on, err := r.waitPower(ctx, true, 0)
		if err != nil {
			return err
		}
		if on {
			cfg, err := r.pc.CurrentConfig(ctx, r.vm.node, *r.row.Vmid)
			if err == nil && cfg["lock"] != "" {
				// It may only run for a backup.
				locked = fmt.Errorf("VM is locked (%s)", cfg["lock"])
				return transient("%s", locked)
			}
			return err
		}
		up, err := r.pc.Power(ctx, r.vm.node, *r.row.Vmid, pve.PowerStart)
		if err == nil {
			err = r.pc.WaitTask(ctx, r.vm.node, up)
		}
		if foundLocked(err) {
			locked = err
			return transient("%s", err)
		}
		if err != nil {
			return err
		}
		on, err = r.waitPower(ctx, true, startWait)
		if err == nil && !on {
			err = timedOut("vm %d did not start within %s", *r.row.Vmid, startWait)
		}
		return err
	})
	if err == nil {
		return "", nil
	}
	if locked != nil {
		// Something locked it after it was read. That isn't a failed try.
		if err := r.setStatus(ctx, server.StatusOff); err != nil {
			return "", err
		}
		if _, err := r.heldUp(ctx, "Proxmox has locked its VM: "+locked.Error()); err != nil {
			return "", err
		}
		return "It couldn't be started: " + locked.Error(), nil
	}
	if !refused(err) {
		return "", &stepError{"start", err}
	}
	on, perr := r.waitPower(ctx, true, 0)
	if on || perr != nil {
		return "", perr
	}
	return "It couldn't be started: " + err.Error(), nil
}

// undo puts back what the move changed and fails it. The VM is on the source, or turns out not to be.
func (r *moveRun) undo(ctx context.Context) error {
	asked := r.mv.AskedAt != nil
	if asked {
		adopted, err := r.adopt(ctx)
		if err != nil && !snoozed(err) {
			return r.orLanded(ctx, err)
		}
		if adopted || err != nil {
			return err
		}
	}
	// The VM is read after its tasks, so a lock seen now belongs to no running move.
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
	end := moveEnd{node: r.vm.node, code: actions.CodeMoveFailed, note: r.mv.Failure}
	stuck := r.vm.lock() == "migrate"
	if r.mv.IsoVolid != nil || r.mv.ShutdownSentAt != nil {
		if stuck, err = r.waitLock(ctx); err != nil {
			return err
		}
	}
	if r.mv.IsoVolid != nil {
		end.isoPending = stuck
		if !stuck {
			err := r.isoBack(ctx)
			if err != nil && !refused(err) {
				return err
			}
			if err != nil {
				end.isoPending = true
				end.note = join(end.note, "Its ISO couldn't be attached again yet: "+err.Error())
			}
		}
	}
	if stuck {
		end.note = join(end.note, r.lockedNote())
	}
	if r.mv.Mode == servermove.ModeRestart {
		why, err := r.runAgain(ctx, stuck)
		if err != nil {
			return err
		}
		if why != "" {
			end.code, end.note = actions.CodeMoveFailedOff, join(end.note, why)
		}
	}
	if asked {
		end.note = join(end.note, r.leftNote(ctx, r.vm.lock() == "migrate"))
	}
	end.status = r.powerStatus()
	return r.settle(ctx, end)
}

// runAgain leaves a server that Nebla shut down running on its source, also when the guest shuts down late.
func (r *moveRun) runAgain(ctx context.Context, stuck bool) (why string, err error) {
	if err := r.watchLateShutdown(ctx); err != nil {
		return "", err
	}
	switch {
	case !r.stoppedByMove():
		return "", nil
	case stuck:
		return r.offLocked(), nil
	}
	return r.start(ctx)
}

// waitLock snoozes while a lock that Proxmox drops by itself keeps the VM from being changed or started. stuck is set for
// one that stays: a dead migration's, or any that was there for moveLockLimit.
func (r *moveRun) waitLock(ctx context.Context) (stuck bool, err error) {
	switch l := r.vm.lock(); l {
	case "":
		return false, nil
	case "migrate":
		return true, nil
	default:
		return r.heldUp(ctx, "Proxmox has locked its VM: "+l)
	}
}

// heldUp snoozes the move until it was held up for moveLockLimit in all, counted from a saved time.
func (r *moveRun) heldUp(ctx context.Context, why string) (over bool, err error) {
	if r.mv.LockWaitSince == nil {
		if err := r.save(ctx, r.mv.Update().SetLockWaitSince(time.Now())); err != nil {
			return false, err
		}
	}
	if time.Since(*r.mv.LockWaitSince) >= moveLockLimit {
		return true, nil
	}
	if err := r.setWaiting(ctx, why); err != nil {
		return false, err
	}
	return false, river.JobSnooze(moveLockWait)
}

// foundLocked reports a task or request that failed because the VM is locked.
func foundLocked(err error) bool {
	var task *pve.TaskError
	var pe *pve.Error
	return (errors.As(err, &task) || errors.As(err, &pe)) && strings.Contains(err.Error(), "is locked")
}

func (r *moveRun) offLocked() string {
	return "It is off, and can't be started while Proxmox has it locked: " + r.vm.lock()
}

func (r *moveRun) lockedNote() string {
	if l := r.vm.lock(); l != "migrate" {
		return fmt.Sprintf("Proxmox kept its VM locked on %s: %s. Check what holds it.", r.vm.node, l)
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
	r.w.mu.Lock()
	delete(r.w.warned, r.mv.ID)
	r.w.mu.Unlock()
	return nil
}
