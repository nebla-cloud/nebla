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
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	m "github.com/nebla-cloud/nebla/internal/ent/rescuemedia"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/pve"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type RescueWorker struct {
	river.WorkerDefaults[RescueArgs]
	o WorkerOptions
}

func NewRescueWorker(o WorkerOptions) *RescueWorker {
	o.defaults()
	return &RescueWorker{o: o}
}

func (*RescueWorker) Timeout(*river.Job[RescueArgs]) time.Duration { return 30 * time.Minute }

type rescueRun struct {
	o     WorkerOptions
	row   *ent.Server
	pc    pve.Client
	j     *rm.Session
	enter bool
	power string
}

var (
	errUnsupported = errors.New("unsupported rescue configuration")
	errShutdown    = errors.New("guest did not shut down")
	errUnsettled   = errors.New("unsettled rescue power request")
	errSuperseded  = errors.New("rescue action superseded")
)

func (w *RescueWorker) Work(ctx context.Context, job *river.Job[RescueArgs]) error {
	a := job.Args
	unlock, ok, err := db.TryAdvisoryLock(ctx, w.o.BootLocks, "rescue-server", strconv.FormatInt(a.ServerID, 10))
	if err != nil {
		return err
	}
	if !ok {
		return river.JobSnooze(3 * time.Second)
	}
	defer unlock()
	act, row, ret, stop := w.o.begin(ctx, a.ActionID, a.ServerID)
	if stop {
		return ret
	}
	j := row.RescueSession
	if act.Finished != nil || j == nil || j.ID != a.SessionID || j.ActionID != a.ActionID {
		return nil
	}
	r := rescueRun{o: w.o, row: row, j: j, enter: act.Command == rm.Enter}
	if job.Attempt < j.Attempt {
		return errSuperseded
	}
	if job.Attempt != j.Attempt {
		if err := r.update(ctx, func(c *ent.Client, row *ent.Server) error {
			j.Attempt = job.Attempt
			return c.Server.UpdateOneID(row.ID).SetRescueSession(j).Exec(ctx)
		}); err != nil {
			return err
		}
	}
	w.o.Logger.Info("rescue mode action", "server_id", row.ID, "action_id", act.ID, "command", act.Command, "force_stop", j.Force)
	r.pc, err = w.o.Catalog.ProxmoxFor(ctx, row.LocationID)
	if err == nil {
		err = r.run(ctx)
	}
	var snooze *rivertype.JobSnoozeError
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.As(err, &snooze) {
		return err
	}
	if errors.Is(err, errSuperseded) {
		return err
	}
	if err != nil && job.Attempt < MaxAttempts && (retryable(err) || errors.Is(err, context.DeadlineExceeded)) {
		return errors.New("retrying rescue operation")
	}
	return r.finish(ctx, err)
}

