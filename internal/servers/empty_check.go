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
	"slices"
	"sync"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/imagetemplate"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/ent/volume"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/pve"
)

// EmptyCheck is what emptying a node would do, if it started now. For admins only.
type EmptyCheck struct {
	// Servers are in the order they would move, blocked ones last.
	Servers []EmptyServer
	// Targets are the nodes that may take servers.
	Targets []string
	// These stay on the node.
	Snapshots, Volumes, Templates, OtherGuests int
	// Reason is why nothing can start; the rest is empty then.
	Reason string
}

// EmptyServer is one server of a node that is to be emptied.
type EmptyServer struct {
	ID, ProjectID int64
	Name, Project string
	MemoryMB      int
	How           MoveHow
	// Firewall is as MoveCheck's. A running server that has to wait counts as well.
	Firewall bool
	// Wait is set when it is only blocked for now.
	Wait bool
	// Node is where it would go now; "" when blocked.
	Node string
	// Reason is why it restarts or is blocked.
	Reason string
	Notes  []string
}

const (
	emptyNoServers = "It has no servers"
	emptyNoTarget  = "No other node is online and switched on for new servers"

	// emptyReads is how many VMs are read at once.
	emptyReads = 4
)

// emptyVM is a server with what Proxmox says about it; err is why that couldn't be read.
type emptyVM struct {
	row *ent.Server
	vm  *moveVM
	err error
}

// CheckEmpty works out how the servers of a node can move to others. It changes nothing.
func (s *Service) CheckEmpty(ctx context.Context, locationID, nodeID int64) (EmptyCheck, error) {
	n, err := s.o.Ent.Node.Query().Where(node.ID(nodeID), node.LocationID(locationID)).Only(ctx)
	if err != nil {
		return EmptyCheck{}, notFound(err)
	}
	loc, err := s.o.Catalog.GetLocation(ctx, locationID)
	if err != nil {
		return EmptyCheck{}, err
	}
	rows, err := s.o.Ent.Server.Query().Where(server.LocationID(locationID), server.Node(n.Name)).WithProject().Order(server.ByID()).All(ctx)
	if err != nil {
		return EmptyCheck{}, err
	}
	targets, why := emptyTargets(loc, n)
	open, err := s.openEmpty(ctx, locationID)
	if err != nil {
		return EmptyCheck{}, err
	}
	if open != nil {
		why = "Nebla is already emptying " + open.Node
	}
	if why == "" && len(rows) == 0 {
		why = emptyNoServers
	}
	if why != "" {
		return EmptyCheck{Reason: why}, nil
	}
	site, err := s.readMoveSite(ctx, loc)
	if err != nil {
		return EmptyCheck{}, err
	}
	out := EmptyCheck{Targets: targets}
	if err := s.countStaying(ctx, site.pc, n, &out); err != nil {
		return EmptyCheck{}, err
	}
	vms, err := s.readEmptyVMs(ctx, site, rows)
	if err != nil {
		return EmptyCheck{}, err
	}
	// A VM that was moved by hand is no longer this node's; the reconciler corrects its row.
	vms = slices.DeleteFunc(vms, func(v emptyVM) bool { return v.vm != nil && v.vm.node != "" && v.vm.node != n.Name })
	err = db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		loads, err := lockNodes(ctx, etx, loc.ID, site.disks)
		if err != nil {
			return err
		}
		out.Servers, err = s.planEmpty(ctx, etx, site, vms, loads)
		return err
	})
	if err != nil {
		return EmptyCheck{}, err
	}
	return out, nil
}

// emptyTargets are the nodes that may take n's servers, or why none can.
func emptyTargets(loc catalog.Location, n *ent.Node) (targets []string, why string) {
	switch {
	case !loc.MoveOK:
		return nil, moveNoRight
	case n.Status != "online":
		return nil, n.Name + " is not online"
	case len(loc.Nodes) < 2:
		return nil, moveNoOther
	}
	for _, o := range loc.Nodes {
		if o.Name != n.Name && o.Enabled && o.Status == "online" {
			targets = append(targets, o.Name)
		}
	}
	if len(targets) == 0 {
		return nil, emptyNoTarget
	}
	return targets, ""
}

// readEmptyVMs reads the servers' VMs, a few at a time. One that can't be read doesn't stop the others.
func (s *Service) readEmptyVMs(ctx context.Context, site *moveSite, rows []*ent.Server) ([]emptyVM, error) {
	out := make([]emptyVM, len(rows))
	slots := make(chan struct{}, emptyReads)
	var wg sync.WaitGroup
	for i, row := range rows {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			vm, err := s.readMoveVM(ctx, site, row)
			out[i] = emptyVM{row, vm, err}
		})
	}
	wg.Wait()
	if !slices.ContainsFunc(out, func(v emptyVM) bool { return v.err == nil }) {
		return nil, moveUnreadable(out[0].err)
	}
	return out, nil
}

