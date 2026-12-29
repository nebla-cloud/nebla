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
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/riverqueue/river"
)

const (
	KindPowerServer = "power_server"
	powerWait       = 2 * time.Minute
	powerTimeout    = 5 * time.Minute
	// rebootTimeout is how long a guest gets to honor ACPI before a reboot falls back to reset.
	rebootTimeout = time.Minute
)

// PowerServerArgs is the power_server job; From is the status when it was requested.
type PowerServerArgs struct {
	ServerID int64       `json:"server_id"`
	ActionID int64       `json:"action_id"`
	Op       pve.PowerOp `json:"op"`
	From     string      `json:"from_status"`
}

func (PowerServerArgs) Kind() string                 { return KindPowerServer }
func (PowerServerArgs) InsertOpts() river.InsertOpts { return insertOpts() }

// powerCommand is the action command for each power op.
var powerCommand = map[pve.PowerOp]string{
	pve.PowerStart: "start_server", pve.PowerStop: "stop_server", pve.PowerShutdown: "shutdown_server",
	pve.PowerReboot: "reboot_server", pve.PowerReset: "reset_server",
}

// PowerCommands are the action commands of the power ops.
func PowerCommands() []string { return slices.Collect(maps.Values(powerCommand)) }

// stops reports whether op leaves the VM stopped.
func stops(op pve.PowerOp) bool { return op == pve.PowerStop || op == pve.PowerShutdown }

// Power queues a power op; the job skips Proxmox when the VM is already in the target state.
func (s *Service) Power(ctx context.Context, projectID, id int64, op pve.PowerOp) (actions.Action, error) {
	cmd, ok := powerCommand[op]
	if !ok {
		return actions.Action{}, invalid("unknown power op %q", op)
	}
	return s.queue(ctx, projectID, id, cmd, func(_ *ent.Client, row *ent.Server) (func(int64) river.JobArgs, error) {
		switch {
		case row.Status == StatusMissing:
			return nil, ErrMissing
		case row.Vmid == nil:
			return nil, errNotReady
		}
		from := string(row.Status)
		return func(actionID int64) river.JobArgs {
			return PowerServerArgs{ServerID: id, ActionID: actionID, Op: op, From: from}
		}, nil
	})
}

// PowerServerWorker runs one power op and sets the status Proxmox ends in.
type PowerServerWorker struct {
	river.WorkerDefaults[PowerServerArgs]
	o WorkerOptions
}

func NewPowerServerWorker(o WorkerOptions) *PowerServerWorker {
	o.defaults()
	return &PowerServerWorker{o: o}
}

func (*PowerServerWorker) Timeout(*river.Job[PowerServerArgs]) time.Duration { return powerTimeout }

func (w *PowerServerWorker) Work(ctx context.Context, job *river.Job[PowerServerArgs]) error {
	// Share the transition lock even for reboot fallbacks. A delayed power
	// worker must never issue a start between the two optical updates.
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
	var pc pve.Client
	a := job.Args
	run := func(ctx context.Context) error {
		var err error
		if pc, err = w.o.Catalog.ProxmoxFor(ctx, row.LocationID); err != nil {
			return &stepError{"connect to proxmox", err}
		}
		return w.run(ctx, pc, row, a)
	}
	fail := func(ctx context.Context, f failure) error {
		if pc == nil {
			pc, _ = w.o.Catalog.ProxmoxFor(ctx, row.LocationID)
		}
		st, seen := realStatus(ctx, pc, row.ID, row.Vmid, cmp.Or(a.From, string(row.Status)))
		if err := setPowerStatus(ctx, w.o.Ent, row, st, seen); err != nil {
			return err
		}
		return failAction(ctx, w.o.Ent, a.ActionID, f)
	}
	return contract{job: job.JobRow, name: string(a.Op), finished: act.Finished != nil, log: actionLog(w.o.Logger, act, row.ID),
		run: run, fail: fail}.work(ctx)
}

