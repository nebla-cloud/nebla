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

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/pve"
)

// PromisedMemory is the full memory of the location's servers by node, in bytes; error servers without a VM don't count.
func PromisedMemory(ctx context.Context, c *ent.Client, locationID int64) (map[string]int64, error) {
	rows, err := c.Server.Query().Where(server.LocationID(locationID), server.NodeNEQ(""),
		server.Or(server.StatusNEQ(StatusError), server.VmidNotNil())).Select(server.FieldNode, server.FieldMemoryMB).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Node] += int64(r.MemoryMB) << 20
	}
	return out, nil
}

// diskReadTimeout bounds the storage reads of one create; past it, disk space isn't checked.
const diskReadTimeout = 5 * time.Second

// nodeDisk is the storage a node's new disks go to, as Proxmox reports it now.
type nodeDisk struct {
	Storage string
	Shared  bool
	Avail   int64
}

// readDisks asks every enabled, online node of loc about its disk storage; a node that can't answer is left out.
func (s *Service) readDisks(ctx context.Context, loc catalog.Location) map[string]nodeDisk {
	out := map[string]nodeDisk{}
	pc, err := s.o.Catalog.ProxmoxFor(ctx, loc.ID)
	if err != nil {
		s.o.Logger.WarnContext(ctx, "placement: disk space not checked", "location_id", loc.ID, "err", err)
		return out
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
			want := n.DiskStorage(loc)
			list, err := pc.Storages(ctx, n.Name)
			i := slices.IndexFunc(list, func(st pve.Storage) bool { return st.ID == want })
			if err != nil || i < 0 {
				s.o.Logger.WarnContext(ctx, "placement: disk space not checked", "location_id", loc.ID, "node", n.Name, "storage", want, "err", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out[n.Name] = nodeDisk{Storage: want, Shared: list[i].Shared, Avail: list[i].Avail}
		})
	}
	wg.Wait()
	return out
}

// diskFree is each known node's room for a new disk: what its storage reports minus the disks still being created there.
func diskFree(ctx context.Context, c *ent.Client, locationID int64, disks map[string]nodeDisk) (map[string]int64, error) {
	rows, err := c.Server.Query().Where(server.LocationID(locationID), server.StatusIn(StatusInitializing, StatusRebuilding)).
		Select(server.FieldNode, server.FieldDiskGB).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for name, d := range disks {
		free := d.Avail
		for _, r := range rows {
			if r.Node == name || d.Shared && disks[r.Node].Storage == d.Storage {
				free -= int64(r.DiskGB) << 30
			}
		}
		out[name] = free
	}
	return out, nil
}