// planEmpty decides about every server, in the order they would move. Each planned move takes its room before the next
// server is looked at. The caller holds the locks lockNodes takes.
func (s *Service) planEmpty(ctx context.Context, tx *ent.Client, site *moveSite, vms []emptyVM, loads []NodeLoad) ([]EmptyServer, error) {
	slices.SortStableFunc(vms, func(a, b emptyVM) int {
		return cmp.Or(cmp.Compare(site.moveRank(a, loads), site.moveRank(b, loads)), cmp.Compare(a.row.MemoryMB, b.row.MemoryMB))
	})
	site.planned = map[int64][]string{}
	var out []EmptyServer
	for _, v := range vms {
		row, err := tx.Server.Get(ctx, v.row.ID)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		es := EmptyServer{ID: row.ID, ProjectID: row.ProjectID, Name: row.Name, Project: v.row.Edges.Project.Name, MemoryMB: row.MemoryMB, How: MoveBlocked}
		if v.err != nil {
			es.Reason, es.Wait = "Proxmox couldn't "+v.err.Error(), true
			if es.Firewall, err = asksFirewall(ctx, tx, row, row.Status == server.StatusRunning); err != nil {
				return nil, err
			}
			out = append(out, es)
			continue
		}
		check, err := s.checkMove(ctx, tx, site, v.vm, row, loads)
		if err != nil {
			return nil, err
		}
		es.How, es.Node, es.Notes = check.How, check.Node, check.Notes
		es.Firewall = check.Firewall && check.How == MoveLive
		es.Reason = cmp.Or(check.RestartReason, check.Reason)
		if es.Wait = check.How == MoveBlocked && check.Passes; es.Wait {
			if es.Firewall, err = asksFirewall(ctx, tx, row, v.vm.running || row.Status == server.StatusRunning); err != nil {
				return nil, err
			}
		}
		out = append(out, es)
		if i := slices.IndexFunc(loads, func(n NodeLoad) bool { return n.Name == check.Node }); i >= 0 {
			loads[i].take(row.MemoryMB, v.vm.diskGB(row))
			if g := row.PlacementGroupID; g != nil {
				site.planned[*g] = append(site.planned[*g], check.Node)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b EmptyServer) int { return cmp.Compare(howRank[a.How], howRank[b.How]) })
	return out, nil
}

// asksFirewall reports whether a server that has to wait may need the choice about firewalls once it can move.
func asksFirewall(ctx context.Context, tx *ent.Client, row *ent.Server, running bool) (bool, error) {
	if !running {
		return false, nil
	}
	fws, err := firewalls.Effective(ctx, tx, row.ID)
	return len(fws) > 0, err
}

// howRank is the order servers leave a node in: off ones can't be disturbed, and restarts wait until the room is known.
var howRank = map[MoveHow]int{MoveOff: 0, MoveLive: 1, MoveRestart: 2, MoveBlocked: 3}

// moveRank is v's place in that order before any move is planned.
func (site *moveSite) moveRank(v emptyVM, loads []NodeLoad) int {
	switch {
	case v.err != nil:
		return howRank[MoveBlocked]
	case !v.vm.running:
		return howRank[MoveOff]
	}
	req := PlaceRequest{MemoryMB: v.row.MemoryMB, DiskGB: v.vm.diskGB(v.row), Exclude: v.vm.node, NoClone: true}
	for _, n := range loads {
		if req.DiskGB == 0 {
			n.DiskFree = nil
		}
		if t := site.target(v.vm, n, req); t.OK && t.How == MoveLive {
			return howRank[MoveLive]
		}
	}
	return howRank[MoveRestart]
}

// countStaying counts what emptying n leaves on it.
func (s *Service) countStaying(ctx context.Context, pc pve.Client, n *ent.Node, out *EmptyCheck) error {
	var err error
	if out.Snapshots, err = s.o.Ent.Snapshot.Query().Where(snapshot.LocationID(n.LocationID), snapshot.Node(n.Name)).Count(ctx); err != nil {
		return err
	}
	if out.Volumes, err = s.o.Ent.Volume.Query().Where(volume.LocationID(n.LocationID), volume.Node(n.Name), volume.ServerIDIsNil()).Count(ctx); err != nil {
		return err
	}
	if out.Templates, err = s.o.Ent.ImageTemplate.Query().Where(imagetemplate.LocationID(n.LocationID), imagetemplate.Node(n.Name)).Count(ctx); err != nil {
		return err
	}
	guests, err := pc.Guests(ctx)
	if err != nil {
		return moveUnreadable(err)
	}
	ours, err := s.ownVMIDs(ctx, n.LocationID)
	if err != nil {
		return err
	}
	for _, g := range guests {
		if g.Node == n.Name && !ours[g.VMID] {
			out.OtherGuests++
		}
	}
	return nil
}

// ownVMIDs are the VMs of the location that Nebla knows: servers, snapshots and image templates.
func (s *Service) ownVMIDs(ctx context.Context, locationID int64) (map[int]bool, error) {
	out := map[int]bool{}
	srvs, err := s.o.Ent.Server.Query().Where(server.LocationID(locationID)).Select(server.FieldVmid, server.FieldRebuildVmid).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range srvs {
		for _, id := range []*int{r.Vmid, r.RebuildVmid} {
			if id != nil {
				out[*id] = true
			}
		}
	}
	snaps, err := s.o.Ent.Snapshot.Query().Where(snapshot.LocationID(locationID), snapshot.VmidNotNil()).Select(snapshot.FieldVmid).Ints(ctx)
	if err != nil {
		return nil, err
	}
	tmpls, err := s.o.Ent.ImageTemplate.Query().Where(imagetemplate.LocationID(locationID)).Select(imagetemplate.FieldVmid).Ints(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range append(snaps, tmpls...) {
		out[id] = true
	}
	return out, nil
}
