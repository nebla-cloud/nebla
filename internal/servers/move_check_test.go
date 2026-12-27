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
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/backup"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/ent/volume"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

// moveEnv has server web running on pve1 with a 20 GB node-local disk and a node-local seed ISO, and pve2 with room for it.
type moveEnv struct {
	*testutil.ServerEnv
	id   int64
	vmid int
}

func newMoveEnv(t *testing.T) *moveEnv {
	t.Helper()
	e := newEnv(t)
	localDisks(t, e, 100, 100)
	s := e.RunningServer("web")
	m := &moveEnv{ServerEnv: e, id: s.ServerID, vmid: 100 + int(s.ServerID)}
	iso := "local:iso/nb-srv-" + sid(m.id) + "-1.iso"
	m.server(func(u *ent.ServerUpdateOne) { u.SetCreateStep(servers.StepDone).SetIsoVolid(iso) })
	m.vm("scsi0", "local-lvm:vm-"+strconv.Itoa(m.vmid)+"-disk-0,size=20G")
	m.vm("ide2", iso+",media=cdrom")
	m.vm("net0", "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1")
	m.vm("serial0", "socket")
	m.vm("cpu", "x86-64-v2-AES")
	return m
}

func (m *moveEnv) vm(key, value string) { m.App.PVE.SetVMConfig(m.vmid, key, value) }

func (m *moveEnv) server(f func(*ent.ServerUpdateOne)) {
	u := m.App.Ent.Server.UpdateOneID(m.id)
	f(u)
	u.ExecX(context.Background())
}

func (m *moveEnv) node(name string, f func(*ent.NodeUpdate)) {
	u := m.App.Ent.Node.Update().Where(node.Name(name))
	f(u)
	u.ExecX(context.Background())
}

func (m *moveEnv) off() {
	m.App.PVE.SetVMStatus(m.vmid, "stopped")
	m.server(func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusOff) })
}

// sharedDisk puts the boot disk on ceph.
func (m *moveEnv) sharedDisk() { m.vm("scsi0", "ceph:vm-"+strconv.Itoa(m.vmid)+"-disk-0,size=20G") }

// addPVE3 adds a third node, with less free memory than pve2.
func (m *moveEnv) addPVE3() {
	m.App.PVE.AddNode("pve3", 16, 65536)
	m.App.PVE.AddStorage("pve3", "local", []string{"iso"}, false)
	m.App.PVE.AddStorage("pve3", "local-lvm", []string{"images"}, false)
	m.App.PVE.AddStorage("pve3", "ceph", []string{"images"}, true)
	m.App.Ent.Node.Create().SetLocationID(m.Location).SetName("pve3").SetStatus("online").SetEnabled(true).SetMaxcpu(16).
		SetMaxmem(64 << 30).SetMem(8 << 30).ExecX(context.Background())
}

func (m *moveEnv) firewall(t *testing.T) {
	t.Helper()
	fw := fwService(m.ServerEnv)
	f, _, err := fw.Create(context.Background(), m.Project, firewalls.CreateInput{Name: "fw", Rules: []firewalls.RuleInput{tcpIn("22")}})
	require.NoError(t, err)
	_, err = fw.ApplyTo(context.Background(), m.Project, f.ID, []firewalls.ResourceInput{{Type: "server", ServerID: &m.id}})
	require.NoError(t, err)
}

func (m *moveEnv) check(t *testing.T) servers.MoveCheck {
	t.Helper()
	got, err := serverService(m.ServerEnv).CheckMove(context.Background(), m.id)
	require.NoError(t, err)
	return got
}

func (m *moveEnv) blocked(t *testing.T, reason string) {
	t.Helper()
	passes := reason == "Another action is running" || strings.HasPrefix(reason, "Proxmox has locked its VM")
	require.Equal(t, servers.MoveCheck{How: servers.MoveBlocked, Reason: reason, Passes: passes}, m.check(t))
}

var liveTarget = servers.MoveTarget{Name: "pve2", OK: true, How: servers.MoveLive, Pause: "seconds"}

// sharedTarget is liveTarget with nothing to copy.
var sharedTarget = servers.MoveTarget{Name: "pve2", OK: true, How: servers.MoveLive, Pause: "short"}

