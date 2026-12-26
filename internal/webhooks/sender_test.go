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
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/webhook"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/stretchr/testify/require"
)

// The example of the Standard Webhooks libraries.
func TestSignVectors(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString("MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	require.NoError(t, err)
	require.Equal(t, "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=",
		webhooks.Sign(key, "msg_p5jXN8AQM9LWM0D4loKWxJek", time.Unix(1614265330, 0), []byte(`{"test": 2432232314}`)))
}

// verify is written from the specification, apart from Sign.
func verify(t *testing.T, secret string, h http.Header, body string) {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	require.NoError(t, err)
	m := hmac.New(sha256.New, key)
	_, _ = io.WriteString(m, h.Get("webhook-id")+"."+h.Get("webhook-timestamp")+"."+body)
	require.Equal(t, "v1,"+base64.StdEncoding.EncodeToString(m.Sum(nil)), h.Get("webhook-signature"))
}

type got struct {
	method, path, body string
	h                  http.Header
}

// receiver answers with status and keeps what it got.
type receiver struct {
	*httptest.Server
	status atomic.Int32
	mu     sync.Mutex
	all    []got
}

func newReceiver(t *testing.T, status int) *receiver {
	r := &receiver{}
	r.status.Store(int32(status))
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		r.all = append(r.all, got{q.Method, q.URL.RequestURI(), string(b), q.Header})
		r.mu.Unlock()
		if r.status.Load() == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(int(r.status.Load()))
		_, _ = io.WriteString(w, "RESPONSE-MARKER")
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) got() []got {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]got{}, r.all...)
}

type mailbox struct {
	mu   sync.Mutex
	sent map[string]mail.Message
	n    int
}

func (m *mailbox) Send(_ context.Context, to string, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sent == nil {
		m.sent = map[string]mail.Message{}
	}
	m.sent[to] = msg
	m.n++
	return nil
}

func (m *mailbox) to() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for k := range m.sent {
		out = append(out, k)
	}
	return out
}

// clock is real time plus what the test adds.
type clock struct{ ahead atomic.Int64 }

func (c *clock) now() time.Time      { return time.Now().Add(time.Duration(c.ahead.Load())) }
func (c *clock) add(d time.Duration) { c.ahead.Add(int64(d)) }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type senv struct {
	*wenv
	clock *clock
	mail  *mailbox
	logs  *syncBuf
	o     webhooks.SenderOptions
}

func newSendEnv(t *testing.T) *senv {
	t.Helper()
	e := &senv{wenv: newEnv(t), clock: &clock{}, mail: &mailbox{}, logs: &syncBuf{}}
	e.o = webhooks.SenderOptions{Ent: e.c, Box: newBox(t, "k"), Mail: e.mail, BaseURL: "https://panel.example.com", Version: "t",
		Logger: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: e.clock.now}
	return e
}

// start runs a sender until stop, which waits for it.
func (e *senv) start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { webhooks.NewSender(e.o).Run(ctx); close(done) }()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(stop)
	return stop
}

// anyAddress lets project webhooks reach test servers.
func (e *senv) anyAddress() {
	e.o = e.o.WithClient(func(fetch.Mode) *http.Client { return fetch.NewWebhookClient(fetch.ModeAny, "t") })
}

// put saves a webhook without the checks of Create.
func (e *senv) put(t *testing.T, projectID int64, url string, topics ...string) (id int64, secret string) {
	t.Helper()
	w, secret, err := e.Create(bg, projectID, in("https://hooks.example.com", topics...))
	require.NoError(t, err)
	e.c.Webhook.UpdateOneID(w.ID).SetURL(url).ExecX(bg)
	return w.ID, secret
}

func (e *senv) change(t *testing.T, projectID int64) {
	e.record(t, audit.Entry{Event: audit.ServerUpdate, ProjectID: projectID})
}

func (e *senv) last(id int64) *ent.WebhookDelivery {
	return e.c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(id)).Order(ent.Desc("id")).FirstX(bg)
}

func eventually(t *testing.T, f func() bool, msg string) {
	t.Helper()
	require.Eventually(t, f, 15*time.Second, 10*time.Millisecond, msg)
}

