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

package auth_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/passwordreset"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pquerna/otp/totp"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

const newPW = "brand-new-password"

type sentMail struct {
	to  string
	msg mail.Message
}

// fakeMailer records every message, then fails it when fail says so.
type fakeMailer struct {
	mu   sync.Mutex
	off  bool
	down int // how many more Enabled calls fail
	sent []sentMail
	fail func(n int, m mail.Message) error
}

func (f *fakeMailer) Enabled(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down > 0 {
		f.down--
		return false, errors.New("settings are down")
	}
	return !f.off, nil
}

func (f *fakeMailer) Send(_ context.Context, to string, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentMail{to, m})
	if f.fail != nil {
		return f.fail(len(f.sent), m)
	}
	return nil
}

func (f *fakeMailer) all() []sentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMail(nil), f.sent...)
}

// linkToken reads the token from the fragment of a mailed link.
func linkToken(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	require.NoError(t, err)
	q, err := url.ParseQuery(u.Fragment)
	require.NoError(t, err)
	require.NotEmpty(t, q.Get("token"))
	return q.Get("token")
}

func (e adminEnv) reset(t *testing.T, email string) string {
	t.Helper()
	tok, to, err := e.svc.CreateReset(t.Context(), email)
	require.NoError(t, err)
	require.NotEmpty(t, tok)
	require.Equal(t, auth.NormalizeEmail(email), to)
	return tok
}

func (e adminEnv) resets(t *testing.T, userID int64) int {
	t.Helper()
	n, err := e.db.PasswordReset.Query().Where(passwordreset.UserID(userID)).Count(t.Context())
	require.NoError(t, err)
	return n
}

func (e adminEnv) enableEmail(sender mail.Sender) {
	e.svc.EnableEmail(sender, "https://panel.example.test", slog.New(slog.DiscardHandler),
		func(context.Context, *ent.Client) (bool, error) { return true, nil })
}

func TestResetPassword(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	u := e.user(t, "u@example.com", false)
	other := e.user(t, "other@example.com", false)
	var sender fakeMailer
	e.enableEmail(&sender)
	s1, s2, otherSession := e.session(t, u.ID), e.session(t, u.ID), e.session(t, other.ID)
	first, tok, otherTok := e.reset(t, "u@example.com"), e.reset(t, " U@Example.com "), e.reset(t, "other@example.com")
	require.Equal(t, 2, e.resets(t, u.ID), "a new request keeps earlier links")
	row := e.db.PasswordReset.Query().Where(passwordreset.ID(auth.HashSecret(tok))).OnlyX(ctx)
	require.WithinDuration(t, time.Now().Add(auth.ResetTTL), row.ExpiresAt, time.Minute)
	require.Empty(t, sender.all(), "creating a token sends nothing")

	require.NoError(t, e.svc.ResetPassword(ctx, tok, newPW))
	require.False(t, e.live(t, s1))
	require.False(t, e.live(t, s2))
	require.True(t, e.live(t, otherSession))
	require.Zero(t, e.resets(t, u.ID))
	require.Equal(t, 1, e.resets(t, other.ID))
	_, err := e.svc.Login(ctx, u.Email, newPW, "")
	require.NoError(t, err)
	_, err = e.svc.Login(ctx, u.Email, pw, "")
	requireCode(t, err, 401, "invalid_credentials")
	requireCode(t, e.svc.ResetPassword(ctx, tok, newPW), 422, "invalid_reset_token")
	requireCode(t, e.svc.ResetPassword(ctx, first, newPW), 422, "invalid_reset_token")

	sent := sender.all()
	require.Len(t, sent, 1)
	require.Equal(t, u.Email, sent[0].to)
	require.Equal(t, mail.PasswordChanged.Title, sent[0].msg.Title)
	require.NoError(t, e.svc.ResetPassword(ctx, otherTok, newPW))
}

func TestResetKeepsTwoFactor(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	u := e.user(t, "u@example.com", false)
	e.addPasskeyState(t, u.ID)
	secret, _, err := e.svc.EnrollTOTP(ctx, u.ID, pw)
	require.NoError(t, err)
	code, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.NoError(t, e.svc.VerifyTOTP(ctx, u.ID, code, ""))

	require.NoError(t, e.svc.ResetPassword(ctx, e.reset(t, u.Email), newPW))
	_, err = e.svc.Login(ctx, u.Email, newPW, "")
	requireCode(t, err, 401, "totp_required")
	creds, _ := e.passkeyState(t, u.ID)
	require.Equal(t, 1, creds)
}