func TestCheckMoveLive(t *testing.T) {
	m := newMoveEnv(t)
	require.Equal(t, servers.MoveCheck{How: servers.MoveLive, Pause: "seconds", Node: "pve2", Targets: []servers.MoveTarget{liveTarget}}, m.check(t))

	m.sharedDisk()
	require.Equal(t, servers.MoveCheck{How: servers.MoveLive, Pause: "short", Node: "pve2", Targets: []servers.MoveTarget{sharedTarget}}, m.check(t))
	require.False(t, slices.ContainsFunc(m.App.PVE.Calls(), func(c string) bool {
		return c == "POST /nodes/pve1/qemu/"+strconv.Itoa(m.vmid)+"/migrate"
	}), "a check moves nothing")

	_, err := serverService(m.ServerEnv).CheckMove(context.Background(), m.id+1000)
	requireAPI(t, err, http.StatusNotFound, "not_found")
}

func TestCheckMoveTrustsProxmoxOnPower(t *testing.T) {
	m := newMoveEnv(t)
	m.App.PVE.SetVMStatus(m.vmid, "stopped")
	got := m.check(t)
	require.Equal(t, servers.MoveOff, got.How)
	require.Empty(t, got.Pause)
	require.Equal(t, []servers.MoveTarget{{Name: "pve2", OK: true, How: servers.MoveOff}}, got.Targets)

	m.App.PVE.SetVMStatus(m.vmid, "running")
	m.server(func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusOff) })
	require.Equal(t, servers.MoveLive, m.check(t).How)
}

func TestCheckMoveBlocked(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, reason string
		set          func(m *moveEnv)
	}{
		{"no permission", "The location's token needs VM.Migrate", func(m *moveEnv) {
			m.App.Ent.Location.UpdateOneID(m.Location).SetMoveOk(false).ExecX(ctx)
		}},
		{"no permission on this VM", "The location's token needs VM.Migrate", func(m *moveEnv) {
			m.App.PVE.SetPermissions("/vms/"+strconv.Itoa(m.vmid), map[string]int{"VM.Audit": 1})
		}},
		{"busy", "Another action is running", func(m *moveEnv) {
			m.App.Ent.Action.Update().Where(servers.ActionsOf(m.Project, m.id)).SetStatus(action.StatusRunning).ExecX(ctx)
		}},
		{"missing", "Its VM is missing", func(m *moveEnv) { m.server(func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusMissing) }) }},
		{"gone from Proxmox", "Its VM is missing", func(m *moveEnv) { m.App.PVE.DeleteVM(m.vmid) }},
		{"another VM at its VMID", "Its VM is missing", func(m *moveEnv) { m.vm("tags", "someone-else") }},
		{"never built", "It was never finished", func(m *moveEnv) {
			m.server(func(u *ent.ServerUpdateOne) { u.ClearVmid().SetStatus(server.StatusError) })
		}},
		{"half built", "It was never finished", func(m *moveEnv) {
			m.server(func(u *ent.ServerUpdateOne) { u.SetCreateStep(1).SetStatus(server.StatusError) })
		}},
		{"half rebuilt", "It was never finished", func(m *moveEnv) {
			m.server(func(u *ent.ServerUpdateOne) { u.SetRebuildStep(1).SetStatus(server.StatusError) })
		}},
		{"rescue", "It is in rescue mode", func(m *moveEnv) { m.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("active") }) }},
		{"rescue recovery", "It is in rescue mode", func(m *moveEnv) { m.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("recovery_required") }) }},
		{"its node is off", "pve1 is not online", func(m *moveEnv) {
			m.App.PVE.SetNodeOffline("pve1", true)
			m.node("pve1", func(u *ent.NodeUpdate) { u.SetStatus("offline") })
		}},
		{"Proxmox can't reach its node", "pve1 is not online", func(m *moveEnv) { m.App.PVE.SetVMStatus(m.vmid, "unknown") }},
		{"HA", "Proxmox HA manages it", func(m *moveEnv) { m.App.PVE.SetHAManaged(m.vmid, true) }},
		{"locked", "Proxmox has locked its VM: migrate", func(m *moveEnv) { m.vm("lock", "migrate") }},
		{"hostpci", "It uses a device of this node: hostpci0", func(m *moveEnv) { m.vm("hostpci0", "0000:01:00.0") }},
		{"mapped hostpci", "It uses a device of this node: hostpci1", func(m *moveEnv) { m.vm("hostpci1", "mapping=gpu") }},
		{"usb", "It uses a device of this node: usb0", func(m *moveEnv) { m.vm("usb0", "host=1234:5678") }},
		{"usb without the key", "It uses a device of this node: usb0", func(m *moveEnv) { m.vm("usb0", "1234:5678,usb3=1") }},
		{"serial port", "It uses a device of this node: serial1", func(m *moveEnv) { m.vm("serial1", "/dev/ttyS0") }},
		{"parallel port", "It uses a device of this node: parallel0", func(m *moveEnv) { m.vm("parallel0", "/dev/parport0") }},
		{"named by Proxmox only", "It uses a device of this node: ivshmem", func(m *moveEnv) { m.vm("ivshmem", "size=32") }},
		{"physical CD drive", "It uses a device of this node: ide0", func(m *moveEnv) { m.vm("ide0", "cdrom,media=cdrom") }},
		{"unknown disk", "It has a disk Nebla doesn't manage: scsi1", func(m *moveEnv) { m.vm("scsi1", "local-lvm:vm-1-disk-7,size=1G") }},
		{"unused disk", "It has a disk Nebla doesn't manage: unused0", func(m *moveEnv) { m.vm("unused0", "local-lvm:vm-1-disk-7") }},
		{"physical disk", "It has a disk Nebla doesn't manage: scsi1", func(m *moveEnv) { m.vm("scsi1", "/dev/sdb,size=1G") }},
		{"someone's ISO", "It has a disk Nebla doesn't manage: ide0", func(m *moveEnv) { m.vm("ide0", "local:iso/tools.iso,media=cdrom") }},
		{"volume on this node", "It has a volume on this node's own storage: data", func(m *moveEnv) {
			v := m.App.Ent.Volume.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName("data").SetLabels(map[string]string{}).
				SetSizeGB(1).SetStorage("local-lvm").SetNode("pve1").SetVolid("local-lvm:vm-1-disk-7").SetServerID(m.id).SetDevice("virtio1").
				SetStatus(volume.StatusAttached).SaveX(ctx)
			m.vm("virtio1", v.Volid)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMoveEnv(t)
			tc.set(m)
			m.blocked(t, tc.reason)
		})
	}
}

