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

// ServerDiskReading is the last look at how full a server's disks are. Only servers under a disk alert are looked at.
type ServerDiskReading struct{ ent.Schema }

func (ServerDiskReading) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("server_id").Immutable(),
		// percent and mount are those of the fullest filesystem; percent is null when it couldn't be read.
		field.Float("percent").Optional().Nillable(),
		field.Text("mount").Default(""),
		// reason is why it couldn't be read.
		field.Enum("reason").Values("agent_off", "agent_not_answering", "not_allowed").Optional().Nillable(),
		field.Time("checked_at"),
	}
}

func (ServerDiskReading) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("server", Server.Type).Field("server_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (ServerDiskReading) Indexes() []ent.Index {
	return []ent.Index{index.Fields("server_id").Unique().StorageKey("server_disk_readings_server_id_key")}
}
