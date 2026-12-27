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
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/riverqueue/river"
)

// KindMoveServer is the move job and the action's command.
const KindMoveServer = "move_server"

const (
	moveTimeout = 15 * time.Minute
	// A guest gets shutdownTimeout to shut down, and is watched for shutdownGrace after that in case it still does.
	shutdownTimeout = 3 * time.Minute
	shutdownGrace   = 5 * time.Minute
	moveSendTimeout = 30 * time.Second
	moveRetry       = 5 * time.Second
	moveLockWait    = 10 * time.Second
	movePollFast    = 2 * time.Second
	movePollSlow    = 10 * time.Second
	moveSaveTimeout = 10 * time.Second
	// moveAskAgain is how long a request without an answer gets to show up as a task, counted from before it was sent.
	moveAskAgain  = moveSendTimeout + 15*time.Second
	moveWarnEvery = time.Minute
	// moveOffLockLimit is how long a lock may delay the migration of a server that Nebla shut down. Snapshots are done
	// by then; for anything longer it is better to have the server back.
	moveOffLockLimit = 5 * time.Minute
	// moveStartLockLimit is how long locks may delay the start of a server that Nebla shut down. A backup doesn't delay it,
	// so a longer one was most likely left behind, and somebody has to know that the server is off.
	moveStartLockLimit = 30 * time.Minute
	// moveISOLockLimit is how long locks may keep the CD drive waiting when no start is due. Its owner can do nothing with
	// the server meanwhile, and the reconciler attaches the ISO later.
	moveISOLockLimit = 5 * time.Minute
	// moveGoneAfter is how long a node must have been missing from the cluster's list before it counts as removed. The list
	// can lack one for a moment, as while a node is added again.
	moveGoneAfter = 5 * time.Minute
	// moveStuckAfter is how long a VM must have been locked for a migration without a task before that counts as left behind:
	// Proxmox can list a new task late.
	moveStuckAfter = 30 * time.Second
	moveTries      = 3
	moveLooks      = 5
	// waitingNote starts a note that only says what a running move waits for.
	waitingNote = "Waiting: "
)

// The steps of a move, saved when done.
const (
	moveReserved = 1 + iota
	moveShutdown
	moveISOOut
	moveAsked
	moveMoved
	moveISOIn
	moveStarted
)

// MoveServerArgs is the move_server job; what to do is in the action's server_moves row.
type MoveServerArgs struct {
	ServerID int64 `json:"server_id"`
	ActionID int64 `json:"action_id"`
}

func (MoveServerArgs) Kind() string { return KindMoveServer }

// InsertOpts leaves room for panel restarts during a long copy; what may fail the move is counted by the contract.
func (MoveServerArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1000} }

// MoveServerWorker moves one server. Until Proxmox has been asked, a failure gives up after the usual attempts. After that
// it never gives up: it looks where the VM is until it knows.
type MoveServerWorker struct {
	river.WorkerDefaults[MoveServerArgs]
	o                               WorkerOptions
	afterStep                       func(step int)
	afterAsked, afterPost, afterISO func()
}

func NewMoveServerWorker(o WorkerOptions) *MoveServerWorker {
	o.defaults()
	return &MoveServerWorker{o: o}
}

func (*MoveServerWorker) Timeout(*river.Job[MoveServerArgs]) time.Duration { return moveTimeout }

// moveRun is one attempt's state.
type moveRun struct {
	w   *MoveServerWorker
	o   *WorkerOptions
	log *slog.Logger
	pc  pve.Client
	row *ent.Server
	mv  *ent.ServerMove
	vm  moveSeen
	// fresh is set when this attempt saved asked_at and hasn't asked yet; conntrack is whether to hand over connections.
	fresh, conntrack bool
	// lockSince is the wait for a lock that ended in this attempt. It goes on if the attempt finds the next lock.
	lockSince *time.Time
	// silent is the node that kept the last look from finding the VM.
	silent string
	// removed says which of the move's nodes the last look found removed from the cluster.
	removed string
	// over is set when the move turns out to be finished: another run settled it, and this one may write nothing more.
	over bool
}