func (w *PowerServerWorker) run(ctx context.Context, pc pve.Client, row *ent.Server, a PowerServerArgs) error {
	if row.Vmid == nil {
		return missing("server has no VM")
	}
	vmid := *row.Vmid
	v, found, err := findVM(ctx, pc, vmid)
	if err != nil {
		return &stepError{"find vm", err}
	}
	if !found || !OwnedBy(v, row.ID) {
		return missing("vm %d is missing", vmid)
	}
	want, mid := "running", StatusStarting
	if stops(a.Op) {
		want, mid = "stopped", StatusStopping
	}
	if a.Op == pve.PowerStart || stops(a.Op) {
		if err := w.o.Ent.Server.UpdateOneID(row.ID).SetStatus(server.Status(mid)).Exec(ctx); err != nil {
			return err
		}
	}
	if v.Status != want || (a.Op != pve.PowerStart && !stops(a.Op)) {
		if err := w.power(ctx, pc, row, v.Node, vmid, a.Op); err != nil {
			return &stepError{string(a.Op) + " vm", err}
		}
	}
	if err := waitStatus(ctx, pc, vmid, want, w.o.PowerWait, w.o.PollInterval); err != nil {
		return &stepError{string(a.Op) + " vm", err}
	}
	status := StatusRunning
	if want == "stopped" {
		status = StatusOff
	}
	return db.WithTx(ctx, w.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		if err := setPowerStatus(ctx, etx, row, status, true); err != nil {
			return err
		}
		return actions.Succeed(ctx, etx, a.ActionID)
	})
}

// setPowerStatus saves the status a power op ended in, and that the password was used if the installed system was seen running.
func setPowerStatus(ctx context.Context, c *ent.Client, row *ent.Server, status string, seen bool) error {
	u := c.Server.UpdateOneID(row.ID).SetStatus(server.Status(status))
	if seen && status == StatusRunning && BootsInstalled(row) {
		u.SetPasswordBooted(true)
	}
	return u.Exec(ctx)
}

// power runs op and waits for its task; a reboot the guest ignores becomes a reset, or a start if it powered off late.
func (w *PowerServerWorker) power(ctx context.Context, pc pve.Client, row *ent.Server, node string, vmid int, op pve.PowerOp) error {
	send := func(op pve.PowerOp) error {
		if !stops(op) && (row.RescueSession != nil || row.RescueState != rescuemode.Inactive) {
			if err := CheckRescueBoot(ctx, pc, row); err != nil {
				if errors.Is(err, rescuemode.ErrConflict) || errors.Is(err, errMedia) || errors.Is(err, errUnsupported) {
					if e := FlagRescueDrift(ctx, w.o.Ent, row); e != nil {
						return e
					}
					return &permanentError{"rescue_config_conflict", "rescue boot changed"}
				}
				return err
			}
		}
		return w.task(ctx, pc, node, vmid, op)
	}
	err := send(op)
	var te *pve.TaskError
	if op != pve.PowerReboot || !errors.As(err, &te) || !strings.Contains(te.ExitStatus, "powerdown failed") {
		return err
	}
	w.o.Logger.Info("guest ignored the reboot request; resetting the vm", "vmid", vmid)
	err = send(pve.PowerReset)
	if !errors.As(err, &te) || !strings.Contains(te.ExitStatus, "not running") {
		return err
	}
	w.o.Logger.Info("guest powered off after the reboot timeout; starting the vm", "vmid", vmid)
	return send(pve.PowerStart)
}

// task sends op and waits for its task, at most PowerWait.
func (w *PowerServerWorker) task(ctx context.Context, pc pve.Client, node string, vmid int, op pve.PowerOp) error {
	var up pve.UPID
	var err error
	if op == pve.PowerReboot {
		up, err = pc.Reboot(ctx, node, vmid, rebootTimeout)
	} else {
		up, err = pc.Power(ctx, node, vmid, op)
	}
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, w.o.PowerWait)
	defer cancel()
	err = pc.WaitTask(wctx, node, up)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return timedOut("%s did not finish within %s", op, w.o.PowerWait)
	}
	return err
}
