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

// Package webhooks manages webhooks and sends them what was saved for them: audit entries, by audit.Record, and alerts.
package webhooks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/predicate"
	"github.com/nebla-cloud/nebla/internal/ent/webhook"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/nebla-cloud/nebla/internal/fetch"
)

const (
	// Limit is how many webhooks a project, or the panel, can have.
	Limit        = 10
	resourceType = "webhook"
)

var (
	errNotFound = apierr.New(http.StatusNotFound, "webhook_not_found", "webhook not found")
	errLimit    = apierr.New(http.StatusUnprocessableEntity, "webhook_limit", "there can be at most "+strconv.Itoa(Limit)+" webhooks")
	errPaused   = apierr.New(http.StatusConflict, "webhook_paused", "the webhook is paused; resume it first")
	errNoBox    = apierr.New(http.StatusServiceUnavailable, "service_unavailable", "PANEL_SECRET_KEY is not usable")
)

func invalid(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "invalid_input", msg)
}

func badURL(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "webhook_url_invalid", msg)
}

type Options struct {
	Ent *ent.Client
	Box *crypto.Box
	// Resolver is net.DefaultResolver when nil.
	Resolver fetch.Resolver
}

// Service manages webhooks. In every method projectID is 0 for the panel's own.
type Service struct{ o Options }

func New(o Options) *Service { return &Service{o: o} }

type Webhook struct {
	ID        int64
	CreatedAt time.Time
	Name, URL string
	// Topics are the events it gets, by the part before the dot; none means all.
	Topics []string
	// Status is active or paused, PausedReason manual or failing.
	Status, PausedReason string
	// NeedsSecret means the saved secret can't be read, so nothing can be signed until there is a new one.
	NeedsSecret  bool
	LastDelivery *Delivery
}

type Input struct {
	Name, URL string
	Topics    []string
}

type Delivery struct {
	ID        int64
	CreatedAt time.Time
	Event     string
	// Status is pending, delivered, failed or cancelled.
	Status                       string
	Attempts                     int
	LastAttemptAt, NextAttemptAt *time.Time
	ResponseCode                 *int
	Error                        string
}

func toDelivery(d *ent.WebhookDelivery) Delivery {
	out := Delivery{ID: d.ID, CreatedAt: d.CreatedAt, Event: d.Event, Status: string(d.Status), Attempts: d.Attempts,
		LastAttemptAt: d.LastAttemptAt, ResponseCode: d.ResponseCode}
	if d.Status == webhookdelivery.StatusPending {
		out.NextAttemptAt = &d.NextAttemptAt
	}
	if d.Error != nil {
		out.Error = *d.Error
	}
	return out
}

// in limits a query to one project's webhooks, or to the panel's.
func in(projectID int64) predicate.Webhook {
	if projectID == 0 {
		return webhook.ProjectIDIsNil()
	}
	return webhook.ProjectID(projectID)
}

func (s *Service) view(ctx context.Context, tx *ent.Client, w *ent.Webhook) (Webhook, error) {
	out := Webhook{ID: w.ID, CreatedAt: w.CreatedAt, Name: w.Name, URL: w.URL, Topics: w.Topics, Status: string(w.Status)}
	if w.PausedReason != nil {
		out.PausedReason = string(*w.PausedReason)
	}
	_, err := openSecret(s.o.Box, w.Secret)
	out.NeedsSecret = err != nil
	d, err := tx.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(w.ID)).Order(webhookdelivery.ByID(entsql.OrderDesc())).First(ctx)
	switch {
	case ent.IsNotFound(err):
	case err != nil:
		return Webhook{}, err
	default:
		out.LastDelivery = new(toDelivery(d))
	}
	return out, nil
}

func openSecret(box *crypto.Box, sealed []byte) ([]byte, error) {
	if box == nil {
		return nil, crypto.ErrDecrypt
	}
	return box.Open(sealed)
}