func TestCheckMoveProxmoxSnapshot(t *testing.T) {
	m := newMoveEnv(t)
	ctx := context.Background()
	tags := servers.TagNebla + ";" + servers.ServerTag(m.id)
	replace := func(cfg map[string]string) {
		cfg["tags"] = tags
		m.App.PVE.AddForeignGuest(pve.GuestRef{VMID: m.vmid, Node: "pve1", Kind: "qemu"}, cfg, map[string]map[string]string{"before": {}})
	}
	const why = "It has a Proxmox snapshot and a local disk"
	replace(map[string]string{"scsi0": "local-lvm:vm-1-disk-0,size=20G"})
	m.blocked(t, why)
	// The snapshot keeps the ISO even when the drive is emptied.
	replace(map[string]string{"scsi0": "ceph:vm-1-disk-0,size=20G", "ide2": *m.App.Ent.Server.GetX(ctx, m.id).IsoVolid + ",media=cdrom"})
	m.blocked(t, why)
	replace(map[string]string{"scsi0": "ceph:vm-1-disk-0,size=20G"})
	require.Equal(t, servers.MoveOff, m.check(t).How)
}

func TestCheckMoveHarmlessHardware(t *testing.T) {
	m := newMoveEnv(t)
	attachVol(t, m.ServerEnv, m.id, m.vmid, "data", "virtio1", 1)
	m.vm("usb0", "spice")
	m.vm("ide0", "none,media=cdrom")
	m.vm("scsi1", "ceph:vm-1-disk-7,size=1G")
	require.Equal(t, []servers.MoveTarget{liveTarget}, m.check(t).Targets)
}

