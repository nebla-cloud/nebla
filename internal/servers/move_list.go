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
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
)

// NodeServer is a server as a node's admin list shows it.
type NodeServer struct {
	ID             int64
	Name           string
	ProjectID      int64
	ProjectName    string
	Status         string
	MemoryMB       int
	DiskGB         int
	PlacementGroup *PlacementGroupRef
	// Move is the open move, or else the last one; nil if it never moved.
	Move *NodeMove
}

// NodeMove is one move of a server; for admins only.
type NodeMove struct {
	ID, ActionID int64
	// Status is the action's.
	Status   string
	From, To string
	Started  time.Time
	Finished *time.Time
	Note     string
}

// NodeServers lists the servers on a node, with a fixed number of queries. For admins only.
func (s *Service) NodeServers(ctx context.Context, locationID, nodeID int64, page, perPage int) ([]NodeServer, int, error) {
	n, err := s.o.Ent.Node.Query().Where(node.ID(nodeID), node.LocationID(locationID)).Only(ctx)
	if err != nil {
		return nil, 0, notFound(err)
	}
	q := s.o.Ent.Server.Query().Where(server.LocationID(locationID), server.Node(n.Name))
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	page, perPage = max(page, 1), max(perPage, 1)
	rows, err := q.Order(server.ByID()).Offset((page - 1) * perPage).Limit(perPage).WithProject().WithPlacementGroup().All(ctx)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	moves, err := s.lastMoves(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]NodeServer, len(rows))
	for i, r := range rows {
		out[i] = NodeServer{ID: r.ID, Name: r.Name, ProjectID: r.ProjectID, ProjectName: r.Edges.Project.Name, Status: string(r.Status),
			MemoryMB: r.MemoryMB, DiskGB: r.DiskGB, Move: moves[r.ID]}
		if g := r.Edges.PlacementGroup; g != nil {
			out[i].PlacementGroup = &PlacementGroupRef{ID: g.ID, Name: g.Name}
		}
	}
	return out, total, nil
}

// lastMoves is each server's newest move, which is the open one if there is any.
func (s *Service) lastMoves(ctx context.Context, serverIDs []int64) (map[int64]*NodeMove, error) {
	var last []struct {
		ServerID int64 `json:"server_id"`
		Max      int64 `json:"max"`
	}
	err := s.o.Ent.ServerMove.Query().Where(servermove.ServerIDIn(serverIDs...)).
		GroupBy(servermove.FieldServerID).Aggregate(ent.Max(servermove.FieldID)).Scan(ctx, &last)
	if err != nil || len(last) == 0 {
		return nil, err
	}
	ids := make([]int64, len(last))
	for i, l := range last {
		ids[i] = l.Max
	}
	moves, err := s.o.Ent.ServerMove.Query().Where(servermove.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for i, m := range moves {
		ids[i] = m.ActionID
	}
	acts, err := s.o.Ent.Action.Query().Where(action.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	status := map[int64]string{}
	for _, a := range acts {
		status[a.ID] = string(a.Status)
	}
	out := map[int64]*NodeMove{}
	for _, m := range moves {
		out[m.ServerID] = &NodeMove{ID: m.ID, ActionID: m.ActionID, Status: status[m.ActionID], From: m.Source, To: m.Target,
			Started: m.CreatedAt, Finished: m.FinishedAt, Note: m.Note}
	}
	return out, nil
}
