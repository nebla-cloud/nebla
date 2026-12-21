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

package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"golang.org/x/time/rate"

	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
)

const (
	KindResetMail        = "password_reset_mail"
	KindResetCleanup     = "password_reset_cleanup"
	ResetCleanupInterval = 15 * time.Minute
)

// ResetMailArgs mails a reset link to Email if it has an account. The token is made by the worker and never stored here.
type ResetMailArgs struct {
	Email string `json:"email"`
}

func (ResetMailArgs) Kind() string { return KindResetMail }

func (ResetMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5}
}

// ResetMailer sends mail and reports whether it currently can; an error means unknown.
type ResetMailer interface {
	mail.Sender
	Enabled(ctx context.Context) (bool, error)
}

type ResetJobOptions struct {
	Auth    *Service
	Mail    ResetMailer
	BaseURL string
	Limit   *ratelimit.Limiter // nil means 3 per hour per email
}

// RegisterResetJobs adds the reset mail worker and the cleanup worker.
func RegisterResetJobs(w *river.Workers, o ResetJobOptions) {
	if o.Limit == nil {
		o.Limit = ratelimit.New(rate.Every(20*time.Minute), 3)
	}
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	river.AddWorker(w, &resetMailWorker{o: o})
	river.AddWorker(w, &resetCleanupWorker{s: o.Auth})
}

type resetMailWorker struct {
	river.WorkerDefaults[ResetMailArgs]
	o ResetJobOptions
}

// Timeout leaves room for the queries around a 30 second SMTP send.
func (*resetMailWorker) Timeout(*river.Job[ResetMailArgs]) time.Duration { return time.Minute }

func (w *resetMailWorker) Work(ctx context.Context, job *river.Job[ResetMailArgs]) error {
	// Retries are free, or a failing mail server would use up the user's requests. Counted before anything that can
	// fail, so a request always pays on its first attempt and a retry can't get past the limit.
	if job.Attempt == 1 && !w.o.Limit.Allow(NormalizeEmail(job.Args.Email)) {
		slog.InfoContext(ctx, "password reset mail skipped: too many requests for one address", "job_id", job.ID)
		return nil
	}
	on, err := w.o.Mail.Enabled(ctx)
	if err != nil {
		return err
	}
	if !on {
		slog.WarnContext(ctx, "password reset mail skipped: email is not set up or its saved settings can't be read", "job_id", job.ID)
		return nil
	}
	token, to, err := w.o.Auth.CreateReset(ctx, job.Args.Email)
	if err != nil || token == "" {
		return err
	}
	return resetSendError(w.o.Mail.Send(ctx, to, mail.ResetLink(w.o.BaseURL+"/reset-password#token="+token)))
}

// resetSendError drops the mail server's own words: River stores and logs job errors, and a server that refuses a
// message may quote the link in it.
func resetSendError(err error) error {
	if err == nil {
		return nil
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Errorf("send password reset mail: the mail server replied with code %d", reply.Code)
	}
	var malformed textproto.ProtocolError
	if errors.As(err, &malformed) {
		return errors.New("send password reset mail: the mail server sent a malformed reply")
	}
	return fmt.Errorf("send password reset mail: %w", err)
}

// ResetCleanupArgs is the periodic job that deletes expired reset tokens.
type ResetCleanupArgs struct{}

func (ResetCleanupArgs) Kind() string { return KindResetCleanup }

// InsertOpts allow one run per interval, even across restarts.
func (ResetCleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: ResetCleanupInterval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

func ResetCleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(ResetCleanupInterval),
		func() (river.JobArgs, *river.InsertOpts) { return ResetCleanupArgs{}, nil },
		&river.PeriodicJobOpts{ID: KindResetCleanup, RunOnStart: true})
}

type resetCleanupWorker struct {
	river.WorkerDefaults[ResetCleanupArgs]
	s *Service
}

func (*resetCleanupWorker) Timeout(*river.Job[ResetCleanupArgs]) time.Duration { return time.Minute }

func (w *resetCleanupWorker) Work(ctx context.Context, _ *river.Job[ResetCleanupArgs]) error {
	return w.s.deleteExpiredResets(ctx)
}
