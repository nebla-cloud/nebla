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

package alerts_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertrecipient"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

// person adds a user to the alert's recipients, in the project with a role or as a panel admin when role is "".
func (e *env) person(a *ent.Alert, email, role string) int64 {
	e.t.Helper()
	u := e.App.CreateUser(email, role == "")
	if role != "" {
		require.NoError(e.t, e.App.Ent.ProjectMember.Create().SetProjectID(e.Project).SetUserID(u.ID).SetRole(role).Exec(bg))
	}
	require.NoError(e.t, e.App.Ent.AlertRecipient.Create().SetAlertID(a.ID).SetUserID(u.ID).Exec(bg))
	return u.ID
}

func (e *env) mails() []alerts.MailArgs {
	e.t.Helper()
	rows, err := e.App.SQL.QueryContext(bg, `SELECT args FROM river_job WHERE kind = 'alert_mail' ORDER BY id`)
	require.NoError(e.t, err)
	defer rows.Close()
	var out []alerts.MailArgs
	for rows.Next() {
		var raw []byte
		require.NoError(e.t, rows.Scan(&raw))
		var a alerts.MailArgs
		require.NoError(e.t, json.Unmarshal(raw, &a))
		out = append(out, a)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func (e *env) kinds() []string {
	out := []string{}
	for _, m := range e.mails() {
		out = append(out, m.Mail)
	}
	return out
}

func lineNames(m alerts.MailArgs) []string {
	var out []string
	for _, l := range m.Lines {
		out = append(out, l.Name)
	}
	return out
}

func TestOneMailForManyServers(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	jo, sam := e.person(a, "jo@example.test", "member"), e.person(a, "sam@example.test", "admin")
	for i := range 25 {
		e.cpu(e.server(e.Project, fmt.Sprintf("s%02d", i), nil), 0.91+float64(i)/1000)
	}
	e.run(7)
	got := e.mails()
	require.Len(t, got, 2)
	require.ElementsMatch(t, []int64{jo, sam}, []int64{got[0].UserID, got[1].UserID})
	require.Equal(t, "triggered", got[0].Mail)
	require.Len(t, got[0].Lines, 20)
	require.Equal(t, 5, got[0].More)
	require.Equal(t, mail.AlertLine{Name: "s24", Value: "93.4%"}, got[0].Lines[0], "the highest come first")
}

type failingJobs struct{ next alerts.Inserter }

func (f failingJobs) InsertTx(ctx context.Context, tx *sql.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	if _, err := f.next.InsertTx(ctx, tx, args, opts); err != nil {
		return nil, err
	}
	return nil, errors.New("stopped after queueing")
}

func TestMailIsQueuedWithTheIncident(t *testing.T) {
	e := newEnv(t)
	e.person(e.alert(nil), "jo@example.test", "member")
	e.cpu(e.server(e.Project, "web-1", nil), 0.95)
	e.run(5)
	e.jobs = failingJobs{e.App.Jobs}
	require.Error(t, e.c.Run(bg, e.Location))
	require.Empty(t, e.incidents())
	require.Empty(t, e.mails())
	e.jobs = e.App.Jobs
	e.run(1)
	require.Len(t, e.incidents(), 1)
	require.Equal(t, []string{"triggered"}, e.kinds())
}

func TestReminders(t *testing.T) {
	for remind, want := range map[alert.Remind]int{alert.RemindNever: 0, alert.RemindHourly: 3} {
		t.Run(string(remind), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.person(e.alert(func(c *ent.AlertCreate) { c.SetRemind(remind) }), "jo@example.test", "member")
			one, two := e.server(e.Project, "one", nil), e.server(e.Project, "two", nil)
			e.cpu(one, 0.95)
			e.run(20)
			e.cpu(two, 0.96)
			e.run(5 + 180 - 20 + 1)
			n := 0
			for _, m := range e.mails() {
				if m.Mail == "reminder" {
					n++
					require.Equal(t, []string{"two", "one"}, lineNames(m))
				}
			}
			require.Equal(t, want, n)
		})
	}
}

func TestDailyReminder(t *testing.T) {
	e := newEnv(t)
	e.person(e.alert(func(c *ent.AlertCreate) { c.SetRemind(alert.RemindDaily) }), "jo@example.test", "member")
	e.cpu(e.server(e.Project, "one", nil), 0.95)
	e.run(6)
	e.now = e.now.Add(24*time.Hour - 2*time.Minute)
	e.run(1)
	require.Equal(t, []string{"triggered"}, e.kinds())
	e.run(1)
	require.Equal(t, []string{"triggered", "reminder"}, e.kinds())
}

// A reminder says "still above", so it only lists servers this check saw above the limit.
func TestReminderOnlyListsWhatIsStillOver(t *testing.T) {
	setup := func(t *testing.T) (e *env, one, two *ent.Server) {
		e = newEnv(t)
		e.person(e.alert(func(c *ent.AlertCreate) { c.SetRemind(alert.RemindHourly) }), "jo@example.test", "member")
		one, two = e.server(e.Project, "one", nil), e.server(e.Project, "two", nil)
		e.cpu(one, 0.95)
		e.cpu(two, 0.96)
		e.run(6 + 57)
		require.Equal(t, []string{"triggered"}, e.kinds())
		return e, one, two
	}
	t.Run("recovering", func(t *testing.T) {
		e, one, _ := setup(t)
		e.cpu(one, 0.03)
		e.run(4)
		require.Equal(t, []string{"triggered", "reminder"}, e.kinds())
		require.Equal(t, []string{"two"}, lineNames(e.mails()[1]))
	})
	t.Run("no reading", func(t *testing.T) {
		e, one, two := setup(t)
		e.App.PVE.SetVMUsage(*one.Vmid, pve.VMUsage{})
		e.App.PVE.SetVMUsage(*two.Vmid, pve.VMUsage{})
		e.run(4)
		require.Equal(t, []string{"triggered"}, e.kinds())
	})
}

func TestQuietEndings(t *testing.T) {
	e := newEnv(t)
	a := e.alert(func(c *ent.AlertCreate) { c.SetScope(alert.ScopeLabel).SetSelector("env=prod") })
	e.person(a, "jo@example.test", "member")
	prod := map[string]string{"env": "prod"}
	off, gone, moved, fine := e.server(e.Project, "off", prod), e.server(e.Project, "gone", prod), e.server(e.Project, "moved", prod), e.server(e.Project, "fine", prod)
	for _, s := range []*ent.Server{off, gone, moved, fine} {
		e.cpu(s, 0.95)
	}
	e.run(6)
	require.Equal(t, []string{"triggered"}, e.kinds())
	require.NoError(t, e.App.Ent.Server.UpdateOneID(off.ID).SetStatus(server.StatusOff).Exec(bg))
	require.NoError(t, e.App.Ent.Server.DeleteOneID(gone.ID).Exec(bg))
	require.NoError(t, e.App.Ent.Server.UpdateOneID(moved.ID).SetLabels(map[string]string{}).Exec(bg))
	e.run(2)
	require.Equal(t, []string{"triggered"}, e.kinds())
	e.cpu(fine, 0.10)
	e.run(6)
	require.Equal(t, []string{"triggered", "recovered"}, e.kinds())
	require.Equal(t, []string{"fine"}, lineNames(e.mails()[1]))
}

// outbox is a mailer that remembers what it sent.
type outbox struct {
	off  bool
	sent map[string]mail.Message
}

func (o *outbox) Enabled(context.Context) (bool, error) { return !o.off, nil }
func (o *outbox) Send(_ context.Context, to string, m mail.Message) error {
	if o.sent == nil {
		o.sent = map[string]mail.Message{}
	}
	o.sent[to] = m
	return nil
}

func (e *env) mailWorker(m alerts.Mailer) *alerts.MailWorker {
	return alerts.NewMailWorker(alerts.MailOptions{Ent: e.App.Ent, Mail: m, BaseURL: "https://panel.test/", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func mailJob(a alerts.MailArgs, age time.Duration) *river.Job[alerts.MailArgs] {
	return &river.Job[alerts.MailArgs]{JobRow: &rivertype.JobRow{ID: 1, CreatedAt: time.Now().Add(-age)}, Args: a}
}

func TestSendMail(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	args := alerts.MailArgs{AlertID: a.ID, Mail: "triggered", UserID: e.person(a, "jo@example.test", "member"), Alert: "High CPU",
		Metric: alerts.ServerCPU, Limit: 90, ForMinutes: 10, Lines: []mail.AlertLine{{Name: "web-1", Value: "97%"}}}
	box := &outbox{}
	require.NoError(t, e.mailWorker(box).Work(bg, mailJob(args, 59*time.Minute)))
	m := box.sent["jo@example.test"]
	require.Equal(t, "web-1: CPU above 90%", m.Subject)
	require.Equal(t, "CPU has been above 90% for 10 minutes on web-1 in p.", m.Body)
	require.Equal(t, fmt.Sprintf("https://panel.test/p/%d/alerts", e.Project), m.URL)

	late := &outbox{}
	require.NoError(t, e.mailWorker(late).Work(bg, mailJob(args, 61*time.Minute)))
	require.Empty(t, late.sent, "too old to be useful")
	off := &outbox{off: true}
	require.NoError(t, e.mailWorker(off).Work(bg, mailJob(args, 0)))
	require.Empty(t, off.sent)
}

func TestRemovedRecipient(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	panel, err := e.App.Ent.Alert.Create().SetName("Nodes").SetMetric("node_cpu").SetLimitValue(90).SetForMinutes(5).
		SetScope(alert.ScopeAll).SetTargets([]string{}).Save(bg)
	require.NoError(t, err)
	left, dropped := e.person(a, "left@example.test", "member"), e.person(a, "dropped@example.test", "member")
	boss := e.person(panel, "boss@example.test", "")
	send := func(alertID, user int64) int {
		box := &outbox{}
		require.NoError(t, e.mailWorker(box).Work(bg, mailJob(alerts.MailArgs{AlertID: alertID, Mail: "recovered", UserID: user,
			Metric: alerts.ServerCPU, Limit: 90, Lines: []mail.AlertLine{{Name: "x", Value: "1%"}}}, 0)))
		return len(box.sent)
	}
	require.Equal(t, 1, send(a.ID, left))
	require.Equal(t, 1, send(a.ID, dropped))
	require.Equal(t, 1, send(panel.ID, boss))

	_, err = e.App.Ent.ProjectMember.Delete().Where(projectmember.UserID(left)).Exec(bg)
	require.NoError(t, err)
	_, err = e.App.Ent.AlertRecipient.Delete().Where(alertrecipient.UserID(dropped)).Exec(bg)
	require.NoError(t, err)
	require.NoError(t, e.App.Ent.User.UpdateOneID(boss).SetIsAdmin(false).Exec(bg))
	require.Zero(t, send(a.ID, left))
	require.Zero(t, send(a.ID, dropped))
	require.Zero(t, send(panel.ID, boss))
}

type smtpBox struct{ mail.Sender }

func (smtpBox) Enabled(context.Context) (bool, error) { return true, nil }

// River stores job errors, so the mail server's words must not reach them.
func TestSendErrorHidesTheReply(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	args := alerts.MailArgs{AlertID: a.ID, Mail: "triggered", UserID: e.person(a, "jo@example.test", "member"), Metric: alerts.ServerCPU,
		Limit: 90, Lines: []mail.AlertLine{{Name: "web-1", Value: "97%"}}}
	srv := mailtest.Start(t, mailtest.Options{RejectRcpt: "550 no jo@example.test here"})
	smtp := mail.NewSMTP(mail.Config{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionNone, From: "a@example.test"}, "https://panel.test")
	err := e.mailWorker(smtpBox{smtp}).Work(bg, mailJob(args, 0))
	require.EqualError(t, err, "send alert mail: the mail server replied with code 550")
}
