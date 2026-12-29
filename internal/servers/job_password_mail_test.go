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
package servers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

// mailbox records every message, then fails it when fail says so.
type mailbox struct {
	mu   sync.Mutex
	off  bool
	down error // what Enabled fails with
	sent []mail.Message
	to   []string
	fail func(n int, m mail.Message) error
}

func (f *mailbox) Enabled(context.Context) (bool, error) { return !f.off, f.down }

func (f *mailbox) Send(_ context.Context, to string, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent, f.to = append(f.sent, m), append(f.to, to)
	if f.fail != nil {
		return f.fail(len(f.sent), m)
	}
	return nil
}

func (f *mailbox) all() []mail.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mail.Message(nil), f.sent...)
}

func detailValue(m mail.Message, label string) string {
	for _, d := range m.Details {
		if d.Label == label {
			return d.Value
		}
	}
	return ""
}

func mailOptions(t *testing.T, e *testutil.ServerEnv, box *mailbox) servers.PasswordMailOptions {
	t.Helper()
	_, seal := mailService(t, e)
	return servers.PasswordMailOptions{Ent: e.App.Ent, Box: seal, Mail: box, BaseURL: "https://panel.example.test/", Logger: quiet()}
}

func mailJob(id int64, attempt int) *river.Job[servers.PasswordMailArgs] {
	return &river.Job[servers.PasswordMailArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: attempt, MaxAttempts: 8}, Args: servers.PasswordMailArgs{ID: id}}
}

// addMember creates a user with role in the project and returns their id.
func addMember(t *testing.T, e *testutil.ServerEnv, email, role string) int64 {
	t.Helper()
	id := e.App.CreateUser(email, false).ID
	e.App.Ent.ProjectMember.Create().SetProjectID(e.Project).SetUserID(id).SetRole(role).ExecX(context.Background())
	return id
}

// waitingMail creates a keyless server whose password is to be emailed, without building it.
func waitingMail(t *testing.T, e *testutil.ServerEnv, mods ...func(*servers.CreateInput)) (servers.Created, int64) {
	t.Helper()
	svc, _ := mailService(t, e)
	in := keyless("web")
	in.EmailUserID = addMember(t, e, "maker@example.com", projects.RoleMember)
	for _, m := range mods {
		m(&in)
	}
	c, err := svc.CreateWithPassword(context.Background(), e.Project, in)
	require.NoError(t, err)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	return c, rows[0].ID
}

