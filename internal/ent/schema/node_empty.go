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
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// NodeEmpty is one run that moves the servers of a node to others.
type NodeEmpty struct{ ent.Schema }

func (NodeEmpty) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "node_empties"}}
}

func (NodeEmpty) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("location_id").Immutable(),
		field.Text("node").Immutable(),
		// restart allows shutting down servers that can't move while running.
		field.Bool("restart").Default(false).Immutable(),
		// firewall is how servers with a firewall go; none was asked for when there were none.
		field.Enum("firewall").Values("none", "live", "restart").Default("none").Immutable(),
		// stopping finishes the open move first. stopped is an admin's stop, failed is Nebla's own.
		field.Enum("status").Values("running", "stopping", "done", "stopped", "failed").Default("running"),
		// reason is why it failed, or what it waits for; for admins only.
		field.Text("reason").Default(""),
		field.Int("failed_in_row").Default(0),
		// stuck_since is since when Proxmox or the node hasn't answered.
		field.Time("stuck_since").Optional().Nillable(),
		// The admin who started it. Without a foreign key, like the audit log's.
		field.Enum("actor_kind").Values("user", "token", "system").Immutable(),
		field.Int64("actor_id").Default(0).Immutable(),
		field.Text("actor_name").Immutable(),
		field.Text("actor_ip").Default("").Immutable(),
		// river_job_id is the job that works on it, so that a lost one is replaced only once.
		field.Int64("river_job_id").Optional().Nillable(),
		createdAt(),
		field.Time("finished_at").Optional().Nillable(),
	}
}

func (NodeEmpty) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("location", Location.Type).Field("location_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.From("items", NodeEmptyItem.Type).Ref("empty"),
	}
}

func (NodeEmpty) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("location_id").Unique().StorageKey("node_empties_location_open_key").
			Annotations(entsql.IndexWhere("finished_at IS NULL")),
		index.Fields("location_id", "node").StorageKey("node_empties_location_node_idx"),
	}
}
