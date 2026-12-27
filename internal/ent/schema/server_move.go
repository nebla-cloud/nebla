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

// ServerMove is a server's move to another node. While finished_at is null it holds room on both nodes.
type ServerMove struct{ ent.Schema }

func (ServerMove) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("server_id").Immutable(),
		field.Int64("location_id").Immutable(),
		// action_id has no FK, like the audit log's.
		field.Int64("action_id").Immutable(),
		field.Text("source").Immutable(),
		field.Text("target").Immutable(),
		// off servers stay off; restart shuts the server down and starts it on the target.
		field.Enum("mode").Values("live", "off", "restart"),
		field.Bool("was_running").Default(false),
		// memory_mb and disk_gb are what the move needs on the target.
		field.Int("memory_mb"),
		field.Int("disk_gb"),
		// disk_storage is where the local disks go on the target; "" means nothing is copied.
		field.Text("disk_storage").Default(""),
		// iso_volid is the ISO to put back, set just before the drive is emptied.
		field.Text("iso_volid").Optional().Nillable(),
		// shutdown_sent_at is saved before a restart move's shutdown is sent. Without it the server isn't started again.
		field.Time("shutdown_sent_at").Optional().Nillable(),
		// lock_wait_since is since when the move has been held up by Proxmox: by a lock before the copy, before the start or
		// before the CD drive is changed, by a task that can't be read, or by a node that doesn't say what it runs. Each wait
		// has its own limit, and this is cleared when it ends.
		field.Time("lock_wait_since").Optional().Nillable(),
		// migrate_idle_since is since when Proxmox has had the VM locked for a migration without running one.
		field.Time("migrate_idle_since").Optional().Nillable(),
		// node_gone_since is since when the cluster's list of nodes has lacked the source or the target.
		field.Time("node_gone_since").Optional().Nillable(),
		// step is the last finished job step, so retries resume.
		field.Int("step").Default(0),
		// asked_at is saved before Proxmox is asked to migrate, upid once it answered.
		field.Text("upid").Optional().Nillable(),
		field.Time("asked_at").Optional().Nillable(),
		// target_had are the VM's volumes on disk_storage before Proxmox was asked, so that a copy left behind can be named.
		field.JSON("target_had", []string{}).Default([]string{}).Annotations(entsql.Default("[]")),
		// failure is why the move is being undone, saved first so that a retry goes on undoing it; for admins only.
		field.Text("failure").Default(""),
		// note is for admins only.
		field.Text("note").Default(""),
		// iso_pending marks a finished move whose ISO still has to be written.
		field.Bool("iso_pending").Default(false),
		// iso_left marks a move whose old ISO, iso_volid, still has to be deleted on the source: it holds the user data.
		field.Bool("iso_left").Default(false),
		createdAt(),
		field.Time("finished_at").Optional().Nillable(),
	}
}

func (ServerMove) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("server", Server.Type).Field("server_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("location", Location.Type).Field("location_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.NoAction)),
	}
}

func (ServerMove) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("server_id").Unique().StorageKey("server_moves_server_open_key").
			Annotations(entsql.IndexWhere("finished_at IS NULL")),
		index.Fields("action_id").Unique().StorageKey("server_moves_action_id_key"),
		index.Fields("location_id").StorageKey("server_moves_location_id_idx"),
	}
}
