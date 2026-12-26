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
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AlertIncident is one time a target was over an alert's limit. It keeps its own copy of the alert's name and limit,
// because the alert may change or go.
type AlertIncident struct{ ent.Schema }

func (AlertIncident) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		// alert_id has no foreign key: history outlives the alert.
		field.Int64("alert_id").Immutable(),
		field.Int64("project_id").Optional().Nillable().Immutable(),
		field.Text("alert_name").Immutable(),
		field.Text("metric").Immutable(),
		field.Int("limit_value").Immutable(),
		field.Int("for_minutes").Immutable(),
		field.Text("target").Immutable(),
		field.Text("target_name").Immutable(),
		// detail is the mount point for a full disk, else "".
		field.Text("detail").Default(""),
		field.Float("value"),
		field.Float("peak"),
		// peak_detail is the detail that goes with peak: another disk may have become the fullest since.
		field.Text("peak_detail").Default(""),
		// started_at is when the limit was crossed, before the alert's lasting time.
		field.Time("started_at").Immutable(),
		field.Time("ended_at").Optional().Nillable(),
		field.Enum("end_reason").Values("recovered", "stopped", "deleted", "no_longer_matches", "alert_changed", "alert_paused", "alert_deleted").
			Optional().Nillable(),
		// last_notified_at is when the last email about it was queued.
		field.Time("last_notified_at").Default(time.Now),
	}
}

func (AlertIncident) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("project", Project.Type).Field("project_id").Unique().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (AlertIncident) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("project_id", "id").StorageKey("alert_incidents_project_id_idx"),
		index.Fields("alert_id").StorageKey("alert_incidents_alert_id_idx"),
		index.Fields("ended_at").StorageKey("alert_incidents_ended_at_idx"),
	}
}
