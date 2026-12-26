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
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/webhook"
	"github.com/nebla-cloud/nebla/internal/ent/webhookdelivery"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// hook adds a webhook of a project, or of the panel when that is 0.
func (e *env) hook(project int64, topics ...string) *ent.Webhook {
	e.t.Helper()
	c := e.App.Ent.Webhook.Create().SetName("w").SetURL("https://hooks.example.com/x").SetTopics(append([]string{}, topics...)).SetSecret([]byte("s"))
	if project != 0 {
		c.SetProjectID(project)
	}
	w, err := c.Save(bg)
	require.NoError(e.t, err)
	return w
}

func (e *env) deliveries(w *ent.Webhook) []*ent.WebhookDelivery {
	e.t.Helper()
	rows, err := e.App.Ent.WebhookDelivery.Query().Where(webhookdelivery.WebhookID(w.ID)).Order(ent.Asc(webhookdelivery.FieldID)).All(bg)
	require.NoError(e.t, err)
	return rows
}

// sent lists the message ids a webhook gets.
func (e *env) sent(w *ent.Webhook) []string {
	out := []string{}
	for _, d := range e.deliveries(w) {
		out = append(out, d.MessageID)
	}
	return out
}

func TestAlertDeliveries(t *testing.T) {
	t.Run("a server", func(t *testing.T) {
		e := newEnv(t)
		e.alert(nil)
		own, panel, other := e.hook(e.Project, "alert"), e.hook(0), e.hook(e.App.Ent.Project.Create().SetName("other").SaveX(bg).ID)
		servers, paused := e.hook(e.Project, "server"), e.hook(e.Project)
		paused.Update().SetStatus(webhook.StatusPaused).ExecX(bg)
		one, two := e.server(e.Project, "one", nil), e.server(e.Project, "two", nil)
		e.cpu(one, 0.95)
		e.cpu(two, 0.96)
		e.run(6)
		in := e.incidents()
		require.Len(t, in, 2)
		want := []string{"alr_" + itoa(in[0].ID) + "_triggered", "alr_" + itoa(in[1].ID) + "_triggered"}
		require.ElementsMatch(t, want, e.sent(own), "one for each server")
		require.ElementsMatch(t, want, e.sent(panel))

		e.run(10)
		require.Len(t, e.sent(own), 2, "sent once")
		e.cpu(one, 0.10)
		e.run(6)
		var ended *ent.AlertIncident
		for _, i := range e.incidents() {
			if i.EndedAt != nil {
				ended = i
			}
		}
		require.Equal(t, "one", ended.TargetName)
		require.Equal(t, "alr_"+itoa(ended.ID)+"_recovered", e.sent(own)[2])
		require.Len(t, e.sent(panel), 3)
		for _, w := range []*ent.Webhook{other, servers, paused} {
			require.Empty(t, e.sent(w))
		}
		last := e.deliveries(own)[2]
		require.Equal(t, "alert.recovered", last.Event)
		require.Nil(t, last.EntryID)
	})
	t.Run("a node", func(t *testing.T) {
		e := newEnv(t)
		e.panelAlert(alerts.NodeCPU, 90, 5, nil)
		own, panel := e.hook(e.Project), e.hook(0, "alert")
		e.node("pve1", 0.95, 0.10)
		e.run(6)
		require.Len(t, e.sent(panel), 1)
		require.Empty(t, e.sent(own))
	})
	t.Run("reminders", func(t *testing.T) {
		e := newEnv(t)
		e.person(e.alert(func(c *ent.AlertCreate) { c.SetRemind(alert.RemindHourly) }), "jo@example.test", "member")
		w := e.hook(e.Project)
		e.cpu(e.server(e.Project, "one", nil), 0.95)
		e.run(70)
		require.Contains(t, e.kinds(), "reminder")
		require.Len(t, e.sent(w), 1)
	})
	t.Run("quiet endings", func(t *testing.T) {
		e := newEnv(t)
		e.alert(nil)
		w := e.hook(e.Project)
		off, gone := e.server(e.Project, "off", nil), e.server(e.Project, "gone", nil)
		e.cpu(off, 0.95)
		e.cpu(gone, 0.95)
		e.run(6)
		require.Len(t, e.sent(w), 2)
		require.NoError(t, e.App.Ent.Server.UpdateOneID(off.ID).SetStatus(server.StatusOff).Exec(bg))
		require.NoError(t, e.App.Ent.Server.DeleteOneID(gone.ID).Exec(bg))
		e.run(2)
		require.Empty(t, e.open())
		require.Len(t, e.sent(w), 2)
	})
	t.Run("an alert that is changed, paused or deleted", func(t *testing.T) {
		e := newEnv(t)
		svc := alerts.New(e.App.Ent, alerts.NewTargets(e.App.Ent, e.App.Catalog.ProxmoxFor))
		w := e.hook(e.Project)
		e.cpu(e.server(e.Project, "one", nil), 0.95)
		input := alerts.Input{Name: "High CPU", Metric: alerts.ServerCPU, Limit: 90, ForMinutes: 5, Scope: "all", Remind: "never", Enabled: true}
		changed, paused := input, input
		changed.Limit, paused.Enabled = 99, false
		update := func(in alerts.Input) func(int64) error {
			return func(id int64) error { _, err := svc.Update(bg, e.Project, id, in); return err }
		}
		told := func() int {
			n := 0
			for _, d := range e.deliveries(w) {
				if strings.HasPrefix(d.MessageID, "alr_") {
					n++
				}
			}
			return n
		}
		for i, end := range []func(int64) error{update(changed), update(paused), func(id int64) error { return svc.Delete(bg, e.Project, id) }} {
			a := e.alert(nil)
			e.run(6)
			require.Equal(t, i+1, told())
			require.NoError(t, end(a.ID))
			e.run(6)
			require.Empty(t, e.open())
			require.Equal(t, i+1, told(), "it ended without a message")
		}
	})
	t.Run("a Proxmox outage", func(t *testing.T) {
		e := newEnv(t)
		e.alert(nil)
		w := e.hook(e.Project)
		s := e.server(e.Project, "one", nil)
		e.cpu(s, 0.95)
		e.run(6)
		e.App.PVE.SetDown(true)
		for range 10 {
			require.Error(t, e.c.Run(bg, e.Location))
			e.now = e.now.Add(time.Minute)
		}
		require.Len(t, e.sent(w), 1)
		e.App.PVE.SetDown(false)
		e.cpu(s, 0.10)
		e.run(6)
		require.Len(t, e.sent(w), 2, "it recovers once Proxmox is back")
	})
}