func (e *senv) waitAttempts(t *testing.T, id int64, n int) *ent.WebhookDelivery {
	t.Helper()
	eventually(t, func() bool { return e.last(id).Attempts == n }, "attempt "+strconv.Itoa(n))
	return e.last(id)
}

func TestDelivers(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusNoContent)
	id, secret := e.put(t, 0, r.URL+"/in?k=1", "server")
	e.start(t)
	e.change(t, e.a)
	d := e.waitAttempts(t, id, 1)
	require.Equal(t, webhookdelivery.StatusDelivered, d.Status)
	require.Equal(t, 204, *d.ResponseCode)
	require.Nil(t, d.Error)
	require.NotNil(t, d.LastAttemptAt)
	require.Len(t, r.got(), 1)
	g := r.got()[0]
	require.Equal(t, http.MethodPost, g.method)
	require.Equal(t, "/in?k=1", g.path)
	require.Equal(t, d.Body, g.body)
	require.Equal(t, "application/json", g.h.Get("Content-Type"))
	require.Equal(t, "nebla/t (webhook)", g.h.Get("User-Agent"))
	require.Equal(t, "evt_"+strconv.FormatInt(*d.EntryID, 10), g.h.Get("webhook-id"))
	at, err := strconv.ParseInt(g.h.Get("webhook-timestamp"), 10, 64)
	require.NoError(t, err)
	require.WithinDuration(t, e.clock.now(), time.Unix(at, 0), 10*time.Second)
	verify(t, secret, g.h, g.body)
	var body struct{ ID, Type string }
	require.NoError(t, json.Unmarshal([]byte(g.body), &body))
	require.Equal(t, g.h.Get("webhook-id"), body.ID)
	require.Equal(t, "server.update", body.Type)
}

func TestRetryTimes(t *testing.T) {
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}
	e, r := newSendEnv(t), newReceiver(t, http.StatusInternalServerError)
	id, secret := e.put(t, 0, r.URL, "server")
	e.start(t)
	e.change(t, e.a)
	for i, w := range want {
		d := e.waitAttempts(t, id, i+1)
		require.Equal(t, webhookdelivery.StatusPending, d.Status)
		require.Equal(t, "bad_status", *d.Error)
		require.Equal(t, 500, *d.ResponseCode)
		wait := d.NextAttemptAt.Sub(e.clock.now())
		require.GreaterOrEqual(t, wait, w-5*time.Second)
		require.LessOrEqual(t, wait, w+w/10+time.Second)
		require.Len(t, r.got(), i+1, "not before its time")
		e.clock.add(w + w/10 + time.Second)
	}
	d := e.waitAttempts(t, id, 9)
	require.Equal(t, webhookdelivery.StatusFailed, d.Status)
	stamps := map[string]bool{}
	for _, g := range r.got() {
		require.Equal(t, r.got()[0].body, g.body)
		require.Equal(t, r.got()[0].h.Get("webhook-id"), g.h.Get("webhook-id"))
		stamps[g.h.Get("webhook-timestamp")] = true
		verify(t, secret, g.h, g.body)
	}
	require.Len(t, stamps, 9)
}

func TestNoRedirect(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusFound)
	id, _ := e.put(t, 0, r.URL, "server")
	e.start(t)
	e.change(t, e.a)
	d := e.waitAttempts(t, id, 1)
	require.Equal(t, "redirect", *d.Error)
	require.Equal(t, 302, *d.ResponseCode)
	require.Len(t, r.got(), 1)
}

func TestErrorCodes(t *testing.T) {
	e := newSendEnv(t)
	closed := httptest.NewServer(nil)
	closed.Close()
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(secure.Close)
	refused, _ := e.put(t, 0, closed.URL, "server")
	badCert, _ := e.put(t, 0, secure.URL, "server")
	e.start(t)
	e.change(t, e.a)
	require.Equal(t, "connection_failed", *e.waitAttempts(t, refused, 1).Error)
	require.Equal(t, "tls_failed", *e.waitAttempts(t, badCert, 1).Error)
	require.Nil(t, e.last(badCert).ResponseCode)
}

