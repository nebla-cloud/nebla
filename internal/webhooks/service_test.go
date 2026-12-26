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
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/stretchr/testify/require"
)

var bg = context.Background()

// resolver answers with a public address for every name except those listed.
type resolver map[string]string

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ip, ok := r[host]; ok {
		if ip == "" {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
}

type wenv struct {
	*webhooks.Service
	c    *ent.Client
	sql  *sql.DB
	a, b int64
}

func newBox(t *testing.T, secret string) *crypto.Box {
	t.Helper()
	box, err := crypto.NewBox([]byte(strings.Repeat(secret, 32)))
	require.NoError(t, err)
	return box
}

func newEnv(t *testing.T) *wenv {
	t.Helper()
	c, sqlDB := testutil.NewEntSQL(t)
	return &wenv{Service: webhooks.New(webhooks.Options{Ent: c, Box: newBox(t, "k"), Resolver: resolver{"inside.example.com": "10.0.0.5", "unknown.example.com": ""}}),
		c: c, sql: sqlDB, a: c.Project.Create().SetName("a").SaveX(bg).ID, b: c.Project.Create().SetName("b").SaveX(bg).ID}
}

func in(url string, topics ...string) webhooks.Input {
	return webhooks.Input{Name: "bot", URL: url, Topics: topics}
}

func (e *wenv) add(t *testing.T, projectID int64, topics ...string) webhooks.Webhook {
	t.Helper()
	w, _, err := e.Create(bg, projectID, in("https://hooks.example.com/x", topics...))
	require.NoError(t, err)
	return w
}

func (e *wenv) record(t *testing.T, en audit.Entry) {
	t.Helper()
	require.NoError(t, db.InTx(bg, e.c, func(tx *ent.Client) error { return audit.Record(bg, tx, en) }))
}

func requireCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.Equal(t, code, ae.Code, ae.Msg)
	require.Equal(t, status, ae.Status)
}

func TestCreateLimits(t *testing.T) {
	e := newEnv(t)
	for range 9 {
		e.add(t, e.a)
	}
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = e.Create(bg, e.a, in("https://hooks.example.com")) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		requireCode(t, err, 422, "webhook_limit")
	}
	require.Equal(t, 1, ok, "only the tenth fits")
	for range 10 {
		e.add(t, 0)
	}
	_, _, err := e.Create(bg, 0, in("https://hooks.example.com"))
	requireCode(t, err, 422, "webhook_limit")
	e.add(t, e.b)
}

func TestURLRules(t *testing.T) {
	e := newEnv(t)
	inside := []string{"http://hooks.example.com", "https://127.0.0.1/x", "https://10.0.0.1", "https://[::1]", "https://inside.example.com"}
	for _, u := range inside {
		_, _, err := e.Create(bg, e.a, in(u))
		requireCode(t, err, 422, "webhook_url_invalid")
		w, _, err := e.Create(bg, 0, in(u))
		require.NoError(t, err, u)
		require.Equal(t, u, w.URL)
	}
	w := e.add(t, e.a)
	for _, u := range []string{"", "hooks.example.com", "ftp://hooks.example.com", "https://user:pw@example.com", "https://me@example.com",
		"https://example.com/" + strings.Repeat("a", 2100)} {
		for _, p := range []int64{e.a, 0} {
			_, _, err := e.Create(bg, p, in(u))
			requireCode(t, err, 422, "webhook_url_invalid")
		}
		_, err := e.Update(bg, e.a, w.ID, in(u))
		requireCode(t, err, 422, "webhook_url_invalid")
	}
}

// Otherwise a project owner could find out which names exist inside the panel's network.
func TestUnknownHostIsRefusedLikeAnInsideOne(t *testing.T) {
	e := newEnv(t)
	_, _, inside := e.Create(bg, e.a, in("https://inside.example.com"))
	_, _, unknown := e.Create(bg, e.a, in("https://unknown.example.com"))
	requireCode(t, inside, 422, "webhook_url_invalid")
	require.Equal(t, inside, unknown)
}

