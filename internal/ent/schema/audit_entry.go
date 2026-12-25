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
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AuditResource is one thing an audit entry is about, named as it was at the time.
type AuditResource struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// AuditChange is one changed field; a secret one says only that it changed.
type AuditChange struct {
	Field  string `json:"field"`
	Old    any    `json:"old,omitempty"`
	New    any    `json:"new,omitempty"`
	Secret bool   `json:"secret,omitempty"`
}

// AuditEntry has no foreign keys: it outlives the users, projects and resources it names.
type AuditEntry struct{ ent.Schema }

func (AuditEntry) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		createdAt(),
		field.Text("event").Immutable(),
		field.Enum("outcome").Values("succeeded", "started", "failed").Default("succeeded").Immutable(),
		field.Enum("actor_kind").Values("user", "token", "system").Immutable(),
		field.Int64("actor_id").Optional().Nillable().Immutable(),
		field.Text("actor_name").Immutable(),
		field.Text("ip").Optional().Nillable().Immutable(),
		// panel_admin marks changes made through an admin route; project owners don't see the IP of those.
		field.Bool("panel_admin").Default(false).Immutable(),
		field.Int64("project_id").Optional().Nillable().Immutable(),
		field.Text("project_name").Default("").Immutable(),
		field.JSON("resources", []AuditResource{}).Immutable(),
		field.JSON("changes", []AuditChange{}).Immutable(),
		field.Int64("action_id").Optional().Nillable().Immutable(),
		field.Text("error_code").Optional().Nillable().Immutable(),
	}
}

func (AuditEntry) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("project_id", "id").StorageKey("audit_entries_project_id_idx"),
		index.Fields("created_at").StorageKey("audit_entries_created_at_idx"),
		index.Fields("action_id").StorageKey("audit_entries_action_id_idx").
			Annotations(entsql.IndexWhere("action_id IS NOT NULL")),
	}
}