// errMoveOver stops a run whose move is finished.
var errMoveOver = errors.New("the move is already finished")

func (w *MoveServerWorker) Work(ctx context.Context, job *river.Job[MoveServerArgs]) error {
	// Held for the whole attempt, like a power job's: nothing else may start or stop the server meanwhile.
	unlock, ok, err := db.TryAdvisoryLock(ctx, w.o.BootLocks, "rescue-server", strconv.FormatInt(job.Args.ServerID, 10))
	if err != nil {
		return err
	}
	if !ok {
		return river.JobSnooze(3 * time.Second)
	}
	defer unlock()
	act, row, ret, stop := w.o.begin(ctx, job.Args.ActionID, job.Args.ServerID)
	if stop {
		return ret
	}
	mv, err := w.o.Ent.ServerMove.Query().Where(servermove.ActionID(act.ID)).Only(ctx)
	if err != nil {
		return err
	}
	if mv.FinishedAt != nil {
		return nil
	}
	r := &moveRun{w: w, o: &w.o, log: actionLog(w.o.Logger, act, row.ID), row: row, mv: mv}
	if !r.past() {
		run := r.before
		if act.Finished != nil {
			run = func(context.Context) error { return permanent("its action ended before the move did") }
		}
		try := func(ctx context.Context) error {
			err := run(ctx)
			if r.over {
				return river.JobSnooze(moveRetry)
			}
			return err
		}
		err := contract{job: job.JobRow, name: "move", log: r.log, run: try, fail: r.giveUp}.work(ctx)
		if r.over {
			return river.JobSnooze(moveRetry)
		}
		if !r.past() {
			return err
		}
	}
	err = r.after(ctx)
	if r.over {
		// The next run finds nothing left to do, or a server that was deleted.
		return river.JobSnooze(moveRetry)
	}
	if err == nil || snoozed(err) {
		return err
	}
	// Nothing here may end the job: the server could be on either node.
	r.waiting(ctx, err)
	return river.JobSnooze(moveRetry)
}

// past reports a move that no longer ends by running out of attempts.
func (r *moveRun) past() bool {
	return r.mv.AskedAt != nil || r.mv.Failure != "" || r.mv.Step >= moveMoved
}

// giveUp saves why the move is undone; undo does the rest.
func (r *moveRun) giveUp(ctx context.Context, f failure) error {
	err := r.save(ctx, r.mv.Update().SetFailure(cmp.Or(f.detail, f.code)))
	if r.over {
		return nil
	}
	return err
}

// save writes to the move while it is open. A run that lost its lock may come here after another one settled the move.
func (r *moveRun) save(ctx context.Context, u *ent.ServerMoveUpdateOne) error {
	m, err := u.Where(servermove.FinishedAtIsNil()).Save(ctx)
	if ent.IsNotFound(err) {
		r.over = true
		return errMoveOver
	}
	if err != nil {
		return err
	}
	r.mv = m
	return nil
}

// done saves step with what else u sets. Whatever it waited for is over.
func (r *moveRun) done(ctx context.Context, step int, u *ent.ServerMoveUpdateOne) error {
	if err := r.save(ctx, u.SetStep(step).SetNote(r.note())); err != nil {
		return err
	}
	if err := actions.Progress(ctx, r.o.Ent, r.mv.ActionID, step*100/(moveStarted+1)); err != nil {
		return err
	}
	if r.w.afterStep != nil {
		r.w.afterStep(step)
	}
	return ctx.Err()
}

// note is the move's note unless it only says what it waits for.
func (r *moveRun) note() string {
	if strings.HasPrefix(r.mv.Note, waitingNote) {
		return ""
	}
	return r.mv.Note
}