// check returns in as it is saved, or why it can't be.
func (s *Service) check(ctx context.Context, projectID int64, in Input) (Input, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 100 {
		return in, invalid("name must be 1-100 characters")
	}
	known := audit.Topics()
	if projectID != 0 {
		known = audit.ProjectTopics()
	}
	topics := []string{}
	for _, t := range in.Topics {
		if !slices.Contains(known, t) {
			return in, invalid("unknown topic " + strconv.Quote(t))
		}
		if !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	in.Topics = topics
	u, err := url.Parse(in.URL)
	if err != nil {
		return in, badURL("the URL is not valid")
	}
	mode := fetch.ModeAny
	if projectID != 0 {
		mode = fetch.ModePublic
		if u.Scheme != "https" {
			return in, badURL("the URL must start with https://")
		}
	}
	if u.User != nil {
		return in, badURL("the URL can't contain a user name or password")
	}
	var ue *fetch.URLError
	if err := fetch.CheckURL(ctx, mode, in.URL, s.o.Resolver); errors.As(err, &ue) {
		// Which names exist inside the panel's network is none of a project's business.
		if projectID != 0 && (ue.Reason == fetch.ReasonUnresolvable || ue.Reason == fetch.ReasonForbidden) {
			return in, badURL("the URL can't be used: its host can't be found or isn't public")
		}
		return in, badURL("the URL can't be used: " + ue.Reason)
	} else if err != nil {
		return in, err
	}
	return in, nil
}

// shownURL is what the audit log and mail show: many services put a secret in the rest.
func shownURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (s *Service) List(ctx context.Context, projectID int64) ([]Webhook, error) {
	rows, err := s.o.Ent.Webhook.Query().Where(in(projectID)).Order(webhook.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Webhook, len(rows))
	for i, w := range rows {
		if out[i], err = s.view(ctx, s.o.Ent, w); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Create also returns the signing secret, which can't be read again.
func (s *Service) Create(ctx context.Context, projectID int64, input Input) (Webhook, string, error) {
	if s.o.Box == nil {
		return Webhook{}, "", errNoBox
	}
	input, err := s.check(ctx, projectID, input)
	if err != nil {
		return Webhook{}, "", err
	}
	secret, sealed := newSecret(s.o.Box)
	var out Webhook
	err = db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		// Two requests at once must not both take the last place.
		if err := lockSet(ctx, tx, projectID); err != nil {
			return err
		}
		n, err := tx.Webhook.Query().Where(in(projectID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= Limit {
			return errLimit
		}
		c := tx.Webhook.Create().SetName(input.Name).SetURL(input.URL).SetTopics(input.Topics).SetSecret(sealed)
		if projectID != 0 {
			c.SetProjectID(projectID)
		}
		w, err := c.Save(ctx)
		if err != nil {
			return err
		}
		if err := audit.RecordChange(ctx, tx, audit.WebhookCreate, projectID, resource(w),
			audit.Diff("url", nil, shownURL(w.URL)), audit.Diff("topics", nil, w.Topics)); err != nil {
			return err
		}
		out, err = s.view(ctx, tx, w)
		return err
	})
	if err != nil {
		return Webhook{}, "", err
	}
	return out, secret, nil
}

func resource(w *ent.Webhook) audit.Resource {
	return audit.Resource{Type: resourceType, ID: w.ID, Name: w.Name}
}

// change runs fn on the locked webhook, saves what fn sets and returns the result.
func (s *Service) change(ctx context.Context, projectID, id int64, fn func(tx *ent.Client, w *ent.Webhook) (*ent.Webhook, error)) (Webhook, error) {
	var out Webhook
	err := db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		w, err := lock(ctx, tx, projectID, id)
		if err != nil {
			return err
		}
		if w, err = fn(tx, w); err != nil {
			return err
		}
		out, err = s.view(ctx, tx, w)
		return err
	})
	return out, err
}

// lock doesn't use ForUpdate: that would also hold up every change that is being recorded for this webhook, and two
// people changing two webhooks would wait for each other.
func lock(ctx context.Context, tx *ent.Client, projectID, id int64) (*ent.Webhook, error) {
	w, err := noKeyUpdate(tx.Webhook.Query().Where(webhook.ID(id), in(projectID))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, errNotFound
	}
	return w, err
}

func noKeyUpdate(q *ent.WebhookQuery) *ent.WebhookQuery {
	q.Modify(func(s *entsql.Selector) { s.For(entsql.LockNoKeyUpdate) })
	return q
}

// lockSet makes adding and deleting the webhooks of one project, or of the panel, take turns.
func lockSet(ctx context.Context, tx *ent.Client, projectID int64) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('webhooks:' || $1))`, strconv.FormatInt(projectID, 10))
	return err
}

func (s *Service) Update(ctx context.Context, projectID, id int64, input Input) (Webhook, error) {
	input, err := s.check(ctx, projectID, input)
	if err != nil {
		return Webhook{}, err
	}
	return s.change(ctx, projectID, id, func(tx *ent.Client, w *ent.Webhook) (*ent.Webhook, error) {
		u := tx.Webhook.UpdateOne(w).SetName(input.Name).SetURL(input.URL).SetTopics(input.Topics)
		where := audit.Diff("url", shownURL(w.URL), shownURL(input.URL))
		if w.URL != input.URL {
			// A new address starts with a clean record.
			u.ClearFailingSince()
			if where == nil {
				where = []audit.Change{audit.SecretChanged("url")}
			}
		}
		changes := slices.Concat(audit.Diff("name", w.Name, input.Name), where, audit.Diff("topics", w.Topics, input.Topics))
		if len(changes) == 0 {
			return w, nil
		}
		n, err := u.Save(ctx)
		if err != nil {
			return nil, err
		}
		return n, audit.RecordChange(ctx, tx, audit.WebhookUpdate, projectID, resource(n), changes)
	})
}

// SetPaused pauses or resumes. Pausing cancels what is still waiting; what happens meanwhile is not sent later.
func (s *Service) SetPaused(ctx context.Context, projectID, id int64, paused bool) (Webhook, error) {
	return s.change(ctx, projectID, id, func(tx *ent.Client, w *ent.Webhook) (*ent.Webhook, error) {
		if paused == (w.Status == webhook.StatusPaused) {
			return w, nil
		}
		if paused {
			return pause(ctx, tx, w, webhook.PausedReasonManual)
		}
		if err := cancelWaiting(ctx, tx, id); err != nil {
			return nil, err
		}
		n, err := tx.Webhook.UpdateOne(w).SetStatus(webhook.StatusActive).ClearPausedReason().ClearFailingSince().Save(ctx)
		if err != nil {
			return nil, err
		}
		return n, recordStatus(ctx, tx, w, n)
	})
}

func pause(ctx context.Context, tx *ent.Client, w *ent.Webhook, why webhook.PausedReason) (*ent.Webhook, error) {
	n, err := tx.Webhook.UpdateOne(w).SetStatus(webhook.StatusPaused).SetPausedReason(why).Save(ctx)
	if err != nil {
		return nil, err
	}
	if err := cancelWaiting(ctx, tx, w.ID); err != nil {
		return nil, err
	}
	return n, recordStatus(ctx, tx, w, n)
}

func recordStatus(ctx context.Context, tx *ent.Client, old, w *ent.Webhook) error {
	var projectID int64
	if w.ProjectID != nil {
		projectID = *w.ProjectID
	}
	return audit.RecordChange(ctx, tx, audit.WebhookUpdate, projectID, resource(w), audit.Diff("status", string(old.Status), string(w.Status)))
}

func cancelWaiting(ctx context.Context, tx *ent.Client, id int64) error {
	return tx.WebhookDelivery.Update().Where(webhookdelivery.WebhookID(id), webhookdelivery.StatusEQ(webhookdelivery.StatusPending)).
		SetStatus(webhookdelivery.StatusCancelled).Exec(ctx)
}

// RotateSecret replaces the signing secret at once and returns the new one, which can't be read again.
func (s *Service) RotateSecret(ctx context.Context, projectID, id int64) (string, error) {
	if s.o.Box == nil {
		return "", errNoBox
	}
	secret, sealed := newSecret(s.o.Box)
	_, err := s.change(ctx, projectID, id, func(tx *ent.Client, w *ent.Webhook) (*ent.Webhook, error) {
		n, err := tx.Webhook.UpdateOne(w).SetSecret(sealed).Save(ctx)
		if err != nil {
			return nil, err
		}
		return n, audit.RecordChange(ctx, tx, audit.WebhookRotateSecret, projectID, resource(n), []audit.Change{audit.SecretChanged("secret")})
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (s *Service) Delete(ctx context.Context, projectID, id int64) error {
	return db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		if err := lockSet(ctx, tx, projectID); err != nil {
			return err
		}
		w, err := lock(ctx, tx, projectID, id)
		if err != nil {
			return err
		}
		if err := tx.Webhook.DeleteOne(w).Exec(ctx); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.WebhookDelete, projectID, resource(w), audit.Diff("url", shownURL(w.URL), nil))
	})
}

// Test sends the webhook an event of its own, whatever topics it follows.
func (s *Service) Test(ctx context.Context, projectID, id int64) (Delivery, error) {
	var out Delivery
	err := db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		w, err := lock(ctx, tx, projectID, id)
		if err != nil {
			return err
		}
		if w.Status == webhook.StatusPaused {
			return errPaused
		}
		if err := audit.RecordFor(ctx, tx, audit.Entry{Event: audit.WebhookTest, ProjectID: projectID, Resources: []audit.Resource{resource(w)}}, id); err != nil {
			return err
		}
		d, err := tx.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(id), webhookdelivery.Event(string(audit.WebhookTest))).
			Order(webhookdelivery.ByID(entsql.OrderDesc())).First(ctx)
		if err != nil {
			return fmt.Errorf("webhooks: test delivery: %w", err)
		}
		out = toDelivery(d)
		return nil
	})
	return out, err
}

// Deliveries returns up to limit, newest first; before is the id to continue from, or 0.
func (s *Service) Deliveries(ctx context.Context, projectID, id, before int64, limit int) ([]Delivery, error) {
	ok, err := s.o.Ent.Webhook.Query().Where(webhook.ID(id), in(projectID)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotFound
	}
	q := s.o.Ent.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(id))
	if before != 0 {
		q.Where(webhookdelivery.IDLT(before))
	}
	rows, err := q.Order(webhookdelivery.ByID(entsql.OrderDesc())).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Delivery, len(rows))
	for i, d := range rows {
		out[i] = toDelivery(d)
	}
	return out, nil
}

// Resend sends a delivery again now, with the same id and body and a full set of retries.
func (s *Service) Resend(ctx context.Context, projectID, id, deliveryID int64) (Delivery, error) {
	var out Delivery
	err := db.InTx(ctx, s.o.Ent, func(tx *ent.Client) error {
		w, err := lock(ctx, tx, projectID, id)
		if err != nil {
			return err
		}
		d, err := tx.WebhookDelivery.Query().Where(webhookdelivery.ID(deliveryID), webhookdelivery.WebhookID(id)).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if w.Status == webhook.StatusPaused {
			return errPaused
		}
		if d.LeasedUntil == nil || d.LeasedUntil.Before(time.Now()) {
			if d, err = tx.WebhookDelivery.UpdateOne(d).SetStatus(webhookdelivery.StatusPending).SetAttempts(0).SetNextAttemptAt(time.Now()).
				ClearLeasedUntil().ClearResponseCode().ClearError().Save(ctx); err != nil {
				return err
			}
		}
		out = toDelivery(d)
		return nil
	})
	return out, err
}