func TestInputRules(t *testing.T) {
	e := newEnv(t)
	for _, bad := range []webhooks.Input{
		{Name: " ", URL: "https://a.example.com"}, {Name: strings.Repeat("n", 101), URL: "https://a.example.com"},
		in("https://a.example.com", "nope"), in("https://a.example.com", "user"),
	} {
		_, _, err := e.Create(bg, e.a, bad)
		requireCode(t, err, 422, "invalid_input")
	}
	w, _, err := e.Create(bg, 0, in("https://a.example.com", "user", "server", "user"))
	require.NoError(t, err, "the panel's own topics are for panel webhooks")
	require.Equal(t, []string{"user", "server"}, w.Topics)
	_, _, err = e.Create(bg, e.a, webhooks.Input{Name: strings.Repeat("名", 100), URL: "https://a.example.com"})
	require.NoError(t, err, "characters count, not bytes")
}

func TestSecretIsSealed(t *testing.T) {
	e := newEnv(t)
	w, secret, err := e.Create(bg, e.a, in("https://hooks.example.com"))
	require.NoError(t, err)
	raw, ok := strings.CutPrefix(secret, "whsec_")
	require.True(t, ok)
	key, err := base64.StdEncoding.DecodeString(raw)
	require.NoError(t, err)
	require.Len(t, key, 32)
	require.NotContains(t, string(e.c.Webhook.GetX(bg, w.ID).Secret), string(key))
	second, err := e.RotateSecret(bg, e.a, w.ID)
	require.NoError(t, err)
	require.NotEqual(t, secret, second)

	list, err := e.List(bg, e.a)
	require.NoError(t, err)
	require.False(t, list[0].NeedsSecret)
	other := webhooks.New(webhooks.Options{Ent: e.c, Box: newBox(t, "z")})
	list, err = other.List(bg, e.a)
	require.NoError(t, err)
	require.True(t, list[0].NeedsSecret, "the panel's own key changed")
}

func TestWebhookEntriesHideTheURL(t *testing.T) {
	e := newEnv(t)
	e.add(t, 0)
	w, secret, err := e.Create(bg, e.a, in("https://hooks.example.com:8443/MARKER?token=MARKER"))
	require.NoError(t, err)
	_, err = e.Update(bg, e.a, w.ID, webhooks.Input{Name: "new", URL: "https://hooks.example.com:8443/MARKER2", Topics: []string{"server"}})
	require.NoError(t, err)
	_, err = e.Update(bg, e.a, w.ID, webhooks.Input{Name: "new", URL: "https://other.example.com/MARKER2", Topics: []string{"server"}})
	require.NoError(t, err)
	_, err = e.Update(bg, e.a, w.ID, webhooks.Input{Name: "new", URL: "https://other.example.com/MARKER2", Topics: []string{"server"}})
	require.NoError(t, err)
	next, err := e.RotateSecret(bg, e.a, w.ID)
	require.NoError(t, err)
	require.NoError(t, e.Delete(bg, e.a, w.ID))

	es := e.c.AuditEntry.Query().Where().Order(ent.Asc("id")).AllX(bg)
	var got []string
	for _, en := range es[1:] {
		got = append(got, en.Event)
		require.Equal(t, e.a, *en.ProjectID)
		require.Equal(t, "webhook", en.Resources[0].Type)
		require.NotEmpty(t, en.Resources[0].Name)
	}
	require.Equal(t, []string{"webhook.create", "webhook.update", "webhook.update", "webhook.rotate_secret", "webhook.delete"}, got,
		"saving the same values again records nothing")
	require.Contains(t, es[1].Changes, audit.Change{Field: "url", New: "https://hooks.example.com:8443"})
	require.Equal(t, []audit.Change{{Field: "name", Old: "bot", New: "new"}, {Field: "url", Secret: true},
		{Field: "topics", Old: []any{}, New: []any{"server"}}}, es[2].Changes)
	require.Equal(t, []audit.Change{{Field: "url", Old: "https://hooks.example.com:8443", New: "https://other.example.com"}}, es[3].Changes)
	require.Equal(t, []audit.Change{{Field: "secret", Secret: true}}, es[4].Changes)

	rows, err := e.sql.Query(`SELECT changes::text || resources::text FROM audit_entries UNION ALL SELECT body FROM webhook_deliveries`)
	require.NoError(t, err)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		require.NotContains(t, s, "MARKER")
		require.NotContains(t, s, secret)
		require.NotContains(t, s, next)
		n++
	}
	require.Greater(t, n, 10)
}