// waiting shows admins why the move takes long, and logs it once in a while.
func (r *moveRun) waiting(ctx context.Context, why error) {
	if at := r.mv.ShutdownSentAt; r.silent != "" && at != nil && r.row.Status == server.StatusOff && time.Since(*at) >= moveStartLockLimit {
		// Nothing can be done until then, but somebody has to know.
		why = fmt.Errorf("the server is off because of this move, and %s doesn't answer. The move goes on when it does: %w", r.silent, why)
	}
	if r.o.WaitLog.due(r.mv.ID) {
		r.log.Warn("move is waiting", "step", r.mv.Step, "err", why)
	}
	if err := r.setWaiting(ctx, why.Error()); err != nil && ctx.Err() == nil && !r.over {
		r.log.Error("save the move's note", "err", err)
	}
}

func (r *moveRun) setWaiting(ctx context.Context, why string) error {
	if r.note() != "" || r.mv.Note == waitingNote+why {
		return nil
	}
	return r.save(ctx, r.mv.Update().SetNote(waitingNote+why))
}

// setStatus writes the server's status while the move is open; after that it belongs to others.
func (r *moveRun) setStatus(ctx context.Context, st server.Status) error {
	if r.row.Status == st {
		return nil
	}
	return db.WithTx(ctx, r.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		// settle takes the same lock, so what is read after it holds until the end.
		row, err := LockServerRow(ctx, etx, r.row.ProjectID, r.row.ID)
		if err != nil {
			return err
		}
		open, err := etx.ServerMove.Query().Where(servermove.ID(r.mv.ID), servermove.FinishedAtIsNil()).Exist(ctx)
		if err != nil {
			return err
		}
		if !open {
			r.over = true
			return errMoveOver
		}
		if row, err = etx.Server.UpdateOne(row).SetStatus(st).Save(ctx); err != nil {
			return err
		}
		r.row = row
		return nil
	})
}

func (r *moveRun) connect(ctx context.Context) error {
	if r.pc != nil {
		return nil
	}
	pc, err := r.o.Catalog.ProxmoxFor(ctx, r.row.LocationID)
	if err != nil {
		return &stepError{"connect to proxmox", err}
	}
	r.pc = pc
	return nil
}

func (r *moveRun) pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(r.o.PollInterval):
		return nil
	}
}

// refused reports an answer that asking again won't change; anything else leaves open what Proxmox did.
func refused(err error) bool {
	var perm *permanentError
	var task *pve.TaskError
	var pe *pve.Error
	switch {
	case errors.As(err, &perm), errors.As(err, &task):
		return true
	case errors.As(err, &pe):
		return pe.Status < 502 && !slices.Contains([]int{http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests}, pe.Status) &&
			!pve.IsTransient(err)
	}
	return false
}

// before does what comes ahead of asking Proxmox. Nothing it leaves behind is lost: undo reverts it.
func (r *moveRun) before(ctx context.Context) error {
	err := r.look(ctx, false)
	if errors.Is(err, errVMGone) {
		return missing("%s", err)
	}
	if err != nil {
		return err
	}
	if r.vm.node != r.mv.Source {
		return r.left(ctx, "")
	}
	if err := r.unlocked(ctx); err != nil {
		return err
	}
	if r.mv.Step < moveShutdown {
		if err := r.shutdown(ctx); err != nil {
			return err
		}
		if r.mv.ShutdownSentAt != nil {
			// That took a while, and a backup may have begun.
			if err := r.reread(ctx); err != nil {
				return err
			}
			if err := r.unlocked(ctx); err != nil {
				return err
			}
		}
	}
	if r.mv.Step < moveISOOut {
		if err := r.isoOut(ctx); err != nil {
			return err
		}
	}
	return r.prepare(ctx)
}