func TestCheckMoveTargets(t *testing.T) {
	ctx := context.Background()
	const noRoom = "No node has room"
	for _, tc := range []struct {
		name   string
		set    func(t *testing.T, m *moveEnv)
		target servers.MoveTarget
		reason string
	}{
		{"offline", func(_ *testing.T, m *moveEnv) { m.node("pve2", func(u *ent.NodeUpdate) { u.SetStatus("offline") }) },
			servers.MoveTarget{Reason: "not online"}, "No other node is online"},
		{"memory", func(_ *testing.T, m *moveEnv) { m.node("pve2", func(u *ent.NodeUpdate) { u.SetMem(63 << 30) }) },
			servers.MoveTarget{Reason: "not enough memory"}, noRoom},
		{"disk", func(t *testing.T, m *moveEnv) { localDisks(t, m.ServerEnv, 100, 19) },
			servers.MoveTarget{Reason: "not enough disk"}, noRoom},
		{"disk that outgrew its plan", func(t *testing.T, m *moveEnv) {
			localDisks(t, m.ServerEnv, 100, 25)
			m.vm("scsi0", "local-lvm:vm-1-disk-0,size=30G")
		}, servers.MoveTarget{Reason: "not enough disk"}, noRoom},
		{"disabled", func(_ *testing.T, m *moveEnv) { m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) }) },
			servers.MoveTarget{NeedsOverride: true, How: servers.MoveLive, Pause: "seconds", Reason: "switched off for new servers"},
			"Every other node is switched off for new servers. An admin can still choose pve2"},
		{"memory limit", func(_ *testing.T, m *moveEnv) { m.node("pve2", func(u *ent.NodeUpdate) { u.SetMemoryLimitPercent(1) }) },
			servers.MoveTarget{NeedsOverride: true, How: servers.MoveLive, Pause: "seconds", Reason: "over its memory limit"},
			"Every other node is over its memory limit. An admin can still choose pve2"},
		{"disabled and full", func(_ *testing.T, m *moveEnv) {
			m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false).SetMem(63 << 30) })
		}, servers.MoveTarget{Reason: "not enough memory"}, noRoom},
		{"disabled and without disk", func(t *testing.T, m *moveEnv) {
			localDisks(t, m.ServerEnv, 100, 19)
			m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
		}, servers.MoveTarget{Reason: "not enough disk"}, noRoom},
		{"placement group", func(t *testing.T, m *moveEnv) {
			newGroup(t, m.ServerEnv, "web")
			for _, id := range []int64{m.id, onNode(t, m.ServerEnv, "b", "pve2")} {
				_, err := setGroup(m.ServerEnv, id, "web")
				require.NoError(t, err)
			}
		}, servers.MoveTarget{Reason: "placement group"}, "Every node with room already has a server from its placement group"},
		{"bridge", func(_ *testing.T, m *moveEnv) { m.App.PVE.SetBridges("pve2", "vmbr1") },
			servers.MoveTarget{Reason: "no bridge vmbr0"}, "No other node has bridge vmbr0"},
		{"private network", func(_ *testing.T, m *moveEnv) { m.vm("net1", "virtio=BC:24:11:00:00:02,bridge=nb0001") },
			servers.MoveTarget{Reason: "no bridge nb0001"}, "No other node has bridge nb0001"},
		{"disk storage", func(_ *testing.T, m *moveEnv) { m.App.PVE.RemoveStorage("pve2", "local-lvm") },
			servers.MoveTarget{Reason: "no storage local-lvm"}, "No other node has storage local-lvm"},
		{"disk storage of its own", func(_ *testing.T, m *moveEnv) {
			m.node("pve2", func(u *ent.NodeUpdate) { u.SetDiskStorageOverride("fast") })
		}, servers.MoveTarget{Reason: "no storage fast"}, "No other node has storage fast"},
		{"shared boot disk", func(_ *testing.T, m *moveEnv) {
			m.sharedDisk()
			m.App.PVE.SetStorageInactive("pve2", "ceph")
		}, servers.MoveTarget{Reason: "no storage ceph"}, "No other node has storage ceph"},
		{"shared ISO", func(_ *testing.T, m *moveEnv) {
			m.App.PVE.AddStorage("pve1", "nfs", []string{"iso"}, true)
			m.server(func(u *ent.ServerUpdateOne) { u.SetIsoVolid("nfs:iso/a.iso") })
			m.vm("ide2", "nfs:iso/a.iso,media=cdrom")
		}, servers.MoveTarget{Reason: "no storage nfs"}, "No other node has storage nfs"},
		{"no ISO storage", func(_ *testing.T, m *moveEnv) { m.App.PVE.RemoveStorage("pve2", "local") },
			servers.MoveTarget{Reason: "no storage local"}, "No other node has storage local"},
		{"inactive ISO storage", func(_ *testing.T, m *moveEnv) { m.App.PVE.SetStorageInactive("pve2", "local") },
			servers.MoveTarget{Reason: "no storage local"}, "No other node has storage local"},
		{"storages unreadable", func(_ *testing.T, m *moveEnv) { m.App.PVE.FailNext("GET /nodes/pve2/storage", 500) },
			servers.MoveTarget{Reason: "couldn't be checked"}, "No other node could be checked"},
		{"bridges unreadable", func(_ *testing.T, m *moveEnv) { m.App.PVE.FailNext("GET /nodes/pve2/network", 500) },
			servers.MoveTarget{Reason: "couldn't be checked"}, "No other node could be checked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMoveEnv(t)
			tc.set(t, m)
			tc.target.Name = "pve2"
			if tc.target.How == "" {
				tc.target.How = servers.MoveBlocked
			}
			passes := tc.reason == "No other node is online" || tc.reason == "No other node could be checked"
			require.Equal(t, servers.MoveCheck{How: servers.MoveBlocked, Reason: tc.reason, Passes: passes, Targets: []servers.MoveTarget{tc.target}}, m.check(t))
		})
	}

	t.Run("a shared boot disk needs no room", func(t *testing.T) {
		m := newMoveEnv(t)
		// The server being built there takes the free space below zero.
		b := onNode(t, m.ServerEnv, "b", "pve2")
		localDisks(t, m.ServerEnv, 5, 5)
		m.App.Ent.Server.UpdateOneID(b).SetStatus(server.StatusInitializing).ExecX(ctx)
		m.sharedDisk()
		require.Equal(t, []servers.MoveTarget{sharedTarget}, m.check(t).Targets)
	})
	t.Run("only one node", func(t *testing.T) {
		m := newMoveEnv(t)
		m.App.Ent.Node.Delete().Where(node.Name("pve2")).ExecX(ctx)
		m.blocked(t, "This location has no other node")
	})
	t.Run("several nodes", func(t *testing.T) {
		m := newMoveEnv(t)
		m.addPVE3()
		reason := func(want string) {
			t.Helper()
			got := m.check(t)
			require.Equal(t, servers.MoveBlocked, got.How)
			require.Equal(t, want, got.Reason)
		}
		m.App.PVE.SetBridges("pve2", "vmbr1")
		m.App.PVE.SetBridges("pve3", "vmbr1")
		reason("No other node has bridge vmbr0")
		m.App.PVE.RemoveStorage("pve3", "local-lvm")
		reason("No node can take it: pve2 no bridge vmbr0, pve3 no storage local-lvm")
		m.node("pve3", func(u *ent.NodeUpdate) { u.SetMem(63 << 30) })
		reason("No node can take it: pve2 no bridge vmbr0, pve3 not enough memory")
		m.App.PVE.SetStorageAvail("pve2", "local-lvm", 5<<10)
		reason(noRoom)

		// pve2 has room again, and a server of the group.
		m.App.PVE.SetStorageAvail("pve2", "local-lvm", 100<<10)
		newGroup(t, m.ServerEnv, "web")
		for _, id := range []int64{m.id, onNode(t, m.ServerEnv, "b", "pve2")} {
			_, err := setGroup(m.ServerEnv, id, "web")
			require.NoError(t, err)
		}
		reason("Every node with room already has a server from its placement group")
		m.node("pve3", func(u *ent.NodeUpdate) { u.SetStatus("offline") })
		reason("No node can take it: pve2 placement group, pve3 not online")
	})
}