// The host passes the check when it is saved and points inside when it is used.
func TestAddressCheckedWhenSending(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
	inside := strings.Replace(r.URL, "127.0.0.1", "localhost", 1)
	project, _ := e.put(t, e.a, inside, "server")
	panel, _ := e.put(t, 0, inside, "server")
	e.start(t)
	e.change(t, e.a)
	require.Equal(t, "address_not_allowed", *e.waitAttempts(t, project, 1).Error)
	require.Equal(t, webhookdelivery.StatusDelivered, e.waitAttempts(t, panel, 1).Status)
	require.Len(t, r.got(), 1)
}

func TestSlowReceiverDoesNotBlockOthers(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
	e.anyAddress()
	release := make(chan struct{})
	var open, most atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		_, _ = io.Copy(io.Discard, q.Body)
		if n := open.Add(1); n > most.Load() {
			most.Store(n)
		}
		defer open.Add(-1)
		select {
		case <-release:
		case <-q.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	defer close(release)
	for range 10 {
		e.put(t, e.a, slow.URL, "server")
	}
	id, _ := e.put(t, e.b, r.URL, "server")
	e.start(t)
	for range 5 {
		e.change(t, e.a)
	}
	eventually(t, func() bool { return open.Load() == 4 }, "the slow project is using all it can")
	at := time.Now()
	e.change(t, e.b)
	require.Equal(t, webhookdelivery.StatusDelivered, e.waitAttempts(t, id, 1).Status)
	require.Less(t, time.Since(at), 3*time.Second)
	require.EqualValues(t, 4, most.Load())
}

// hanging accepts connections and never answers, until release.
func hanging(t *testing.T) (srv *httptest.Server, release func()) {
	stop := make(chan struct{})
	srv = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		_, _ = io.Copy(io.Discard, q.Body)
		select {
		case <-stop:
		case <-q.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	release = sync.OnceFunc(func() { close(stop) })
	t.Cleanup(release)
	return srv, release
}

// Webhooks that are known to fail don't use up the places of the ones that work.
func TestFailingWebhooksDoNotDelayOthers(t *testing.T) {
	for _, x := range []struct {
		name string
		// The project of each failing webhook; the working one is in e.b.
		projects func(*senv) []int64
	}{
		{"same project", func(e *senv) []int64 { return []int64{e.b, e.b, e.b, e.b} }},
		{"many projects", func(e *senv) (out []int64) {
			for i := range 40 {
				out = append(out, e.c.Project.Create().SetName("p"+strconv.Itoa(i)).SaveX(bg).ID)
			}
			return out
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
			dead, release := hanging(t)
			defer release()
			e.anyAddress()
			projects := x.projects(e)
			for _, p := range projects {
				id, _ := e.put(t, p, dead.URL, "server")
				e.c.Webhook.UpdateOneID(id).SetFailingSince(e.clock.now()).ExecX(bg)
			}
			// The working webhook is newer, and so is what it gets.
			for _, p := range projects {
				for range 3 {
					e.change(t, p)
				}
			}
			id, _ := e.put(t, e.b, r.URL, "server")
			e.start(t)
			time.Sleep(1500 * time.Millisecond)
			at := time.Now()
			for range 10 {
				e.change(t, e.b)
			}
			eventually(t, func() bool { return len(r.got()) == 10 }, "all sent")
			require.Less(t, time.Since(at), 5*time.Second)
			require.Equal(t, webhookdelivery.StatusDelivered, e.waitAttempts(t, id, 1).Status)
		})
	}
}

// A webhook that is rarely used isn't paused by one short problem days after an earlier one.
func TestQuietWebhookGetsItsRetries(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusServiceUnavailable)
	id, _ := e.put(t, 0, r.URL, "server")
	e.c.Webhook.UpdateOneID(id).SetFailingSince(e.clock.now().Add(-4 * 24 * time.Hour)).ExecX(bg)
	e.start(t)
	e.change(t, e.a)
	e.waitAttempts(t, id, 1)
	require.Equal(t, webhook.StatusActive, e.c.Webhook.GetX(bg, id).Status)
	r.status.Store(http.StatusOK)
	e.clock.add(2 * time.Minute)
	require.Equal(t, webhookdelivery.StatusDelivered, e.waitAttempts(t, id, 2).Status)
	require.Nil(t, e.c.Webhook.GetX(bg, id).FailingSince)
}

// Otherwise a project owner could find out which names exist inside the panel's network.
func TestUnknownHostLooksLikeARefusedOne(t *testing.T) {
	e := newSendEnv(t)
	project, _ := e.put(t, e.a, "https://nebla-test.invalid/x", "server")
	panel, _ := e.put(t, 0, "https://nebla-test.invalid/x", "server")
	e.start(t)
	e.change(t, e.a)
	require.Equal(t, "address_not_allowed", *e.waitAttempts(t, project, 1).Error)
	require.Equal(t, "connection_failed", *e.waitAttempts(t, panel, 1).Error)
}

func TestTimeout(t *testing.T) {
	e := newSendEnv(t)
	e.o.Timeout = 200 * time.Millisecond
	stop := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		_, _ = io.Copy(io.Discard, q.Body)
		select {
		case <-stop:
		case <-q.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(stop) })
	id, _ := e.put(t, 0, slow.URL, "server")
	e.start(t)
	e.change(t, e.a)
	require.Equal(t, "timeout", *e.waitAttempts(t, id, 1).Error)
}

