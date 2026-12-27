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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	// moveLockLimit is how long other locks in Proxmox may keep a move from its last steps: three times what Nebla gives a
	// backup of its own, as one scheduled in Proxmox may take longer.
	moveLockLimit = 6 * time.Hour
	moveTries     = 3
	moveLooks     = 5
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

	mu sync.Mutex
	// warned is when each waiting move was last logged.
	warned map[int64]time.Time
}

func NewMoveServerWorker(o WorkerOptions) *MoveServerWorker {
	o.defaults()
	return &MoveServerWorker{o: o, warned: map[int64]time.Time{}}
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
}

// moveSeen is the VM as last seen.
type moveSeen struct {
	node    string
	running bool
	cfg     map[string]string
}

func (v moveSeen) lock() string { return v.cfg["lock"] }

// errVMGone means no node has the VM any more.
var errVMGone = errors.New("the VM no longer exists in Proxmox")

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
		err := contract{job: job.JobRow, name: "move", log: r.log, run: run, fail: r.giveUp}.work(ctx)
		if !r.past() {
			return err
		}
	}
	err = r.after(ctx)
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
	return r.save(ctx, r.mv.Update().SetFailure(cmp.Or(f.detail, f.code)))
}

func (r *moveRun) save(ctx context.Context, u *ent.ServerMoveUpdateOne) error {
	m, err := u.Save(ctx)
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
	r.w.mu.Lock()
	last := r.w.warned[r.mv.ID]
	due := time.Since(last) >= moveWarnEvery
	if due {
		r.w.warned[r.mv.ID] = time.Now()
	}
	r.w.mu.Unlock()
	if due {
		r.log.Warn("move is waiting", "step", r.mv.Step, "err", why)
	}
	if err := r.setWaiting(ctx, why.Error()); err != nil && ctx.Err() == nil {
		r.log.Error("save the move's note", "err", err)
	}
}

func (r *moveRun) setWaiting(ctx context.Context, why string) error {
	if r.note() != "" || r.mv.Note == waitingNote+why {
		return nil
	}
	return r.save(ctx, r.mv.Update().SetNote(waitingNote+why))
}