func TestCheckMoveOtherCPU(t *testing.T) {
	old := pve.CPU{Vendor: "AuthenticAMD", Model: "old", Flags: []string{"fpu"}}
	restart := func(name, why string) servers.MoveTarget {
		return servers.MoveTarget{Name: name, OK: true, How: servers.MoveRestart, RestartReason: why}
	}
	m := newMoveEnv(t)
	m.addPVE3()
	m.vm("cpu", "host")
	m.firewall(t)
	require.Equal(t, "pve2", m.check(t).Node, "it has the most free memory")

	m.App.PVE.SetCPU("pve2", old)
	got := m.check(t)
	require.Equal(t, []servers.MoveTarget{restart("pve2", "different CPU model"), {Name: "pve3", OK: true, How: servers.MoveLive, Pause: "seconds"}}, got.Targets)
	require.Equal(t, "pve3", got.Node, "a live move beats more room")
	require.Equal(t, servers.MoveLive, got.How)
	require.Empty(t, got.Reason)
	require.True(t, got.Firewall)

	m.App.PVE.SetCPU("pve3", old)
	got = m.check(t)
	require.Equal(t, servers.MoveRestart, got.How)
	require.Equal(t, "different CPU model", got.RestartReason)
	require.Empty(t, got.Reason)
	require.Equal(t, "pve2", got.Node)
	require.Empty(t, got.Pause)
	require.False(t, got.Firewall, "it restarts anyway")

	m.off()
	require.Equal(t, servers.MoveOff, m.check(t).How)
}

// An admin who overrides still has to hear that the server restarts, and why.
func TestCheckMoveOverrideThatRestarts(t *testing.T) {
	m := newMoveEnv(t)
	m.vm("cpu", "host")
	m.App.PVE.SetCPU("pve2", pve.CPU{Vendor: "AuthenticAMD", Model: "old", Flags: []string{"fpu"}})
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
	got := m.check(t)
	require.Equal(t, "switched off for new servers", got.Targets[0].Reason)
	require.Equal(t, "different CPU model", got.Targets[0].RestartReason)
	require.Empty(t, got.RestartReason, "Nebla picks no node")
}

