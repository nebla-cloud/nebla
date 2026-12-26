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

package webhooks

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/ent/webhook"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/mail"
)

const (
	pollEvery = time.Second
	timeout   = 10 * time.Second
	// lease must be longer than timeout; a send whose lease ran out is sent again.
	lease       = 30 * time.Second
	saveTimeout = 15 * time.Second
	mailTimeout = time.Minute
	pauseAfter  = 3 * 24 * time.Hour
	maxResponse = 64 << 10

	// How many sends run at once. A project's limit keeps its slow receivers from holding up everyone else.
	perWebhook = 2
	perOwner   = 4
	inTotal    = 64
	// A webhook that failed last time may make others wait for its timeout, so together those get half the places.
	failingPerOwner = perOwner / 2
	failingInTotal  = inTotal / 2

	// pauseTries is how often a delivery must have failed before it can pause the webhook. A rarely used webhook would
	// otherwise be paused by one short problem days after an earlier one.
	pauseTries = 5
)

// Why a delivery failed. The network's own words could tell a project owner about the panel's network.
const (
	errTimeout    = "timeout"
	errConnection = "connection_failed"
	errTLS        = "tls_failed"
	errAddress    = "address_not_allowed"
	errRedirect   = "redirect"
	errStatus     = "bad_status"
	errSecret     = "secret_unreadable"
)

// retries is how long to wait after each failed attempt; after the last one the delivery has failed.
var retries = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// retryAfter adds up to 10%, so that receivers coming back aren't hit by everything at once.
func retryAfter(attempts int) (time.Duration, bool) {
	if attempts > len(retries) {
		return 0, false
	}
	d := retries[attempts-1]
	return d + rand.N(d/10), true
}

type SenderOptions struct {
	Ent     *ent.Client
	Box     *crypto.Box
	Mail    mail.Sender
	BaseURL string
	Version string
	Logger  *slog.Logger
	// Now and Timeout are for tests.
	Now     func() time.Time
	Timeout time.Duration
	client  func(fetch.Mode) *http.Client
}

// Sender sends waiting deliveries. Its state is in the database, so a restart loses nothing.
type Sender struct {
	o             SenderOptions
	public, inner *http.Client
	wg            sync.WaitGroup
	// done wakes Run when a send ends.
	done chan struct{}

	mu       sync.Mutex
	webhooks map[int64]int
	// The rest are counted for working webhooks and for failing ones.
	total  [2]int
	owners [2]map[int64]int
}

func NewSender(o SenderOptions) *Sender {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	if o.Timeout == 0 {
		o.Timeout = timeout
	}
	if o.client == nil {
		o.client = func(m fetch.Mode) *http.Client { return fetch.NewWebhookClient(m, o.Version) }
	}
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	return &Sender{o: o, public: o.client(fetch.ModePublic), inner: o.client(fetch.ModeAny), done: make(chan struct{}, 1),
		webhooks: map[int64]int{}, owners: [2]map[int64]int{{}, {}}}
}

// Run sends until ctx ends, then waits for the sends in progress.
func (s *Sender) Run(ctx context.Context) {
	defer s.wg.Wait()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		if err := s.round(ctx); err != nil && ctx.Err() == nil {
			s.o.Logger.Error("webhooks: look for deliveries", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.done:
		}
	}
}

// due is a delivery to send; owner is its project, or 0 for the panel.
type due struct {
	id, webhookID, owner int64
	failing              bool
	entryID              int64
	attempts             int
	event, body, url     string
	secret               []byte
}

// round starts every send that is due and within the limits.
func (s *Sender) round(ctx context.Context) error {
	now := s.o.Now()
	rows, err := s.o.Ent.QueryContext(ctx, `SELECT d.id, w.id, coalesce(w.project_id, 0), w.failing_since IS NOT NULL FROM webhooks w
		CROSS JOIN LATERAL (SELECT id, next_attempt_at FROM webhook_deliveries
			WHERE webhook_id = w.id AND status = 'pending' AND next_attempt_at <= $1 AND (leased_until IS NULL OR leased_until <= $1)
			ORDER BY next_attempt_at, id LIMIT $2) d
		WHERE w.status = 'active' ORDER BY w.failing_since IS NOT NULL, d.next_attempt_at, d.id`, now, perWebhook)
	if err != nil {
		return err
	}
	var found []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.webhookID, &d.owner, &d.failing); err != nil {
			return errors.Join(err, rows.Close())
		}
		found = append(found, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, d := range found {
		if !s.enter(d) {
			continue
		}
		ok, err := s.claim(ctx, &d, now)
		if err != nil || !ok {
			s.leave(d)
			if err != nil {
				return err
			}
			continue
		}
		s.wg.Go(func() {
			defer s.leave(d)
			s.deliver(d)
		})
	}
	return nil
}

