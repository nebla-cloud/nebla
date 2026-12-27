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
	"errors"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/riverqueue/river"
)

// moveSeen is the VM as last seen.
type moveSeen struct {
	node string
	// running is whether the guest runs. idle is a VM that Proxmox still runs without its guest, mostly for a backup.
	running, idle bool
	// stuck is set by migrating: a migration left its lock and no longer runs.
	stuck bool
	// blind is why it isn't known whether a migration still runs, once nobody waits for that any longer.
	blind string
	cfg   map[string]string
}

func (v moveSeen) lock() string { return v.cfg["lock"] }

// held is why Proxmox won't change or migrate the VM now, or "".
func (v moveSeen) held() string {
	switch l := v.lock(); {
	case l != "":
		return "Proxmox has locked its VM: " + l
	case v.idle:
		// Proxmox takes it for running, so it neither migrates nor starts it until it has ended.
		return "Proxmox is still ending its VM"
	}
	return ""
}

// startable reports whether a start can work. During a backup it does, for a VM that Proxmox runs without its guest.
func (v moveSeen) startable() bool { return v.held() == "" || v.idle && v.lock() == "backup" }

// readPower reads the VM's power state where it was last seen.
func (r *moveRun) readPower(ctx context.Context) error {
	p, err := r.pc.PowerState(ctx, r.vm.node, *r.row.Vmid)
	if err != nil {
		return &stepError{"read vm power state", err}
	}
	r.vm.running, r.vm.idle = p == "running", p == "prelaunch" || p == "shutdown"
	return nil
}

// saw takes over a config that was just read. What is known about a migration's lock goes with the lock.
func (r *moveRun) saw(ctx context.Context, cfg map[string]string) error {
	r.vm.cfg = cfg
	if r.vm.lock() == "migrate" {
		return nil
	}
	r.vm.stuck, r.vm.blind = false, ""
	return r.migrateNotIdle(ctx)
}

func (r *moveRun) migrateNotIdle(ctx context.Context) error {
	if r.mv.MigrateIdleSince == nil {
		return nil
	}
	return r.save(ctx, r.mv.Update().ClearMigrateIdleSince())
}

// reread reads the VM's lock and power state again where it was last seen.
func (r *moveRun) reread(ctx context.Context) error {
	cfg, err := r.pc.CurrentConfig(ctx, r.vm.node, *r.row.Vmid)
	if err != nil {
		return &stepError{"read vm config", err}
	}
	if err := r.saw(ctx, cfg); err != nil {
		return err
	}
	return r.readPower(ctx)
}

// errVMGone means no node has the VM any more.
var errVMGone = errors.New("the VM no longer exists in Proxmox")

// look finds the VM and reads it where it is. Proxmox may list a VM that just changed nodes on the old one or not at all,
// so only what the node itself confirms counts. With gone set, a VM still on the source is looked at again as well.
func (r *moveRun) look(ctx context.Context, gone bool) error {
	if err := r.connect(ctx); err != nil {
		return err
	}
	r.silent = ""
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
			r.silent = "Proxmox"
			return &stepError{"find vm", err}
		}
		if v.Status == "unknown" {
			r.silent = v.Node
			return transient("%s is not online", v.Node)
		}
		cfg, err := r.pc.CurrentConfig(ctx, v.Node, vmid)
		if errors.Is(err, pve.ErrNotFound) {
			continue
		}
		if err != nil {
			r.silent = v.Node
			return &stepError{"read vm config", err}
		}
		r.vm = moveSeen{node: v.Node}
		if err := r.saw(ctx, cfg); err != nil {
			return err
		}
		err = r.readPower(ctx)
		if errors.Is(err, pve.ErrNotFound) {
			continue
		}
		if err != nil {
			r.silent = v.Node
			return err
		}
		seen = true
		if v.Node == r.mv.Source {
			if err := r.sourceAnswered(ctx); err != nil {
				return err
			}
		}
		if !gone || v.Node != r.mv.Source {
			return nil
		}
	}
	if seen {
		return nil
	}
	return r.confirmGone(ctx)
}