// mailJobs returns the args of the queued password mail jobs.
func mailJobs(t *testing.T, e *testutil.ServerEnv) []string {
	t.Helper()
	rows, err := e.App.SQL.Query(`select args::text from river_job where kind = 'server_password_mail' order by id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestPasswordMailSentAfterBuild(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.App.PVE.AddTemplate("pve1", 9001, "ceph")
	e.Admin.CreateImage("debian", e.Location, 9001)
	c, mailID := waitingMail(t, e, func(in *servers.CreateInput) { in.IPv6.New = true })
	require.Empty(t, mailJobs(t, e))

	o := opts(e)
	o.Jobs = func() *jobs.Jobs { return e.App.Jobs }
	require.NoError(t, servers.NewCreateServerWorker(o).Work(ctx, jobOf(queuedArgs[servers.CreateServerArgs](t, e, c.Action.ID), 1)))
	queued := mailJobs(t, e)
	require.Len(t, queued, 1)
	require.JSONEq(t, fmt.Sprintf(`{"id":%d}`, mailID), queued[0])

	box := &mailbox{}
	w := servers.NewPasswordMailWorker(mailOptions(t, e, box))
	require.NoError(t, w.Work(ctx, mailJob(mailID, 1)))
	require.Empty(t, mails(t, e))
	sent := box.all()
	require.Len(t, sent, 1)
	require.Equal(t, []string{"maker@example.com"}, box.to)
	password := detailValue(sent[0], "Password")
	require.Regexp(t, passwordRE, password)
	requireHash(t, srvRow(t, e, c.Server.ID).RootPasswordHash, password)
	require.Equal(t, "Your server web is ready", sent[0].Subject)
	require.Equal(t, c.Server.IPv4.String(), detailValue(sent[0], "IPv4"))
	require.Equal(t, "2001:db8::10", detailValue(sent[0], "IPv6"))
	require.NotContains(t, sent[0].Body, "Start it first")
	require.Equal(t, fmt.Sprintf("https://panel.example.test/p/%d/servers/%d", e.Project, c.Server.ID), sent[0].URL)

	require.NoError(t, w.Work(ctx, mailJob(mailID, 2)))
	require.Len(t, box.all(), 1, "a job without its row sends nothing")

	// A rebuild queues one too.
	svc, _ := mailService(t, e)
	a, _, err := svc.Rebuild(ctx, e.Project, c.Server.ID, servers.RebuildSource{Image: "debian", EmailUserID: e.App.CreateUser("other@example.com", false).ID})
	require.NoError(t, err)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	require.Len(t, mailJobs(t, e), 1)
	finishRebuild(t, e, servers.NewRebuildServerWorker(o), queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
	queued = mailJobs(t, e)
	require.Len(t, queued, 2)
	require.JSONEq(t, fmt.Sprintf(`{"id":%d}`, rows[0].ID), queued[1])
}

func TestPasswordMailNotSentWhenBuildFails(t *testing.T) {
	ctx := context.Background()
	requireDropped := func(t *testing.T, e *testutil.ServerEnv, action int64) {
		t.Helper()
		got, err := actions.Get(ctx, e.App.Ent, e.Project, action)
		require.NoError(t, err)
		require.Equal(t, actions.StatusError, got.Status)
		require.Empty(t, mails(t, e))
		require.Empty(t, mailJobs(t, e))
	}
	withJobs := func(e *testutil.ServerEnv) servers.WorkerOptions {
		o := opts(e)
		o.Jobs = func() *jobs.Jobs { return e.App.Jobs }
		return o
	}

	t.Run("create", func(t *testing.T) {
		e := newEnv(t)
		c, _ := waitingMail(t, e)
		e.App.PVE.FailNext("/resize", http.StatusInternalServerError)
		w := servers.NewCreateServerWorker(withJobs(e))
		require.Error(t, w.Work(ctx, jobOf(queuedArgs[servers.CreateServerArgs](t, e, c.Action.ID), servers.MaxAttempts)))
		requireDropped(t, e, c.Action.ID)
	})

	// swapped fails the start of the new VM, after the disks were swapped.
	for _, swapped := range []bool{false, true} {
		t.Run(fmt.Sprintf("rebuild swapped=%t", swapped), func(t *testing.T) {
			e, s, _, _ := keylessRebuildEnv(t)
			svc, _ := mailService(t, e)
			o := withJobs(e)
			if swapped {
				pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
				require.NoError(t, err)
				o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return startFault{pc} }})
			} else {
				e.App.PVE.FailNext("/resize", http.StatusInternalServerError)
			}
			a, _, err := svc.Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian", EmailUserID: e.App.CreateUser("maker@example.com", false).ID})
			require.NoError(t, err)
			require.Len(t, mails(t, e), 1)
			require.Error(t, servers.NewRebuildServerWorker(o).Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, a.ID), servers.MaxAttempts)))
			requireDropped(t, e, a.ID)
		})
	}
}

func TestPasswordMailRetries(t *testing.T) {
	e := newEnv(t)
	_, id := waitingMail(t, e)
	box := &mailbox{}
	// Mail servers quote the offending line when they refuse a message.
	box.fail = func(n int, m mail.Message) error {
		if n > 1 {
			return nil
		}
		return fmt.Errorf("mail: %w", &textproto.Error{Code: 554, Msg: "blocked " + detailValue(m, "Password")})
	}
	workers := river.NewWorkers()
	servers.RegisterPasswordMail(workers, mailOptions(t, e, box))
	j := testutil.StartJobs(t, e.App.Pool, e.App.SQL, workers)
	res, err := j.Client.Insert(t.Context(), servers.PasswordMailArgs{ID: id}, nil)
	require.NoError(t, err)
	job := testutil.WaitJob(t, j, res.Job.ID)

	require.Equal(t, rivertype.JobStateCompleted, job.State)
	require.Equal(t, jobs.QueueDefault, job.Queue)
	require.Equal(t, 8, job.MaxAttempts)
	require.Equal(t, 2, job.Attempt)
	sent := box.all()
	require.Len(t, sent, 2)
	require.Empty(t, mails(t, e))
	password := detailValue(sent[0], "Password")
	require.NotEmpty(t, password)
	require.Len(t, job.Errors, 1)
	require.Contains(t, job.Errors[0].Error, "554")
	require.NotContains(t, job.Errors[0].Error, "blocked")
	require.NotContains(t, job.Errors[0].Error, password)
	require.NotContains(t, string(job.Metadata)+string(job.EncodedArgs), password)
}

func TestPasswordMailLastAttemptDeletes(t *testing.T) {
	e := newEnv(t)
	_, id := waitingMail(t, e)
	box := &mailbox{fail: func(int, mail.Message) error { return errors.New("connection refused") }}
	w := servers.NewPasswordMailWorker(mailOptions(t, e, box))
	require.ErrorContains(t, w.Work(t.Context(), mailJob(id, 7)), "connection refused")
	require.Len(t, mails(t, e), 1)
	require.ErrorContains(t, w.Work(t.Context(), mailJob(id, 8)), "connection refused")
	require.Empty(t, mails(t, e))
}

func TestPasswordMailDisabled(t *testing.T) {
	e := newEnv(t)
	_, id := waitingMail(t, e)
	box := &mailbox{down: errors.New("settings are down")}
	w := servers.NewPasswordMailWorker(mailOptions(t, e, box))
	require.ErrorContains(t, w.Work(t.Context(), mailJob(id, 1)), "settings are down")
	require.Len(t, mails(t, e), 1, "unknown is not off")

	box.down, box.off = nil, true
	require.NoError(t, w.Work(t.Context(), mailJob(id, 2)))
	require.Empty(t, mails(t, e))
	require.Empty(t, box.all())
}

func TestPasswordMailUnreadable(t *testing.T) {
	e := newEnv(t)
	_, id := waitingMail(t, e)
	_, err := e.App.SQL.Exec(`update server_password_mails set sealed = 'garbage'`)
	require.NoError(t, err)
	box := &mailbox{}
	require.NoError(t, servers.NewPasswordMailWorker(mailOptions(t, e, box)).Work(t.Context(), mailJob(id, 1)))
	require.Empty(t, mails(t, e))
	require.Empty(t, box.all())
}

func TestPasswordMailServerDeleted(t *testing.T) {
	e := newEnv(t)
	c, id := waitingMail(t, e)
	require.NoError(t, e.App.Ent.Server.DeleteOneID(c.Server.ID).Exec(t.Context()))
	require.Empty(t, mails(t, e))
	box := &mailbox{}
	require.NoError(t, servers.NewPasswordMailWorker(mailOptions(t, e, box)).Work(t.Context(), mailJob(id, 1)))
	require.Empty(t, box.all())
}

func TestPasswordMailCleanup(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	c, _ := waitingMail(t, e)
	row := mails(t, e)[0]
	require.NoError(t, e.App.Ent.ServerPasswordMail.DeleteOneID(row.ID).Exec(ctx))
	add := func(action int64, age time.Duration) int64 {
		return e.App.Ent.ServerPasswordMail.Create().SetServerID(c.Server.ID).SetActionID(action).SetUserID(row.UserID).
			SetSealed(row.Sealed).SetCreatedAt(time.Now().Add(-age)).SaveX(ctx).ID
	}
	add(1, 25*time.Hour)
	kept := add(2, 23*time.Hour)
	workers := river.NewWorkers()
	servers.RegisterPasswordMail(workers, mailOptions(t, e, &mailbox{}))
	j := testutil.StartJobs(t, e.App.Pool, e.App.SQL, workers)
	res, err := j.Client.Insert(ctx, servers.PasswordMailCleanupArgs{}, nil)
	require.NoError(t, err)
	job := testutil.WaitJob(t, j, res.Job.ID)
	require.Equal(t, rivertype.JobStateCompleted, job.State)
	require.Equal(t, jobs.QueueMaintenance, job.Queue)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	require.Equal(t, kept, rows[0].ID)
	require.NotNil(t, servers.PasswordMailCleanupPeriodicJob())
}

func TestPasswordMailServerOff(t *testing.T) {
	e := newEnv(t)
	c, id := waitingMail(t, e)
	e.App.Ent.Server.UpdateOneID(c.Server.ID).SetStatus(server.StatusOff).ExecX(t.Context())
	box := &mailbox{}
	require.NoError(t, servers.NewPasswordMailWorker(mailOptions(t, e, box)).Work(t.Context(), mailJob(id, 1)))
	require.Len(t, box.all(), 1)
	require.Contains(t, box.all()[0].Body, "Start it first")
}

// Access may be lost between the request and the send.
func TestPasswordMailNeedsAccess(t *testing.T) {
	for _, tc := range []struct {
		role string
		sent bool
	}{{"", false}, {projects.RoleReadOnly, false}, {projects.RoleMember, true}, {projects.RoleAdmin, true}, {projects.RoleOwner, true}} {
		t.Run("role="+tc.role, func(t *testing.T) {
			e := newEnv(t)
			_, id := waitingMail(t, e)
			who := projectmember.UserID(mails(t, e)[0].UserID)
			if tc.role == "" {
				e.App.Ent.ProjectMember.Delete().Where(who).ExecX(t.Context())
			} else {
				e.App.Ent.ProjectMember.Update().Where(who).SetRole(tc.role).ExecX(t.Context())
			}
			box := &mailbox{}
			require.NoError(t, servers.NewPasswordMailWorker(mailOptions(t, e, box)).Work(t.Context(), mailJob(id, 1)))
			require.Equal(t, tc.sent, len(box.all()) == 1)
			require.Empty(t, mails(t, e))
		})
	}
}

// addMail adds a waiting password mail of an earlier action.
func addMail(t *testing.T, e *testutil.ServerEnv, serverID, actionID int64) *ent.ServerPasswordMail {
	t.Helper()
	_, seal := mailService(t, e)
	user := addMember(t, e, fmt.Sprintf("mail%d@example.com", actionID), projects.RoleMember)
	return e.App.Ent.ServerPasswordMail.Create().SetServerID(serverID).SetActionID(actionID).SetUserID(user).
		SetSealed(seal.Seal([]byte("old"))).SaveX(context.Background())
}

func mailActions(t *testing.T, e *testutil.ServerEnv) []int64 {
	t.Helper()
	var ids []int64
	for _, m := range mails(t, e) {
		ids = append(ids, m.ActionID)
	}
	return ids
}

func TestRebuildDropsOlderPasswordMail(t *testing.T) {
	ctx := context.Background()
	const old, other = 9001, 9002
	setup := func(t *testing.T) (*testutil.ServerEnv, *servers.RebuildServerWorker, actions.Action) {
		e, s, w, _ := keylessRebuildEnv(t)
		addMail(t, e, s.ServerID, old)
		addMail(t, e, e.CreateServer("other", nil).ServerID, other)
		svc, _ := mailService(t, e)
		a, _, err := svc.Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian", EmailUserID: addMember(t, e, "maker@example.com", projects.RoleMember)})
		require.NoError(t, err)
		return e, w, a
	}
	t.Run("swapped", func(t *testing.T) {
		e, w, a := setup(t)
		servers.SetRebuildAfterStep(w, func(n int) {
			switch n {
			case servers.StepFirewall:
				require.ElementsMatch(t, []int64{old, other, a.ID}, mailActions(t, e), "the old password still works")
			case servers.StepSwap:
				require.ElementsMatch(t, []int64{other, a.ID}, mailActions(t, e))
			}
		})
		finishRebuild(t, e, w, queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
		require.ElementsMatch(t, []int64{other, a.ID}, mailActions(t, e))
	})
	t.Run("failed before the swap", func(t *testing.T) {
		e, w, a := setup(t)
		e.App.PVE.FailNext("/resize", http.StatusInternalServerError)
		require.Error(t, w.Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, a.ID), servers.MaxAttempts)))
		require.ElementsMatch(t, []int64{old, other}, mailActions(t, e))
	})
}

func TestRestoreDropsOlderPasswordMail(t *testing.T) {
	ctx := context.Background()
	for _, diskBooted := range []bool{true, false} {
		t.Run(fmt.Sprintf("disk=%t", diskBooted), func(t *testing.T) {
			e := newRestoreEnv(t)
			addMail(t, e.ServerEnv, e.s.ServerID, 9001)
			_, j := e.request(t, e.backUp(t, e.sameNet(t)).Update().SetPasswordBooted(diskBooted).SaveX(ctx), 1)
			require.Len(t, mails(t, e.ServerEnv), 1)
			require.NoError(t, e.w.Work(ctx, j))
			if diskBooted {
				require.Empty(t, mails(t, e.ServerEnv))
			} else {
				require.Len(t, mails(t, e.ServerEnv), 1, "the restored disk gets that same password")
			}
		})
	}
}

func TestResetPasswordDropsPasswordMail(t *testing.T) {
	e := newResetEnv(t)
	addMail(t, e.ServerEnv, e.srv.ServerID, 9001)
	e.App.PVE.FailSetUserPassword(http.StatusInternalServerError)
	_, _, err := e.reset(t.Context())
	require.Error(t, err)
	require.Len(t, mails(t, e.ServerEnv), 1, "the old password still works")

	e.App.PVE.FailSetUserPassword(0)
	_, pw, err := e.reset(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, pw)
	require.Empty(t, mails(t, e.ServerEnv))
}