func TestBacklogIsSentWithoutWaiting(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
	e.put(t, 0, r.URL, "server")
	for range 30 {
		e.change(t, e.a)
	}
	e.start(t)
	at := time.Now()
	eventually(t, func() bool { return len(r.got()) == 30 }, "all sent")
	require.Less(t, time.Since(at), 8*time.Second, "one second per round of two would take 15")
}

func TestCrashDuringSend(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
	id, _ := e.put(t, 0, r.URL, "server")
	e.change(t, e.a)
	e.last(id).Update().SetLeasedUntil(e.clock.now().Add(30 * time.Second)).ExecX(bg)
	e.start(t)
	time.Sleep(1500 * time.Millisecond)
	require.Empty(t, r.got(), "someone may still be sending it")
	e.clock.add(31 * time.Second)
	require.Equal(t, webhookdelivery.StatusDelivered, e.waitAttempts(t, id, 1).Status)
	require.Nil(t, e.last(id).LeasedUntil)
}

func TestStopWaitsForSends(t *testing.T) {
	e := newSendEnv(t)
	started, finish := make(chan struct{}), make(chan struct{})
	r := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { close(started); <-finish }))
	t.Cleanup(r.Close)
	id, _ := e.put(t, 0, r.URL, "server")
	e.change(t, e.a)
	stop := e.start(t)
	<-started
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stopped in the middle of a send")
	case <-time.After(300 * time.Millisecond):
	}
	close(finish)
	<-stopped
	require.Equal(t, webhookdelivery.StatusDelivered, e.last(id).Status)
}

func TestUnreadableSecret(t *testing.T) {
	e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
	id, _ := e.put(t, 0, r.URL, "server")
	e.o.Box = newBox(t, "z")
	e.start(t)
	e.change(t, e.a)
	require.Equal(t, "secret_unreadable", *e.waitAttempts(t, id, 1).Error)
	require.Empty(t, r.got())
}

func (e *senv) user(t *testing.T, email string, admin bool) int64 {
	t.Helper()
	return e.c.User.Create().SetEmail(email).SetName("x").SetPasswordHash("x").SetIsAdmin(admin).SaveX(bg).ID
}

