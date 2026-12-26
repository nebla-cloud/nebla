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

package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
)

// Topic is what the event is about: the part before the dot. Webhooks choose events by topic, so that a new event
// reaches everyone who already follows its topic.
func (e Event) Topic() string {
	topic, _, _ := strings.Cut(string(e), ".")
	return topic
}

// panelTopics never happen inside a project.
var panelTopics = []string{"session", "user", "passkey", "settings", "email_settings", "sso_settings", "location", "node",
	"location_enrollment", "ip_pool", "server_type", "image", "os_template"}

// Topics lists every topic, in the order of Events.
func Topics() []string {
	var out []string
	for _, e := range events {
		if t := e.Topic(); !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// ProjectTopics lists the topics a project's webhook can get.
func ProjectTopics() []string {
	return slices.DeleteFunc(Topics(), func(t string) bool { return slices.Contains(panelTopics, t) })
}

// payload is Row with the names webhook receivers expect.
type payload struct {
	ID         string      `json:"id"`
	Type       Event       `json:"type"`
	Outcome    string      `json:"outcome"`
	CreatedAt  time.Time   `json:"created_at"`
	Project    *RowProject `json:"project"`
	Actor      RowActor    `json:"actor"`
	IP         *string     `json:"ip"`
	PanelAdmin bool        `json:"panel_admin"`
	Resources  []Resource  `json:"resources"`
	Changes    []Change    `json:"changes"`
	ActionID   *int64      `json:"action_id"`
	ErrorCode  *string     `json:"error_code"`
}

// MessageID identifies an entry to webhook receivers, the same on every retry.
func MessageID(entryID int64) string { return "evt_" + strconv.FormatInt(entryID, 10) }

// Payload is the body webhooks get for r.
func Payload(r Row) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	// The database keeps microseconds; a fresh entry may still have more.
	at := r.CreatedAt.UTC().Truncate(time.Microsecond)
	err := enc.Encode(payload{ID: MessageID(r.ID), Type: r.Event, Outcome: r.Outcome, CreatedAt: at, Project: r.Project,
		Actor: r.Actor, IP: r.IP, PanelAdmin: r.PanelAdmin, Resources: r.Resources, Changes: r.Changes, ActionID: r.ActionID, ErrorCode: r.ErrorCode})
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
}

type target struct{ id, projectID int64 }

// queueDeliveries saves e for every active webhook that follows it.
func queueDeliveries(ctx context.Context, tx *ent.Client, e *ent.AuditEntry) error {
	// The lock makes a webhook that is being deleted drop out here instead of failing the insert, and with it the change.
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(project_id, 0) FROM webhooks
		WHERE status = 'active' AND (project_id IS NULL OR project_id = $1) AND (topics = '[]' OR topics ? $2)
		ORDER BY id FOR KEY SHARE`, e.ProjectID, Event(e.Event).Topic())
	if err != nil {
		return err
	}
	var to []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.projectID); err != nil {
			return errors.Join(err, rows.Close())
		}
		to = append(to, t)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, t := range to {
		if err := QueueDelivery(ctx, tx, e, t.id, t.projectID); err != nil {
			return err
		}
	}
	return nil
}

// QueueDelivery saves e for one webhook of projectID, or of the panel when that is 0, unless it is already saved.
func QueueDelivery(ctx context.Context, tx *ent.Client, e *ent.AuditEntry, webhookID, projectID int64) error {
	body, err := Payload(RowFor(e, projectID))
	if err != nil {
		return fmt.Errorf("audit: webhook body: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO webhook_deliveries (webhook_id, entry_id, event, body) VALUES ($1, $2, $3, $4)
		ON CONFLICT (webhook_id, entry_id) DO NOTHING`, webhookID, e.ID, e.Event, string(body))
	return err
}
