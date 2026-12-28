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
	"location_enrollment", "ip_pool", "server_type", "image", "os_template", "os_catalog"}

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
	// The database keeps microseconds; a fresh entry may still have more.
	at := r.CreatedAt.UTC().Truncate(time.Microsecond)
	return Encode(payload{ID: MessageID(r.ID), Type: r.Event, Outcome: r.Outcome, CreatedAt: at, Project: r.Project,
		Actor: r.Actor, IP: r.IP, PanelAdmin: r.PanelAdmin, Resources: r.Resources, Changes: r.Changes, ActionID: r.ActionID, ErrorCode: r.ErrorCode})
}

// Follower is an active webhook that follows a topic. ProjectID is 0 for one of the panel.
type Follower struct{ ID, ProjectID int64 }

// Followers returns the webhooks of the project, and of the panel, that follow the topic. projectID is nil for what
// happens outside projects. They stay locked until the transaction ends.
func Followers(ctx context.Context, tx *ent.Client, projectID *int64, topic string) ([]Follower, error) {
	// The lock makes a webhook that is being deleted drop out here instead of failing the insert, and with it the change.
	rows, err := tx.QueryContext(ctx, `SELECT id, coalesce(project_id, 0) FROM webhooks
		WHERE status = 'active' AND (project_id IS NULL OR project_id = $1) AND (topics = '[]' OR topics ? $2)
		ORDER BY id FOR KEY SHARE`, projectID, topic)
	if err != nil {
		return nil, err
	}
	var to []Follower
	for rows.Next() {
		var f Follower
		if err := rows.Scan(&f.ID, &f.ProjectID); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		to = append(to, f)
	}
	return to, errors.Join(rows.Err(), rows.Close())
}

// Message is an event as webhooks get it.
type Message struct {
	ID    string // the same on every retry, and never used for another event
	Event string
	Body  []byte
}

// Encode writes a webhook body.
func Encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
}

// Deliver saves m for a webhook, unless it is already saved. The sender picks it up when the transaction commits.
func Deliver(ctx context.Context, tx *ent.Client, webhookID int64, m Message) error {
	return deliver(ctx, tx, webhookID, nil, m)
}

func deliver(ctx context.Context, tx *ent.Client, webhookID int64, entryID *int64, m Message) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO webhook_deliveries (webhook_id, message_id, entry_id, event, body) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (webhook_id, message_id) DO NOTHING`, webhookID, m.ID, entryID, m.Event, string(m.Body))
	return err
}

// queueDeliveries saves e for every active webhook that follows it.
func queueDeliveries(ctx context.Context, tx *ent.Client, e *ent.AuditEntry) error {
	to, err := Followers(ctx, tx, e.ProjectID, Event(e.Event).Topic())
	if err != nil {
		return err
	}
	for _, f := range to {
		if err := queueDelivery(ctx, tx, e, f.ID, f.ProjectID); err != nil {
			return err
		}
	}
	return nil
}

// queueDelivery saves e for one webhook of projectID, or of the panel when that is 0, unless it is already saved.
func queueDelivery(ctx context.Context, tx *ent.Client, e *ent.AuditEntry, webhookID, projectID int64) error {
	body, err := Payload(RowFor(e, projectID))
	if err != nil {
		return fmt.Errorf("audit: webhook body: %w", err)
	}
	return deliver(ctx, tx, webhookID, &e.ID, Message{ID: MessageID(e.ID), Event: e.Event, Body: body})
}
