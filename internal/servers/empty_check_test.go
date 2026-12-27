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
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

// more adds another server on pve1, set up like the first.
func (m *moveEnv) more(name string, memoryMB int) *moveEnv {
	s := m.RunningServer(name)
	o := &moveEnv{ServerEnv: m.ServerEnv, id: s.ServerID, vmid: 100 + int(s.ServerID)}
	iso := "local:iso/nb-srv-" + sid(o.id) + "-1.iso"
	o.server(func(u *ent.ServerUpdateOne) { u.SetCreateStep(servers.StepDone).SetIsoVolid(iso).SetMemoryMB(memoryMB) })
	o.vm("scsi0", "local-lvm:vm-"+strconv.Itoa(o.vmid)+"-disk-0,size=20G")
	o.vm("ide2", iso+",media=cdrom")
	o.vm("net0", "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1")
	o.vm("cpu", "x86-64-v2-AES")
	return o
}

func (m *moveEnv) nodeID(name string) int64 {
	return m.App.Ent.Node.Query().Where(node.Name(name), node.LocationID(m.Location)).OnlyIDX(context.Background())
}

func (m *moveEnv) checkEmpty(t *testing.T) servers.EmptyCheck {
	t.Helper()
	got, err := serverService(m.ServerEnv).CheckEmpty(context.Background(), m.Location, m.nodeID("pve1"))
	require.NoError(t, err)
	return got
}

// otherCPU gives node another CPU model that can do the same.
func (m *moveEnv) otherCPU(t *testing.T, node string) {
	t.Helper()
	pc, err := m.App.Catalog.ProxmoxFor(context.Background(), m.Location)
	require.NoError(t, err)
	cpu, err := pc.NodeCPU(context.Background(), node)
	require.NoError(t, err)
	cpu.Model += " other"
	m.App.PVE.SetCPU(node, cpu)
}

// planned is name, how and target of each server, in order.
func planned(c servers.EmptyCheck) []string {
	out := []string{}
	for _, s := range c.Servers {
		out = append(out, strings.TrimSpace(s.Name+" "+string(s.How)+" "+s.Node))
	}
	return out
}

func isAPIErr(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.Equal(t, []any{status, code}, []any{ae.Status, ae.Code}, err)
}

func TestCheckEmptyOrder(t *testing.T) {
	m := newMoveEnv(t)
	localDisks(t, m.ServerEnv, 500, 500)
	m.server(func(u *ent.ServerUpdateOne) { u.SetMemoryMB(4096) })
	restart, blocked := m.more("restart", 1024), m.more("rescue", 1024)
	m.more("small", 1024)
	off := m.more("off", 8192)
	m.more("middle", 2048)
	off.off()
	restart.vm("cpu", "host")
	m.otherCPU(t, "pve2")
	blocked.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("active") })

	got := m.checkEmpty(t)
	require.Empty(t, got.Reason)
	require.Equal(t, []string{"pve2"}, got.Targets)
	require.Equal(t, []string{"off off pve2", "small live pve2", "middle live pve2", "web live pve2", "restart restart pve2", "rescue blocked"}, planned(got))
	require.NotEmpty(t, got.Servers[4].Reason)
	require.Equal(t, "It is in rescue mode", got.Servers[5].Reason)
	first := got.Servers[0]
	require.Equal(t, []any{off.id, m.Project, "p", 8192, false}, []any{first.ID, first.ProjectID, first.Project, first.MemoryMB, first.Wait})
}

func TestCheckEmptyFirewall(t *testing.T) {
	m := newMoveEnv(t)
	m.more("open", 4096)
	m.firewall(t)
	got := m.checkEmpty(t)
	require.Equal(t, []string{"web live pve2", "open live pve2"}, planned(got))
	require.True(t, got.Servers[0].Firewall)
	require.False(t, got.Servers[1].Firewall)
}

// Each one fits alone; the preview must not promise room twice.
func TestCheckEmptyCountsPlannedMoves(t *testing.T) {
	const noRoom = "No node has room"
	t.Run("disk", func(t *testing.T) {
		m := newMoveEnv(t)
		m.more("two", 4096)
		localDisks(t, m.ServerEnv, 100, 39)
		got := m.checkEmpty(t)
		require.Equal(t, []string{"web live pve2", "two blocked"}, planned(got))
		require.Equal(t, noRoom, got.Servers[1].Reason)
	})
	t.Run("memory", func(t *testing.T) {
		m := newMoveEnv(t)
		m.more("two", 4096)
		m.node("pve2", func(u *ent.NodeUpdate) { u.SetMaxmem(16 << 30).SetMem(11 << 30) })
		got := m.checkEmpty(t)
		require.Equal(t, []string{"web live pve2", "two blocked"}, planned(got))
		require.Equal(t, noRoom, got.Servers[1].Reason)
	})
	t.Run("memory limit", func(t *testing.T) {
		m := newMoveEnv(t)
		m.more("two", 4096)
		m.node("pve2", func(u *ent.NodeUpdate) { u.SetMaxmem(50 << 30).SetMem(0).SetMemoryLimitPercent(10) })
		require.Equal(t, []string{"web live pve2", "two blocked"}, planned(m.checkEmpty(t)))
	})
	t.Run("spread", func(t *testing.T) {
		m := newMoveEnv(t)
		m.addPVE3()
		m.more("two", 4096)
		m.node("pve2", func(u *ent.NodeUpdate) { u.SetMaxmem(64 << 30).SetMem(7 << 30) })
		require.Equal(t, []string{"web live pve2", "two live pve3"}, planned(m.checkEmpty(t)))
	})
	t.Run("placement group", func(t *testing.T) {
		ctx := context.Background()
		m := newMoveEnv(t)
		two, three := m.more("two", 4096), m.more("three", 8192)
		m.addPVE3()
		g := m.App.Ent.PlacementGroup.Create().SetProjectID(m.Project).SetName("g").SetLabels(map[string]string{}).SaveX(ctx)
		for _, s := range []*moveEnv{m, two, three} {
			s.server(func(u *ent.ServerUpdateOne) { u.SetPlacementGroupID(g.ID) })
		}
		got := m.checkEmpty(t)
		require.Equal(t, []string{"web live pve2", "two live pve3", "three blocked"}, planned(got))
		require.Equal(t, "Every node with room already has a server from its placement group", got.Servers[2].Reason)
	})
}