func TestOtherProjectIsNotFound(t *testing.T) {
	e := newEnv(t)
	ofA, panel := e.add(t, e.a), e.add(t, 0)
	e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: e.a})
	del := e.c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(ofA.ID)).FirstIDX(bg)
	for _, x := range []struct{ project, id int64 }{{e.b, ofA.ID}, {0, ofA.ID}, {e.a, panel.ID}, {e.a, 999}} {
		_, err := e.Update(bg, x.project, x.id, in("https://a.example.com"))
		requireCode(t, err, 404, "webhook_not_found")
		_, err = e.SetPaused(bg, x.project, x.id, true)
		requireCode(t, err, 404, "webhook_not_found")
		_, err = e.RotateSecret(bg, x.project, x.id)
		requireCode(t, err, 404, "webhook_not_found")
		requireCode(t, e.Delete(bg, x.project, x.id), 404, "webhook_not_found")
		_, err = e.Test(bg, x.project, x.id)
		requireCode(t, err, 404, "webhook_not_found")
		_, err = e.Deliveries(bg, x.project, x.id, 0, 10)
		requireCode(t, err, 404, "webhook_not_found")
		_, err = e.Resend(bg, x.project, x.id, del)
		requireCode(t, err, 404, "webhook_not_found")
	}
	second := e.add(t, e.a)
	_, err := e.Resend(bg, e.a, second.ID, del)
	requireCode(t, err, 404, "webhook_not_found")
	list, err := e.List(bg, e.b)
	require.NoError(t, err)
	require.Empty(t, list)
}

func (e *wenv) events(t *testing.T, projectID, id int64) []string {
	t.Helper()
	ds, err := e.Deliveries(bg, projectID, id, 0, 100)
	require.NoError(t, err)
	out := []string{}
	for _, d := range ds {
		out = append(out, d.Event)
	}
	return out
}

func TestTestDelivery(t *testing.T) {
	e := newEnv(t)
	servers, all := e.add(t, e.a, "server"), e.add(t, e.a, "server", "webhook")
	quiet := e.add(t, e.a, "backup")
	before := e.events(t, e.a, all.ID)
	d, err := e.Test(bg, e.a, servers.ID)
	require.NoError(t, err)
	require.Equal(t, "webhook.test", d.Event)
	require.Equal(t, "pending", d.Status)
	require.Equal(t, []string{"webhook.test"}, e.events(t, e.a, servers.ID), "even though it doesn't follow webhooks")
	require.Empty(t, e.events(t, e.a, quiet.ID))
	require.Len(t, e.events(t, e.a, all.ID), len(before)+1, "it follows webhooks, tests included")
	_, err = e.Test(bg, e.a, all.ID)
	require.NoError(t, err)
	require.Len(t, e.events(t, e.a, all.ID), len(before)+2, "once, not twice")
}