// kind is the index of d in the counters.
func (d due) kind() int {
	if d.failing {
		return 1
	}
	return 0
}

func (s *Sender) enter(d due) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := d.kind()
	if s.webhooks[d.webhookID] >= perWebhook || s.total[0]+s.total[1] >= inTotal || s.owners[0][d.owner]+s.owners[1][d.owner] >= perOwner ||
		d.failing && (s.total[k] >= failingInTotal || s.owners[k][d.owner] >= failingPerOwner) {
		return false
	}
	s.total[k]++
	s.webhooks[d.webhookID]++
	s.owners[k][d.owner]++
	return true
}

func (s *Sender) leave(d due) {
	s.mu.Lock()
	k := d.kind()
	s.total[k]--
	if s.webhooks[d.webhookID]--; s.webhooks[d.webhookID] == 0 {
		delete(s.webhooks, d.webhookID)
	}
	if s.owners[k][d.owner]--; s.owners[k][d.owner] == 0 {
		delete(s.owners[k], d.owner)
	}
	s.mu.Unlock()
	select {
	case s.done <- struct{}{}:
	default:
	}
}

// claim leases d and fills in the rest; false means it is no longer due.
func (s *Sender) claim(ctx context.Context, d *due, now time.Time) (bool, error) {
	rows, err := s.o.Ent.QueryContext(ctx, `UPDATE webhook_deliveries d SET leased_until = $2 FROM webhooks w
		WHERE d.id = $1 AND w.id = d.webhook_id AND w.status = 'active' AND d.status = 'pending' AND d.next_attempt_at <= $3
			AND (d.leased_until IS NULL OR d.leased_until <= $3)
		RETURNING d.entry_id, d.attempts, d.event, d.body, w.url, w.secret`, d.id, now.Add(lease), now)
	if err != nil {
		return false, err
	}
	ok := rows.Next()
	if ok {
		err = rows.Scan(&d.entryID, &d.attempts, &d.event, &d.body, &d.url, &d.secret)
	}
	return ok, errors.Join(err, rows.Err(), rows.Close())
}

// deliver runs apart from Run's context: a send in progress is finished when the panel stops.
func (s *Sender) deliver(d due) {
	log := s.o.Logger.With("webhook_id", d.webhookID, "delivery_id", d.id, "event", d.event, "host", shownURL(d.url))
	code, fail := s.post(d)
	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	paused, err := s.save(ctx, d, code, fail)
	if err != nil {
		log.Error("webhooks: save the result", "err", err)
		return
	}
	if fail == "" {
		log.Debug("webhook delivered", "status", code)
		return
	}
	log.Info("webhook delivery failed", "attempt", d.attempts+1, "reason", fail, "status", code)
	if paused != nil {
		log.Warn("webhook paused after 3 days of failures")
		s.mailPaused(log, paused)
	}
}

// post returns the response code, or 0 without one, and why it failed, or "".
func (s *Sender) post(d due) (int, string) {
	key, err := openSecret(s.o.Box, d.secret)
	if err != nil {
		return 0, errSecret
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.o.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, strings.NewReader(d.body))
	if err != nil {
		return 0, errConnection
	}
	id, at := audit.MessageID(d.entryID), s.o.Now()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(at.Unix(), 10))
	req.Header.Set("webhook-signature", Sign(key, id, at, []byte(d.body)))
	c := s.inner
	if d.owner != 0 {
		c = s.public
	}
	res, err := c.Do(req)
	if err != nil {
		var dns *net.DNSError
		if d.owner != 0 && errors.As(err, &dns) {
			// A project mustn't learn which names exist inside the panel's network.
			return 0, errAddress
		}
		return 0, reason(err)
	}
	// Reading a little lets the connection be used again.
	_, _ = io.CopyN(io.Discard, res.Body, maxResponse)
	_ = res.Body.Close()
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return res.StatusCode, ""
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return res.StatusCode, errRedirect
	}
	return res.StatusCode, errStatus
}

