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

// Alert tells people when a metric crosses a limit. One without a project belongs to the panel.
type Alert struct{ ent.Schema }

func (Alert) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		createdAt(),
		field.Int64("project_id").Optional().Nillable().Immutable(),
		field.Text("name"),
		field.Text("metric"),
		field.Int("limit_value"),
		// for_minutes is 0 for metrics that trigger at once.
		field.Int("for_minutes"),
		field.Enum("scope").Values("all", "label", "chosen"),
		field.Text("selector").Default(""),
		// targets are the chosen ones, written as in alert_states.
		field.JSON("targets", []string{}),
		field.Enum("remind").Values("never", "hourly", "daily").Default("never"),
		field.Bool("enabled").Default(true),
	}
}

func (Alert) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("project", Project.Type).Field("project_id").Unique().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.From("recipients", AlertRecipient.Type).Ref("alert"),
		edge.From("states", AlertState.Type).Ref("alert"),
	}
}

func (Alert) Indexes() []ent.Index {
	return []ent.Index{index.Fields("project_id").StorageKey("alerts_project_id_idx")}
}
