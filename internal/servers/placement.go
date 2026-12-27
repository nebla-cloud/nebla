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
	"net/http"
	"slices"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/catalog"
)

// Placement strategies of a location.
const (
	StrategySpread = "spread"
	StrategyFill   = "fill"
)

// NodeLoad is what placement knows about a node; sizes are bytes.
type NodeLoad struct {
	Name    string
	Enabled bool
	Status  string
	MaxMem  int64
	Mem     int64
	// Reserved is the memory of panel servers placed here that Mem doesn't show yet.
	Reserved int64
	// Promised is the full memory of every panel server here, running or not.
	Promised int64
	// MemoryLimit caps Promised as a percentage of MaxMem; 0 means no limit.
	MemoryLimit int
	// DiskFree is the room left for a new disk; nil when unknown, which never blocks the node.
	DiskFree *int64
}

func (n NodeLoad) free() int64 { return n.MaxMem - n.Mem - n.Reserved }

// take counts a server that is to come here.
func (n *NodeLoad) take(memoryMB, diskGB int) {
	n.Reserved += int64(memoryMB) << 20
	n.Promised += int64(memoryMB) << 20
	if n.DiskFree != nil {
		left := *n.DiskFree - int64(diskGB)<<30
		n.DiskFree = &left
	}
}

// PlaceRequest is what a new server needs; an empty Strategy means StrategySpread.
type PlaceRequest struct {
	Strategy  string
	MemoryMB  int
	DiskGB    int
	Templates []catalog.Template
	// Taken are the nodes that already hold a server of the new server's placement group.
	Taken map[string]bool
	// Exclude is the node a moving server leaves.
	Exclude string
	// AnyNode is an admin's own pick: it may be disabled or over its memory limit.
	AnyNode bool
	// NoClone needs no template: a move brings its own disk.
	NoClone bool
}

type Placement struct {
	Node         string
	TemplateVMID int
}

// Reject says why a node was passed over; it is for admins only.
type Reject struct{ Node, Reason string }

var errNoCapacity = apierr.New(http.StatusUnprocessableEntity, "resource_unavailable", "no host in this location has room for this server")

var errGroupFull = apierr.New(http.StatusUnprocessableEntity, "placement_group_full", "Every host with room already has a server from this placement group.")

const rejectGroup = "placement group"

// rejectMemory is the reason a node with too little free memory is turned down for.
const rejectMemory = "not enough memory"

// template is the VMID to clone on node, or 0 when there is none or nothing to clone; a node's own template beats a shared one.
func (r PlaceRequest) template(node string) int {
	if r.NoClone {
		return 0
	}
	shared := 0
	for _, t := range r.Templates {
		if t.Node == node {
			return t.VMID
		}
		if t.Node == "" && shared == 0 {
			shared = t.VMID
		}
	}
	return shared
}

// reject is why n can't take the server, or "" when it fits.
func (r PlaceRequest) reject(n NodeLoad) string {
	need := int64(r.MemoryMB) << 20
	switch {
	case r.Exclude != "" && n.Name == r.Exclude:
		return "source"
	case !n.Enabled && !r.AnyNode:
		return "disabled"
	case n.Status != "online":
		return "offline"
	case !r.NoClone && r.template(n.Name) == 0:
		return "no template"
	case n.free() < need:
		return rejectMemory
	case !r.AnyNode && n.MemoryLimit > 0 && n.Promised+need > n.MaxMem*int64(n.MemoryLimit)/100:
		return "memory limit"
	case n.DiskFree != nil && *n.DiskFree < int64(r.DiskGB)<<30:
		return "not enough disk"
	case r.Taken[n.Name]:
		return rejectGroup
	}
	return ""
}

// Place picks the node with the most free memory that fits, or the least when filling; ties go to the first name.
func Place(nodes []NodeLoad, req PlaceRequest) (Placement, []Reject, error) {
	var rejects []Reject
	var best *NodeLoad
	for i := range nodes {
		n := &nodes[i]
		if why := req.reject(*n); why != "" {
			rejects = append(rejects, Reject{Node: n.Name, Reason: why})
			continue
		}
		if best == nil {
			best = n
			continue
		}
		order := cmp.Compare(best.free(), n.free())
		if req.Strategy == StrategyFill {
			order = -order
		}
		if order > 0 || order == 0 && n.Name > best.Name {
			continue
		}
		best = n
	}
	if best == nil {
		// The group check comes last, so such a node had room.
		if slices.ContainsFunc(rejects, func(r Reject) bool { return r.Reason == rejectGroup }) {
			return Placement{}, rejects, errGroupFull
		}
		return Placement{}, rejects, errNoCapacity
	}
	return Placement{Node: best.Name, TemplateVMID: req.template(best.Name)}, rejects, nil
}