func TestAutoPause(t *testing.T) {
	for _, x := range []struct {
		name    string
		project bool
		link    string
		mails   []string
	}{
		{"project", true, "/webhooks", []string{"o1@example.com", "o2@example.com"}},
		{"panel", false, "/admin/webhooks", []string{"root@example.com"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			e, r := newSendEnv(t), newReceiver(t, http.StatusOK)
			e.anyAddress()
			e.user(t, "root@example.com", true)
			for email, role := range map[string]string{"o1@example.com": "owner", "o2@example.com": "owner", "m@example.com": "member"} {
				e.c.ProjectMember.Create().SetProjectID(e.a).SetUserID(e.user(t, email, false)).SetRole(role).ExecX(bg)
			}
			var owner int64
			if x.project {
				owner = e.a
			}
			id, _ := e.put(t, owner, r.URL+"/HIDDEN", "server")
			e.start(t)
			send := func(status int) {
				r.status.Store(int32(status))
				e.change(t, e.a)
				eventually(t, func() bool { return e.last(id).Attempts > 0 }, "sent")
			}
			send(500)
			require.NotNil(t, e.c.Webhook.GetX(bg, id).FailingSince)
			e.clock.add(2 * 24 * time.Hour)
			send(200)
			require.Nil(t, e.c.Webhook.GetX(bg, id).FailingSince, "a success starts over")
			send(500)
			e.clock.add(3*24*time.Hour - time.Hour)
			send(500)
			require.Equal(t, webhook.StatusActive, e.c.Webhook.GetX(bg, id).Status)
			require.Empty(t, e.mail.to())
			e.clock.add(2 * time.Hour)
			e.change(t, e.a) // cancelled if a retry fails first and pauses the webhook
			eventually(t, func() bool {
				e.clock.add(time.Hour) // on to the next retry
				return e.c.Webhook.GetX(bg, id).Status == webhook.StatusPaused
			}, "paused")
			require.Equal(t, webhook.PausedReasonFailing, *e.c.Webhook.GetX(bg, id).PausedReason)
			require.Zero(t, e.c.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(id), webhookdelivery.StatusEQ("pending")).CountX(bg))
			eventually(t, func() bool { return len(e.mail.to()) == len(x.mails) }, "mailed")
			require.ElementsMatch(t, x.mails, e.mail.to())
			require.Equal(t, len(x.mails), e.mail.n)
			msg := e.mail.sent[x.mails[0]]
			require.True(t, strings.HasPrefix(msg.URL, "https://panel.example.com/") && strings.HasSuffix(msg.URL, x.link), msg.URL)
			raw, _ := json.Marshal(msg)
			require.NotContains(t, string(raw), "HIDDEN")
			en := e.c.AuditEntry.Query().Order(ent.Desc("id")).FirstX(bg)
			require.Equal(t, "webhook.update", en.Event)
			require.Equal(t, "Nebla", en.ActorName)
			require.Equal(t, []audit.Change{{Field: "status", Old: "active", New: "paused"}}, en.Changes)
		})
	}
}

// A send that was under way when the webhook was paused keeps its result but isn't retried.
func TestPauseDuringSend(t *testing.T) {
	for status, want := range map[int]webhookdelivery.Status{200: "delivered", 500: "cancelled"} {
		e := newSendEnv(t)
		started, finish := make(chan struct{}), make(chan struct{})
		r := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { close(started); <-finish; w.WriteHeader(status) }))
		t.Cleanup(r.Close)
		id, _ := e.put(t, 0, r.URL, "server")
		e.change(t, e.a)
		e.start(t)
		<-started
		_, err := e.SetPaused(bg, 0, id, true)
		require.NoError(t, err)
		close(finish)
		require.Equal(t, want, e.waitAttempts(t, id, 1).Status)
	}
}

func TestResponseBodyIsNotKept(t *testing.T) {
	e := newSendEnv(t)
	var wrote atomic.Int64
	r := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		chunk := []byte(strings.Repeat("RESPONSE-MARKER ", 1024))
		for range 2000 {
			n, err := w.Write(chunk)
			wrote.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(r.Close)
	id, _ := e.put(t, 0, r.URL+"/URL-MARKER", "server")
	e.start(t)
	e.change(t, e.a)
	d := e.waitAttempts(t, id, 1)
	raw, err := json.Marshal(d)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "RESPONSE-MARKER")
	require.Contains(t, e.logs.String(), "bad_status")
	require.NotContains(t, e.logs.String(), "MARKER")
	require.Less(t, wrote.Load(), int64(20<<20), "not read to the end")
}

func TestCleanup(t *testing.T) {
	e := newSendEnv(t)
	id, _ := e.put(t, 0, "https://hooks.example.com", "server")
	add := func(n int, age time.Duration) {
		for i := range n {
			e.c.WebhookDelivery.Create().SetWebhookID(id).SetMessageID(fmt.Sprint("evt_", int64(age)+int64(i))).SetEvent("server.update").SetBody("{}").
				SetCreatedAt(time.Now().Add(-age)).ExecX(bg)
		}
	}
	add(7, 31*24*time.Hour)
	add(2, 29*24*time.Hour)
	n, err := webhooks.Cleanup(bg, e.c, 3)
	require.NoError(t, err)
	require.Equal(t, 7, n)
	require.Equal(t, 2, e.c.WebhookDelivery.Query().CountX(bg))
	require.NotNil(t, webhooks.CleanupPeriodicJob())
}