func TestCheckMoveCPUWithoutNamedFeatures(t *testing.T) {
	m := newMoveEnv(t)
	m.App.PVE.SetCPU("pve2", pve.CPU{Vendor: "AuthenticAMD", Model: "old", Flags: strings.Fields("cx16 lahf_lm popcnt pni sse4_1 sse4_2 ssse3")})
	want := func(flag string) {
		t.Helper()
		require.Equal(t, servers.MoveCheck{How: servers.MoveBlocked, Reason: "No other node's CPU has " + flag,
			Targets: []servers.MoveTarget{{Name: "pve2", How: servers.MoveBlocked, Reason: "its CPU lacks " + flag}}}, m.check(t))
	}
	want("aes")
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
	want("aes")
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(true) })
	m.off()
	want("aes")
	m.vm("cpu", "kvm64,flags=+avx2")
	want("avx2")
	m.vm("cpu", "kvm64")
	require.Equal(t, servers.MoveOff, m.check(t).How)
	m.App.PVE.SetVMStatus(m.vmid, "running")
	require.Equal(t, servers.MoveRestart, m.check(t).How)
	m.vm("cpu", "x86-64-v2")
	require.Equal(t, servers.MoveLive, m.check(t).How)

	// It would apply at the next start.
	pc, err := m.App.Catalog.ProxmoxFor(context.Background(), m.Location)
	require.NoError(t, err)
	require.NoError(t, pc.SetConfig(context.Background(), "pve1", m.vmid, map[string]string{"cpu": "x86-64-v3"}))
	want("aes")
}

func TestCheckMoveUEFI(t *testing.T) {
	own := func(m *moveEnv, storage string, n int) string {
		return storage + ":vm-" + strconv.Itoa(m.vmid) + "-disk-" + strconv.Itoa(n) + ",size=4M"
	}
	const tpm = "It has a TPM on this node's own storage"
	t.Run("EFI disk moves live", func(t *testing.T) {
		m := newMoveEnv(t)
		m.vm("efidisk0", own(m, "local-lvm", 1))
		require.Equal(t, servers.MoveCheck{How: servers.MoveLive, Pause: "seconds", Node: "pve2", Targets: []servers.MoveTarget{liveTarget}}, m.check(t))
	})
	t.Run("beside a shared boot disk", func(t *testing.T) {
		m := newMoveEnv(t)
		m.sharedDisk()
		m.vm("efidisk0", own(m, "local-lvm", 1))
		localDisks(t, m.ServerEnv, 1, 0)
		require.Equal(t, servers.MoveCheck{How: servers.MoveLive, Pause: "seconds", Node: "pve2", Targets: []servers.MoveTarget{liveTarget}}, m.check(t),
			"it needs no room check")
		m.App.PVE.RemoveStorage("pve2", "local-lvm")
		require.Equal(t, "No other node has storage local-lvm", m.check(t).Reason)
	})
	t.Run("on file storage", func(t *testing.T) {
		m := newMoveEnv(t)
		id := strconv.Itoa(m.vmid)
		m.vm("efidisk0", "local:"+id+"/vm-"+id+"-disk-1.qcow2,size=4M")
		require.Equal(t, servers.MoveLive, m.check(t).How)
	})
	t.Run("local TPM", func(t *testing.T) {
		m := newMoveEnv(t)
		m.sharedDisk()
		m.firewall(t)
		m.vm("tpmstate0", own(m, "local-lvm", 2))
		require.Equal(t, servers.MoveCheck{How: servers.MoveRestart, RestartReason: tpm, Node: "pve2",
			Targets: []servers.MoveTarget{{Name: "pve2", OK: true, How: servers.MoveRestart, RestartReason: tpm}}}, m.check(t))
		m.off()
		require.Equal(t, servers.MoveOff, m.check(t).How)
	})
	t.Run("shared TPM", func(t *testing.T) {
		m := newMoveEnv(t)
		m.vm("tpmstate0", own(m, "ceph", 2))
		require.Equal(t, servers.MoveLive, m.check(t).How)
	})
	t.Run("another VM's", func(t *testing.T) {
		m := newMoveEnv(t)
		m.vm("efidisk0", "local-lvm:vm-1-disk-1,size=4M")
		m.blocked(t, "It has a disk Nebla doesn't manage: efidisk0")
	})
}