func reason(err error) string {
	var (
		ne      net.Error
		cert    *tls.CertificateVerificationError
		record  tls.RecordHeaderError
		alert   tls.AlertError
		unknown x509.UnknownAuthorityError
	)
	switch {
	case errors.Is(err, fetch.ErrForbidden):
		return errAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return errTimeout
	case errors.As(err, &cert), errors.As(err, &record), errors.As(err, &alert), errors.As(err, &unknown):
		return errTLS
	}
	return errConnection
}

// save stores the result and returns the webhook if this failure paused it.
func (s *Sender) save(ctx context.Context, d due, code int, fail string) (paused *ent.Webhook, err error) {
	now := s.o.Now()
	err = db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		paused = nil
		// The webhook first, in the same order as pausing and resending.
		w, err := noKeyUpdate(tx.Webhook.Query().Where(webhook.ID(d.webhookID))).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		row, err := tx.WebhookDelivery.Query().Where(webhookdelivery.ID(d.id)).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.Attempts != d.attempts {
			return nil // its lease ran out and someone else sent it
		}
		u := tx.WebhookDelivery.UpdateOne(row).SetAttempts(d.attempts + 1).SetLastAttemptAt(now).ClearLeasedUntil()
		// Setting and clearing a field in one update is an error, so each happens in one place.
		if code != 0 {
			u.SetResponseCode(code)
		} else {
			u.ClearResponseCode()
		}
		if fail == "" {
			if err := u.SetStatus(webhookdelivery.StatusDelivered).ClearError().Exec(ctx); err != nil {
				return err
			}
			if w.FailingSince == nil {
				return nil
			}
			return tx.Webhook.UpdateOne(w).ClearFailingSince().Exec(ctx)
		}
		u.SetError(fail)
		// One cancelled while it was being sent stays cancelled.
		if row.Status == webhookdelivery.StatusPending {
			if wait, again := retryAfter(d.attempts + 1); again {
				u.SetNextAttemptAt(now.Add(wait))
			} else {
				u.SetStatus(webhookdelivery.StatusFailed)
			}
		}
		if err := u.Exec(ctx); err != nil {
			return err
		}
		switch {
		case w.Status != webhook.StatusActive:
			return nil
		case w.FailingSince == nil:
			return tx.Webhook.UpdateOne(w).SetFailingSince(now).Exec(ctx)
		case now.Sub(*w.FailingSince) < pauseAfter, d.attempts+1 < pauseTries:
			return nil
		}
		paused, err = pause(ctx, tx, w, webhook.PausedReasonFailing)
		return err
	})
	return paused, err
}

// mailPaused tells the project's owners, or the panel's admins.
func (s *Sender) mailPaused(log *slog.Logger, w *ent.Webhook) {
	ctx, cancel := context.WithTimeout(context.Background(), mailTimeout)
	defer cancel()
	q, link := s.o.Ent.User.Query().Where(user.IsAdmin(true)), "/admin/webhooks"
	if w.ProjectID != nil {
		var owners []int64
		err := s.o.Ent.ProjectMember.Query().Where(projectmember.ProjectID(*w.ProjectID), projectmember.Role("owner")).
			Select(projectmember.FieldUserID).Scan(ctx, &owners)
		if err != nil {
			log.Error("webhooks: find owners to mail", "err", err)
			return
		}
		q, link = s.o.Ent.User.Query().Where(user.IDIn(owners...)), "/p/"+strconv.FormatInt(*w.ProjectID, 10)+"/webhooks"
	}
	to, err := q.Select(user.FieldEmail).Strings(ctx)
	if err != nil {
		log.Error("webhooks: find people to mail", "err", err)
		return
	}
	msg := mail.WebhookPaused(s.o.BaseURL+link, w.Name, shownURL(w.URL))
	for _, email := range to {
		if err := s.o.Mail.Send(ctx, email, msg); err != nil {
			log.Error("webhooks: mail about the pause", "err", err)
		}
	}
}