func TestResetRejects(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	u := e.user(t, "u@example.com", false)
	expired := e.reset(t, u.Email)
	require.NoError(t, e.db.PasswordReset.Update().SetExpiresAt(time.Now().Add(-time.Second)).Exec(ctx))
	tok := e.reset(t, u.Email)
	for name, bad := range map[string]string{"expired": expired, "unknown": "nope", "empty": "", "truncated": tok[:len(tok)-1]} {
		t.Run(name, func(t *testing.T) {
			requireCode(t, e.svc.ResetPassword(ctx, bad, newPW), 422, "invalid_reset_token")
		})
	}
	requireCode(t, e.svc.ResetPassword(ctx, tok, "123456789"), 422, "invalid_input")
	_, err := e.svc.Login(ctx, u.Email, pw, "")
	require.NoError(t, err, "a refused reset changes nothing")
	require.NoError(t, e.svc.ResetPassword(ctx, tok, newPW))
}

func TestResetConcurrent(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	u := e.user(t, "u@example.com", false)
	for i := range 5 {
		tok := e.reset(t, u.Email)
		pws := []string{fmt.Sprintf("first-password-%d", i), fmt.Sprintf("second-password-%d", i)}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for n := range pws {
			wg.Go(func() { errs[n] = e.svc.ResetPassword(ctx, tok, pws[n]) })
		}
		wg.Wait()
		won := 0
		if errs[0] != nil {
			won = 1
		}
		require.NoError(t, errs[won])
		requireCode(t, errs[1-won], 422, "invalid_reset_token")
		_, err := e.svc.Login(ctx, u.Email, pws[won], "")
		require.NoError(t, err)
	}
}

func TestResetInvalidatedByChanges(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	admin := e.user(t, "admin@example.com", true)
	u := e.user(t, "u@example.com", false)
	update := func(name, email string) error {
		_, err := e.svc.AdminUpdateUser(ctx, admin.ID, u.ID, name, email, false, "")
		return err
	}
	dead := func(tok string) {
		t.Helper()
		requireCode(t, e.svc.ResetPassword(ctx, tok, newPW), 422, "invalid_reset_token")
		require.Zero(t, e.resets(t, u.ID))
	}

	tok := e.reset(t, "u@example.com")
	require.NoError(t, update("Renamed", "u@example.com"))
	require.Equal(t, 1, e.resets(t, u.ID), "a name change keeps the link")
	require.NoError(t, e.svc.ChangePassword(ctx, u.ID, pw, "changed-password", ""))
	dead(tok)

	tok = e.reset(t, "u@example.com")
	require.NoError(t, e.svc.AdminSetPassword(ctx, admin.ID, u.ID, "admin-set-password", false))
	dead(tok)

	tok = e.reset(t, "u@example.com")
	require.NoError(t, update("Renamed", "moved@example.com"))
	dead(tok)

	var sender fakeMailer
	e.enableEmail(&sender)
	tok = e.reset(t, "moved@example.com")
	require.NoError(t, update("Renamed", "staged@example.com"))
	require.Equal(t, 1, e.resets(t, u.ID), "a staged address change keeps the link")
	sent := sender.all()
	require.Len(t, sent, 1)
	require.NoError(t, e.svc.ConfirmEmail(ctx, "staged@example.com", linkToken(t, sent[0].msg.URL)))
	dead(tok)
	require.NoError(t, e.svc.ResetPassword(ctx, e.reset(t, "staged@example.com"), newPW))
}

func TestResetKeepsActivation(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	e.enableEmail(&fakeMailer{})
	u, err := e.svc.AdminCreateUser(ctx, "u@example.com", pw, "U", false)
	require.NoError(t, err)
	require.NoError(t, e.svc.ResetPassword(ctx, e.reset(t, u.Email), newPW))
	_, err = e.svc.Login(ctx, u.Email, newPW, "")
	requireCode(t, err, 403, "email_verification_required")
}

// waitForLock polls until a query in this database waits on a lock.
func waitForLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int
		err := pool.QueryRow(t.Context(), `select count(*) from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock'`).Scan(&n)
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond)
}