func TestCheckMoveUnreadableCPU(t *testing.T) {
	flags := []string{"fpu"}
	for _, tc := range []struct {
		name string
		cpu  *pve.CPU // nil fails the read
	}{
		{"failed", nil},
		{"no vendor", &pve.CPU{Model: "a", Flags: flags}},
		{"no model", &pve.CPU{Vendor: "AuthenticAMD", Flags: flags}},
		{"no flags", &pve.CPU{Vendor: "AuthenticAMD", Model: "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMoveEnv(t)
			check := func(node, setting string) servers.MoveTarget {
				t.Helper()
				if tc.cpu == nil {
					m.App.PVE.FailNext("GET /nodes/"+node+"/status", 500)
				}
				m.vm("cpu", setting)
				got := m.check(t)
				require.Len(t, got.Targets, 1)
				require.Equal(t, got.How, got.Targets[0].How)
				return got.Targets[0]
			}
			restart := func(node string) servers.MoveTarget {
				return servers.MoveTarget{Name: "pve2", OK: true, How: servers.MoveRestart, RestartReason: "the CPU of " + node + " couldn't be read"}
			}
			unchecked := servers.MoveTarget{Name: "pve2", How: servers.MoveBlocked, Reason: "couldn't be checked"}
			good := pve.CPU{Vendor: "AuthenticAMD", Model: "a", Flags: strings.Fields("fpu cx16 lahf_lm popcnt pni sse4_1 sse4_2 ssse3 aes")}

			// The source: only a live move is out.
			m.App.PVE.SetCPU("pve2", good)
			if tc.cpu != nil {
				m.App.PVE.SetCPU("pve1", *tc.cpu)
			}
			for _, setting := range []string{"kvm64", "host", "x86-64-v2-AES"} {
				require.Equal(t, restart("pve1"), check("pve1", setting), setting)
			}

			m.App.PVE.SetCPU("pve1", good)
			if tc.cpu != nil {
				m.App.PVE.SetCPU("pve2", *tc.cpu)
			}
			require.Equal(t, restart("pve2"), check("pve2", "kvm64"))
			require.Equal(t, restart("pve2"), check("pve2", "host"))
			require.Equal(t, unchecked, check("pve2", "x86-64-v2-AES"))
			require.Equal(t, unchecked, check("pve2", "kvm64,flags=+aes"))
			m.off()
			require.Equal(t, unchecked, check("pve2", "x86-64-v2-AES"))
			require.Equal(t, servers.MoveTarget{Name: "pve2", OK: true, How: servers.MoveOff}, check("pve2", "kvm64"))
			pc, err := m.App.Catalog.ProxmoxFor(context.Background(), m.Location)
			require.NoError(t, err)
			m.App.PVE.SetVMStatus(m.vmid, "running")
			require.NoError(t, pc.SetConfig(context.Background(), "pve1", m.vmid, map[string]string{"cpu": "x86-64-v3"}))
			require.Equal(t, unchecked, check("pve2", "kvm64"), "a pending change counts")
		})
	}
}

func TestCheckMoveUsesOneConnection(t *testing.T) {
	m := newMoveEnv(t)
	m.App.SQL.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := serverService(m.ServerEnv).CheckMove(ctx, m.id)
	require.NoError(t, err)
	require.Equal(t, "pve2", got.Node)
}

func TestCheckMovePicksByStrategy(t *testing.T) {
	m := newMoveEnv(t)
	m.addPVE3()
	require.Equal(t, "pve2", m.check(t).Node)
	m.App.Ent.Location.UpdateOneID(m.Location).SetPlacementStrategy(servers.StrategyFill).ExecX(context.Background())
	require.Equal(t, "pve3", m.check(t).Node)
}

func TestCheckMoveFirewall(t *testing.T) {
	m := newMoveEnv(t)
	require.False(t, m.check(t).Firewall)
	m.firewall(t)
	got := m.check(t)
	require.Equal(t, servers.MoveLive, got.How, "a firewall apply doesn't block")
	require.True(t, got.Firewall)
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
	require.True(t, m.check(t).Firewall, "the admin can still pick pve2")
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(true) })
	m.off()
	got = m.check(t)
	require.Equal(t, servers.MoveOff, got.How)
	require.False(t, got.Firewall)
}

func TestCheckMoveNotes(t *testing.T) {
	ctx := context.Background()
	m := newMoveEnv(t)
	m.App.PVE.AddStorage("pve1", "dump", []string{"backup"}, false)
	m.App.PVE.AddStorage("pve1", "pbs", []string{"backup"}, true)
	snap := func(name, node string, st snapshot.Status) {
		m.App.Ent.Snapshot.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName(name).SetLabels(map[string]string{}).
			SetServerID(m.id).SetSizeGB(1).SetNode(node).SetStatus(st).ExecX(ctx)
	}
	back := func(storage string) {
		m.App.Ent.Backup.Create().SetProjectID(m.Project).SetServerID(m.id).SetLocationID(m.Location).SetStorage(storage).SetNode("pve1").
			SetKind(backup.KindManual).SetStatus(backup.StatusAvailable).SetInstanceGeneration(1).ExecX(ctx)
	}
	snap("shared", "", snapshot.StatusAvailable)
	snap("failed", "pve1", snapshot.StatusError)
	back("pbs")
	require.Empty(t, m.check(t).Notes)
	snap("one", "pve1", snapshot.StatusAvailable)
	back("dump")
	require.Equal(t, []string{
		"Its snapshot stays on pve1. It can't be restored to it while it is on another node.",
		"Its backup stays on pve1. It can't be restored to it while it is on another node.",
	}, m.check(t).Notes)
	snap("two", "pve1", snapshot.StatusAvailable)
	back("dump")
	m.App.Ent.ImageTemplate.Update().SetNode("pve1").ExecX(ctx)
	require.Equal(t, []string{
		"Its 2 snapshots stay on pve1. They can't be restored to it while it is on another node.",
		"Its 2 backups stay on pve1. They can't be restored to it while it is on another node.",
		"Its image has no template on pve2, so it can't be rebuilt there.",
	}, m.check(t).Notes)
}

