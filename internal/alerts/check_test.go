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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

var bg = context.Background()

// env checks alerts against the fake Proxmox with a clock the test moves.
type env struct {
	*testutil.ServerEnv
	t   *testing.T
	c   *alerts.Checker
	now time.Time
	mac int
	// jobs is where the checker queues mail.
	jobs alerts.Inserter
}

func (e *env) InsertTx(ctx context.Context, tx *sql.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return e.jobs.InsertTx(ctx, tx, args, opts)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{ServerEnv: testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t))), t: t,
		now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	e.jobs = e.App.Jobs
	e.c = e.checker()
	return e
}

func (e *env) checker() *alerts.Checker { return e.checkerAt(func() time.Time { return e.now }) }

func (e *env) checkerAt(now func() time.Time) *alerts.Checker {
	return alerts.NewChecker(alerts.CheckerOptions{SQL: e.App.SQL, Ent: e.App.Ent, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Proxmox: e.App.Catalog.ProxmoxFor, Jobs: func() alerts.Inserter { return e }, Now: now})
}

// server adds a running server of a project, with its VM in the fake.
func (e *env) server(project int64, name string, labels map[string]string) *ent.Server {
	e.t.Helper()
	e.mac++
	if labels == nil {
		labels = map[string]string{}
	}
	vmid := 1000 + e.mac
	row, err := e.App.Ent.Server.Create().SetProjectID(project).SetName(name).SetLocationID(e.Location).SetNode("pve1").SetVmid(vmid).
		SetTemplateVmid(testutil.TemplateVMID).SetServerTypeID(e.Type).SetStatus(server.StatusRunning).SetMAC(fmt.Sprintf("bc:24:11:00:00:%02x", e.mac)).
		SetLabels(labels).SetCores(2).SetMemoryMB(2048).SetDiskGB(20).SetSSHKeys([]string{}).Save(bg)
	require.NoError(e.t, err)
	e.App.PVE.AddVM("pve1", vmid, name)
	e.App.PVE.SetVMConfig(vmid, "tags", "nebla;"+servers.ServerTag(row.ID))
	e.App.PVE.SetVMStatus(vmid, "running")
	e.cpu(row, 0.10)
	return row
}

func (e *env) cpu(s *ent.Server, v float64) { e.App.PVE.SetVMUsage(*s.Vmid, pve.VMUsage{CPU: &v}) }

// alert adds "CPU above 90% for 5 minutes" on all servers, changed by edit.
func (e *env) alert(edit func(*ent.AlertCreate)) *ent.Alert {
	e.t.Helper()
	c := e.App.Ent.Alert.Create().SetProjectID(e.Project).SetName("High CPU").SetMetric(string(alerts.ServerCPU)).SetLimitValue(90).
		SetForMinutes(5).SetScope(alert.ScopeAll).SetTargets([]string{})
	if edit != nil {
		edit(c)
	}
	a, err := c.Save(bg)
	require.NoError(e.t, err)
	return a
}

// run checks once a minute, n times.
func (e *env) run(n int) {
	e.t.Helper()
	for range n {
		require.NoError(e.t, e.c.Run(bg, e.Location))
		e.now = e.now.Add(time.Minute)
	}
}

func (e *env) incidents() []*ent.AlertIncident {
	e.t.Helper()
	rows, err := e.App.Ent.AlertIncident.Query().Order(alertincident.ByID()).All(bg)
	require.NoError(e.t, err)
	return rows
}

// open lists the names of targets with an open incident.
func (e *env) open() []string {
	out := []string{}
	for _, i := range e.incidents() {
		if i.EndedAt == nil {
			out = append(out, i.TargetName)
		}
	}
	return out
}

func (e *env) states() int {
	n, err := e.App.Ent.AlertState.Query().Count(bg)
	require.NoError(e.t, err)
	return n
}

func (e *env) reads() int {
	n := 0
	for _, c := range e.App.PVE.Calls() {
		if c == "GET /cluster/resources" {
			n++
		}
	}
	return n
}