func TestCreateResetEmailChanged(t *testing.T) {
	ctx := t.Context()
	pool := testutil.NewDB(t)
	client, _ := db.NewEnt(pool)
	t.Cleanup(func() { client.Close() })
	e := adminEnv{db: client, svc: auth.New(client, ext.Defaults(nil).Registration)}
	u := e.user(t, "old@example.com", false)

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = auth.LockUser(ctx, tx.Client(), u.ID)
	require.NoError(t, err)
	require.NoError(t, tx.User.UpdateOneID(u.ID).SetEmail("new@example.com").Exec(ctx))

	var tok, to string
	done := make(chan error, 1)
	go func() {
		var err error
		tok, to, err = e.svc.CreateReset(ctx, "old@example.com")
		done <- err
	}()
	waitForLock(t, pool)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	require.Empty(t, tok)
	require.Empty(t, to)
	require.Zero(t, client.PasswordReset.Query().CountX(ctx))
}

type resetJobEnv struct {
	adminEnv
	jobs *jobs.Jobs
	mail *fakeMailer
}

func newResetJobEnv(t *testing.T, limit *ratelimit.Limiter) resetJobEnv {
	t.Helper()
	pool := testutil.NewDB(t)
	client, sqlDB := db.NewEnt(pool)
	t.Cleanup(func() { client.Close() })
	e := resetJobEnv{adminEnv: adminEnv{db: client, svc: auth.New(client, ext.Defaults(nil).Registration)}, mail: &fakeMailer{}}
	workers := river.NewWorkers()
	auth.RegisterResetJobs(workers, auth.ResetJobOptions{Auth: e.svc, Mail: e.mail, BaseURL: "https://panel.example.test/", Limit: limit})
	e.jobs = testutil.StartJobs(t, pool, sqlDB, workers)
	return e
}

// run works one job to its end.
func (e resetJobEnv) run(t *testing.T, args river.JobArgs) *rivertype.JobRow {
	t.Helper()
	res, err := e.jobs.Client.Insert(t.Context(), args, nil)
	require.NoError(t, err)
	return testutil.WaitJob(t, e.jobs, res.Job.ID)
}

