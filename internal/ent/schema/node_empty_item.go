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

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// NodeEmptyItem is one server of a run that empties a node.
type NodeEmptyItem struct{ ent.Schema }

func (NodeEmptyItem) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("empty_id").Immutable(),
		// server_id is null once the server is deleted.
		field.Int64("server_id").Optional().Nillable(),
		field.Text("server_name").Immutable(),
		field.Int("position").Immutable(),
		// waiting servers are tried again. not_started ones moved but are off. gone ones were
		// deleted or left the node some other way.
		field.Enum("state").Values("queued", "waiting", "moving", "moved", "not_started", "skipped", "failed", "gone").Default("queued"),
		// reason is for admins only.
		field.Text("reason").Default(""),
		field.Time("waiting_since").Optional().Nillable(),
		// move_id is saved in the transaction that starts the move, so that none is ever forgotten.
		field.Int64("move_id").Optional().Nillable(),
	}
}

func (NodeEmptyItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("empty", NodeEmpty.Type).Field("empty_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("server", Server.Type).Field("server_id").Unique().
			Annotations(entsql.OnDelete(entsql.SetNull)),
		edge.To("move", ServerMove.Type).Field("move_id").Unique().
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

func (NodeEmptyItem) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("empty_id", "server_id").Unique().StorageKey("node_empty_items_empty_server_key"),
		index.Fields("server_id").StorageKey("node_empty_items_server_id_idx"),
		index.Fields("move_id").StorageKey("node_empty_items_move_id_idx"),
	}
}