func reason(i *ent.AlertIncident) string {
	if i.EndReason == nil {
		return ""
	}
	return string(*i.EndReason)
}

func TestCheckTriggersAndRecovers(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	s := e.server(e.Project, "web-1", nil)
	start := e.now
	e.cpu(s, 0.95)
	e.run(5)
	require.Empty(t, e.incidents())
	require.Equal(t, 1, e.states())
	e.run(1)
	got := e.incidents()
	require.Len(t, got, 1)
	require.Equal(t, a.ID, got[0].AlertID)
	require.Equal(t, e.Project, *got[0].ProjectID)
	require.Equal(t, fmt.Sprintf("server:%d", s.ID), got[0].Target)
	require.Equal(t, "web-1", got[0].TargetName)
	require.Equal(t, "High CPU", got[0].AlertName)
	require.InDelta(t, 95, got[0].Value, 0.001)
	require.True(t, got[0].StartedAt.Equal(start), "started %s", got[0].StartedAt)
	require.Nil(t, got[0].EndedAt)

	e.cpu(s, 0.99)
	e.run(1)
	e.cpu(s, 0.20)
	e.run(5)
	require.Equal(t, []string{"web-1"}, e.open())
	ended := e.now
	e.run(3)
	got = e.incidents()
	require.Len(t, got, 1)
	require.InDelta(t, 99, got[0].Peak, 0.001)
	require.InDelta(t, 20, got[0].Value, 0.001)
	require.Equal(t, "recovered", reason(got[0]))
	require.True(t, got[0].EndedAt.Equal(ended), "ended %s", got[0].EndedAt)
	require.Zero(t, e.states())
}

func TestCheckMetrics(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "web-1", nil)
	for _, m := range []alerts.Metric{alerts.ServerMemory, alerts.ServerNetworkIn, alerts.ServerNetworkOut, alerts.ServerDiskRead, alerts.ServerDiskWrite} {
		e.alert(func(c *ent.AlertCreate) { c.SetName(string(m)).SetMetric(string(m)).SetLimitValue(9) })
	}
	for i := range 8 {
		up := float64(i * 60)
		e.App.PVE.SetVMUsage(*s.Vmid, pve.VMUsage{Uptime: int64(100 + i*60), Mem: new(50.0), MaxMem: new(200.0),
			NetIn: new(up * 10e6 / 8), NetOut: new(up * 20e6 / 8), DiskRead: new(up * 30e6), DiskWrite: new(up * 40e6)})
		e.run(1)
	}
	got := map[string]float64{}
	for _, i := range e.incidents() {
		got[i.Metric] = i.Value
	}
	require.InDeltaMapValues(t, map[string]float64{"server_memory": 25, "server_network_in": 10, "server_network_out": 20,
		"server_disk_read": 30, "server_disk_write": 40}, got, 0.001)
}

func TestCheckScopes(t *testing.T) {
	e := newEnv(t)
	prod := map[string]string{"env": "prod"}
	a, b, c := e.server(e.Project, "a", prod), e.server(e.Project, "b", nil), e.server(e.Project, "c", nil)
	e.alert(func(x *ent.AlertCreate) { x.SetName("all").SetForMinutes(5) })
	e.alert(func(x *ent.AlertCreate) { x.SetName("label").SetScope(alert.ScopeLabel).SetSelector("env=prod") })
	e.alert(func(x *ent.AlertCreate) {
		x.SetName("chosen").SetScope(alert.ScopeChosen).SetTargets([]string{fmt.Sprintf("server:%d", b.ID)})
	})
	for _, s := range []*ent.Server{a, b, c} {
		e.cpu(s, 0.95)
	}
	open := func() map[string][]string {
		m := map[string][]string{}
		for _, i := range e.incidents() {
			if i.EndedAt == nil {
				m[i.AlertName] = append(m[i.AlertName], i.TargetName)
			}
		}
		return m
	}
	e.run(6)
	got := open()
	require.ElementsMatch(t, []string{"a", "b", "c"}, got["all"])
	require.Equal(t, []string{"a"}, got["label"])
	require.Equal(t, []string{"b"}, got["chosen"])

	// c gains the label, a loses it, and d is new.
	require.NoError(t, e.App.Ent.Server.UpdateOneID(c.ID).SetLabels(prod).Exec(bg))
	require.NoError(t, e.App.Ent.Server.UpdateOneID(a.ID).SetLabels(map[string]string{}).Exec(bg))
	d := e.server(e.Project, "d", prod)
	e.cpu(d, 0.95)
	e.run(6)
	got = open()
	require.ElementsMatch(t, []string{"a", "b", "c", "d"}, got["all"])
	require.ElementsMatch(t, []string{"c", "d"}, got["label"])
	for _, i := range e.incidents() {
		if i.AlertName == "label" && i.TargetName == "a" {
			require.Equal(t, "no_longer_matches", reason(i))
		}
	}
}