func TestResetMailJob(t *testing.T) {
	const prefix = "https://panel.example.test/reset-password#token="

	t.Run("known email", func(t *testing.T) {
		e := newResetJobEnv(t, nil)
		u := e.user(t, "u@example.com", false)
		job := e.run(t, auth.ResetMailArgs{Email: " U@Example.com"})
		require.Equal(t, rivertype.JobStateCompleted, job.State)
		require.Equal(t, "password_reset_mail", job.Kind)
		require.Equal(t, jobs.QueueDefault, job.Queue)
		require.Equal(t, 5, job.MaxAttempts)
		require.JSONEq(t, `{"email":" U@Example.com"}`, string(job.EncodedArgs))
		sent := e.mail.all()
		require.Len(t, sent, 1)
		require.Equal(t, u.Email, sent[0].to, "the address comes from the account")
		require.True(t, strings.HasPrefix(sent[0].msg.URL, prefix), "no double slash after the base URL")
		require.NoError(t, e.svc.ResetPassword(t.Context(), linkToken(t, sent[0].msg.URL), newPW))
	})

	t.Run("unknown email", func(t *testing.T) {
		e := newResetJobEnv(t, nil)
		require.Equal(t, rivertype.JobStateCompleted, e.run(t, auth.ResetMailArgs{Email: "nobody@example.com"}).State)
		require.Empty(t, e.mail.all())
		require.Zero(t, e.db.PasswordReset.Query().CountX(t.Context()))
	})

	t.Run("mail disabled", func(t *testing.T) {
		e := newResetJobEnv(t, nil)
		e.mail.off = true
		u := e.user(t, "u@example.com", false)
		var logs bytes.Buffer
		old := slog.Default()
		// SetDefault also points the log package at the new handler and doesn't undo that itself.
		defer log.SetFlags(log.Flags())
		defer log.SetOutput(log.Writer())
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(old)
		job := e.run(t, auth.ResetMailArgs{Email: u.Email})
		require.Equal(t, rivertype.JobStateCompleted, job.State)
		require.Equal(t, 1, job.Attempt)
		require.Empty(t, e.mail.all())
		require.Zero(t, e.resets(t, u.ID))
		require.Contains(t, logs.String(), "password reset mail skipped: email is not set up or its saved settings can't be read")
		require.NotContains(t, logs.String(), u.Email)
	})

	// The limiter holds one token: the retry sends without taking one, and the failed check doesn't earn a free mail.
	t.Run("settings error", func(t *testing.T) {
		e := newResetJobEnv(t, ratelimit.New(rate.Every(24*time.Hour), 1))
		u := e.user(t, "u@example.com", false)
		e.mail.down = 1
		job := e.run(t, auth.ResetMailArgs{Email: u.Email})
		require.Equal(t, rivertype.JobStateCompleted, job.State)
		require.Equal(t, 2, job.Attempt)
		require.Len(t, job.Errors, 1)
		require.Contains(t, job.Errors[0].Error, "settings are down")
		require.Len(t, e.mail.all(), 1)

		e.mail.down = 1
		require.Equal(t, rivertype.JobStateCompleted, e.run(t, auth.ResetMailArgs{Email: u.Email}).State)
		require.Len(t, e.mail.all(), 1, "a settings error doesn't get past the limit")
	})

	t.Run("limit", func(t *testing.T) {
		e := newResetJobEnv(t, nil)
		u := e.user(t, "u@example.com", false)
		other := e.user(t, "other@example.com", false)
		for _, email := range []string{"u@example.com", "U@example.com", " u@example.com", "u@example.com"} {
			require.Equal(t, rivertype.JobStateCompleted, e.run(t, auth.ResetMailArgs{Email: email}).State)
		}
		require.Len(t, e.mail.all(), 3)
		require.Equal(t, 3, e.resets(t, u.ID))
		e.run(t, auth.ResetMailArgs{Email: other.Email})
		require.Len(t, e.mail.all(), 4, "the limit is per email")
	})

	// The limiter holds one token, so the retry can only send if it takes none.
	t.Run("failed send", func(t *testing.T) {
		e := newResetJobEnv(t, ratelimit.New(rate.Every(24*time.Hour), 1))
		u := e.user(t, "u@example.com", false)
		// Mail servers quote the offending link when they refuse a message.
		e.mail.fail = func(n int, m mail.Message) error {
			if n > 1 {
				return nil
			}
			return fmt.Errorf("mail: %w", &textproto.Error{Code: 554, Msg: "blocked link " + m.URL})
		}
		job := e.run(t, auth.ResetMailArgs{Email: u.Email})
		require.Equal(t, rivertype.JobStateCompleted, job.State)
		require.Equal(t, 2, job.Attempt)
		sent := e.mail.all()
		require.Len(t, sent, 2)
		require.Len(t, job.Errors, 1)
		require.Contains(t, job.Errors[0].Error, "554")
		require.NotContains(t, job.Errors[0].Error, linkToken(t, sent[0].msg.URL))
		require.NotContains(t, string(job.Metadata), linkToken(t, sent[0].msg.URL))
		require.NoError(t, e.svc.ResetPassword(t.Context(), linkToken(t, sent[1].msg.URL), newPW))
	})

	t.Run("other send errors keep their text", func(t *testing.T) {
		e := newResetJobEnv(t, nil)
		u := e.user(t, "u@example.com", false)
		e.mail.fail = func(n int, _ mail.Message) error {
			if n > 1 {
				return nil
			}
			return errors.New("mail: dial: connection refused")
		}
		job := e.run(t, auth.ResetMailArgs{Email: u.Email})
		require.Len(t, job.Errors, 1)
		require.Contains(t, job.Errors[0].Error, "connection refused")
	})
}

func TestResetCleanup(t *testing.T) {
	ctx := t.Context()
	e := newResetJobEnv(t, nil)
	u := e.user(t, "u@example.com", false)
	add := func(id byte, ttl time.Duration) {
		require.NoError(t, e.db.PasswordReset.Create().SetID([]byte{id}).SetUserID(u.ID).SetExpiresAt(time.Now().Add(ttl)).Exec(ctx))
	}
	add(1, -time.Minute)
	add(2, time.Minute)
	add(3, -time.Minute)

	// A reset holding one of its rows must not block the cleanup, or the two could deadlock.
	tx, err := e.db.Tx(ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.PasswordReset.Query().Where(passwordreset.ID([]byte{3})).ForUpdate().Only(ctx)
	require.NoError(t, err)
	job := e.run(t, auth.ResetCleanupArgs{})
	require.Equal(t, rivertype.JobStateCompleted, job.State)
	require.Equal(t, jobs.QueueMaintenance, job.Queue)
	require.Equal(t, [][]byte{{2}, {3}}, e.db.PasswordReset.Query().Order(passwordreset.ByID()).IDsX(ctx))
	require.NotNil(t, auth.ResetCleanupPeriodicJob())
}
