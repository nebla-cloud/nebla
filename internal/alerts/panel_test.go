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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/pve"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// panelAlert adds an alert of the panel's own; edit changes it.
func (e *env) panelAlert(m alerts.Metric, limit, minutes int, edit func(*ent.AlertCreate)) *ent.Alert {
	e.t.Helper()
	c := e.App.Ent.Alert.Create().SetName("Panel").SetMetric(string(m)).SetLimitValue(limit).SetForMinutes(minutes).
		SetScope(alert.ScopeAll).SetTargets([]string{})
	if edit != nil {
		edit(c)
	}
	a, err := c.Save(bg)
	require.NoError(e.t, err)
	return a
}

func (e *env) node(name string, cpu, mem float64) {
	e.App.PVE.SetNodeUsage(name, pve.NodeUsage{CPU: &cpu, Mem: new(mem * 100), MaxMem: new(100.0)})
}

func (e *env) openTargets() []string {
	out := []string{}
	for _, i := range e.incidents() {
		if i.EndedAt == nil {
			out = append(out, i.Target)
		}
	}
	return out
}

func TestNodeAlerts(t *testing.T) {
	e := newEnv(t)
	loc := e.Location
	other := e.Admin.CreateLocation("eu-2")
	key := func(id int64, node string) string { return "node:" + itoa(id) + "/" + node }
	e.person(e.panelAlert(alerts.NodeCPU, 90, 5, nil), "boss@example.test", "")
	e.panelAlert(alerts.NodeMemory, 80, 5, func(c *ent.AlertCreate) { c.SetScope(alert.ScopeChosen).SetTargets([]string{key(loc, "pve2")}) })
	e.node("pve1", 0.95, 0.10)
	e.node("pve2", 0.10, 0.85)

	e.run(5)
	require.Empty(t, e.openTargets())
	e.run(1)
	require.ElementsMatch(t, []string{key(loc, "pve1"), key(loc, "pve2")}, e.openTargets())
	require.ElementsMatch(t, []string{"pve1 (eu-1)", "pve2 (eu-1)"}, e.open())
	for _, i := range e.incidents() {
		require.Nil(t, i.ProjectID)
	}
	require.Equal(t, []string{"triggered"}, e.kinds())
	require.Equal(t, []string{"pve1 (eu-1)"}, lineNames(e.mails()[0]))

	// The same node name in another location is another node.
	for range 6 {
		require.NoError(t, e.c.Run(bg, other))
		e.now = e.now.Add(time.Minute)
	}
	require.ElementsMatch(t, []string{key(loc, "pve1"), key(loc, "pve2"), key(other, "pve1")}, e.openTargets())

	// An offline node has no reading, so nothing changes and nobody is told it recovered.
	before := len(e.mails())
	e.App.PVE.SetNodeOffline("pve1", true)
	e.run(10)
	require.Contains(t, e.openTargets(), key(loc, "pve1"))
	require.Len(t, e.mails(), before)
	e.App.PVE.SetNodeOffline("pve1", false)
	e.node("pve1", 0.05, 0.10)
	e.run(6)
	require.ElementsMatch(t, []string{key(loc, "pve2"), key(other, "pve1")}, e.openTargets())
	require.Equal(t, "recovered", e.kinds()[before])
}

func TestStorageAlerts(t *testing.T) {
	e := newEnv(t)
	loc := itoa(e.Location)
	e.App.PVE.AddNode("pve3", 4, 8192)
	e.App.PVE.AddStorage("pve3", "ceph", []string{"images"}, true)
	e.panelAlert(alerts.StorageFull, 85, 0, nil)
	e.run(1)
	require.Empty(t, e.openTargets())
	e.App.PVE.SetStorageUsage("ceph", 86, 100)
	e.run(1)
	require.Equal(t, []string{"storage:" + loc + "/ceph"}, e.openTargets(), "shared storage counts once")
	require.Equal(t, []string{"ceph (eu-1)"}, e.open())
	e.App.PVE.SetStorageUsage("local", 90, 100)
	e.run(1)
	require.ElementsMatch(t, []string{"storage:" + loc + "/ceph", "storage:" + loc + "/pve1/local", "storage:" + loc + "/pve2/local"}, e.openTargets())
	require.Contains(t, e.open(), "pve1/local (eu-1)")
	e.App.PVE.SetStorageUsage("ceph", 84, 100)
	e.run(1)
	require.Len(t, e.openTargets(), 3, "it has to fall 2 points")
	e.App.PVE.SetStorageUsage("ceph", 82, 100)
	e.App.PVE.SetStorageUsage("local", 10, 100)
	e.run(1)
	require.Empty(t, e.openTargets())
}

// While Proxmox can't be read, the panel's incidents stay; a node taken out of the cluster closes its own.
func TestPanelProxmoxDown(t *testing.T) {
	e := newEnv(t)
	e.panelAlert(alerts.NodeCPU, 90, 5, nil)
	e.node("pve1", 0.95, 0.10)
	e.run(6)
	require.Len(t, e.openTargets(), 1)
	e.App.PVE.SetDown(true)
	for range 10 {
		require.Error(t, e.c.Run(bg, e.Location))
		e.now = e.now.Add(time.Minute)
	}
	require.Len(t, e.openTargets(), 1)
	e.App.PVE.SetDown(false)
	_, err := e.App.SQL.ExecContext(bg, `UPDATE alert_states SET target = $1`, "node:"+itoa(e.Location)+"/gone")
	require.NoError(t, err)
	e.run(1)
	require.Equal(t, alertincident.EndReasonDeleted, *e.incidents()[0].EndReason)
}

// Pages that list what can be covered share one reading of a location.
func TestTargetsAreReadOnceAMinute(t *testing.T) {
	e := newEnv(t)
	svc := alerts.New(e.App.Ent, alerts.NewTargets(e.App.Ent, e.App.Catalog.ProxmoxFor))
	before := e.reads()
	for range 3 {
		all, unreachable, err := svc.Targets(bg)
		require.NoError(t, err)
		require.NotEmpty(t, all)
		require.Empty(t, unreachable)
	}
	require.Equal(t, 1, e.reads()-before)
}
