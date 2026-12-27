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
	"slices"
	"sync"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
	"github.com/nebla-cloud/nebla/internal/pve"
)

// PromisedMemory is the full memory of the location's servers by node, in bytes. A moving server counts once on each of its
// two nodes; error servers without a VM don't count.
func PromisedMemory(ctx context.Context, c *ent.Client, locationID int64) (map[string]int64, error) {
	moves, err := openMoves(ctx, c, locationID)
	if err != nil {
		return nil, err
	}
	rows, err := c.Server.Query().Where(server.LocationID(locationID), placementgroups.HoldsNode()).
		Select(server.FieldNode, server.FieldMemoryMB).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	on := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.Node] += int64(r.MemoryMB) << 20
		on[r.ID] = r.Node
	}
	for _, m := range moves {
		for _, n := range []string{m.Source, m.Target} {
			if on[m.ServerID] != n {
				out[n] += int64(m.MemoryMB) << 20
			}
		}
	}
	return out, nil
}

// diskReadTimeout bounds the storage reads of one create; past it, disk space isn't checked.
const diskReadTimeout = 5 * time.Second

// nodeDisk is what a storage reports on one node.
type nodeDisk struct {
	Shared bool
	Avail  int64
}

// diskRoom is the location's disk space as read before the create transaction.
type diskRoom struct {
	// storage is where each node's new disks go, by node, for every node of the location.
	storage map[string]string
	// read has only the nodes that answered.
	read map[string]nodeDisk
	// building are the servers being created before the read, and lastID the newest server then. One that finishes
	// during the read may be missing from the space it reported.
	building []int64
	lastID   int64
	// moving and lastMoveID are the same for moves.
	moving     []int64
	lastMoveID int64
}

// startDiskRoom notes what is being built or moved; call it before asking the nodes about their storages.
func (s *Service) startDiskRoom(ctx context.Context, loc catalog.Location) (diskRoom, error) {
	out := diskRoom{storage: map[string]string{}, read: map[string]nodeDisk{}}
	for _, n := range loc.Nodes {
		out.storage[n.Name] = n.DiskStorage(loc)
	}
	var err error
	if out.building, err = s.o.Ent.Server.Query().Where(server.LocationID(loc.ID), server.StatusIn(StatusInitializing, StatusRebuilding)).
		IDs(ctx); err != nil {
		return out, err
	}
	if out.lastID, err = s.o.Ent.Server.Query().Order(server.ByID(entsql.OrderDesc())).FirstID(ctx); err != nil && !ent.IsNotFound(err) {
		return out, err
	}
	if out.lastMoveID, err = s.o.Ent.ServerMove.Query().Order(servermove.ByID(entsql.OrderDesc())).FirstID(ctx); err != nil && !ent.IsNotFound(err) {
		return out, err
	}
	if out.moving, err = s.o.Ent.ServerMove.Query().Where(servermove.LocationID(loc.ID), servermove.FinishedAtIsNil()).IDs(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// add records node's disk storage from its storage list; false when the list doesn't say how much room it has.
func (r *diskRoom) add(node string, list []pve.Storage) bool {
	i := slices.IndexFunc(list, func(st pve.Storage) bool { return st.ID == r.storage[node] && st.Active && st.Total > 0 })
	if i < 0 {
		return false
	}
	r.read[node] = nodeDisk{Shared: list[i].Shared, Avail: list[i].Avail}
	return true
}

// readDisks asks every enabled, online node of loc about its disk storage.
func (s *Service) readDisks(ctx context.Context, loc catalog.Location) (diskRoom, error) {
	out, err := s.startDiskRoom(ctx, loc)
	if err != nil {
		return out, err
	}
	pc, err := s.o.Catalog.ProxmoxFor(ctx, loc.ID)
	if err != nil {
		s.o.Logger.WarnContext(ctx, "placement: disk space not checked", "location_id", loc.ID, "err", err)
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, diskReadTimeout)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range loc.Nodes {
		if !n.Enabled || n.Status != "online" {
			continue
		}
		wg.Go(func() {
			list, err := pc.Storages(ctx, n.Name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || !out.add(n.Name, list) {
				s.o.Logger.WarnContext(ctx, "placement: disk space not checked", "location_id", loc.ID, "node", n.Name, "storage", out.storage[n.Name], "err", err)
			}
		})
	}
	wg.Wait()
	return out, nil
}

// diskFree is each answering node's room for a new disk: what its storage reported minus the disks it may not show yet.
func diskFree(ctx context.Context, c *ent.Client, locationID int64, room diskRoom) (map[string]int64, error) {
	moves, err := c.ServerMove.Query().Where(servermove.LocationID(locationID), servermove.DiskStorageNEQ(""),
		servermove.Or(servermove.FinishedAtIsNil(), servermove.IDIn(room.moving...), servermove.IDGT(room.lastMoveID))).All(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := c.Server.Query().Where(server.LocationID(locationID),
		server.Or(server.StatusIn(StatusInitializing, StatusRebuilding), server.IDIn(room.building...), server.IDGT(room.lastID))).
		Select(server.FieldNode, server.FieldDiskGB).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for name, d := range room.read {
		free := d.Avail
		counted := map[int64]bool{}
		for _, r := range rows {
			if r.Node == name || d.Shared && room.storage[r.Node] == room.storage[name] {
				free -= int64(r.DiskGB) << 30
				counted[r.ID] = true
			}
		}
		for _, m := range moves {
			if !counted[m.ServerID] && m.DiskStorage == room.storage[name] && (m.Target == name || d.Shared) {
				free -= int64(m.DiskGB) << 30
				counted[m.ServerID] = true
			}
		}
		out[name] = free
	}
	return out, nil
}