func TestOneCallPerLocation(t *testing.T) {
	e := newEnv(t)
	for i := range 50 {
		e.server(e.Project, fmt.Sprintf("s%d", i), nil)
	}
	before := e.reads()
	e.run(3)
	require.Equal(t, before, e.reads(), "no alerts, no request")
	e.alert(func(c *ent.AlertCreate) { c.SetEnabled(false) })
	e.run(1)
	require.Equal(t, before, e.reads(), "a paused alert, no request")
	for range 5 {
		e.alert(nil)
	}
	e.run(1)
	require.Equal(t, before+1, e.reads())
}

func TestProxmoxDown(t *testing.T) {
	e := newEnv(t)
	e.alert(nil)
	s := e.server(e.Project, "web-1", nil)
	e.cpu(s, 0.95)
	e.run(6)
	require.Equal(t, []string{"web-1"}, e.open())
	before := e.App.Ent.AlertState.Query().OnlyX(bg)

	e.App.PVE.SetDown(true)
	for range 10 {
		require.Error(t, e.c.Run(bg, e.Location))
		e.now = e.now.Add(time.Minute)
	}
	require.Equal(t, []string{"web-1"}, e.open())
	require.Equal(t, before.String(), e.App.Ent.AlertState.Query().OnlyX(bg).String())

	e.App.PVE.SetDown(false)
	e.cpu(s, 0.10)
	e.run(5)
	require.Equal(t, []string{"web-1"}, e.open())
	e.run(1)
	require.Equal(t, "recovered", reason(e.incidents()[0]))
}

func TestReusedVMID(t *testing.T) {
	e := newEnv(t)
	e.alert(nil)
	s := e.server(e.Project, "web-1", nil)
	e.cpu(s, 0.95)
	e.App.PVE.SetVMConfig(*s.Vmid, "tags", "")
	e.run(10)
	e.App.PVE.SetVMConfig(*s.Vmid, "tags", "nebla;"+servers.ServerTag(s.ID+1000))
	e.run(10)
	require.Empty(t, e.incidents())
	require.Zero(t, e.states())
}

func TestRestartKeepsPendingTime(t *testing.T) {
	e := newEnv(t)
	e.alert(func(c *ent.AlertCreate) { c.SetForMinutes(10) })
	s := e.server(e.Project, "web-1", nil)
	e.cpu(s, 0.95)
	e.run(6)
	e.c = e.checker()
	e.run(4)
	require.Empty(t, e.incidents())
	e.run(1)
	require.Equal(t, []string{"web-1"}, e.open())
}

func TestStoppedAndDeleted(t *testing.T) {
	e := newEnv(t)
	e.alert(nil)
	byName := map[string]*ent.Server{}
	for _, n := range []string{"off", "missing", "error", "gone", "stopping"} {
		byName[n] = e.server(e.Project, n, nil)
		e.cpu(byName[n], 0.95)
	}
	e.run(6)
	require.Len(t, e.open(), 5)
	for n, s := range byName {
		if n != "gone" {
			require.NoError(t, e.App.Ent.Server.UpdateOneID(s.ID).SetStatus(server.Status(n)).Exec(bg))
		}
	}
	require.NoError(t, e.App.Ent.Server.DeleteOneID(byName["gone"].ID).Exec(bg))
	// Closing them doesn't wait for Proxmox.
	e.App.PVE.SetDown(true)
	require.Error(t, e.c.Run(bg, e.Location))
	require.Equal(t, []string{"stopping"}, e.open())
	for _, i := range e.incidents() {
		want := map[string]string{"gone": "deleted", "stopping": ""}
		if w, ok := want[i.TargetName]; ok {
			require.Equal(t, w, reason(i), i.TargetName)
		} else {
			require.Equal(t, "stopped", reason(i), i.TargetName)
		}
	}
}