// golden compares a body, laid out for reading, with a file.
func golden(t *testing.T, file, body string) {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, json.Indent(&b, []byte(body), "", "  "))
	b.WriteByte('\n')
	file = "testdata/" + file
	if *update {
		require.NoError(t, os.WriteFile(file, b.Bytes(), 0o644))
	}
	want, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, string(want), b.String())
}

func TestAlertBody(t *testing.T) {
	t.Run("a server", func(t *testing.T) {
		e := newEnv(t)
		e.App.Ent.Project.UpdateOneID(e.Project).SetName("R&D <1>").ExecX(bg)
		e.alert(nil)
		w := e.hook(e.Project)
		s := e.server(e.Project, "web-1", nil)
		e.cpu(s, 0.97)
		e.run(6)
		e.cpu(s, 0.25)
		e.run(6)
		got := e.deliveries(w)
		require.Len(t, got, 2)
		golden(t, "triggered.json", got[0].Body)
		golden(t, "recovered.json", got[1].Body)
		for _, d := range got {
			var body struct{ ID, Type string }
			require.NoError(t, json.Unmarshal([]byte(d.Body), &body))
			require.Equal(t, d.MessageID, body.ID)
			require.Equal(t, d.Event, body.Type)
		}
	})
	t.Run("a disk", func(t *testing.T) {
		e := newEnv(t)
		e.diskAlert(nil)
		w := e.hook(e.Project)
		e.agent(e.server(e.Project, "web-1", nil), "/var", 95)
		e.readDisks()
		e.run(1)
		golden(t, "disk.json", e.deliveries(w)[0].Body)
	})
	t.Run("a node", func(t *testing.T) {
		e := newEnv(t)
		e.panelAlert(alerts.NodeCPU, 90, 5, nil)
		w := e.hook(0)
		e.node("pve1", 0.95, 0.10)
		e.run(6)
		golden(t, "node.json", e.deliveries(w)[0].Body)
	})
	t.Run("a storage", func(t *testing.T) {
		e := newEnv(t)
		e.panelAlert(alerts.StorageFull, 85, 0, nil)
		w := e.hook(0)
		e.App.PVE.AddStorage("pve1", "ceph", []string{"images"}, true)
		e.App.PVE.SetStorageUsage("ceph", 86, 100)
		e.run(1)
		golden(t, "storage.json", e.deliveries(w)[0].Body)
	})
}

func TestDeliveryRollsBackWithIncident(t *testing.T) {
	e := newEnv(t)
	a := e.alert(nil)
	e.person(a, "jo@example.test", "member")
	w := e.hook(e.Project)
	e.cpu(e.server(e.Project, "web-1", nil), 0.95)
	e.run(5)
	e.jobs = failingJobs{e.App.Jobs}
	require.Error(t, e.c.Run(bg, e.Location))
	require.Empty(t, e.incidents())
	require.Empty(t, e.sent(w))
	e.jobs = e.App.Jobs
	e.run(1)
	require.Len(t, e.sent(w), 1)
}

// The other way round: an incident whose delivery can't be saved is found again by the next check.
func TestIncidentRollsBackWithDelivery(t *testing.T) {
	e := newEnv(t)
	e.person(e.alert(nil), "jo@example.test", "member")
	w := e.hook(e.Project)
	e.cpu(e.server(e.Project, "web-1", nil), 0.95)
	e.run(5)
	exec := func(q string) {
		_, err := e.App.SQL.ExecContext(bg, q)
		require.NoError(t, err)
	}
	exec(`ALTER TABLE webhook_deliveries ADD CONSTRAINT no_more CHECK (event <> 'alert.triggered')`)
	require.Error(t, e.c.Run(bg, e.Location))
	require.Empty(t, e.incidents())
	require.Empty(t, e.mails())
	exec(`ALTER TABLE webhook_deliveries DROP CONSTRAINT no_more`)
	e.run(1)
	require.Len(t, e.sent(w), 1)
	require.Len(t, e.mails(), 1)
}