// unlocked snoozes while the VM can't be moved, as for a running action. A server that Nebla shut down doesn't wait long,
// except for a migration, which may take it to another node.
func (r *moveRun) unlocked(ctx context.Context) error {
	why := r.vm.held()
	if why == "" {
		return r.lockGone(ctx)
	}
	stuck, err := r.migrating(ctx)
	if err != nil {
		return err
	}
	if stuck {
		return permanent("A migration of its VM stopped in Proxmox without finishing")
	}
	if r.vm.blind != "" {
		return permanent("%s", join(why, r.vm.blind))
	}
	if r.mv.ShutdownSentAt == nil {
		if err := r.setWaiting(ctx, why); err != nil {
			return err
		}
		return river.JobSnooze(moveLockWait)
	}
	if _, err := r.heldUp(ctx, why, moveOffLockLimit); err != nil {
		return err
	}
	return permanent("It couldn't be moved within %s of its shutdown. %s", moveOffLockLimit, why)
}

// shutdown asks the guest of a restart move to shut down; it never pulls the plug.
func (r *moveRun) shutdown(ctx context.Context) error {
	if r.mv.Mode == servermove.ModeRestart {
		if r.vm.running {
			first := r.mv.ShutdownSentAt == nil
			// Saved first: from here on the server may go off because of Nebla, at any later moment.
			if err := r.save(ctx, r.mv.Update().SetShutdownSentAt(time.Now())); err != nil {
				return err
			}
			if err := r.setStatus(ctx, server.StatusStopping); err != nil {
				return err
			}
			if _, err := r.pc.Shutdown(ctx, r.vm.node, *r.row.Vmid, r.o.ShutdownTimeout); err != nil {
				if first && (refused(err) || foundLocked(err)) {
					// No shutdown is under way, so Nebla isn't why the server goes off later.
					if err := r.setStatus(ctx, server.StatusRunning); err != nil {
						return err
					}
					if err := r.save(ctx, r.mv.Update().ClearShutdownSentAt()); err != nil {
						return err
					}
				}
				return &stepError{"shut down", err}
			}
			// The state decides, not the task: a guest may ignore ACPI or take its time.
			off, err := r.waitPower(ctx, false, r.o.ShutdownTimeout)
			if err != nil {
				return err
			}
			if !off {
				return timedOut("vm %d did not shut down within %s", *r.row.Vmid, r.o.ShutdownTimeout)
			}
		}
		if err := r.setStatus(ctx, server.StatusOff); err != nil {
			return err
		}
	}
	return r.done(ctx, moveShutdown, r.mv.Update())
}

// prepare saves that Proxmox is about to be asked.
func (r *moveRun) prepare(ctx context.Context) error {
	act, err := r.o.Ent.Action.Get(ctx, r.mv.ActionID)
	if err != nil {
		return err
	}
	if act.Finished != nil {
		return permanent("its action ended before the move did")
	}
	if err := r.readPower(ctx); err != nil {
		return err
	}
	if r.vm.running && r.mv.Mode != servermove.ModeLive {
		return permanent("vm %d was started in Proxmox during the move", *r.row.Vmid)
	}
	if r.vm.idle {
		// Proxmox takes it for running and would refuse.
		return r.unlocked(ctx)
	}
	r.conntrack = false
	if r.mv.Mode == servermove.ModeLive && r.vm.running {
		if r.conntrack, err = r.bothAtLeast9(ctx); err != nil {
			return err
		}
	}
	u := r.mv.Update().SetAskedAt(time.Now()).SetNote(r.note())
	if at := r.mv.AskedAt; at != nil {
		// The first request may have left something there, so what was there before it stands.
		u.Where(servermove.AskedAt(*at))
	} else {
		had := []string{}
		if r.mv.DiskStorage != "" {
			if had, err = r.volumesThere(ctx); err != nil {
				return err
			}
		}
		u.SetTargetHad(had).Where(servermove.AskedAtIsNil())
	}
	if err := r.save(ctx, u); err != nil {
		if !r.over {
			return err
		}
		now, gerr := r.o.Ent.ServerMove.Get(ctx, r.mv.ID)
		if gerr != nil || now.FinishedAt != nil {
			return err
		}
		// Another run asks at this moment. This one only follows.
		r.mv, r.over = now, false
		return river.JobSnooze(moveRetry)
	}
	r.fresh = true
	if r.w.afterAsked != nil {
		r.w.afterAsked()
	}
	return nil
}

