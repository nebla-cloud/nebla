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

// Webhook is where audit events are sent. One without a project belongs to the panel and gets every event.
type Webhook struct{ ent.Schema }

func (Webhook) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		createdAt(),
		field.Int64("project_id").Optional().Nillable().Immutable(),
		field.Text("name"),
		// url often has a secret in its path, so logs and audit entries only show its host.
		field.Text("url").Sensitive(),
		// topics are the event names before the dot; none means all.
		field.JSON("topics", []string{}),
		// secret is the signing key, sealed with crypto.Box.
		field.Bytes("secret").Sensitive(),
		field.Enum("status").Values("active", "paused").Default("active"),
		field.Enum("paused_reason").Values("manual", "failing").Optional().Nillable(),
		// failing_since is the first failure after the last success.
		field.Time("failing_since").Optional().Nillable(),
	}
}

func (Webhook) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("project", Project.Type).Field("project_id").Unique().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Webhook) Indexes() []ent.Index {
	return []ent.Index{index.Fields("project_id").StorageKey("webhooks_project_id_idx")}
}
