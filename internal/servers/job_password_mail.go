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

package servers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/ipaddress"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/serverpasswordmail"
	"github.com/nebla-cloud/nebla/internal/ipam"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/projects"
)

const (
	KindPasswordMail            = "server_password_mail"
	KindPasswordMailCleanup     = "server_password_mail_cleanup"
	PasswordMailCleanupInterval = 15 * time.Minute
	// passwordMailTTL is how long a sealed password may wait to be sent.
	passwordMailTTL = 24 * time.Hour
)

// PasswordMailArgs mails the root password held in one server_password_mails row.
type PasswordMailArgs struct {
	ID int64 `json:"id"`
}

func (PasswordMailArgs) Kind() string { return KindPasswordMail }

func (PasswordMailArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 8}
}

// PasswordMailer sends mail and reports whether it currently can; an error means unknown.
type PasswordMailer interface {
	mail.Sender
	Enabled(ctx context.Context) (bool, error)
}

type PasswordMailOptions struct {
	Ent     *ent.Client
	Box     *crypto.Box
	Mail    PasswordMailer
	BaseURL string
	Logger  *slog.Logger
}

// RegisterPasswordMail adds the password mail worker and the cleanup worker.
func RegisterPasswordMail(w *river.Workers, o PasswordMailOptions) {
	river.AddWorker(w, newPasswordMailWorker(o))
	river.AddWorker(w, &passwordMailCleanupWorker{ent: o.Ent})
}

type passwordMailWorker struct {
	river.WorkerDefaults[PasswordMailArgs]
	o PasswordMailOptions
}

func newPasswordMailWorker(o PasswordMailOptions) *passwordMailWorker {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	return &passwordMailWorker{o: o}
}

// Timeout leaves room for the queries around a 30 second SMTP send.
func (*passwordMailWorker) Timeout(*river.Job[PasswordMailArgs]) time.Duration { return time.Minute }

// Work sends the password and deletes its row; a failure keeps the row only while attempts are left.
func (w *passwordMailWorker) Work(ctx context.Context, job *river.Job[PasswordMailArgs]) error {
	row, err := w.o.Ent.ServerPasswordMail.Get(ctx, job.Args.ID)
	if ent.IsNotFound(err) {
		return nil
	}
	if err == nil {
		err = w.send(ctx, row)
	}
	if err != nil && job.Attempt < job.MaxAttempts {
		return err
	}
	derr := w.o.Ent.ServerPasswordMail.DeleteOneID(job.Args.ID).Exec(context.WithoutCancel(ctx))
	if ent.IsNotFound(derr) {
		derr = nil
	}
	return errors.Join(err, derr)
}

// send returns nil when the row is done with: sent, or never going to be.
func (w *passwordMailWorker) send(ctx context.Context, row *ent.ServerPasswordMail) error {
	log := w.o.Logger.With("server_id", row.ServerID, "action_id", row.ActionID)
	on, err := w.o.Mail.Enabled(ctx)
	if err != nil {
		return err
	}
	if !on {
		log.WarnContext(ctx, "root password mail skipped: email is not set up or its saved settings can't be read")
		return nil
	}
	password, err := w.o.Box.Open(row.Sealed)
	if err != nil {
		log.ErrorContext(ctx, "root password mail dropped: the sealed password can't be opened")
		return nil
	}
	user, err := w.o.Ent.User.Get(ctx, row.UserID)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	srv, err := w.o.Ent.Server.Get(ctx, row.ServerID)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	member, err := w.o.Ent.ProjectMember.Query().Where(projectmember.ProjectID(srv.ProjectID), projectmember.UserID(user.ID),
		projectmember.RoleNEQ(projects.RoleReadOnly)).Exist(ctx)
	if err != nil {
		return err
	}
	if !member {
		log.WarnContext(ctx, "root password mail dropped: its recipient can no longer manage the server")
		return nil
	}
	ips, err := w.o.Ent.IPAddress.Query().Where(ipaddress.KindEQ(ipaddress.KindPrimary), ipaddress.ServerID(srv.ID)).All(ctx)
	if err != nil {
		return err
	}
	m := mail.ServerMail{Server: srv.Name, Password: string(password), Off: srv.Status == server.StatusOff, Link: fmt.Sprintf("%s/p/%d/servers/%d", w.o.BaseURL, srv.ProjectID, srv.ID)}
	for _, ip := range ips {
		if ip.Family == ipam.FamilyIPv6 {
			m.IPv6 = ip.IP
		} else {
			m.IPv4 = ip.IP
		}
	}
	if err := w.o.Mail.Send(ctx, user.Email, mail.ServerReady(m)); err != nil {
		return fmt.Errorf("send root password mail: %w", mail.WithoutReply(err))
	}
	return nil
}

// queuePasswordMailTx queues the mail for the password action actionID made, if it is to be emailed.
func queuePasswordMailTx(ctx context.Context, tx *sql.Tx, etx *ent.Client, j *jobs.Jobs, actionID int64) error {
	if j == nil {
		return nil
	}
	id, err := etx.ServerPasswordMail.Query().Where(serverpasswordmail.ActionID(actionID)).OnlyID(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = j.InsertTx(ctx, tx, PasswordMailArgs{ID: id}, nil)
	return err
}

// dropStalePasswordMail deletes the server's unsent passwords, which no longer work, but not the one of action keep.
func dropStalePasswordMail(ctx context.Context, c *ent.Client, serverID, keep int64) error {
	_, err := c.ServerPasswordMail.Delete().Where(serverpasswordmail.ServerID(serverID), serverpasswordmail.ActionIDNEQ(keep)).Exec(ctx)
	return err
}

// DropPasswordMail deletes the unsent password of a failed action.
func DropPasswordMail(ctx context.Context, c *ent.Client, actionID int64) error {
	_, err := c.ServerPasswordMail.Delete().Where(serverpasswordmail.ActionID(actionID)).Exec(ctx)
	return err
}

// PasswordMailCleanupArgs is the periodic job that deletes passwords never sent.
type PasswordMailCleanupArgs struct{}

func (PasswordMailCleanupArgs) Kind() string { return KindPasswordMailCleanup }

// InsertOpts allow one run per interval, even across restarts.
func (PasswordMailCleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: PasswordMailCleanupInterval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

func PasswordMailCleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(PasswordMailCleanupInterval),
		func() (river.JobArgs, *river.InsertOpts) { return PasswordMailCleanupArgs{}, nil },
		&river.PeriodicJobOpts{ID: KindPasswordMailCleanup, RunOnStart: true})
}

type passwordMailCleanupWorker struct {
	river.WorkerDefaults[PasswordMailCleanupArgs]
	ent *ent.Client
}

func (*passwordMailCleanupWorker) Timeout(*river.Job[PasswordMailCleanupArgs]) time.Duration {
	return time.Minute
}

func (w *passwordMailCleanupWorker) Work(ctx context.Context, _ *river.Job[PasswordMailCleanupArgs]) error {
	_, err := w.ent.ServerPasswordMail.Delete().Where(serverpasswordmail.CreatedAtLT(time.Now().Add(-passwordMailTTL))).Exec(ctx)
	return err
}
