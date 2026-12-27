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

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
)

// openMoves are the location's unfinished moves; each counts on its target as well as its source. Read them before the
// servers: one that lands and finishes in between then still counts on both.
func openMoves(ctx context.Context, c *ent.Client, locationID int64) ([]*ent.ServerMove, error) {
	return c.ServerMove.Query().Where(servermove.LocationID(locationID), servermove.FinishedAtIsNil()).
		WithServer().Order(servermove.ByID()).All(ctx)
}

// movesInGroup are the moves of the group's servers.
func movesInGroup(moves []*ent.ServerMove, groupID int64) []*ent.ServerMove {
	var out []*ent.ServerMove
	for _, m := range moves {
		// The server is nil when it was deleted during the read.
		if s := m.Edges.Server; s != nil && s.PlacementGroupID != nil && *s.PlacementGroupID == groupID {
			out = append(out, m)
		}
	}
	return out
}

// heldNodes are the nodes row holds: its own, and both of its open move.
func heldNodes(row *ent.Server, moves []*ent.ServerMove) []string {
	out := []string{row.Node}
	if i := slices.IndexFunc(moves, func(m *ent.ServerMove) bool { return m.ServerID == row.ID }); i >= 0 {
		out = append(out, moves[i].Source, moves[i].Target)
	}
	return out
}