// Moving back to the node they lie on makes them restorable again.
func TestCheckMoveNotesLeaveOutTheTargetsOwn(t *testing.T) {
	ctx := context.Background()
	m := newMoveEnv(t)
	m.addPVE3()
	m.App.PVE.AddStorage("pve2", "dump", []string{"backup"}, false)
	m.App.Ent.Snapshot.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName("one").SetLabels(map[string]string{}).
		SetServerID(m.id).SetSizeGB(1).SetNode("pve2").SetStatus(snapshot.StatusAvailable).ExecX(ctx)
	m.App.Ent.Backup.Create().SetProjectID(m.Project).SetServerID(m.id).SetLocationID(m.Location).SetStorage("dump").SetNode("pve2").
		SetKind(backup.KindManual).SetStatus(backup.StatusAvailable).SetInstanceGeneration(1).ExecX(ctx)

	got := m.check(t)
	require.Equal(t, "pve2", got.Targets[0].Name)
	require.Empty(t, got.Targets[0].Notes)
	require.Equal(t, []string{
		"Its snapshot stays on pve2. It can't be restored to it while it is on another node.",
		"Its backup stays on pve2. It can't be restored to it while it is on another node.",
	}, got.Targets[1].Notes)
}

// An admin may pick another node than Nebla's, so each one says what the move to it would mean.
func TestCheckMoveEveryTarget(t *testing.T) {
	ctx := context.Background()
	m := newMoveEnv(t)
	m.addPVE3()
	m.App.Ent.ImageTemplate.Update().SetNode("pve3").ExecX(ctx)
	m.App.Ent.Snapshot.Create().SetProjectID(m.Project).SetLocationID(m.Location).SetName("one").SetLabels(map[string]string{}).
		SetServerID(m.id).SetSizeGB(1).SetNode("pve1").SetStatus(snapshot.StatusAvailable).ExecX(ctx)
	stays := "Its snapshot stays on pve1. It can't be restored to it while it is on another node."
	noTemplate := "Its image has no template on pve2, so it can't be rebuilt there."

	got := m.check(t)
	require.Equal(t, "pve2", got.Node)
	require.Equal(t, []string{stays, noTemplate}, got.Targets[0].Notes)
	require.Equal(t, []string{stays}, got.Targets[1].Notes)
	require.Equal(t, got.Targets[0].Notes, got.Notes)
	require.Equal(t, []string{"seconds", "seconds"}, []string{got.Targets[0].Pause, got.Targets[1].Pause})
	require.Equal(t, "seconds", got.Pause)

	// Without a pick there is no template to speak of, but each target still has its own.
	m.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
	m.node("pve3", func(u *ent.NodeUpdate) { u.SetStatus("offline") })
	got = m.check(t)
	require.Empty(t, got.Node)
	require.Equal(t, []string{stays}, got.Notes)
	require.Empty(t, got.Pause)
	require.Equal(t, []string{stays, noTemplate}, got.Targets[0].Notes)
	require.Equal(t, "seconds", got.Targets[0].Pause)
	require.Empty(t, got.Targets[1].Pause, "not a live move")

	// "No node can take it" would be untrue while one can with override.
	require.Equal(t, "Nebla chooses none of the nodes: pve2 switched off for new servers, pve3 not online. An admin can still choose pve2", got.Reason)
	m.node("pve3", func(u *ent.NodeUpdate) { u.SetStatus("online").SetEnabled(false) })
	require.Equal(t, "Every other node is switched off for new servers. An admin can still choose pve2 or pve3", m.check(t).Reason)
}

func TestCheckMoveUnreadableServer(t *testing.T) {
	m := newMoveEnv(t)
	m.App.PVE.FailNext("GET /nodes/pve1/storage", 500)
	_, err := serverService(m.ServerEnv).CheckMove(context.Background(), m.id)
	require.ErrorContains(t, err, "pve1")
}
