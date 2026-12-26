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

package alerts

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/ent/alertrecipient"
	"github.com/nebla-cloud/nebla/internal/ent/alertstate"
	"github.com/nebla-cloud/nebla/internal/ent/predicate"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/labels"
)

// Limit is how many alerts a project, or the panel, can have.
const Limit = 20

const (
	maxPercent = 100
	maxRate    = 1_000_000
)

var (
	errNotFound = apierr.New(http.StatusNotFound, "alert_not_found", "alert not found")
	errLimit    = apierr.New(http.StatusUnprocessableEntity, "alert_limit", "there can be at most "+strconv.Itoa(Limit)+" alerts")
)

func errRecipient(projectID int64) error {
	msg := "recipients must be members of the project"
	if projectID == 0 {
		msg = "recipients must be admins"
	}
	return apierr.New(http.StatusUnprocessableEntity, "alert_recipient_invalid", msg)
}

func invalid(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "invalid_input", msg)
}

// Service manages alerts. In every method projectID is 0 for the panel's own.
type Service struct {
	db      *ent.Client
	targets *Targets
}

func New(client *ent.Client, targets *Targets) *Service {
	return &Service{db: client, targets: targets}
}

// Targets lists what the panel's alerts can cover, and the names of the locations that can't be reached now.
func (s *Service) Targets(ctx context.Context) (all []Target, unreachable []string, err error) {
	return s.targets.List(ctx)
}

// options returns what the alerts can cover. The panel's come from Proxmox, so never call it inside a transaction.
func (s *Service) options(ctx context.Context, projectID int64) (options, error) {
	if projectID == 0 {
		return s.targets.options(ctx)
	}
	rows, err := s.db.Server.Query().Where(server.ProjectID(projectID)).Select(server.FieldID, server.FieldName, server.FieldStatus, server.FieldLabels).
		Order(server.ByName()).All(ctx)
	if err != nil {
		return options{}, err
	}
	disks, err := diskReadings(ctx, s.db, rows)
	out := options{targets: make([]target, len(rows))}
	for i, r := range rows {
		t := target{key: serverKey(r.ID), labels: r.Labels}
		if d := disks[r.ID]; d.reason != "" && r.Status == server.StatusRunning && time.Since(d.at) <= diskFresh {
			t.unread = &Unread{ServerID: r.ID, Name: r.Name, Reason: d.reason}
		}
		out.targets[i] = t
	}
	return out, err
}

type Input struct {
	Name              string
	Metric            Metric
	Limit, ForMinutes int
	Scope, Selector   string
	Targets           []string // such as "server:12"
	Remind            string
	Recipients        []int64
	Enabled           bool
}

type Person struct {
	ID          int64
	Name, Email string
}

type Alert struct {
	Input
	ID        int64
	CreatedAt time.Time
	People    []Person // the recipients who can still see the alert
	// Covered is how many targets it covers now, ActiveCount how many of them are over the limit.
	Covered, ActiveCount int
	// Unreadable are the servers a disk alert covers but can't read.
	Unreadable []Unread
}

// Unread is a server whose disks can't be read, and why.
type Unread struct {
	ServerID     int64
	Name, Reason string
}

// Incident is one time a target was over an alert's limit.
type Incident = *ent.AlertIncident

// in limits a query to one project's alerts, or to the panel's.
func in(projectID int64) predicate.Alert {
	if projectID == 0 {
		return alert.ProjectIDIsNil()
	}
	return alert.ProjectID(projectID)
}

