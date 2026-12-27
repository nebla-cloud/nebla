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
	"slices"
	"time"

	"github.com/nebla-cloud/nebla/internal/pve"
)

// moveSeen is the VM as last seen.
type moveSeen struct {
	node string
	// running is whether the guest runs. prelaunch is a stopped VM during its backup, which can be started.
	running, prelaunch bool
	cfg                map[string]string
}

func (v moveSeen) lock() string { return v.cfg["lock"] }

// readPower reads the VM's power state where it was last seen.
func (r *moveRun) readPower(ctx context.Context) error {
	p, err := r.pc.PowerState(ctx, r.vm.node, *r.row.Vmid)
	if err != nil {
		return &stepError{"read vm power state", err}
	}
	r.vm.running, r.vm.prelaunch = p == "running", p == "prelaunch"
	return nil
}

// errVMGone means no node has the VM any more.
var errVMGone = errors.New("the VM no longer exists in Proxmox")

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
		r.vm = moveSeen{node: v.Node, cfg: cfg}
		err = r.readPower(ctx)
		if errors.Is(err, pve.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		seen = true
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
