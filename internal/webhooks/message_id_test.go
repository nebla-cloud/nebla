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

package webhooks_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// beforeMessageIDs returns the migrations, and the version before deliveries got their own message ids.
func (e *senv) beforeMessageIDs(t *testing.T) (*goose.Provider, int64) {
	t.Helper()
	p, err := goose.NewProvider(goose.DialectPostgres, e.sql, os.DirFS("../db/migrations"))
	require.NoError(t, err)
	var before, last int64
	for _, s := range p.ListSources() {
		if strings.HasSuffix(s.Path, "_webhook_message_ids.sql") {
			before = last
		}
		last = s.Version
	}
	require.NotZero(t, before, "webhook_message_ids migration missing")
	return p, before
}

// A delivery that was waiting when the panel was upgraded still has the id its receiver may have seen before.
func TestExistingDeliveriesKeepTheirID(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusNoContent)
	id, secret := e.put(t, 0, r.URL, "server")
	p, before := e.beforeMessageIDs(t)
	_, err := p.DownTo(bg, before)
	require.NoError(t, err)
	_, err = e.sql.Exec(`INSERT INTO webhook_deliveries (webhook_id, entry_id, event, body) VALUES ($1, 41, 'server.update', '{"id":"evt_41"}')`, id)
	require.NoError(t, err)
	_, err = p.Up(bg)
	require.NoError(t, err)

	e.start(t)
	d := e.waitAttempts(t, id, 1)
	require.Equal(t, "evt_41", d.MessageID)
	require.EqualValues(t, 41, *d.EntryID)
	g := r.got()[0]
	require.Equal(t, "evt_41", g.h.Get("webhook-id"))
	verify(t, secret, g.h, g.body)
}

// Going back can't keep what isn't about an audit entry.
func TestMessageIDsDown(t *testing.T) {
	e := newSendEnv(t)
	id, _ := e.put(t, 0, "https://hooks.example.com", "server")
	e.c.WebhookDelivery.Create().SetWebhookID(id).SetMessageID("alr_1_triggered").SetEvent("alert.triggered").SetBody("{}").ExecX(bg)
	e.c.WebhookDelivery.Create().SetWebhookID(id).SetEntryID(5).SetMessageID("evt_5").SetEvent("server.update").SetBody("{}").ExecX(bg)
	p, before := e.beforeMessageIDs(t)
	_, err := p.DownTo(bg, before)
	require.NoError(t, err)
	var entries int
	require.NoError(t, e.sql.QueryRow(`SELECT sum(entry_id) FROM webhook_deliveries`).Scan(&entries))
	require.Equal(t, 5, entries)
}

func TestResendAlert(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusInternalServerError)
	id, secret := e.put(t, 0, r.URL, "server")
	e.c.WebhookDelivery.Create().SetWebhookID(id).SetMessageID("alr_7_triggered").SetEvent("alert.triggered").SetBody(`{"id":"alr_7_triggered"}`).ExecX(bg)
	e.start(t)
	d := e.waitAttempts(t, id, 1)
	r.status.Store(http.StatusNoContent)
	_, err := e.Resend(bg, 0, id, d.ID)
	require.NoError(t, err)
	eventually(t, func() bool { return e.last(id).Status == "delivered" }, "sent again")
	got := r.got()
	require.Len(t, got, 2)
	for _, g := range got {
		require.Equal(t, "alr_7_triggered", g.h.Get("webhook-id"))
		require.Equal(t, `{"id":"alr_7_triggered"}`, g.body)
		verify(t, secret, g.h, g.body)
	}
}