// Lock the server before the action, matching the orphan reconciler.
func (r *rescueRun) update(ctx context.Context, fn func(*ent.Client, *ent.Server) error) error {
	return db.WithTx(ctx, r.o.SQL, func(_ *sql.Tx, c *ent.Client) error {
		row, err := LockServerRow(ctx, c, r.row.ProjectID, r.row.ID)
		if err != nil {
			return err
		}
		j := row.RescueSession
		if j == nil || j.Attempt != r.j.Attempt || j.ID != r.j.ID || j.ActionID != r.j.ActionID || row.RescueState != r.row.RescueState {
			return errSuperseded
		}
		running, err := c.Action.Query().Where(action.ID(j.ActionID), action.StatusEQ(action.StatusRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if !running {
			return errSuperseded
		}
		return fn(c, row)
	})
}

func (r *rescueRun) save(ctx context.Context) error {
	return r.update(ctx, func(c *ent.Client, row *ent.Server) error {
		u := c.Server.UpdateOneID(row.ID).SetRescueSession(r.j)
		// The last start used the original boot configuration, so the installed system booted.
		if r.j.Step == "started" && r.j.Original != nil && maps.Equal(r.j.Before, r.j.Original) {
			u.SetPasswordBooted(true)
		}
		return u.Exec(ctx)
	})
}

func (r *rescueRun) finish(ctx context.Context, cause error) error {
	j := r.j
	state := rm.Recovery
	code := "rescue_recovery_required"
	switch {
	case cause == nil:
		state = rm.Inactive
		if r.enter {
			state = rm.Active
			now := time.Now().UTC()
			j.EnteredAt = &now
		}
	case errors.Is(cause, rm.ErrConflict):
		code = "rescue_config_conflict"
	case errors.Is(cause, errUnsupported):
		code = "rescue_unsupported"
	case errors.Is(cause, errMedia):
		code = "rescue_media_unavailable"
	case errors.Is(cause, errShutdown):
		code = actions.CodeShutdownTimeout
	}
	if cause != nil {
		j.ErrorCode = code
		if r.enter && j.Intent == "" && (j.Step == "" || j.Step == "prepared") {
			state = rm.Inactive
		}
		if !r.enter && errors.Is(cause, errShutdown) && j.EnteredAt != nil {
			state = rm.Active
		}
		if !r.enter && j.Step == "normal" && j.Intent == "" && r.power == "stopped" && !errors.Is(cause, rm.ErrConflict) && !errors.Is(cause, errUnsupported) {
			state = rm.Inactive
		}
	}
	return r.update(ctx, func(c *ent.Client, row *ent.Server) error {
		u := c.Server.UpdateOneID(row.ID).SetRescueState(state)
		if r.power == "running" {
			u.SetStatus(server.StatusRunning)
			// Out of rescue mode, what runs is the installed system.
			if state == rm.Inactive {
				u.SetPasswordBooted(true)
			}
		} else if r.power == "stopped" {
			u.SetStatus(server.StatusOff)
		}
		if state == rm.Inactive {
			if j.Seed != "" {
				if _, err := c.RescueMedia.Update().Where(m.LocationID(row.LocationID), m.Volid(j.Seed), m.State("seed")).SetState("cleanup").Save(ctx); err != nil {
					return err
				}
			}
			u.ClearRescueSession()
		} else {
			u.SetRescueSession(j)
		}
		if err := u.Exec(ctx); err != nil {
			return err
		}
		if cause != nil {
			return actions.Fail(ctx, c, j.ActionID, code, actions.Message(map[bool]string{true: rm.Enter, false: rm.Exit}[r.enter], code))
		}
		return actions.Succeed(ctx, c, j.ActionID)
	})
}

func rescueConfig(ctx context.Context, pc pve.Client, row *ent.Server, j *rm.Session) (map[string]string, string, error) {
	if row.Vmid == nil || *row.Vmid != j.VMID || row.Node != j.Node {
		return nil, "", rm.ErrConflict
	}
	v, err := OwnedVM(ctx, pc, row.ID, j.VMID)
	if err != nil {
		return nil, "", err
	}
	if v.Status == "unknown" {
		return nil, "", transient("rescue node status unavailable")
	}
	if v.Template || v.Node != j.Node || (v.Status != "running" && v.Status != "stopped") {
		return nil, "", rm.ErrConflict
	}
	// The cluster inventory can lag a completed task. Read live power on the owning node.
	power, ha, err := pc.PowerAndHA(ctx, j.Node, j.VMID)
	if err != nil {
		return nil, "", err
	}
	if power != "running" && power != "stopped" {
		return nil, "", transient("rescue power state unavailable")
	}
	if ha {
		return nil, "", errUnsupported
	}
	cfg, err := pc.Config(ctx, j.Node, j.VMID)
	if err != nil {
		return nil, "", err
	}
	cur, err := pc.CurrentConfig(ctx, j.Node, j.VMID)
	if err != nil {
		return nil, "", err
	}
	pending, err := pc.Pending(ctx, j.Node, j.VMID)
	if err != nil {
		return nil, "", err
	}
	for _, item := range pending {
		if item.Pending != "" || item.Delete != 0 {
			return nil, "", rm.ErrConflict
		}
	}
	if cfg["args"] != "" || cfg["hookscript"] != "" || cfg["vmstate"] != "" {
		return nil, "", errUnsupported
	}
	if cfg["digest"] == "" || cfg["lock"] != "" || !maps.Equal(cfg, cur) || !hasTag(cfg["tags"], ServerTag(row.ID)) || !hasTag(cfg["tags"], TagNebla) {
		return nil, "", rm.ErrConflict
	}
	return cfg, power, nil
}

func (r *rescueRun) read(ctx context.Context) (map[string]string, error) {
	cfg, status, err := rescueConfig(ctx, r.pc, r.row, r.j)
	if err == nil {
		r.power = status
	}
	return cfg, err
}

// Validate the live VM as well as the panel allocation. Do not accept an
// external boot override or a physical device in place of the installed disk.
func checkRescueHardware(cfg map[string]string, row *ent.Server) error {
	ram, err := strconv.Atoi(cfg["memory"])
	if err != nil || ram < rescueImage.MinRAM || row.MemoryMB < rescueImage.MinRAM {
		return errUnsupported
	}
	if bios := cfg["bios"]; bios != "" && bios != "seabios" {
		return errUnsupported
	}
	if machine := cfg["machine"]; machine != "" && machine != "pc" && !strings.HasPrefix(machine, "pc-i440fx-") {
		return errUnsupported
	}
	if arch := cfg["arch"]; arch != "" && arch != "x86_64" {
		return errUnsupported
	}
	if _, ok := cfg["sata0"]; ok {
		return errUnsupported
	}
	if _, ok := cfg["sata1"]; ok {
		return errUnsupported
	}
	disk := catalog.BootDisk(cfg)
	drive, _, _ := strings.Cut(cfg[disk], ",")
	storage, volume, ok := strings.Cut(strings.TrimPrefix(drive, "file="), ":")
	if disk == "" || !ok || storage == "" || volume == "" || strings.HasPrefix(volume, "iso/") || strings.Contains(volume, "cloudinit") {
		return errUnsupported
	}
	if legacy := cfg["bootdisk"]; legacy != "" && legacy != disk {
		return errUnsupported
	}
	if strings.Contains(cfg["boot"], "sata0") || strings.Contains(cfg["boot"], "sata1") {
		return errUnsupported
	}
	net := strings.Split(cfg["net0"], ",")
	_, mac, _ := strings.Cut(net[0], "=")
	if row.MAC == "" || !strings.EqualFold(mac, row.MAC) || !slices.Contains(net, "firewall=1") {
		return rm.ErrConflict
	}
	if row.IsoVolid != nil {
		cd := strings.Split(cfg["ide2"], ",")
		if strings.TrimPrefix(cd[0], "file=") != *row.IsoVolid || !slices.Contains(cd, "media=cdrom") {
			return rm.ErrConflict
		}
	}
	return nil
}

func (r *rescueRun) run(ctx context.Context) error {
	j := r.j
	if j.Original == nil {
		if !r.enter {
			// An orphan before the first durable snapshot cannot have changed PVE.
			return nil
		}
		cfg, err := r.read(ctx)
		if err != nil {
			return err
		}
		version, err := r.pc.NodeVersion(ctx, j.Node)
		if err != nil {
			return err
		}
		if !rm.SupportedPVE(version) {
			return errUnsupported
		}
		if err := checkRescueHardware(cfg, r.row); err != nil {
			return err
		}
		j.Original = rm.Snapshot(cfg)
		j.Before = j.Original

		if err = r.save(ctx); err != nil {
			return err
		}
	}
	if r.enter && j.Step == "" {
		if err := r.stage(ctx); err != nil {
			return err
		}
		_, attached, err := firewalls.RulesFor(ctx, r.o.Ent, r.row.ID)
		if err != nil {
			return err
		}
		if attached {
			enabled, err := r.pc.ClusterFirewallEnabled(ctx)
			if err != nil {
				return err
			}
			if !enabled {
				return errUnsupported
			}
		}
		j.Step = "prepared"
		if err := r.save(ctx); err != nil {
			return err
		}
	}
	if j.Intent != "" && j.Intent != "config" {
		if err := r.settle(ctx); err != nil {
			return err
		}
	}
	for range 10 {
		cfg, err := r.read(ctx)
		if err != nil {
			return err
		}
		if !j.Recognized(cfg) {
			return rm.ErrConflict
		}
		// An interrupted preflight never powered the guest down.
		if !r.enter && (j.Step == "" || j.Step == "prepared") && j.NormalReady(cfg) {
			return nil
		}
		target := r.enter && j.RescueReady(cfg) || !r.enter && j.NormalReady(cfg)
		if target {
			if r.power == "running" {
				if !r.enter && j.Intent == "" {
					return nil
				}
				if j.Step != "started" && j.Step != "acknowledged" {
					return rm.ErrConflict
				}
				return nil
			}
			if !r.enter && !j.Start {
				return nil
			}
			if j.Step == "started" && j.StartAction == j.ActionID {
				return errUnsettled
			}
			j.Step = "normal"
			if r.enter {
				j.Step = "configured"
				if err = mediaReady(ctx, r.pc, j); err != nil {
					return err
				}
				if err = r.enforce(ctx); err != nil {
					return err
				}
			}
			j.Before, j.Patch = rm.Snapshot(cfg), nil
			j.Intent = ""
			if err = r.save(ctx); err != nil {
				return err
			}
			if err = r.issue(ctx, "start"); err != nil {
				return err
			}
			continue
		}
		if r.power == "running" {
			if r.enter && (!j.NormalReady(cfg) || j.Step != "prepared") || !r.enter && !j.RescueReady(cfg) {
				return rm.ErrConflict
			}
			if err = r.issue(ctx, "shutdown"); err != nil {
				return err
			}
			continue
		}
		patch, err := j.Next(cfg, r.enter)
		if err != nil || len(patch) == 0 {
			return rm.ErrConflict
		}
		j.Before, j.Patch = rm.Snapshot(cfg), patch
		j.Step = "configuring"
		j.Intent = "config"
		if err = r.save(ctx); err != nil {
			return err
		}
		if err = r.pc.SetConfigDigest(ctx, j.Node, j.VMID, patch, cfg["digest"]); err != nil {
			// PUT is synchronous. Read back a lost reply, never trust a stale digest.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			check, e := r.read(ctx)
			if e != nil {
				return e
			}
			if maps.Equal(check, cfg) {
				return err
			}
		}
	}
	return rm.ErrConflict
}

func (r *rescueRun) enforce(ctx context.Context) error {
	l, ok, err := claimLease(ctx, r.o.SQL, r.row.ID)
	if err != nil {
		return err
	}
	if !ok {
		return river.JobSnooze(3 * time.Second)
	}
	defer l.release(ctx)
	gen, _, err := r.o.applyFirewallsNow(ctx, r.pc, r.row.ID, r.j.Node, r.j.VMID)
	if err != nil {
		return err
	}
	return l.raise(ctx, gen)
}

func (r *rescueRun) issue(ctx context.Context, op string) error {
	j := r.j
	cfg, err := r.read(ctx)
	if err != nil {
		return err
	}
	if op == "start" {
		if r.power != "stopped" || r.enter && !j.RescueReady(cfg) || !r.enter && !j.NormalReady(cfg) {
			return rm.ErrConflict
		}
		if r.enter {
			if err = mediaReady(ctx, r.pc, j); err != nil {
				return err
			}
		}
	} else if r.power != "running" || r.enter && !j.NormalReady(cfg) || !r.enter && !j.RescueReady(cfg) {
		return rm.ErrConflict
	}
	j.Before, j.Patch = rm.Snapshot(cfg), nil
	if op == "start" {
		j.StartAction = j.ActionID
	}
	j.Intent = op
	j.UPID = ""
	if err = r.save(ctx); err != nil {
		return err
	}
	// Once intent is durable, finish dispatch and recording the reply even
	// during graceful shutdown. Task polling remains cancellable.
	send, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	var up pve.UPID
	if op == "shutdown" {
		up, err = r.pc.Shutdown(send, j.Node, j.VMID, 120*time.Second)
	} else {
		if op == "stop" {
			r.o.Logger.Warn("forced rescue power off", "server_id", r.row.ID, "action_id", j.ActionID)
		}
		up, err = r.pc.Power(send, j.Node, j.VMID, pve.PowerOp(op))
	}
	if err != nil {
		var httpErr *pve.Error
		var opErr *net.OpError
		// PVE forwards AnyEvent::HTTP 595 during connection setup.
		// 596 includes request transmission and remains ambiguous.
		rejected := errors.As(err, &httpErr) && (httpErr.Status == 503 || httpErr.Status == 595 || httpErr.Status >= 400 && httpErr.Status < 500 && httpErr.Status != 408)
		if rejected || errors.As(err, &opErr) && opErr.Op == "dial" || errors.Is(err, pve.ErrFingerprint) {
			j.Intent = ""
			if e := r.save(send); e != nil {
				return e
			}
			return err
		}
		if op == "start" {
			return r.settle(ctx)
		}
		return err
	}
	j.UPID = string(up)
	if err = r.save(send); err != nil {
		return err
	}
	return r.settle(ctx)
}

func (r *rescueRun) settle(ctx context.Context) error {
	j := r.j
	op := j.Intent
	var task *pve.TaskError
	if j.UPID == "" {
		if op != "start" {
			return errUnsettled
		}
		cfg, err := r.read(ctx)
		if err != nil {
			return err
		}
		if r.power != "running" || !maps.Equal(rm.Snapshot(cfg), j.Before) || !(j.RescueReady(cfg) || j.NormalReady(cfg)) {
			return errUnsettled
		}
	} else if err := r.pc.WaitTask(ctx, j.Node, pve.UPID(j.UPID)); err != nil && !errors.As(err, &task) {
		return err
	}
	// A finished task is no longer outstanding, even if the guest has
	// changed power state again. Never wait forever for a historical state.
	j.Intent, j.UPID = "", ""
	if task == nil {
		j.Step = "stopped"
		if op == "start" {
			j.Step = "started"
		}
	}
	if err := r.save(ctx); err != nil {
		return err
	}
	if task == nil {
		return nil
	}
	if _, err := r.read(ctx); err != nil {
		return err
	}
	if (op == "start") == (r.power == "running") {
		if op == "start" {
			j.Step = "started"
		} else {
			j.Step = "stopped"
		}
		return r.save(ctx)
	}
	if op == "shutdown" && strings.Contains(task.ExitStatus, "powerdown failed") {
		if j.Force {
			return r.issue(ctx, "stop")
		}
		return errShutdown
	}
	return task
}

func CheckRescueBoot(ctx context.Context, pc pve.Client, row *ent.Server) error {
	j := row.RescueSession
	if j == nil || row.RescueState != rm.Active {
		return rm.ErrConflict
	}
	cfg, _, err := rescueConfig(ctx, pc, row, j)
	if err != nil {
		return err
	}
	if !j.RescueReady(cfg) {
		return rm.ErrConflict
	}
	return mediaReady(ctx, pc, j)
}

// ObserveRescue never repairs a boot order or stops a guest on drift.
func ObserveRescue(ctx context.Context, c *ent.Client, pc pve.Client, row *ent.Server) error {
	err := CheckRescueBoot(ctx, pc, row)
	if errors.Is(err, rm.ErrConflict) || errors.Is(err, errMedia) || errors.Is(err, errUnsupported) {
		return FlagRescueDrift(ctx, c, row)
	}
	return err
}

func FlagRescueDrift(ctx context.Context, c *ent.Client, row *ent.Server) error {
	j := row.RescueSession
	if j == nil {
		return rm.ErrConflict
	}
	j.ErrorCode = "rescue_config_conflict"
	_, err := c.Server.Update().Where(server.ID(row.ID), server.RescueState(rm.Active), func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) { b.Ident(s.C(server.FieldRescueSession)).WriteString("->>'ID' = ").Arg(j.ID) }))
	}).SetRescueState(rm.Recovery).SetRescueSession(j).Save(ctx)
	return err
}