// clusterNodes is the state of each of the cluster's nodes by name.
func clusterNodes(ctx context.Context, pc pve.Client) (map[string]string, error) {
	list, err := pc.Nodes(ctx)
	if err != nil {
		return nil, &stepError{"list nodes", err}
	}
	if len(list) == 0 {
		return nil, transient("Proxmox lists no nodes")
	}
	out := map[string]string{}
	for _, n := range list {
		out[n.Name] = n.Status
	}
	return out, nil
}

// sourceAnswered forgets that the cluster's list lacked a node: the source is there, so the list was wrong for a moment.
// Only for when nothing is left to look for, or a target that is really gone would never count as gone.
func (r *moveRun) sourceAnswered(ctx context.Context) error {
	if r.mv.NodeGoneSince == nil {
		return nil
	}
	return r.save(ctx, r.mv.Update().ClearNodeGoneSince())
}

// nodes reads the cluster's nodes, and saves since when it lacks one of the move's. gone means that this is no longer a
// passing state: a node that isn't listed has been removed, and nobody has to wait for it.
func (r *moveRun) nodes(ctx context.Context) (nodes map[string]string, gone bool, err error) {
	if nodes, err = clusterNodes(ctx, r.pc); err != nil {
		return nil, false, err
	}
	missing := nodes[r.mv.Source] == "" || nodes[r.mv.Target] == ""
	if u := markGone(r.mv, missing); u != nil {
		if err := r.save(ctx, u); err != nil {
			return nil, false, err
		}
	}
	return nodes, missing && time.Since(*r.mv.NodeGoneSince) >= moveGoneAfter, nil
}

// markGone is the change to m now that a node is missing from the cluster or not, or nil.
func markGone(m *ent.ServerMove, missing bool) *ent.ServerMoveUpdateOne {
	switch {
	case missing && m.NodeGoneSince == nil:
		return m.Update().SetNodeGoneSince(time.Now())
	case !missing && m.NodeGoneSince != nil:
		return m.Update().ClearNodeGoneSince()
	}
	return nil
}

// sourceGone reports whether the source has been removed from the cluster.
func (r *moveRun) sourceGone(ctx context.Context) bool {
	nodes, gone, err := r.nodes(ctx)
	return err == nil && gone && nodes[r.mv.Source] == ""
}

