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

// AlertState is what an alert remembers about one target. It exists only while the target is pending or active.
type AlertState struct{ ent.Schema }

func (AlertState) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("alert_id").Immutable(),
		// target is the kind and id, such as "server:12".
		field.Text("target").Immutable(),
		field.Int64("location_id").Immutable(),
		field.Enum("phase").Values("pending", "active"),
		field.Time("since"),
		field.Time("last_seen"),
		field.Time("under_since").Optional().Nillable(),
		field.Float("value"),
		// incident_id is set while active.
		field.Int64("incident_id").Optional().Nillable(),
	}
}

func (AlertState) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("alert", Alert.Type).Field("alert_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("location", Location.Type).Field("location_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (AlertState) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("alert_id", "target").Unique().StorageKey("alert_states_alert_target_key"),
		index.Fields("location_id").StorageKey("alert_states_location_id_idx"),
		index.Fields("incident_id").StorageKey("alert_states_incident_id_idx"),
	}
}