// lockSet makes adding alerts to one project take turns, so that two requests can't both take the last place.
func lockSet(ctx context.Context, tx *ent.Client, projectID int64) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('alerts:' || $1))`, strconv.FormatInt(projectID, 10))
	return err
}

func (m Metric) known() bool {
	return m.Panel() || m == ServerDiskFull || slices.Contains([]Metric{ServerCPU, ServerMemory, ServerNetworkIn, ServerNetworkOut, ServerDiskRead, ServerDiskWrite}, m)
}

// check returns input as it is saved, or why it can't be. old is nil for a new alert.
func check(ctx context.Context, tx *ent.Client, projectID int64, can options, input Input, old *ent.Alert) (Input, error) {
	input.Name = strings.Join(strings.Fields(input.Name), " ")
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 100 {
		return input, invalid("name must be 1-100 characters")
	}
	if !input.Metric.known() || input.Metric.Panel() != (projectID == 0) {
		return input, invalid("unknown metric " + strconv.Quote(string(input.Metric)))
	}
	most := maxRate
	if input.Metric.Unit() == "%" {
		most = maxPercent
	}
	if input.Limit < 1 || input.Limit > most {
		return input, invalid("limit must be 1 to " + strconv.Itoa(most))
	}
	switch {
	case !input.Metric.Lasts():
		if input.ForMinutes != 0 {
			return input, invalid("for_minutes must be 0 for this metric")
		}
	case !slices.Contains([]int{5, 10, 30, 60}, input.ForMinutes):
		return input, invalid("for_minutes must be 5, 10, 30 or 60")
	}
	if alert.RemindValidator(alert.Remind(input.Remind)) != nil {
		return input, invalid("remind must be never, hourly or daily")
	}
	selector, targets := input.Selector, input.Targets
	input.Selector, input.Targets = "", []string{}
	switch alert.Scope(input.Scope) {
	case alert.ScopeAll:
	case alert.ScopeLabel:
		if projectID == 0 {
			return input, invalid("scope must be all or chosen")
		}
		sel, err := labels.Parse(selector)
		if err != nil {
			return input, invalid("selector must be terms such as env=prod, separated by commas")
		}
		input.Selector = sel.String()
	case alert.ScopeChosen:
		for _, t := range targets {
			if !slices.Contains(input.Targets, t) {
				input.Targets = append(input.Targets, t)
			}
		}
		if err := checkTargets(input.Metric, input.Targets, can, old); err != nil {
			return input, err
		}
	default:
		return input, invalid("scope must be all, label or chosen")
	}
	slices.Sort(input.Recipients)
	input.Recipients = slices.Compact(input.Recipients)
	return input, checkRecipients(ctx, tx, projectID, input.Recipients)
}

// checkTargets accepts what there is now, and what the alert already had: a server deleted since must not block an edit.
func checkTargets(m Metric, targets []string, can options, old *ent.Alert) error {
	if len(targets) == 0 {
		return invalid("choose at least one " + m.noun())
	}
	ok := map[string]bool{}
	for _, t := range can.targets {
		ok[t.key] = true
	}
	for _, t := range targets {
		if !strings.HasPrefix(t, m.prefix()) || !ok[t] && (old == nil || !slices.Contains(old.Targets, t)) {
			return invalid("unknown target " + strconv.Quote(t))
		}
	}
	return nil
}

func checkRecipients(ctx context.Context, tx *ent.Client, projectID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	allowed, err := audience(ctx, tx, projectID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !allowed[id] {
			return errRecipient(projectID)
		}
	}
	return nil
}

// audience holds the users an alert may email: the project's members, or the admins for the panel's.
func audience(ctx context.Context, tx *ent.Client, projectID int64) (map[int64]bool, error) {
	var ids []int64
	var err error
	if projectID == 0 {
		ids, err = tx.User.Query().Where(user.IsAdmin(true)).IDs(ctx)
	} else {
		err = tx.ProjectMember.Query().Where(projectmember.ProjectID(projectID)).Select(projectmember.FieldUserID).Scan(ctx, &ids)
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// recipients lists who an alert emails now: those on it who may still see it.
func recipients(ctx context.Context, tx *ent.Client, allowed map[int64]bool, alertID int64) ([]Person, error) {
	rows, err := tx.AlertRecipient.Query().Where(alertrecipient.AlertID(alertID)).Order(alertrecipient.ByUserID()).
		WithUser(func(q *ent.UserQuery) { q.Select(user.FieldName, user.FieldEmail) }).All(ctx)
	if err != nil {
		return nil, err
	}
	out := []Person{}
	for _, r := range rows {
		if allowed[r.UserID] {
			out = append(out, Person{ID: r.UserID, Name: r.Edges.User.Name, Email: r.Edges.User.Email})
		}
	}
	return out, nil
}

// view fills in what isn't on the row.
func view(ctx context.Context, tx *ent.Client, projectID int64, can options, rows ...*ent.Alert) ([]Alert, error) {
	out := make([]Alert, len(rows))
	allowed, err := audience(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}
	for i, a := range rows {
		people, err := recipients(ctx, tx, allowed, a.ID)
		if err != nil {
			return nil, err
		}
		active, err := tx.AlertState.Query().Where(alertstate.AlertID(a.ID), alertstate.PhaseEQ(alertstate.PhaseActive)).Count(ctx)
		if err != nil {
			return nil, err
		}
		out[i] = Alert{ID: a.ID, CreatedAt: a.CreatedAt, People: people, ActiveCount: active, Covered: can.covered(a), Unreadable: can.unreadable(a), Input: Input{Name: a.Name, Metric: Metric(a.Metric),
			Limit: a.LimitValue, ForMinutes: a.ForMinutes, Scope: string(a.Scope), Selector: a.Selector, Targets: a.Targets,
			Remind: string(a.Remind), Enabled: a.Enabled}}
		for _, p := range people {
			out[i].Recipients = append(out[i].Recipients, p.ID)
		}
	}
	return out, nil
}

// List returns the alerts, and for the panel's the names of the locations that can't be checked now.
func (s *Service) List(ctx context.Context, projectID int64) (all []Alert, unreachable []string, err error) {
	rows, err := s.db.Alert.Query().Where(in(projectID)).Order(alert.ByID()).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	can, err := s.options(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	all, err = view(ctx, s.db, projectID, can, rows...)
	return all, slices.Sorted(maps.Values(can.unreachable)), err
}

func (s *Service) Get(ctx context.Context, projectID, id int64) (Alert, error) {
	a, err := s.db.Alert.Query().Where(alert.ID(id), in(projectID)).Only(ctx)
	if ent.IsNotFound(err) {
		return Alert{}, errNotFound
	}
	if err != nil {
		return Alert{}, err
	}
	can, err := s.options(ctx, projectID)
	if err != nil {
		return Alert{}, err
	}
	return viewOne(ctx, s.db, projectID, can, a)
}

func viewOne(ctx context.Context, tx *ent.Client, projectID int64, can options, a *ent.Alert) (Alert, error) {
	out, err := view(ctx, tx, projectID, can, a)
	if err != nil {
		return Alert{}, err
	}
	return out[0], nil
}

func (s *Service) Create(ctx context.Context, projectID int64, input Input) (Alert, error) {
	var out Alert
	can, err := s.options(ctx, projectID)
	if err != nil {
		return out, err
	}
	err = db.InTx(ctx, s.db, func(tx *ent.Client) error {
		input, err := check(ctx, tx, projectID, can, input, nil)
		if err != nil {
			return err
		}
		if err := lockSet(ctx, tx, projectID); err != nil {
			return err
		}
		n, err := tx.Alert.Query().Where(in(projectID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= Limit {
			return errLimit
		}
		c := tx.Alert.Create().SetName(input.Name).SetMetric(string(input.Metric)).SetLimitValue(input.Limit).SetForMinutes(input.ForMinutes).
			SetScope(alert.Scope(input.Scope)).SetSelector(input.Selector).SetTargets(input.Targets).SetRemind(alert.Remind(input.Remind)).
			SetEnabled(input.Enabled)
		if projectID != 0 {
			c.SetProjectID(projectID)
		}
		a, err := c.Save(ctx)
		if err != nil {
			return err
		}
		if err := setRecipients(ctx, tx, a.ID, input.Recipients); err != nil {
			return err
		}
		if out, err = viewOne(ctx, tx, projectID, can, a); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.AlertCreate, projectID, resource(a), audit.Created(diff(Alert{}, out)))
	})
	return out, err
}

func setRecipients(ctx context.Context, tx *ent.Client, alertID int64, ids []int64) error {
	if _, err := tx.AlertRecipient.Delete().Where(alertrecipient.AlertID(alertID)).Exec(ctx); err != nil {
		return err
	}
	rows := make([]*ent.AlertRecipientCreate, len(ids))
	for i, id := range ids {
		rows[i] = tx.AlertRecipient.Create().SetAlertID(alertID).SetUserID(id)
	}
	return tx.AlertRecipient.CreateBulk(rows...).Exec(ctx)
}

func resource(a *ent.Alert) audit.Resource {
	return audit.Resource{Type: "alert", ID: a.ID, Name: a.Name}
}

// diff is what the audit log says changed. People are recorded by name.
func diff(old, now Alert) []audit.Change {
	names := func(a Alert) []string {
		var out []string
		for _, p := range a.People {
			out = append(out, p.Name)
		}
		return out
	}
	return slices.Concat(audit.Diff("name", old.Name, now.Name), audit.Diff("metric", old.Metric, now.Metric), audit.Diff("limit", old.Limit, now.Limit),
		audit.Diff("for_minutes", old.ForMinutes, now.ForMinutes), audit.Diff("scope", old.Scope, now.Scope), audit.Diff("selector", old.Selector, now.Selector),
		audit.Diff("targets", old.Targets, now.Targets), audit.Diff("remind", old.Remind, now.Remind), audit.Diff("recipients", names(old), names(now)),
		audit.Diff("enabled", old.Enabled, now.Enabled))
}

// change runs fn on the locked alert. The lock waits for a check that is saving, and makes the next one wait.
func (s *Service) change(ctx context.Context, projectID, id int64, fn func(tx *ent.Client, a *ent.Alert) error) error {
	return db.InTx(ctx, s.db, func(tx *ent.Client) error {
		a, err := tx.Alert.Query().Where(alert.ID(id), in(projectID)).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		return fn(tx, a)
	})
}

// Update replaces the alert's settings. What is over the limit now is kept only while the rule and its targets stay the same.
func (s *Service) Update(ctx context.Context, projectID, id int64, input Input) (Alert, error) {
	var out Alert
	can, err := s.options(ctx, projectID)
	if err != nil {
		return out, err
	}
	err = s.change(ctx, projectID, id, func(tx *ent.Client, a *ent.Alert) error {
		input, err := check(ctx, tx, projectID, can, input, a)
		if err != nil {
			return err
		}
		old, err := viewOne(ctx, tx, projectID, can, a)
		if err != nil {
			return err
		}
		n, err := tx.Alert.UpdateOne(a).SetName(input.Name).SetMetric(string(input.Metric)).SetLimitValue(input.Limit).SetForMinutes(input.ForMinutes).
			SetScope(alert.Scope(input.Scope)).SetSelector(input.Selector).SetTargets(input.Targets).SetRemind(alert.Remind(input.Remind)).
			SetEnabled(input.Enabled).Save(ctx)
		if err != nil {
			return err
		}
		if err := setRecipients(ctx, tx, id, input.Recipients); err != nil {
			return err
		}
		switch {
		case !n.Enabled:
			err = closeAll(ctx, tx, id, alertincident.EndReasonAlertPaused)
		case a.Metric != n.Metric || a.LimitValue != n.LimitValue || a.ForMinutes != n.ForMinutes || a.Scope != n.Scope || a.Selector != n.Selector ||
			!slices.Equal(a.Targets, n.Targets):
			err = closeAll(ctx, tx, id, alertincident.EndReasonAlertChanged)
		}
		if err != nil {
			return err
		}
		if out, err = viewOne(ctx, tx, projectID, can, n); err != nil {
			return err
		}
		changes := diff(old, out)
		if len(changes) == 0 {
			return nil
		}
		return audit.RecordChange(ctx, tx, audit.AlertUpdate, projectID, resource(n), changes)
	})
	return out, err
}

// closeAll forgets everything the alert remembers, ending its incidents.
func closeAll(ctx context.Context, tx *ent.Client, alertID int64, why alertincident.EndReason) error {
	rows, err := tx.AlertState.Query().Where(alertstate.AlertID(alertID)).All(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, r := range rows {
		if err := closeState(ctx, tx, r, why, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, projectID, id int64) error {
	return s.change(ctx, projectID, id, func(tx *ent.Client, a *ent.Alert) error {
		if err := closeAll(ctx, tx, id, alertincident.EndReasonAlertDeleted); err != nil {
			return err
		}
		if err := tx.Alert.DeleteOne(a).Exec(ctx); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.AlertDelete, projectID, resource(a))
	})
}

// Incidents lists the newest first. A nil active means open and ended, serverID 0 every server, before 0 the first page.
func (s *Service) Incidents(ctx context.Context, projectID int64, active *bool, serverID, before int64, limit int) ([]Incident, error) {
	q := s.db.AlertIncident.Query().Order(alertincident.ByID(entsql.OrderDesc())).Limit(limit)
	if projectID == 0 {
		q.Where(alertincident.ProjectIDIsNil())
	} else {
		q.Where(alertincident.ProjectID(projectID))
	}
	if active != nil && *active {
		q.Where(alertincident.EndedAtIsNil())
	} else if active != nil {
		q.Where(alertincident.EndedAtNotNil())
	}
	if serverID != 0 {
		q.Where(alertincident.Target(serverKey(serverID)))
	}
	if before != 0 {
		q.Where(alertincident.IDLT(before))
	}
	return q.All(ctx)
}