func TestPauseCancelsWaiting(t *testing.T) {
	e := newEnv(t)
	w := e.add(t, e.a, "server")
	e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: e.a})
	got, err := e.SetPaused(bg, e.a, w.ID, true)
	require.NoError(t, err)
	require.Equal(t, "paused", got.Status)
	require.Equal(t, "manual", got.PausedReason)
	require.Equal(t, "cancelled", got.LastDelivery.Status)
	_, err = e.SetPaused(bg, e.a, w.ID, true)
	require.NoError(t, err)
	last := e.c.AuditEntry.Query().Where().Order(ent.Desc("id")).FirstX(bg)
	require.Equal(t, []audit.Change{{Field: "status", Old: "active", New: "paused"}}, last.Changes, "pausing twice records one entry")

	e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: e.a})
	require.Len(t, e.events(t, e.a, w.ID), 1, "nothing is saved for later while it is paused")
	_, err = e.Test(bg, e.a, w.ID)
	requireCode(t, err, 409, "webhook_paused")
	_, err = e.Resend(bg, e.a, w.ID, got.LastDelivery.ID)
	requireCode(t, err, 409, "webhook_paused")
}

// Every change notifies the other webhooks too, so changing several at once must not deadlock.
func TestChangesAtTheSameTime(t *testing.T) {
	e := newEnv(t)
	var ws []webhooks.Webhook
	for range 6 {
		ws = append(ws, e.add(t, e.a))
	}
	var wg sync.WaitGroup
	errs := make([]error, 60)
	for i := range errs {
		wg.Go(func() {
			w := ws[i%len(ws)]
			if i >= 54 {
				errs[i] = e.Delete(bg, e.a, w.ID)
			} else if _, err := e.RotateSecret(bg, e.a, w.ID); err != nil && err.Error() != "webhook_not_found: webhook not found" {
				errs[i] = err
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
}

func TestResumeClearsFailing(t *testing.T) {
	e := newEnv(t)
	w := e.add(t, e.a)
	_, err := e.SetPaused(bg, e.a, w.ID, true)
	require.NoError(t, err)
	e.c.Webhook.UpdateOneID(w.ID).SetFailingSince(time.Now().Add(-99 * time.Hour)).SetPausedReason("failing").ExecX(bg)
	got, err := e.SetPaused(bg, e.a, w.ID, false)
	require.NoError(t, err)
	require.Equal(t, "active", got.Status)
	require.Empty(t, got.PausedReason)
	require.Nil(t, e.c.Webhook.GetX(bg, w.ID).FailingSince)
}

func TestResend(t *testing.T) {
	e := newEnv(t)
	w := e.add(t, e.a, "server")
	e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: e.a})
	d := e.c.WebhookDelivery.Query().OnlyX(bg)
	d.Update().SetStatus("failed").SetAttempts(9).SetError("timeout").SetNextAttemptAt(time.Now().Add(-time.Hour)).ExecX(bg)
	got, err := e.Resend(bg, e.a, w.ID, d.ID)
	require.NoError(t, err)
	require.Equal(t, "pending", got.Status)
	require.Zero(t, got.Attempts)
	require.Empty(t, got.Error)
	require.WithinDuration(t, time.Now(), *got.NextAttemptAt, time.Minute)
	after := e.c.WebhookDelivery.Query().OnlyX(bg)
	require.Equal(t, d.MessageID, after.MessageID)
	require.Equal(t, d.Body, after.Body)

	// One being sent right now is left alone.
	after.Update().SetAttempts(1).SetLeasedUntil(time.Now().Add(time.Minute)).ExecX(bg)
	got, err = e.Resend(bg, e.a, w.ID, d.ID)
	require.NoError(t, err)
	require.Equal(t, 1, got.Attempts)
}

func TestDeliveriesPage(t *testing.T) {
	e := newEnv(t)
	w := e.add(t, e.a, "server")
	for range 5 {
		e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: e.a})
	}
	first, err := e.Deliveries(bg, e.a, w.ID, 0, 3)
	require.NoError(t, err)
	second, err := e.Deliveries(bg, e.a, w.ID, first[2].ID, 3)
	require.NoError(t, err)
	require.Len(t, first, 3)
	require.Len(t, second, 2)
	require.Greater(t, first[0].ID, first[1].ID)
	require.Greater(t, first[2].ID, second[0].ID)
}