// A server that is gone together with its alerts' reach still closes its incident.
func TestLastServerDeleted(t *testing.T) {
	e := newEnv(t)
	e.alert(nil)
	s := e.server(e.Project, "web-1", nil)
	e.cpu(s, 0.95)
	e.run(6)
	require.NoError(t, e.App.Ent.Server.DeleteOneID(s.ID).Exec(bg))
	e.run(1)
	require.Equal(t, "deleted", reason(e.incidents()[0]))
}

func TestAlertChangedDuringCheck(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	s := e.server(e.Project, "web-1", nil)
	e.cpu(s, 0.95)
	e.run(5)
	e.c = alerts.NewChecker(alerts.CheckerOptions{SQL: e.App.SQL, Ent: e.App.Ent, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return e.now }, Jobs: func() alerts.Inserter { return e },
		Proxmox: func(ctx context.Context, id int64) (pve.Client, error) {
			require.NoError(t, e.App.Ent.Alert.UpdateOneID(a.ID).SetLimitValue(99).Exec(ctx))
			return e.App.Catalog.ProxmoxFor(ctx, id)
		}})
	e.run(1)
	require.Empty(t, e.incidents())
	require.Zero(t, e.states())
}

func TestProjectIsolation(t *testing.T) {
	e := newEnv(t)
	other := e.Admin.CreateProject("other")
	theirs, mine := e.server(other, "theirs", nil), e.server(e.Project, "mine", nil)
	e.cpu(theirs, 0.95)
	e.cpu(mine, 0.95)
	e.alert(func(c *ent.AlertCreate) {
		c.SetScope(alert.ScopeChosen).SetTargets([]string{fmt.Sprintf("server:%d", theirs.ID), fmt.Sprintf("server:%d", mine.ID)})
	})
	e.run(6)
	require.Equal(t, []string{"mine"}, e.open())
}

// An alert that can't be read doesn't stop the others.
func TestBadSelectorOnlySkipsItsAlert(t *testing.T) {
	e := newEnv(t)
	e.alert(func(c *ent.AlertCreate) { c.SetScope(alert.ScopeLabel).SetSelector("===") })
	e.alert(nil)
	e.cpu(e.server(e.Project, "web-1", nil), 0.95)
	e.run(6)
	require.Equal(t, []string{"web-1"}, e.open())
}

func TestCleanup(t *testing.T) {
	e := newEnv(t)
	now := time.Now()
	add := func(name string, ended *time.Time) {
		c := e.App.Ent.AlertIncident.Create().SetAlertID(1).SetProjectID(e.Project).SetAlertName("x").SetMetric("server_cpu").SetLimitValue(90).
			SetForMinutes(5).SetTarget("server:1").SetTargetName(name).SetValue(1).SetPeak(1).SetStartedAt(now.AddDate(0, 0, -60))
		if ended != nil {
			c.SetEndedAt(*ended).SetEndReason(alertincident.EndReasonRecovered)
		}
		require.NoError(t, c.Exec(bg))
	}
	add("old", new(now.AddDate(0, 0, -31)))
	add("old2", new(now.AddDate(0, 0, -32)))
	add("recent", new(now.AddDate(0, 0, -29)))
	add("open", nil)
	n, err := alerts.Cleanup(bg, e.App.Ent, 1)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	var left []string
	for _, i := range e.incidents() {
		left = append(left, i.TargetName)
	}
	require.Equal(t, []string{"recent", "open"}, left)
}