// volumesThere are the VM's volumes on the target's storage.
func (r *moveRun) volumesThere(ctx context.Context) ([]string, error) {
	items, err := r.pc.StorageContent(ctx, r.mv.Target, r.mv.DiskStorage, *r.row.Vmid)
	if err != nil {
		return nil, &stepError{"list volumes on " + r.mv.Target, err}
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Volid
	}
	return out, nil
}

// after goes on from what was saved until the move is settled.
func (r *moveRun) after(ctx context.Context) error {
	switch {
	case r.mv.Failure != "":
		return r.undo(ctx)
	case r.mv.Step >= moveMoved:
		return r.land(ctx)
	case r.fresh:
		return r.send(ctx)
	case r.mv.Upid == nil:
		return r.recover(ctx)
	}
	return r.poll(ctx)
}

// send asks Proxmox to migrate the VM.
func (r *moveRun) send(ctx context.Context) error {
	r.fresh = false
	if err := ctx.Err(); err != nil {
		return err
	}
	p := pve.MigrateParams{Target: r.mv.Target, TargetStorage: r.mv.DiskStorage, Online: r.mv.Mode == servermove.ModeLive && r.vm.running,
		ConntrackState: r.conntrack}
	// A panel that is stopping still waits for the answer.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveSendTimeout)
	defer cancel()
	up, err := r.pc.Migrate(sctx, r.mv.Source, *r.row.Vmid, p)
	if refused(err) {
		return r.failed(ctx, "Proxmox refused the move: "+err.Error())
	}
	if err != nil {
		return &stepError{"ask proxmox to move", err}
	}
	if r.w.afterPost != nil {
		r.w.afterPost()
	}
	return r.follow(ctx, up)
}

// bothAtLeast9 reports whether both nodes can hand over open connections.
func (r *moveRun) bothAtLeast9(ctx context.Context) (bool, error) {
	for _, n := range []string{r.mv.Source, r.mv.Target} {
		v, err := r.pc.NodeVersion(ctx, n)
		if err != nil {
			return false, &stepError{"read the version of " + n, err}
		}
		if !pve.AtLeast(v, 9, 0) {
			return false, nil
		}
	}
	return true, nil
}

// follow saves the task and polls it from the next run on. A panel that is stopping still saves it.
func (r *moveRun) follow(ctx context.Context, up pve.UPID) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveSaveTimeout)
	defer cancel()
	if err := r.done(ctx, moveAsked, r.mv.Update().SetUpid(string(up)).SetFailure("").ClearMigrateIdleSince().ClearLockWaitSince()); err != nil {
		return err
	}
	return r.snoozePoll()
}

func (r *moveRun) snoozePoll() error {
	if r.mv.AskedAt != nil && time.Since(*r.mv.AskedAt) < time.Minute {
		return river.JobSnooze(movePollFast)
	}
	return river.JobSnooze(movePollSlow)
}

// recover finds out what became of a request whose answer was lost; it asks again only when nothing came of it.
func (r *moveRun) recover(ctx context.Context) error {
	adopted, err := r.adopt(ctx)
	if adopted || snoozed(err) {
		return err
	}
	if err != nil {
		over, werr := r.sourceSilent(ctx, err)
		if !over {
			return werr
		}
		return r.failed(ctx, "It isn't known whether Proxmox began the move: "+err.Error())
	}
	err = r.look(ctx, false)
	if errors.Is(err, errVMGone) {
		return r.settleGone(ctx)
	}
	if err != nil {
		return err
	}
	switch {
	case r.vm.node != r.mv.Source:
		return r.landed(ctx, "")
	case r.vm.held() == "" && time.Since(*r.mv.AskedAt) < moveAskAgain:
		return river.JobSnooze(moveRetry)
	}
	err = r.unlocked(ctx)
	if err == nil {
		err = r.prepare(ctx)
	}
	if err != nil {
		if refused(err) {
			return r.failed(ctx, err.Error())
		}
		return err
	}
	return r.send(ctx)
}

