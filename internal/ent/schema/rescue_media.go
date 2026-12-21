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
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type RescueMedia struct{ ent.Schema }

func (RescueMedia) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("location_id"),
		field.Text("node"),
		field.Text("storage"),
		field.Text("volid"),
		field.Int64("size"),
		field.Text("digest"),
		field.Text("state"),
		field.Text("upid").Default(""),
		createdAt(),
	}
}

func (RescueMedia) Indexes() []ent.Index {
	return []ent.Index{index.Fields("location_id", "storage", "volid").Unique(), index.Fields("state", "digest")}
}
