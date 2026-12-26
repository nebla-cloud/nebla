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
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/riverqueue/river"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertrecipient"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
)

const (
	KindMail = "alert_mail"
	// mailTTL is how old an alert email may get before it is dropped as no longer useful.
	mailTTL = time.Hour
)

// MailArgs is one alert email to one person. It carries what happened, because the alert may change before it is sent.
type MailArgs struct {
	AlertID    int64            `json:"alert_id"`
	UserID     int64            `json:"user_id"`
	Mail       string           `json:"mail"`
	Alert      string           `json:"alert"`
	Metric     Metric           `json:"metric"`
	Limit      int              `json:"limit"`
	ForMinutes int              `json:"for_minutes"`
	Lines      []mail.AlertLine `json:"lines"`
	More       int              `json:"more"`
}

func (MailArgs) Kind() string { return KindMail }

func (MailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMail, MaxAttempts: 8}
}

// Mailer sends mail and reports whether it currently can; an error means unknown.
type Mailer interface {
	mail.Sender
	Enabled(ctx context.Context) (bool, error)
}

type MailOptions struct {
	Ent     *ent.Client
	Mail    Mailer
	BaseURL string
	Logger  *slog.Logger
}

// MailWorker sends one alert email.
type MailWorker struct {
	river.WorkerDefaults[MailArgs]
	o MailOptions
}

func NewMailWorker(o MailOptions) *MailWorker {
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	return &MailWorker{o: o}
}

// RegisterMail adds the alert email worker.
func RegisterMail(w *river.Workers, o MailOptions) { river.AddWorker(w, NewMailWorker(o)) }

// Timeout leaves room for the queries around a 30 second SMTP send.
func (*MailWorker) Timeout(*river.Job[MailArgs]) time.Duration { return time.Minute }

func (w *MailWorker) Work(ctx context.Context, job *river.Job[MailArgs]) error {
	if time.Since(job.CreatedAt) > mailTTL {
		w.o.Logger.WarnContext(ctx, "alert mail dropped: it couldn't be sent for an hour", "job_id", job.ID, "alert_id", job.Args.AlertID)
		return nil
	}
	on, err := w.o.Mail.Enabled(ctx)
	if err != nil {
		return err
	}
	if !on {
		w.o.Logger.WarnContext(ctx, "alert mail skipped: email is not set up or its saved settings can't be read", "job_id", job.ID, "alert_id", job.Args.AlertID)
		return nil
	}
	to, m, err := w.message(ctx, job.Args)
	if err != nil || to == "" {
		return err
	}
	if err := w.o.Mail.Send(ctx, to, mail.Alert(m)); err != nil {
		return fmt.Errorf("send alert mail: %w", mail.WithoutReply(err))
	}
	return nil
}

// message returns who to send to and what. The address is "" when the person is off the alert or may no longer see it.
func (w *MailWorker) message(ctx context.Context, a MailArgs) (string, mail.AlertMail, error) {
	none := mail.AlertMail{}
	row, err := w.o.Ent.AlertRecipient.Query().Where(alertrecipient.AlertID(a.AlertID), alertrecipient.UserID(a.UserID)).
		WithUser().WithAlert(func(q *ent.AlertQuery) { q.Select(alert.FieldProjectID).WithProject() }).Only(ctx)
	if ent.IsNotFound(err) {
		return "", none, nil
	}
	if err != nil {
		return "", none, err
	}
	m := mail.AlertMail{Kind: a.Mail, Alert: a.Alert, What: a.Metric.label(), Limit: a.Metric.Format(float64(a.Limit)), Noun: a.Metric.noun(),
		Link: w.o.BaseURL + "/admin/alerts", Lines: a.Lines, More: a.More}
	if a.ForMinutes > 0 {
		m.Lasting = fmt.Sprintf("%d minutes", a.ForMinutes)
	}
	project := row.Edges.Alert.Edges.Project
	if project == nil {
		if !row.Edges.User.IsAdmin {
			return "", none, nil
		}
		return row.Edges.User.Email, m, nil
	}
	in, err := w.o.Ent.ProjectMember.Query().Where(projectmember.ProjectID(project.ID), projectmember.UserID(a.UserID)).Exist(ctx)
	if err != nil || !in {
		return "", none, err
	}
	m.Project, m.Link = project.Name, fmt.Sprintf("%s/p/%d/alerts", w.o.BaseURL, project.ID)
	return row.Edges.User.Email, m, nil
}