// adopt follows a migration of the VM that Proxmox is still running.
func (r *moveRun) adopt(ctx context.Context) (bool, error) {
	if err := r.connect(ctx); err != nil {
		return false, err
	}
	up, ok, err := r.pc.ActiveMigration(ctx, r.mv.Source, *r.row.Vmid)
	if err != nil && r.sourceGone(ctx) {
		return false, nil
	}
	if err != nil {
		return false, &stepError{"list tasks of " + r.mv.Source, err}
	}
	if !ok {
		return false, nil
	}
	if err := r.sourceAnswered(ctx); err != nil {
		return false, err
	}
	return true, r.follow(ctx, up)
}

// task reads the move's own task. forgotten means that Proxmox no longer knows it, so it has ended.
func (r *moveRun) task(ctx context.Context) (st pve.TaskState, forgotten bool, err error) {
	st, err = r.pc.TaskState(ctx, upidNode(*r.mv.Upid), pve.UPID(*r.mv.Upid))
	if err == nil {
		return st, false, nil
	}
	var pe *pve.Error
	if refused(err) && !(errors.As(err, &pe) && pe.Status == http.StatusForbidden) {
		return st, true, nil
	}
	if r.sourceGone(ctx) {
		// It ran there.
		return st, true, nil
	}
	return st, false, &stepError{"read the task", err}
}

// poll looks once whether the task has ended.
func (r *moveRun) poll(ctx context.Context) error {
	if err := r.connect(ctx); err != nil {
		return err
	}
	st, forgotten, err := r.task(ctx)
	if err != nil {
		return r.taskUnread(ctx, err)
	}
	if r.mv.LockWaitSince != nil {
		// Should it be unreadable again, that gets its own time.
		if err := r.save(ctx, r.mv.Update().ClearLockWaitSince()); err != nil {
			return err
		}
	}
	switch {
	case forgotten:
		return r.ended(ctx, "Proxmox no longer knows the task of this move", false)
	case st.Running:
		if err := r.sourceAnswered(ctx); err != nil {
			return err
		}
		if r.note() != r.mv.Note {
			if err := r.save(ctx, r.mv.Update().SetNote("")); err != nil {
				return err
			}
		}
		return r.snoozePoll()
	case st.Exit == "OK":
		return r.ended(ctx, "", true)
	}
	return r.ended(ctx, "The move ended in Proxmox with: "+st.Exit, false)
}

// taskUnread looks at the VM when its task can't be read. Proxmox keeps a VM locked for as long as it migrates it, so one
// without that lock isn't being moved, running or not. With it, a task in the list still proves that it is. A server that
// runs can wait, but one that is off can't be started until the move ends, so that takes at most moveStartLockLimit once
// nothing tells.
func (r *moveRun) taskUnread(ctx context.Context, unread error) error {
	if err := r.look(ctx, false); err != nil {
		if errors.Is(err, errVMGone) {
			return r.settleGone(ctx)
		}
		return unread
	}
	if r.vm.node != r.mv.Source && r.vm.lock() == "" {
		return r.landed(ctx, r.mv.Failure)
	}
	// Off its source, a running server's move has happened and only a lock delays it.
	if r.vm.running && (r.vm.node != r.mv.Source || r.vm.lock() == "migrate") {
		// An earlier read that found no lock may have left its mark, which would cut a later wait short.
		if r.vm.lock() == "migrate" && r.mv.LockWaitSince != nil {
			if err := r.save(ctx, r.mv.Update().ClearLockWaitSince()); err != nil {
				return err
			}
		}
		return unread
	}
	if r.vm.lock() != "migrate" {
		// One failed read mustn't lose how the move ended, so a later run reads the task again.
		first := r.mv.LockWaitSince == nil
		if first {
			if err := r.save(ctx, r.mv.Update().SetLockWaitSince(time.Now())); err != nil {
				return err
			}
		}
		// Proxmox may also set the lock a moment after it accepted.
		if first || time.Since(*r.mv.AskedAt) < moveAskAgain {
			return unread
		}
		if err := r.save(ctx, r.mv.Update().ClearLockWaitSince()); err != nil {
			return err
		}
		return r.failed(ctx, "Proxmox no longer moves its VM, and how the move ended isn't known: "+unread.Error())
	}
	// An empty list proves nothing here: the panel may not be allowed to see the task.
	if busy, _ := r.migrationRuns(ctx); busy {
		return r.stillMoving(ctx)
	}
	if err := r.unanswered(ctx, unread); err != nil {
		return err
	}
	return r.failed(ctx, "It isn't known what became of the move: "+unread.Error())
}