func (r *moveRun) setStatus(ctx context.Context, st server.Status) error {
	if r.row.Status == st {
		return nil
	}
	row, err := r.o.Ent.Server.UpdateOneID(r.row.ID).SetStatus(st).Save(ctx)
	if err != nil {
		return err
	}
	r.row = row
	return nil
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

// look finds the VM and reads it where it is. Proxmox may list a VM that just changed nodes on the old one or not at all,
// so only what the node itself confirms counts. With gone set, a VM still on the source is looked at again as well.
func (r *moveRun) look(ctx context.Context, gone bool) error {
	if err := r.connect(ctx); err != nil {
		return err
	}
	vmid, seen := *r.row.Vmid, false
	for i := range moveLooks {
		if i > 0 {
			if err := r.pause(ctx); err != nil {
				return err
			}
		}
		v, err := OwnedVM(ctx, r.pc, r.row.ID, vmid)
		if errors.Is(err, ErrMissing) {
			continue
		}
		if err != nil {
			return &stepError{"find vm", err}
		}
		if v.Status == "unknown" {
			return transient("%s is not online", v.Node)
		}
		cfg, err := r.pc.CurrentConfig(ctx, v.Node, vmid)
		if errors.Is(err, pve.ErrNotFound) {
			continue
		}
		if err != nil {
			return &stepError{"read vm config", err}
		}
		power, _, err := r.pc.PowerAndHA(ctx, v.Node, vmid)
		if errors.Is(err, pve.ErrNotFound) {
			continue
		}
		if err != nil {
			return &stepError{"read vm power state", err}
		}
		r.vm, seen = moveSeen{v.Node, power == "running", cfg}, true
		if !gone || v.Node != r.mv.Source {
			return nil
		}
	}
	if seen {
		return nil
	}
	return r.confirmGone(ctx)
}

// confirmGone returns errVMGone once both nodes are online and neither has the VM.
func (r *moveRun) confirmGone(ctx context.Context) error {
	nodes, err := r.pc.Nodes(ctx)
	if err != nil {
		return &stepError{"list nodes", err}
	}
	for _, name := range []string{r.mv.Source, r.mv.Target} {
		if !slices.ContainsFunc(nodes, func(n pve.Node) bool { return n.Name == name && n.Status == "online" }) {
			return transient("vm %d isn't listed and %s is not online", *r.row.Vmid, name)
		}
		_, err := r.pc.CurrentConfig(ctx, name, *r.row.Vmid)
		if err == nil {
			return transient("vm %d isn't listed as this server's, but %s has it", *r.row.Vmid, name)
		}
		if !errors.Is(err, pve.ErrNotFound) {
			return &stepError{"read vm config", err}
		}
	}
	return errVMGone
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
	if l := r.vm.lock(); l != "" {
		if err := r.setWaiting(ctx, "Proxmox has locked its VM: "+l); err != nil {
			return err
		}
		return river.JobSnooze(moveLockWait)
	}
	if r.mv.Step < moveShutdown {
		if err := r.shutdown(ctx); err != nil {
			return err
		}
	}
	if r.mv.Step < moveISOOut {
		if err := r.isoOut(ctx); err != nil {
			return err
		}
	}
	return r.prepare(ctx)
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
				if first && refused(err) {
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

// waitPower waits up to limit for the VM to run or to be off, and reports whether it is.
func (r *moveRun) waitPower(ctx context.Context, running bool, limit time.Duration) (bool, error) {
	for deadline := time.Now().Add(limit); ; {
		p, _, err := r.pc.PowerAndHA(ctx, r.vm.node, *r.row.Vmid)
		if err != nil {
			return false, &stepError{"read vm power state", err}
		}
		if r.vm.running = p == "running"; r.vm.running == running {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		if err := r.pause(ctx); err != nil {
			return false, err
		}
	}
}

// prepare saves that Proxmox is about to be asked.
func (r *moveRun) prepare(ctx context.Context) error {
	power, _, err := r.pc.PowerAndHA(ctx, r.vm.node, *r.row.Vmid)
	if err != nil {
		return &stepError{"read vm power state", err}
	}
	r.vm.running = power == "running"
	if r.vm.running && r.mv.Mode != servermove.ModeLive {
		return permanent("vm %d was started in Proxmox during the move", *r.row.Vmid)
	}
	r.conntrack = false
	if r.mv.Mode == servermove.ModeLive && r.vm.running {
		if r.conntrack, err = r.bothAtLeast9(ctx); err != nil {
			return err
		}
	}
	had := []string{}
	if r.mv.DiskStorage != "" {
		if had, err = r.volumesThere(ctx); err != nil {
			return err
		}
	}
	if err := r.save(ctx, r.mv.Update().SetTargetHad(had).SetAskedAt(time.Now()).SetNote(r.note())); err != nil {
		return err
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
	if err := r.done(ctx, moveAsked, r.mv.Update().SetUpid(string(up)).SetFailure("")); err != nil {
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
	if err != nil && !snoozed(err) {
		return r.orLanded(ctx, err)
	}
	if adopted || err != nil {
		return err
	}
	// The VM is read after its tasks, so a lock seen now belongs to no running move.
	err = r.look(ctx, false)
	if errors.Is(err, errVMGone) {
		return r.settleGone(ctx)
	}
	if err != nil {
		return err
	}
	switch l := r.vm.lock(); {
	case r.vm.node != r.mv.Source:
		return r.landed(ctx, "")
	case l == "migrate":
		return r.failed(ctx, "The move stopped in Proxmox without an answer")
	case l != "":
		if err := r.setWaiting(ctx, "Proxmox has locked its VM: "+l); err != nil {
			return err
		}
		return river.JobSnooze(moveLockWait)
	case time.Since(*r.mv.AskedAt) < moveAskAgain:
		return river.JobSnooze(moveRetry)
	}
	if err := r.prepare(ctx); err != nil {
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
	if err != nil {
		return false, &stepError{"list tasks of " + r.mv.Source, err}
	}
	if !ok {
		return false, nil
	}
	return true, r.follow(ctx, up)
}

// poll looks once whether the task has ended.
func (r *moveRun) poll(ctx context.Context) error {
	if err := r.connect(ctx); err != nil {
		return err
	}
	st, err := r.pc.TaskState(ctx, upidNode(*r.mv.Upid), pve.UPID(*r.mv.Upid))
	var pe *pve.Error
	switch {
	case err != nil && refused(err) && !(errors.As(err, &pe) && pe.Status == http.StatusForbidden):
		return r.ended(ctx, "Proxmox no longer knows the task of this move", false)
	case err != nil:
		return r.orLanded(ctx, &stepError{"read the task", err})
	case st.Running:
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

// orLanded goes on without the source's answer when the VM is safely on another node, else it returns err.
func (r *moveRun) orLanded(ctx context.Context, err error) error {
	if r.look(ctx, false) != nil || r.vm.node == r.mv.Source || r.vm.lock() != "" {
		return err
	}
	return r.landed(ctx, r.mv.Failure)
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
	return r.undo(ctx)
}

// left saves that the VM is on another node than its source, with the ISO to write there.
func (r *moveRun) left(ctx context.Context, trouble string) error {
	u := r.mv.Update().SetFailure("")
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