// What only blocks for now is worth waiting for.
func TestCheckEmptyWait(t *testing.T) {
	m := newMoveEnv(t)
	locked, busy := m.more("locked", 4096), m.more("busy", 8192)
	locked.vm("lock", "backup")
	res := act(m.ServerEnv, busy.id, "poweroff", nil)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	res.Body.Close()
	unread := m.more("unread", 1024)
	for range 10 {
		m.App.PVE.FailNext("GET /nodes/pve1/qemu/"+strconv.Itoa(unread.vmid)+"/config", http.StatusInternalServerError)
	}
	got := m.checkEmpty(t)
	require.ElementsMatch(t, []string{"web live pve2", "locked blocked", "busy blocked", "unread blocked"}, planned(got))
	require.Equal(t, "web", got.Servers[0].Name)
	for _, s := range got.Servers[1:] {
		require.True(t, s.Wait, s.Name)
		require.NotEmpty(t, s.Reason, s.Name)
	}
}

func TestCheckEmptyStays(t *testing.T) {
	ctx := context.Background()
	m := newMoveEnv(t)
	for i, on := range []string{"pve1", "pve1", "pve2", ""} {
		m.App.Ent.Snapshot.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName("s" + strconv.Itoa(i)).SetLabels(map[string]string{}).
			SetServerID(m.id).SetSizeGB(1).SetNode(on).SetVmid(700 + i).SetStatus(snapshot.StatusAvailable).ExecX(ctx)
		m.App.PVE.AddVM("pve1", 700+i, "snap")
	}
	for i, on := range []string{"pve1", "pve2"} {
		m.App.Ent.Volume.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName("v" + strconv.Itoa(i)).SetLabels(map[string]string{}).
			SetSizeGB(1).SetStorage("local-lvm").SetNode(on).ExecX(ctx)
	}
	m.App.Ent.ImageTemplate.Update().SetNode("pve1").ExecX(ctx)
	m.App.PVE.AddVM("pve1", 900, "someone else's")
	m.App.PVE.AddContainer("pve1", 901)
	m.App.PVE.AddVM("pve2", 902, "elsewhere")
	got := m.checkEmpty(t)
	require.Equal(t, []int{2, 1, 1, 2}, []int{got.Snapshots, got.Volumes, got.Templates, got.OtherGuests})
}

func TestCheckEmptyReason(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		set          func(m *moveEnv)
	}{
		{"no right", "The location's token needs VM.Migrate", func(m *moveEnv) {
			m.App.Ent.Location.UpdateOneID(m.Location).SetMoveOk(false).ExecX(context.Background())
		}},
		{"offline", "pve1 is not online", func(m *moveEnv) { m.node("pve1", func(u *ent.NodeUpdate) { u.SetStatus("offline") }) }},
		{"no other node", "This location has no other node", func(m *moveEnv) {
			m.App.Ent.Node.Delete().Where(node.Name("pve2")).ExecX(context.Background())
		}},
		{"others off", "No other node is online and switched on for new servers", func(m *moveEnv) {
			m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
		}},
		{"no servers", "It has no servers", func(m *moveEnv) { m.server(func(u *ent.ServerUpdateOne) { u.SetNode("pve2") }) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMoveEnv(t)
			tc.set(m)
			require.Equal(t, tc.reason, m.checkEmpty(t).Reason)
		})
	}
	m := newMoveEnv(t)
	_, err := serverService(m.ServerEnv).CheckEmpty(context.Background(), m.Location, 999999)
	isAPIErr(t, err, http.StatusNotFound, "not_found")
}

func TestCheckEmptyUnreadable(t *testing.T) {
	m := newMoveEnv(t)
	m.App.PVE.SetDown(true)
	_, err := serverService(m.ServerEnv).CheckEmpty(context.Background(), m.Location, m.nodeID("pve1"))
	isAPIErr(t, err, http.StatusServiceUnavailable, "pve_unreachable")
}

func TestCheckEmptyReadsTheNodesOnce(t *testing.T) {
	m := newMoveEnv(t)
	localDisks(t, m.ServerEnv, 500, 500)
	for i := range 6 {
		m.more("s"+strconv.Itoa(i), 1024)
	}
	m.App.SQL.SetMaxOpenConns(1)
	before := len(m.App.PVE.Calls())
	require.Len(t, m.checkEmpty(t).Servers, 7)
	reads := 0
	for _, c := range m.App.PVE.Calls()[before:] {
		if strings.Contains(c, "/nodes/pve2/storage") {
			reads++
		}
	}
	require.LessOrEqual(t, reads, 2)
	require.Equal(t, 7, m.App.Ent.Server.Query().Where(server.Node("pve1")).CountX(context.Background()))
	require.True(t, m.App.Ent.Node.GetX(context.Background(), m.nodeID("pve1")).Enabled, "it changes nothing")
}
