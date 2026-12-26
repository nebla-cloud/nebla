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

// WebhookDelivery is one event, an audit entry or an alert, on its way to one webhook.
type WebhookDelivery struct{ ent.Schema }

func (WebhookDelivery) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		createdAt(),
		field.Int64("webhook_id").Immutable(),
		// message_id tells receivers which event it is, the same on every retry.
		field.Text("message_id").Immutable(),
		// entry_id is set for audit entries. It has no foreign key: the entry may expire first.
		field.Int64("entry_id").Optional().Nillable().Immutable(),
		field.Text("event").Immutable(),
		// body is kept so that every retry sends the same bytes.
		field.Text("body").Immutable(),
		field.Enum("status").Values("pending", "delivered", "failed", "cancelled").Default("pending"),
		field.Int("attempts").Default(0),
		field.Time("next_attempt_at").Default(time.Now).Annotations(entsql.DefaultExpr("now()")),
		// leased_until is set while it is being sent, so that a crash only delays it.
		field.Time("leased_until").Optional().Nillable(),
		field.Time("last_attempt_at").Optional().Nillable(),
		field.Int("response_code").Optional().Nillable(),
		// error is one of the codes in internal/webhooks, never text from the network.
		field.Text("error").Optional().Nillable(),
	}
}

func (WebhookDelivery) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("webhook", Webhook.Type).Field("webhook_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WebhookDelivery) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("webhook_id", "message_id").Unique().StorageKey("webhook_deliveries_webhook_message_key"),
		index.Fields("webhook_id", "id").StorageKey("webhook_deliveries_webhook_id_idx"),
		index.Fields("webhook_id", "next_attempt_at").StorageKey("webhook_deliveries_due_idx").
			Annotations(entsql.IndexWhere("status = 'pending'")),
		index.Fields("created_at").StorageKey("webhook_deliveries_created_at_idx"),
	}
}