// confirmGone returns errVMGone once neither node has the VM: each is online and says so, or was removed from the cluster.
func (r *moveRun) confirmGone(ctx context.Context) error {
	nodes, gone, err := r.nodes(ctx)
	if err != nil {
		return err
	}
	r.removed = ""
	for _, name := range []string{r.mv.Source, r.mv.Target} {
		status := nodes[name]
		if status == "" && gone {
			r.removed = join(r.removed, name+" is no longer in the cluster")
			continue
		}
		if status == "" {
			r.silent = name
			return transient("vm %d isn't listed, and neither is %s", *r.row.Vmid, name)
		}
		if status != "online" {
			r.silent = name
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

// migrating snoozes while Proxmox migrates the VM, whoever asked for it. stuck means a migration left its lock behind: only
// then may anyone be told to remove it. It takes moveStuckAfter without a task on any node, across runs, to say so.
func (r *moveRun) migrating(ctx context.Context) (stuck bool, err error) {
	if r.vm.lock() != "migrate" {
		return false, nil
	}
	for i := range 2 {
		busy, err := r.migrationRuns(ctx)
		if err != nil {
			if cerr := r.migrateNotIdle(ctx); cerr != nil {
				return false, cerr
			}
			return false, r.unanswered(ctx, err)
		}
		if busy {
			return false, r.stillMoving(ctx)
		}
		if i > 0 {
			break
		}
		// Proxmox unlocks the VM as the last thing, so the migration may just have ended. The second look at the tasks is
		// for one that began since the first.
		node := r.vm.node
		if err := r.look(ctx, false); err != nil {
			return false, err
		}
		if r.vm.lock() != "migrate" || r.vm.node != node {
			return false, river.JobSnooze(movePollFast)
		}
	}
	if r.mv.Upid != nil {
		// The panel may not be allowed to see the tasks, and then the lists are empty. Only the move's own task tells.
		st, _, err := r.task(ctx)
		if err != nil {
			if cerr := r.migrateNotIdle(ctx); cerr != nil {
				return false, cerr
			}
			return false, r.unanswered(ctx, err)
		}
		if st.Running {
			return false, r.stillMoving(ctx)
		}
	}
	if r.mv.MigrateIdleSince == nil {
		if err := r.save(ctx, r.mv.Update().SetMigrateIdleSince(time.Now())); err != nil {
			return false, err
		}
	}
	if time.Since(*r.mv.MigrateIdleSince) < moveStuckAfter {
		if err := r.setWaiting(ctx, r.vm.held()); err != nil {
			return false, err
		}
		return false, river.JobSnooze(moveRetry)
	}
	r.vm.stuck = true
	return true, nil
}

// stillMoving waits for a migration that is known to run.
func (r *moveRun) stillMoving(ctx context.Context) error {
	// Its lock ends by itself, so it isn't counted as waiting for one.
	if r.mv.LockWaitSince != nil || r.mv.MigrateIdleSince != nil {
		if err := r.save(ctx, r.mv.Update().ClearLockWaitSince().ClearMigrateIdleSince()); err != nil {
			return err
		}
	}
	if err := r.setWaiting(ctx, "Proxmox is still moving its VM"); err != nil {
		return err
	}
	return r.snoozePoll()
}

// unanswered returns err while a node doesn't say what it runs, although the VM itself can be read. That has no limit while
// the server runs. When it is off, nobody can start it until the move ends: then nil means that it took too long, and blind
// is set. When the node of the VM is away, look fails before this, and the move waits for it without a limit: it starts the
// server when the node is back.
func (r *moveRun) unanswered(ctx context.Context, err error) error {
	if r.vm.running {
		return err
	}
	if _, werr := r.heldUp(ctx, err.Error(), moveStartLockLimit); werr != nil {
		if snoozed(werr) {
			return river.JobSnooze(moveRetry)
		}
		return werr
	}
	r.vm.blind = "Whether a migration of it still runs couldn't be checked: " + err.Error()
	return nil
}

// migrationRuns asks every node for a migration of the VM. It runs on the node the VM leaves, which an admin may have
// chosen. The source has to answer even when it is offline, as the move's own ran there, unless it was removed from the
// cluster. A node that doesn't answer matters only if no other has the migration.
func (r *moveRun) migrationRuns(ctx context.Context) (bool, error) {
	nodes, gone, err := r.nodes(ctx)
	if err != nil {
		return false, err
	}
	var ask []string
	var silent error
	if nodes[r.mv.Source] == "" && !gone {
		silent = transient("%s isn't in the cluster now", r.mv.Source)
	}
	for name, status := range nodes {
		if status == "unknown" {
			silent = transient("Proxmox doesn't know the state of %s", name)
		}
		if name == r.mv.Source || status != "unknown" && status != "offline" {
			ask = append(ask, name)
		}
	}
	for _, n := range ask {
		_, busy, err := r.pc.ActiveMigration(ctx, n, *r.row.Vmid)
		if err != nil {
			silent = &stepError{"list tasks of " + n, err}
		}
		if busy {
			return true, nil
		}
	}
	return false, silent
}

// waitPower waits up to limit for the VM to run or to be off, and reports whether it is.
func (r *moveRun) waitPower(ctx context.Context, running bool, limit time.Duration) (bool, error) {
	for deadline := time.Now().Add(limit); ; {
		if err := r.readPower(ctx); err != nil {
			return false, err
		}
		if r.vm.running == running {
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
