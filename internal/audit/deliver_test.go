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

package audit_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/webhook"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func hook(c *ent.Client, projectID int64, topics ...string) *ent.Webhook {
	w := c.Webhook.Create().SetName("w").SetURL("https://hooks.example.com/x").SetTopics(append([]string{}, topics...)).SetSecret([]byte("s"))
	if projectID != 0 {
		w.SetProjectID(projectID)
	}
	return w.SaveX(bg)
}

func queued(c *ent.Client, w *ent.Webhook) []string {
	return c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(w.ID)).Order(ent.Asc(webhookdelivery.FieldID)).
		Select(webhookdelivery.FieldEvent).StringsX(bg)
}

func TestRecordQueuesDeliveries(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	a, b := c.Project.Create().SetName("a").SaveX(bg), c.Project.Create().SetName("b").SaveX(bg)
	ofA, ofB, panel := hook(c, a.ID), hook(c, b.ID), hook(c, 0)
	backups, both := hook(c, a.ID, "backup"), hook(c, a.ID, "backup", "server")
	paused := hook(c, a.ID)
	paused.Update().SetStatus(webhook.StatusPaused).ExecX(bg)

	record(t, sqlDB, bg, audit.Entry{Event: audit.ServerUpdate, ProjectID: a.ID})
	record(t, sqlDB, bg, audit.Entry{Event: audit.SettingsUpdate})

	require.Equal(t, []string{"server.update"}, queued(c, ofA))
	require.Equal(t, []string{"server.update"}, queued(c, both))
	require.Equal(t, []string{"server.update", "settings.update"}, queued(c, panel))
	for _, w := range []*ent.Webhook{ofB, backups, paused} {
		require.Empty(t, queued(c, w))
	}
	d := c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(ofA.ID)).OnlyX(bg)
	require.Equal(t, webhookdelivery.StatusPending, d.Status)
	require.Equal(t, c.AuditEntry.Query().FirstIDX(bg), *d.EntryID)
	require.WithinDuration(t, time.Now(), d.NextAttemptAt, time.Minute)
}

func TestDeliveriesRollBack(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	hook(c, 0)
	boom := errors.New("boom")
	require.ErrorIs(t, db.WithTx(bg, sqlDB, func(_ *sql.Tx, tx *ent.Client) error {
		require.NoError(t, audit.Record(bg, tx, audit.Entry{Event: audit.ServerUpdate}))
		return boom
	}), boom)
	require.Zero(t, c.WebhookDelivery.Query().CountX(bg))
}

// A webhook deleted at the same moment must not fail the change that is being recorded.
func TestDeletedWebhookDoesNotFailTheChange(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	w := hook(c, 0)
	del, err := sqlDB.BeginTx(bg, nil)
	require.NoError(t, err)
	_, err = del.Exec("DELETE FROM webhooks WHERE id = $1", w.ID)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(bg, 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- db.WithTx(ctx, sqlDB, func(_ *sql.Tx, tx *ent.Client) error {
			return audit.Record(ctx, tx, audit.Entry{Event: audit.ServerUpdate})
		})
	}()
	require.Eventually(t, func() bool {
		var n int
		return sqlDB.QueryRow("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()").Scan(&n) == nil && n > 0
	}, 10*time.Second, 5*time.Millisecond)
	require.NoError(t, del.Commit())
	require.NoError(t, <-done)
	require.Equal(t, 1, c.AuditEntry.Query().CountX(bg))
}

func TestProjectPayloadHidesPanelAdminIP(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	p := c.Project.Create().SetName("a").SaveX(bg)
	own, panel := hook(c, p.ID), hook(c, 0)
	ctx := audit.WithActor(bg, audit.Actor{Kind: audit.KindUser, ID: 7, Name: "root@example.com", IP: "203.0.113.9", PanelAdmin: true})
	record(t, sqlDB, ctx, audit.Entry{Event: audit.ServerUpdate, ProjectID: p.ID})
	body := func(w *ent.Webhook) string {
		return c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(w.ID)).OnlyX(bg).Body
	}
	require.NotContains(t, body(own), "203.0.113.9")
	require.Contains(t, body(own), `"ip":null`)
	require.Contains(t, body(panel), `"ip":"203.0.113.9"`)
}

func TestPayload(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	p := c.Project.Create().SetName("R&D <1>").SaveX(bg)
	hook(c, p.ID)
	ctx := audit.WithActor(bg, audit.Actor{Kind: audit.KindUser, ID: 7, Name: "jo@example.com", IP: "203.0.113.9"})
	record(t, sqlDB, ctx, audit.Entry{Event: audit.ServerUpdate, ProjectID: p.ID, Outcome: audit.Failed, ErrorCode: "storage_full", ActionID: 5,
		Resources: []audit.Resource{{Type: "server", ID: 12, Name: "web-1"}},
		Changes:   []audit.Change{{Field: "name", Old: "web", New: "web-1"}, audit.SecretChanged("password")}})
	e := c.AuditEntry.Query().OnlyX(bg)
	got := c.WebhookDelivery.Query().OnlyX(bg).Body
	require.Equal(t, `{"id":"evt_1","type":"server.update","outcome":"failed","created_at":"`+e.CreatedAt.UTC().Format(time.RFC3339Nano)+`",`+
		`"project":{"id":1,"name":"R&D <1>"},"actor":{"kind":"user","id":7,"name":"jo@example.com"},"ip":"203.0.113.9","panel_admin":false,`+
		`"resources":[{"type":"server","id":12,"name":"web-1"}],"changes":[{"field":"name","old":"web","new":"web-1"},{"field":"password","secret":true}],`+
		`"action_id":5,"error_code":"storage_full"}`, got)
	require.True(t, json.Valid([]byte(got)))
}

func TestTopics(t *testing.T) {
	require.Equal(t, "floating_ip", audit.FloatingIPAssign.Topic())
	all := audit.Topics()
	for _, e := range audit.Events() {
		require.Contains(t, all, e.Topic())
	}
	require.Equal(t, len(all), len(slices.Compact(slices.Sorted(slices.Values(all)))), "no repeats")

	// The panel offers the same topics in its groups; those marked true are the panel's own.
	src, err := os.ReadFile("../../web/src/features/audit/describe.ts")
	require.NoError(t, err)
	var project, web []string
	for _, m := range regexp.MustCompile(`(?m)^  group\(\s*'[^']+',\s*'[^']+',\s*\[([^\]]+)\](,\s*true)?,?\s*\)`).FindAllStringSubmatch(string(src), -1) {
		for _, topic := range regexp.MustCompile(`\w+`).FindAllString(m[1], -1) {
			web = append(web, topic)
			if m[2] == "" {
				project = append(project, topic)
			}
		}
	}
	require.ElementsMatch(t, web, all)
	require.ElementsMatch(t, project, audit.ProjectTopics())
	require.Contains(t, audit.ProjectTopics(), audit.ServerMove.Topic())
	require.NotContains(t, audit.ProjectTopics(), audit.NodeMoveServer.Topic(), "it names nodes")
}