// The job checks every location, and closes incidents nothing tracks any more.
func TestJob(t *testing.T) {
	e := newEnv(t)
	e.alert(nil)
	e.cpu(e.server(e.Project, "web-1", nil), 0.95)
	require.NoError(t, e.App.Ent.AlertIncident.Create().SetAlertID(1).SetProjectID(e.Project).SetAlertName("x").SetMetric("server_cpu").
		SetLimitValue(90).SetForMinutes(5).SetTarget("server:999").SetTargetName("lost").SetValue(1).SetPeak(1).SetStartedAt(e.now).Exec(bg))
	require.NoError(t, e.c.CloseLost(bg))
	require.Equal(t, "deleted", reason(e.incidents()[0]))

	before := e.reads()
	_, err := testutil.WorkJob(t, e.App.Pool, alerts.NewLocationWorker(e.c), alerts.LocationArgs{LocationID: e.Location})
	require.NoError(t, err)
	require.Equal(t, before+1, e.reads())
	e.App.PVE.FailNext("GET /cluster/resources", http.StatusInternalServerError)
	_, err = testutil.WorkJob(t, e.App.Pool, alerts.NewLocationWorker(e.c), alerts.LocationArgs{LocationID: e.Location})
	require.NoError(t, err, "a failed check is logged; the next minute is the retry")
	require.True(t, strings.HasPrefix(alerts.KindAll, "alerts_"))
}

// A panel killed during a check leaves its jobs running in the database, where they would keep new ones out.
func TestReleaseLost(t *testing.T) {
	e := newEnv(t)
	for _, args := range []river.JobArgs{alerts.AllArgs{}, alerts.LocationArgs{LocationID: e.Location}, alerts.DisksArgs{LocationID: e.Location}} {
		insert := func() bool {
			var skipped bool
			require.NoError(t, db.WithTx(bg, e.App.SQL, func(tx *sql.Tx, _ *ent.Client) error {
				res, err := e.App.Jobs.InsertTx(bg, tx, args, nil)
				skipped = err == nil && res.UniqueSkippedAsDuplicate
				return err
			}))
			return !skipped
		}
		require.True(t, insert(), args.Kind())
		_, err := e.App.SQL.ExecContext(bg, `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() WHERE kind = $1`, args.Kind())
		require.NoError(t, err)
		require.False(t, insert(), args.Kind())
		require.NoError(t, alerts.ReleaseLost(bg, e.App.SQL))
		require.True(t, insert(), args.Kind())
	}
}

// Checks run while the maintenance queue is full, so a hung location can't hold them up through the status sync.
func TestChecksHaveTheirOwnQueue(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, jobs.MaxMaintenanceWorkers)
	var c *alerts.Checker
	app := testutil.NewAppWithWorkers(t, func(w *river.Workers, d *httpapi.Deps, _ *fake.Server) {
		c = alerts.NewChecker(alerts.CheckerOptions{SQL: d.SQL, Ent: d.Ent, Logger: slog.New(slog.DiscardHandler),
			Proxmox: d.Catalog.ProxmoxFor, Jobs: func() alerts.Inserter { return d.Jobs }})
		alerts.Register(w, c)
		river.AddWorker(w, river.WorkFunc(func(ctx context.Context, _ *river.Job[hungArgs]) error {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		}))
	})
	defer close(release)
	e := &env{ServerEnv: testutil.NewServerEnv(app), t: t}
	e.alert(nil)
	e.server(e.Project, "web-1", nil)
	for range jobs.MaxMaintenanceWorkers {
		_, err := app.Jobs.Client.Insert(bg, hungArgs{}, nil)
		require.NoError(t, err)
	}
	for range jobs.MaxMaintenanceWorkers {
		<-started
	}
	before := e.reads()
	_, err := app.Jobs.Client.Insert(bg, alerts.AllArgs{}, nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return e.reads() > before }, 5*time.Second, 20*time.Millisecond)
}

type hungArgs struct{}

func (hungArgs) Kind() string                 { return "hung" }
func (hungArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: jobs.QueueMaintenance} }