// sourceSilent deals with a source that doesn't say what it runs. over means that this has taken too long and the move goes
// on without knowing.
func (r *moveRun) sourceSilent(ctx context.Context, silent error) (over bool, err error) {
	if err := r.look(ctx, false); err != nil {
		if errors.Is(err, errVMGone) {
			return false, r.settleGone(ctx)
		}
		return false, silent
	}
	if r.vm.node != r.mv.Source && r.vm.lock() == "" {
		return false, r.landed(ctx, r.mv.Failure)
	}
	if r.mv.Failure != "" && r.vm.lock() != "migrate" && time.Since(*r.mv.AskedAt) >= moveAskAgain {
		// Proxmox locks a VM for as long as it migrates it, so there is nothing to wait for.
		return true, nil
	}
	err = r.unanswered(ctx, silent)
	return err == nil, err
}

func snoozed(err error) bool {
	var s *river.JobSnoozeError
	return errors.As(err, &s)
}

// ended decides from where the VM is, whatever the task said.
func (r *moveRun) ended(ctx context.Context, trouble string, ok bool) error {
	err := r.look(ctx, ok)
	if errors.Is(err, errVMGone) {
		return r.settleGone(ctx)
	}
	if err != nil {
		return err
	}
	if r.vm.node != r.mv.Source {
		return r.landed(ctx, trouble)
	}
	return r.failed(ctx, cmp.Or(trouble, "Proxmox reported success, but the VM is still on "+r.mv.Source))
}

// failed saves why the move is undone and undoes it.
func (r *moveRun) failed(ctx context.Context, why string) error {
	r.log.Error("move failed", "err", why)
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveSaveTimeout)
	defer cancel()
	if err := r.giveUp(sctx, failure{detail: why}); err != nil {
		return err
	}
	if r.over {
		return errMoveOver
	}
	return r.undo(ctx)
}

// left saves that the VM is on another node than its source, with the ISO to write there.
func (r *moveRun) left(ctx context.Context, trouble string) error {
	// A lock seen on the source says nothing about one here.
	u := r.mv.Update().SetFailure("").ClearMigrateIdleSince().ClearLockWaitSince()
	if r.mv.IsoVolid == nil && r.row.IsoVolid != nil {
		// It left before its drive was emptied.
		shared, err := sharedVolume(ctx, r.pc, r.vm.node, *r.row.IsoVolid)
		if err != nil {
			return err
		}
		if !shared {
			u.SetIsoVolid(*r.row.IsoVolid)
		}
	}
	if r.vm.node != r.mv.Target {
		trouble = join(trouble, fmt.Sprintf("It is on %s, not on %s.", r.vm.node, r.mv.Target))
	}
	r.mv.Note = join(r.note(), trouble)
	return r.done(ctx, moveMoved, u)
}

func (r *moveRun) landed(ctx context.Context, trouble string) error {
	if err := r.left(ctx, trouble); err != nil {
		return err
	}
	return r.land(ctx)
}

// join puts sentences behind each other.
func join(parts ...string) string {
	out := ""
	for _, p := range parts {
		p = strings.TrimSpace(p)
		switch {
		case p == "":
		case out == "":
			out = p
		case strings.HasSuffix(out, "."):
			out += " " + p
		default:
			out += ". " + p
		}
	}
	return out
}
