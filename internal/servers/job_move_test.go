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
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
)

// moveRig is a moveEnv whose seed ISO and boot disk are real volumes, with a worker for its moves.
type moveRig struct {
	*moveEnv
	pc  pve.Client
	w   *servers.MoveServerWorker
	o   servers.WorkerOptions
	iso string
	act int64
	job *river.Job[servers.MoveServerArgs]
	// waits are the firewall waits.
	waits []time.Duration
}

func newMoveRig(t *testing.T) *moveRig {
	t.Helper()
	r := newParallelRig(t)
	servers.SetSettleWait(t, func(_ context.Context, d time.Duration) error { r.waits = append(r.waits, d); return nil })
	return r
}

// newParallelRig is newMoveRig without its hook for the firewall waits, which all tests share.
func newParallelRig(t *testing.T) *moveRig {
	t.Helper()
	return newMoveEnv(t).rig(t)
}

func (m *moveEnv) rig(t *testing.T) *moveRig {
	t.Helper()
	ctx := context.Background()
	r := &moveRig{moveEnv: m}
	var err error
	r.pc, err = r.App.Catalog.ProxmoxFor(ctx, r.Location)
	require.NoError(t, err)
	// The instance is older than the ISO, as after an IP change.
	name := "nb-srv-" + sid(r.id) + "-3-testkey.iso"
	r.iso = "local:iso/" + name
	require.NoError(t, r.pc.UploadISO(ctx, "pve1", "local", name, strings.NewReader("the source's file")))
	r.server(func(u *ent.ServerUpdateOne) {
		u.SetIsoVolid(r.iso).SetIsoGeneration(3).SetInstanceGeneration(2).SetIsoNetHash("old")
	})
	r.vm("ide2", r.iso+",media=cdrom")
	r.alloc(t, "pve1")
	r.o = opts(r.ServerEnv)
	r.o.ShutdownTimeout, r.o.ShutdownGrace = 60*time.Millisecond, 60*time.Millisecond
	r.w = servers.NewMoveServerWorker(r.o)
	return r
}

// alloc puts a volume named like the server's boot disk on node.
func (r *moveRig) alloc(t *testing.T, node string) {
	t.Helper()
	_, err := r.pc.AllocVolume(context.Background(), node, "local-lvm", r.vmid, "vm-"+strconv.Itoa(r.vmid)+"-disk-0", 20)
	require.NoError(t, err)
}

func (r *moveRig) move(t *testing.T, in servers.MoveInput) {
	t.Helper()
	a, err := serverService(r.ServerEnv).Move(context.Background(), r.id, in)
	require.NoError(t, err)
	require.Equal(t, servers.KindMoveServer, a.Command)
	r.act = a.ID
	r.job = jobOf(queuedArgs[servers.MoveServerArgs](t, r.ServerEnv, a.ID), 1)
}

// needsRestart makes every target one the running server can't move to.
func (r *moveRig) needsRestart() {
	r.vm("cpu", "host")
	r.App.PVE.SetCPU("pve2", pve.CPU{Vendor: "GenuineIntel", Model: "Xeon", Flags: strings.Fields("pni ssse3 cx16 sse4_1 sse4_2 popcnt aes lahf_lm")})
}

func (r *moveRig) restart(t *testing.T) {
	t.Helper()
	r.needsRestart()
	r.move(t, servers.MoveInput{Running: "restart"})
}

// step works the job once; the result is how long it snoozed, or 0 when it ended.
func (r *moveRig) step(t *testing.T) time.Duration {
	t.Helper()
	err := r.w.Work(context.Background(), r.job)
	var snooze *river.JobSnoozeError
	if errors.As(err, &snooze) {
		return snooze.Duration
	}
	require.NoError(t, err)
	return 0
}

// finish works the job until it ends.
func (r *moveRig) finish(t *testing.T) {
	t.Helper()
	for range 60 {
		d := r.step(t)
		if d == 0 {
			return
		}
		r.idleFor(d)
	}
	t.Fatalf("still running: %+v", r.row())
}

// idleFor lets d go by for a migration lock that no task holds.
func (r *moveRig) idleFor(d time.Duration) {
	if m := r.row(); m.MigrateIdleSince != nil {
		m.Update().SetMigrateIdleSince(m.MigrateIdleSince.Add(-d)).ExecX(context.Background())
	}
}

func (r *moveRig) row() *ent.ServerMove {
	return r.App.Ent.ServerMove.Query().Where(servermove.ActionID(r.act)).OnlyX(context.Background())
}

func (r *moveRig) srv() *ent.Server { return r.App.Ent.Server.GetX(context.Background(), r.id) }

func (r *moveRig) result(t *testing.T) actions.Action {
	t.Helper()
	a, err := actions.GetAny(context.Background(), r.App.Ent, r.act)
	require.NoError(t, err)
	require.NotNil(t, a.Finished)
	return a
}

func (r *moveRig) migrations() int {
	return countCalls(r.ServerEnv, "POST /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/migrate")
}

func (r *moveRig) powerCalls(node, op string) int {
	return countCalls(r.ServerEnv, "POST /nodes/"+node+"/qemu/"+strconv.Itoa(r.vmid)+"/status/"+op)
}

func (r *moveRig) hasISO(t *testing.T, node string) bool {
	t.Helper()
	items, err := r.pc.StorageContent(context.Background(), node, "local", 0)
	require.NoError(t, err)
	return slices.ContainsFunc(items, func(i pve.StorageItem) bool { return i.Volid == r.iso })
}

// landed checks everything a good move leaves behind.
func (r *moveRig) landed(t *testing.T, node, status string) {
	t.Helper()
	a := r.result(t)
	require.Equal(t, actions.StatusSuccess, a.Status, "%+v", a.Error)
	r.at(t, node, status)
	require.False(t, r.row().IsoPending)
	require.True(t, r.hasISO(t, node))
	require.False(t, r.hasISO(t, "pve1"), "old ISO deleted")
	meta := isoFiles(t, r.ServerEnv, r.iso)["meta-data"]
	require.Contains(t, meta, "instance-id: nb-srv-"+sid(r.id)+"-2\n")
	row := r.srv()
	require.Equal(t, r.iso, *row.IsoVolid)
	due, err := servers.ISOSyncDue(context.Background(), r.App.Ent, row)
	require.NoError(t, err)
	require.False(t, due)
}

// at checks where the server is and that its ISO is attached.
func (r *moveRig) at(t *testing.T, node, status string) {
	t.Helper()
	vm, ok := r.App.PVE.VM(r.vmid)
	require.True(t, ok)
	require.Equal(t, node, vm.Node)
	require.Equal(t, map[string]string{"running": "running", "off": "stopped"}[status], vm.Status)
	require.Equal(t, r.iso+",media=cdrom", vm.Config["ide2"])
	row := r.srv()
	require.Equal(t, node, row.Node)
	require.Equal(t, status, string(row.Status))
	require.Nil(t, row.IsoLeaseUntil)
	require.NotNil(t, r.row().FinishedAt)
}

// stayed checks a failed move that changed nothing, and that members learn no more than that.
func (r *moveRig) stayed(t *testing.T, status string, detail ...string) {
	t.Helper()
	r.at(t, "pve1", status)
	require.True(t, r.hasISO(t, "pve1"))
	code := actions.CodeMoveFailed
	if status == "off" && r.row().WasRunning {
		code = actions.CodeMoveFailedOff
	}
	r.failed(t, code, detail...)
}

func (r *moveRig) failed(t *testing.T, code string, detail ...string) {
	t.Helper()
	a := r.result(t)
	require.Equal(t, actions.StatusError, a.Status)
	require.Equal(t, code, a.Error.Code, a.Error.Detail)
	require.Equal(t, actions.Message(servers.KindMoveServer, code), a.Error.Message)
	for _, d := range detail {
		require.Contains(t, a.Error.Detail, d)
	}
	require.Equal(t, a.Error.Detail, r.row().Note)
}

func TestMoveLiveSharedDisk(t *testing.T) {
	r := newMoveRig(t)
	r.sharedDisk()
	r.move(t, servers.MoveInput{})
	m := r.row()
	require.Equal(t, servermove.ModeLive, m.Mode)
	require.True(t, m.WasRunning)
	require.Empty(t, m.DiskStorage)
	require.Zero(t, m.DiskGB)
	require.Equal(t, servers.MoveReserved, m.Step)
	require.Equal(t, 2*time.Second, r.step(t))
	require.Equal(t, "running", string(r.srv().Status))
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Equal(t, map[string]string{"target": "pve2", "online": "1"}, r.App.PVE.MigrateForm(r.vmid))
	require.Zero(t, r.powerCalls("pve1", "shutdown")+r.powerCalls("pve2", "start"))
	require.Empty(t, r.waits)
	require.NoError(t, r.w.Work(context.Background(), r.job), "a late second run does nothing")
}

func TestMoveLiveLocalDisk(t *testing.T) {
	r := newMoveRig(t)
	r.alloc(t, "pve2") // the name is taken there
	for _, n := range []string{"pve1", "pve2"} {
		r.App.PVE.SetNodeVersion(n, "9.3.1")
	}
	r.move(t, servers.MoveInput{Node: "pve2"})
	require.Equal(t, 20, r.row().DiskGB)
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Equal(t, map[string]string{"target": "pve2", "online": "1", "with-local-disks": "1", "targetstorage": "local-lvm",
		"with-conntrack-state": "1"}, r.App.PVE.MigrateForm(r.vmid))
	vm, _ := r.App.PVE.VM(r.vmid)
	require.Equal(t, "local-lvm:vm-"+strconv.Itoa(r.vmid)+"-disk-1,size=20G", vm.Config["scsi0"])
}

func TestMoveConntrackNeedsBothNodes(t *testing.T) {
	for _, old := range []string{"pve1", "pve2"} {
		r := newMoveRig(t)
		for _, n := range []string{"pve1", "pve2"} {
			r.App.PVE.SetNodeVersion(n, "9.0.3")
		}
		r.App.PVE.SetNodeVersion(old, "8.4.1")
		r.move(t, servers.MoveInput{})
		r.finish(t)
		require.NotContains(t, r.App.PVE.MigrateForm(r.vmid), "with-conntrack-state")
	}
}

func TestMoveOff(t *testing.T) {
	r := newMoveRig(t)
	r.off()
	r.move(t, servers.MoveInput{Running: "live"})
	require.Equal(t, servermove.ModeOff, r.row().Mode)
	r.finish(t)
	r.landed(t, "pve2", "off")
	require.NotContains(t, r.App.PVE.MigrateForm(r.vmid), "online")
	require.Zero(t, r.powerCalls("pve2", "start"))
}

func TestMoveRestart(t *testing.T) {
	for _, fw := range []bool{false, true} {
		t.Run("firewall "+strconv.FormatBool(fw), func(t *testing.T) {
			r := newMoveRig(t)
			if fw {
				r.firewall(t)
				r.move(t, servers.MoveInput{Running: "restart"})
			} else {
				r.restart(t)
			}
			require.Equal(t, servermove.ModeRestart, r.row().Mode)
			seen := map[int]string{}
			servers.SetMoveAfterStep(r.w, func(n int) { seen[n] = string(r.srv().Status) })
			servers.SetSettleWait(t, func(_ context.Context, d time.Duration) error {
				vm, _ := r.App.PVE.VM(r.vmid)
				require.Equal(t, "pve2", vm.Node)
				require.Equal(t, "stopped", vm.Status)
				r.waits = append(r.waits, d)
				return nil
			})
			r.finish(t)
			r.landed(t, "pve2", "running")
			require.Equal(t, map[int]string{servers.MoveShutdown: "off", servers.MoveISOOut: "off", servers.MoveAsked: "off",
				servers.MoveMoved: "off", servers.MoveISOIn: "off", servers.MoveStarted: "starting"}, seen)
			require.Equal(t, 1, r.powerCalls("pve1", "shutdown"))
			require.Equal(t, 1, r.powerCalls("pve2", "start"))
			require.Zero(t, r.powerCalls("pve1", "stop"))
			if fw {
				require.Equal(t, []time.Duration{servers.FirewallSettle}, r.waits)
			} else {
				require.Empty(t, r.waits)
			}
		})
	}
}

// sharedISO puts the server's ISO on storage both nodes see.
func (r *moveRig) sharedISO() {
	for _, n := range []string{"pve1", "pve2"} {
		r.App.PVE.AddStorage(n, "nfs", []string{"iso"}, true)
	}
	r.App.Ent.Location.UpdateOneID(r.Location).SetIsoStorage("nfs").ExecX(context.Background())
	r.iso = "nfs:iso/web.iso"
	r.server(func(u *ent.ServerUpdateOne) { u.SetIsoVolid(r.iso) })
	r.vm("ide2", r.iso+",media=cdrom")
}

func TestMoveSharedISO(t *testing.T) {
	r := newMoveRig(t)
	r.sharedISO()
	uploads := len(r.App.PVE.Uploads())
	r.move(t, servers.MoveInput{})
	r.finish(t)
	r.at(t, "pve2", "running")
	require.Len(t, r.App.PVE.Uploads(), uploads)
	require.Zero(t, countCalls(r.ServerEnv, "PUT /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/config"))
	require.Nil(t, r.row().IsoVolid)
}

func TestMoveRefused(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		in     servers.MoveInput
		set    func(t *testing.T, r *moveRig)
		status int
		code   string
		msg    string
	}{
		{"busy", servers.MoveInput{}, func(t *testing.T, r *moveRig) {
			_, err := actions.Create(ctx, r.App.Ent, r.Project, "reboot_server", []actions.Resource{{ID: r.id, Type: "server"}})
			require.NoError(t, err)
		}, http.StatusConflict, "locked", ""},
		{"blocked", servers.MoveInput{Node: "pve2"}, func(_ *testing.T, r *moveRig) { r.App.PVE.SetHAManaged(r.vmid, true) },
			http.StatusConflict, "move_blocked", "Proxmox HA manages it"},
		{"no room", servers.MoveInput{}, func(_ *testing.T, r *moveRig) {
			r.node("pve2", func(u *ent.NodeUpdate) { u.SetMem(63 << 30) })
		}, http.StatusConflict, "move_blocked", "No node has room"},
		{"unknown node", servers.MoveInput{Node: "pve9"}, nil, http.StatusUnprocessableEntity, "move_target_unavailable", "pve9"},
		{"its own node", servers.MoveInput{Node: "pve1"}, nil, http.StatusUnprocessableEntity, "move_target_unavailable", "already on pve1"},
		{"node without room", servers.MoveInput{Node: "pve2", Override: true}, func(_ *testing.T, r *moveRig) {
			r.node("pve2", func(u *ent.NodeUpdate) { u.SetMem(63 << 30) })
		}, http.StatusUnprocessableEntity, "move_target_unavailable", "not enough memory"},
		{"switched off node", servers.MoveInput{Node: "pve2"}, func(_ *testing.T, r *moveRig) {
			r.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
		}, http.StatusUnprocessableEntity, "move_override_needed", "switched off for new servers"},
		{"restart not chosen", servers.MoveInput{}, func(_ *testing.T, r *moveRig) { r.needsRestart() }, http.StatusConflict, "move_choice_needed", "pve2: different CPU"},
		{"live asked, restart needed", servers.MoveInput{Running: "live"}, func(_ *testing.T, r *moveRig) { r.needsRestart() },
			http.StatusConflict, "move_choice_needed", "pve2: different CPU"},
		{"firewall not chosen", servers.MoveInput{}, func(t *testing.T, r *moveRig) { r.firewall(t) }, http.StatusConflict, "move_choice_needed", "firewall"},
		{"nonsense", servers.MoveInput{Running: "now"}, nil, http.StatusUnprocessableEntity, "invalid_input", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMoveRig(t)
			if tc.set != nil {
				tc.set(t, r)
			}
			_, err := serverService(r.ServerEnv).Move(ctx, r.id, tc.in)
			require.Contains(t, requireAPI(t, err, tc.status, tc.code).Msg, tc.msg)
			require.Zero(t, r.App.Ent.ServerMove.Query().CountX(ctx))
			require.Zero(t, r.App.Ent.AuditEntry.Query().Where(auditentry.EventIn("server.move", "node.move_server")).CountX(ctx))
		})
	}
	r := newMoveRig(t)
	_, err := serverService(r.ServerEnv).Move(ctx, r.id+1000, servers.MoveInput{})
	requireAPI(t, err, http.StatusNotFound, "not_found")
}

func TestMoveChoices(t *testing.T) {
	t.Run("override", func(t *testing.T) {
		r := newMoveRig(t)
		r.node("pve2", func(u *ent.NodeUpdate) { u.SetEnabled(false) })
		r.move(t, servers.MoveInput{Node: "pve2", Override: true})
		require.Equal(t, servermove.ModeLive, r.row().Mode)
	})
	t.Run("firewall, live", func(t *testing.T) {
		r := newMoveRig(t)
		r.firewall(t)
		r.move(t, servers.MoveInput{Running: "live"})
		require.Equal(t, servermove.ModeLive, r.row().Mode)
	})
	for _, in := range []servers.MoveInput{{Running: "restart"}, {Node: "pve2", Running: "restart"}} {
		t.Run("a restart is done although it could move live, node "+in.Node, func(t *testing.T) {
			r := newMoveRig(t)
			r.move(t, in)
			require.Equal(t, servermove.ModeRestart, r.row().Mode)
			r.finish(t)
			r.landed(t, "pve2", "running")
			require.Equal(t, 1, r.powerCalls("pve1", "shutdown"))
			require.Equal(t, 1, r.powerCalls("pve2", "start"))
			require.NotContains(t, r.App.PVE.MigrateForm(r.vmid), "online")
		})
	}
	t.Run("a restart of a server that is off", func(t *testing.T) {
		r := newMoveRig(t)
		r.off()
		r.move(t, servers.MoveInput{Running: "restart"})
		require.Equal(t, servermove.ModeOff, r.row().Mode)
		r.finish(t)
		r.landed(t, "pve2", "off")
		require.Zero(t, r.powerCalls("pve2", "start"))
	})
}

// The server changes between Proxmox's answers and the locks.
func TestMoveChangedDuringCheck(t *testing.T) {
	for name, set := range map[string]func(*ent.ServerUpdateOne){
		"node":  func(u *ent.ServerUpdateOne) { u.SetNode("pve2") },
		"power": func(u *ent.ServerUpdateOne) { u.SetStatus(server.StatusOff) },
		"vmid":  func(u *ent.ServerUpdateOne) { u.SetVmid(999) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			asked, release := r.App.PVE.HangStorages("pve2")
			done := make(chan error, 1)
			go func() {
				_, err := serverService(r.ServerEnv).Move(context.Background(), r.id, servers.MoveInput{})
				done <- err
			}()
			<-asked
			r.server(set)
			release()
			requireAPI(t, <-done, http.StatusConflict, "locked")
		})
	}
}

func TestMoveAudit(t *testing.T) {
	ctx := audit.WithActor(context.Background(), audit.Actor{Kind: audit.KindUser, ID: 7, Name: "jo@example.com"})
	entries := func(r *moveRig, ev audit.Event) []*ent.AuditEntry {
		return r.App.Ent.AuditEntry.Query().Where(auditentry.Event(string(ev))).Order(ent.Asc("id")).AllX(ctx)
	}
	for _, exit := range []string{"", "broken pipe"} {
		r := newMoveRig(t)
		if exit != "" {
			r.App.PVE.FailMigrate(r.vmid, exit)
		}
		a, err := serverService(r.ServerEnv).Move(ctx, r.id, servers.MoveInput{})
		require.NoError(t, err)
		r.act, r.job = a.ID, jobOf(queuedArgs[servers.MoveServerArgs](t, r.ServerEnv, a.ID), 1)
		require.Len(t, entries(r, audit.ServerMove), 1)
		r.finish(t)

		end, code := auditentry.OutcomeSucceeded, (*string)(nil)
		if exit != "" {
			end, code = auditentry.OutcomeFailed, new(actions.CodeMoveFailed)
		}
		member, panel := entries(r, audit.ServerMove), entries(r, audit.NodeMoveServer)
		require.Len(t, member, 2)
		require.Len(t, panel, 2)
		for i, want := range []auditentry.Outcome{auditentry.OutcomeStarted, end} {
			for _, e := range []*ent.AuditEntry{member[i], panel[i]} {
				require.Equal(t, want, e.Outcome)
				require.Equal(t, "jo@example.com", e.ActorName)
				require.True(t, e.PanelAdmin)
				require.Equal(t, []audit.Resource{{Type: "server", ID: r.id, Name: "web"}}, e.Resources)
				require.Equal(t, a.ID, *e.ActionID)
			}
			require.Equal(t, r.Project, *member[i].ProjectID)
			require.Empty(t, member[i].Changes)
			require.Nil(t, panel[i].ProjectID)
			require.Equal(t, audit.Diff("node", "pve1", "pve2"), panel[i].Changes)
		}
		require.Equal(t, code, member[1].ErrorCode)
		require.Equal(t, code, panel[1].ErrorCode)
	}
}

func TestMoveResumesAfterEachStep(t *testing.T) {
	setups := map[string]func(t *testing.T, r *moveRig){
		"live":    func(t *testing.T, r *moveRig) { r.move(t, servers.MoveInput{}) },
		"restart": func(t *testing.T, r *moveRig) { r.restart(t) },
	}
	crashes := map[string]func(r *moveRig, crash func()){
		// Reserved is saved by the request; the run after it dies before doing anything.
		"reserved":           func(_ *moveRig, crash func()) { crash() },
		"iso out, not saved": func(r *moveRig, crash func()) { servers.SetMoveAfterISO(r.w, crash) },
		// Killed outright: a panel that is only stopping still saves the answer.
		"answered, not saved": func(r *moveRig, crash func()) {
			servers.SetMoveAfterPost(r.w, func() { crash(); panic("killed") })
		},
	}
	for n, name := range map[int]string{servers.MoveShutdown: "shutdown", servers.MoveISOOut: "iso_out", servers.MoveAsked: "asked",
		servers.MoveMoved: "moved", servers.MoveISOIn: "iso_in", servers.MoveStarted: "started"} {
		crashes[name] = func(r *moveRig, crash func()) {
			servers.SetMoveAfterStep(r.w, func(s int) {
				if s == n {
					crash()
				}
			})
		}
	}
	for mode, setup := range setups {
		for name, arm := range crashes {
			t.Run(mode+"/"+name, func(t *testing.T) {
				r := newMoveRig(t)
				setup(t, r)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				arm(r, cancel)
				for range 20 {
					if ctx.Err() != nil && name != "reserved" {
						break
					}
					require.Error(t, func() (err error) {
						defer func() {
							if recover() != nil {
								err = errors.New("killed")
							}
						}()
						return r.w.Work(ctx, r.job)
					}())
					if name == "reserved" {
						break
					}
				}
				require.Error(t, ctx.Err(), "the hook ran")
				require.Nil(t, r.row().FinishedAt)
				// A new panel.
				r.w = servers.NewMoveServerWorker(r.o)
				r.finish(t)
				r.landed(t, "pve2", "running")
				require.Equal(t, 1, r.migrations())
				if mode == "restart" {
					require.Equal(t, 1, r.powerCalls("pve1", "shutdown"))
					require.Equal(t, 1, r.powerCalls("pve2", "start"))
				}
			})
		}
	}
}

// The panel stopped before the request went out: it is sent once it surely isn't under way.
func TestMoveResumesBeforeAsking(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	ctx, cancel := context.WithCancel(context.Background())
	servers.SetMoveAfterAsked(r.w, cancel)
	require.Error(t, r.w.Work(ctx, r.job))
	require.Zero(t, r.migrations())
	require.NotNil(t, r.row().AskedAt)

	r.w = servers.NewMoveServerWorker(r.o)
	require.Equal(t, 5*time.Second, r.step(t))
	require.Zero(t, r.migrations(), "too soon")
	r.row().Update().SetAskedAt(time.Now().Add(-35 * time.Second)).ExecX(context.Background())
	require.Equal(t, 5*time.Second, r.step(t))
	require.Zero(t, r.migrations(), "the request itself may take 30 seconds")
	r.row().Update().SetAskedAt(time.Now().Add(-time.Minute)).ExecX(context.Background())
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Equal(t, 1, r.migrations())
}

func TestMoveLostReply(t *testing.T) {
	for _, held := range []bool{true, false} {
		t.Run("still running "+strconv.FormatBool(held), func(t *testing.T) {
			r := newMoveRig(t)
			if held {
				r.App.PVE.HoldTasks("qmigrate")
			}
			r.App.PVE.DropMigrateReply(r.vmid)
			r.move(t, servers.MoveInput{})
			require.Equal(t, 5*time.Second, r.step(t))
			require.Nil(t, r.row().Upid)
			if held {
				require.Equal(t, 2*time.Second, r.step(t))
				require.NotNil(t, r.row().Upid)
				r.App.PVE.ReleaseTasks("qmigrate")
			}
			r.finish(t)
			r.landed(t, "pve2", "running")
			require.Equal(t, 1, r.migrations())
		})
	}
}

func TestMovePolls(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	for range 3 {
		require.Equal(t, 2*time.Second, r.step(t))
	}
	r.row().Update().SetAskedAt(time.Now().Add(-2 * time.Minute)).ExecX(context.Background())
	require.Equal(t, 10*time.Second, r.step(t))
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve2", "running")
}

func TestMoveOutlivesAnOutage(t *testing.T) {
	r := newMoveRig(t)
	var logs bytes.Buffer
	r.o.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	r.w = servers.NewMoveServerWorker(r.o)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.SetDown(true)
	r.job.Attempt = 5
	for range 200 {
		require.Equal(t, 5*time.Second, r.step(t))
	}
	require.Equal(t, 1, strings.Count(logs.String(), "level=WARN"), logs.String())
	require.Contains(t, r.row().Note, "proxmox down")
	a, err := actions.GetAny(context.Background(), r.App.Ent, r.act)
	require.NoError(t, err)
	require.Equal(t, actions.StatusRunning, a.Status)
	r.App.PVE.SetDown(false)
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Empty(t, r.row().Note)
}

// Proxmox goes away while the server is already shut down: it must not be left off.
func TestMoveOutageAfterShutdown(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	servers.SetMoveAfterStep(r.w, func(n int) {
		if n == servers.MoveShutdown {
			r.App.PVE.SetDown(true)
		}
	})
	for r.job.Attempt = 1; r.job.Attempt < servers.MaxAttempts; r.job.Attempt++ {
		require.Error(t, r.w.Work(context.Background(), r.job))
	}
	for range 5 {
		require.Equal(t, 5*time.Second, r.step(t))
	}
	r.App.PVE.SetDown(false)
	r.finish(t)
	r.stayed(t, "running", "proxmox down")
	require.Zero(t, r.migrations())
}

func TestMoveOutageBeforeAnything(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.App.PVE.SetDown(true)
	r.job.Attempt = servers.MaxAttempts
	r.finish(t)
	r.App.PVE.SetDown(false)
	r.stayed(t, "running", "proxmox down")
}

func TestMoveRefusedByProxmox(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.App.PVE.SetPermissions("/vms/"+strconv.Itoa(r.vmid), map[string]int{"VM.Audit": 1})
	r.finish(t)
	r.stayed(t, "running", "VM.Migrate")
	require.Equal(t, 1, r.migrations())
}

func TestMoveFailsInProxmox(t *testing.T) {
	t.Run("live", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "storage migration failed")
		r.move(t, servers.MoveInput{})
		r.finish(t)
		r.stayed(t, "running", "storage migration failed")
		require.Zero(t, r.powerCalls("pve1", "start"))
		require.NotContains(t, r.row().Note, "may be left")
	})
	t.Run("restart", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "storage migration failed")
		r.restart(t)
		r.finish(t)
		r.stayed(t, "running", "storage migration failed")
		require.Equal(t, 1, r.powerCalls("pve1", "start"))
	})
	t.Run("disk left behind", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.alloc(t, "pve2")
		r.App.PVE.ReleaseTasks("qmigrate")
		r.finish(t)
		r.stayed(t, "running", "copy failed", "pve2", "local-lvm:vm-"+strconv.Itoa(r.vmid)+"-disk-0")
	})
}

// A panel that dies while undoing goes on undoing, and doesn't ask again.
func TestMoveUndoResumes(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.step(t)
	r.App.PVE.FailNext("GET /nodes/pve1/tasks", http.StatusServiceUnavailable)
	require.Equal(t, 5*time.Second, r.step(t))
	require.Contains(t, r.row().Failure, "copy failed")
	r.w = servers.NewMoveServerWorker(r.o)
	r.finish(t)
	r.stayed(t, "running", "copy failed")
	require.Equal(t, 1, r.migrations())
}

func TestMoveTaskFailedButLanded(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.App.PVE.FailMigrate(r.vmid, "cleanup failed")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.MoveVM(r.vmid, "pve2")
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Contains(t, r.row().Note, "cleanup failed")
}

func TestMoveToThirdNode(t *testing.T) {
	r := newMoveRig(t)
	r.addPVE3()
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{Node: "pve2"})
	r.step(t)
	r.App.PVE.FailMigrate(r.vmid, "aborted")
	r.App.PVE.ReleaseTasks("qmigrate")
	r.App.PVE.MoveVM(r.vmid, "pve3")
	r.finish(t)
	r.landed(t, "pve3", "running")
	require.Contains(t, r.row().Note, "pve3")
}

// An admin moved it in Proxmox before the job got to it.
func TestMoveAlreadyGone(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.App.PVE.MoveVM(r.vmid, "pve2")
	r.finish(t)
	require.Equal(t, actions.StatusSuccess, r.result(t).Status)
	r.at(t, "pve2", "running")
	require.Zero(t, r.migrations())
}

func TestMoveWaitsForALock(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.vm("lock", "backup")
	for range 8 {
		require.Equal(t, 10*time.Second, r.step(t))
	}
	require.Contains(t, r.row().Note, "backup")
	require.Zero(t, r.migrations())
	r.vm("lock", "")
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Empty(t, r.row().Note)
}

func TestMoveNodeForgotTheTask(t *testing.T) {
	setup := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.App.PVE.ForgetTasks()
		return r
	}
	t.Run("landed", func(t *testing.T) {
		r := setup(t)
		r.vm("lock", "")
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.finish(t)
		r.landed(t, "pve2", "running")
	})
	t.Run("stayed", func(t *testing.T) {
		r := setup(t)
		r.vm("lock", "")
		r.finish(t)
		r.stayed(t, "running")
		require.Equal(t, 1, r.migrations())
	})
	t.Run("stayed locked", func(t *testing.T) {
		r := setup(t)
		r.finish(t)
		r.failed(t, actions.CodeMoveFailed, "qm unlock "+strconv.Itoa(r.vmid))
		require.True(t, r.row().IsoPending)
	})
}

func TestMoveSourceOffline(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.ForgetTasks()
	r.App.PVE.SetNodeOffline("pve1", true)
	for range 20 {
		require.Equal(t, 5*time.Second, r.step(t))
	}
	r.App.PVE.SetNodeOffline("pve1", false)
	r.vm("lock", "")
	r.finish(t)
	r.stayed(t, "running")
}

// The source can't answer any more, but the VM is known to be on the target.
func TestMoveSourceDiesAfterLanding(t *testing.T) {
	setup := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.App.PVE.HoldTasks("qmigrate")
		r.move(t, servers.MoveInput{})
		return r
	}
	t.Run("asked", func(t *testing.T) {
		r := setup(t)
		r.step(t)
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.App.PVE.FailNext("/status", http.StatusServiceUnavailable)
		require.Equal(t, 5*time.Second, r.step(t), "Proxmox still has it locked")
		r.vm("lock", "")
		r.App.PVE.FailNext("/status", http.StatusServiceUnavailable)
		require.Zero(t, r.step(t))
		r.landed(t, "pve2", "running")
	})
	t.Run("no answer", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.DropMigrateReply(r.vmid)
		r.step(t)
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.vm("lock", "")
		r.App.PVE.FailNext("GET /nodes/pve1/tasks", http.StatusServiceUnavailable)
		require.Zero(t, r.step(t))
		r.landed(t, "pve2", "running")
	})
}

func TestMoveBrieflyUnlisted(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.HideVM(r.vmid, true)
	r.App.PVE.ReleaseTasks("qmigrate")
	require.Equal(t, 5*time.Second, r.step(t), "its config is there, so it isn't missing")
	r.App.PVE.HideVM(r.vmid, false)
	r.finish(t)
	r.landed(t, "pve2", "running")
}

func TestMoveVMDeleted(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.DeleteVM(r.vmid)
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.failed(t, actions.CodeServerMissing)
	require.Equal(t, server.StatusMissing, r.srv().Status)
	require.NotNil(t, r.row().FinishedAt)
	require.True(t, r.row().IsoPending, "its drive is still empty should it come back")
}

func TestMoveKilledCopy(t *testing.T) {
	r := newMoveRig(t)
	r.alloc(t, "pve2") // was there before
	r.App.PVE.KillMigrate(r.vmid)
	r.move(t, servers.MoveInput{})
	r.finish(t)
	vmid := strconv.Itoa(r.vmid)
	r.failed(t, actions.CodeMoveFailed, "locked", "qm unlock "+vmid, "pve2", "local-lvm:vm-"+vmid+"-disk-1", "stopped and started", "next live move",
		"A leftover copy of the VM may still be running on pve2. Before you stop it, check that no migration of the VM runs.")
	require.NotContains(t, r.row().Note, "disk-0")
	require.True(t, r.row().IsoPending)
	vm, _ := r.App.PVE.VM(r.vmid)
	require.Equal(t, "pve1", vm.Node)
	require.Equal(t, "running", vm.Status)
	require.Equal(t, "migrate", vm.Config["lock"], "never unlocked")
	row := r.srv()
	require.Equal(t, "pve1", row.Node)
	require.Equal(t, server.StatusRunning, row.Status)
	require.True(t, r.hasISO(t, "pve1"))

	// The repair, once an admin unlocked it.
	r.vm("lock", "")
	require.NoError(t, servers.PlaceISO(context.Background(), r.o, r.pc, r.id, r.row().Source))
	r.at(t, "pve1", "running")
	require.True(t, r.hasISO(t, "pve1"))
}

func TestMoveKilledRestart(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.KillMigrate(r.vmid)
	r.restart(t)
	r.finish(t)
	r.failed(t, actions.CodeMoveFailedOff, "qm unlock", "is off")
	require.NotContains(t, r.row().Note, "still be running", "a copy of a VM that is off runs nothing")
	require.Equal(t, server.StatusOff, r.srv().Status)
	require.Zero(t, r.powerCalls("pve1", "start"))
}

// With shared disks nothing is copied, but the target's process is there all the same.
func TestMoveKilledSharedDisk(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.row().Update().SetDiskStorage("").ExecX(context.Background())
	r.App.PVE.ForgetTasks()
	r.finish(t)
	r.failed(t, actions.CodeMoveFailed, "qm unlock", "may still be running on pve2")
	require.NotContains(t, r.row().Note, "disk")
}

func TestMoveISONotWritten(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.step(t)
	for range 3 {
		r.App.PVE.FailNext("/nodes/pve2/storage/local/upload", http.StatusInternalServerError)
	}
	r.finish(t)
	require.Equal(t, actions.StatusSuccess, r.result(t).Status)
	m := r.row()
	require.True(t, m.IsoPending)
	require.Contains(t, m.Note, "ISO")
	require.Equal(t, "pve2", r.srv().Node)
	require.Equal(t, server.StatusRunning, r.srv().Status)

	require.NoError(t, servers.PlaceISO(context.Background(), r.o, r.pc, r.id, m.Source))
	r.at(t, "pve2", "running")
	require.False(t, r.hasISO(t, "pve1"))
}

func TestMoveISORetried(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.FailNext("/nodes/pve2/storage/local/upload", http.StatusServiceUnavailable)
	require.Equal(t, 5*time.Second, r.step(t))
	r.finish(t)
	r.landed(t, "pve2", "running")
}

func TestMoveDriveHeldBack(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldConfig(r.vmid, "ide2")
	r.move(t, servers.MoveInput{})
	r.finish(t)
	r.stayed(t, "running", "CD drive")
	require.Zero(t, r.migrations())
	items, err := r.pc.Pending(context.Background(), "pve1", r.vmid)
	require.NoError(t, err)
	for _, i := range items {
		require.Empty(t, i.Pending, i.Key)
	}
}

func TestMoveWontStart(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	r.step(t)
	for range 3 {
		r.App.PVE.FailNext("/nodes/pve2/qemu/"+strconv.Itoa(r.vmid)+"/status/start", http.StatusInternalServerError)
	}
	r.finish(t)
	r.at(t, "pve2", "off")
	r.failed(t, actions.CodeMoveNotStarted, "injected failure")
}

func TestMoveGuestIgnoresShutdown(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
	r.restart(t)
	r.finish(t)
	r.stayed(t, "running", "did not shut down within")
	require.Zero(t, r.migrations())
	require.Zero(t, r.powerCalls("pve1", "stop"))
	require.Zero(t, countCalls(r.ServerEnv, "PUT /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/config"), "ISO untouched")
}

func TestMoveGuestShutsDownLate(t *testing.T) {
	r := newMoveRig(t)
	r.o.ShutdownGrace = 10 * time.Second
	r.w = servers.NewMoveServerWorker(r.o)
	r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
	r.restart(t)
	done := make(chan struct{})
	go func() { defer close(done); r.finish(t) }()
	require.Eventually(t, func() bool { return r.row().Failure != "" && r.srv().Status == server.StatusRunning }, 10*time.Second, 5*time.Millisecond)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	<-done
	r.stayed(t, "running", "did not shut down within")
	require.Equal(t, 1, r.powerCalls("pve1", "start"))
}

func TestMoveGuestPowersItselfOff(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve2", "off")
	require.Zero(t, r.powerCalls("pve2", "start"))
}

// Somebody starts it in Proxmox after Nebla shut it down.
func TestMoveStartedMeanwhile(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	servers.SetMoveAfterStep(r.w, func(n int) {
		if n == servers.MoveISOOut {
			r.App.PVE.SetVMStatus(r.vmid, "running")
		}
	})
	r.finish(t)
	r.stayed(t, "running", "started in Proxmox")
	require.Zero(t, r.migrations())
}

func TestMoveHoldsOffISOSyncs(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	r.step(t)
	_, err := servers.SyncISO(context.Background(), r.o, r.id, true)
	require.ErrorContains(t, err, "seed iso")
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	changed, err := servers.SyncISO(context.Background(), r.o, r.id, true)
	require.NoError(t, err)
	require.True(t, changed)
}

func TestMoveSharesThePowerLock(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	_, release, err := servers.LockInstalledBoot(context.Background(), r.App.SQL, r.App.Ent, r.id)
	require.NoError(t, err)
	require.Equal(t, 3*time.Second, r.step(t))
	release()
	r.finish(t)
}

// The node's measured memory is read once a minute, so what just landed is added to it.
func TestMoveTargetNeverLooksEmptier(t *testing.T) {
	r := newMoveRig(t)
	mem := func(name string) int64 {
		return r.App.Ent.Node.Query().Where(node.Name(name)).OnlyX(context.Background()).Mem
	}
	free := func() int64 {
		l := nodeLoads(t, r.ServerEnv, nil)["pve2"]
		return l.MaxMem - l.Mem - l.Reserved
	}
	src, before := mem("pve1"), free()
	r.move(t, servers.MoveInput{})
	want := before - 2<<30
	require.Equal(t, want, free())
	r.finish(t)
	require.Equal(t, want, free())
	require.Equal(t, src, mem("pve1"))
}

// The whole thing through River, with its own snoozes.
func TestMoveThroughRiver(t *testing.T) {
	r := newMoveRig(t)
	r.move(t, servers.MoveInput{})
	res, err := testutil.WorkJob(t, r.App.Pool, r.w, r.job.Args)
	require.NoError(t, err)
	require.Equal(t, river.EventKindJobSnoozed, res.EventKind)
}

// The reconciler ended the action of a job it took for lost, then the job ran after all.
func TestMoveActionAlreadyEnded(t *testing.T) {
	ctx := context.Background()
	for _, asked := range []bool{false, true} {
		t.Run("asked "+strconv.FormatBool(asked), func(t *testing.T) {
			r := newMoveRig(t)
			r.App.PVE.HoldTasks("qmigrate")
			r.move(t, servers.MoveInput{})
			if asked {
				r.step(t)
			}
			require.NoError(t, actions.Fail(ctx, r.App.Ent, r.act, actions.CodeOrphaned, "lost"))
			r.App.PVE.ReleaseTasks("qmigrate")
			r.finish(t)
			if asked {
				r.at(t, "pve2", "running")
				require.Equal(t, 1, r.migrations())
			} else {
				r.at(t, "pve1", "running")
				require.Zero(t, r.migrations())
			}
			require.Equal(t, actions.CodeOrphaned, r.result(t).Error.Code)
		})
	}
}

// Rescue owns the server's boot, whoever let it in during the move.
func TestMoveNeverStartsDuringRescue(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	servers.SetMoveAfterStep(r.w, func(n int) {
		if n == servers.MoveISOIn {
			r.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("active") })
		}
	})
	r.step(t)
	for range 3 {
		require.Equal(t, 5*time.Second, r.step(t))
	}
	require.Zero(t, r.powerCalls("pve2", "start"))
	r.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("inactive") })
	r.finish(t)
	r.landed(t, "pve2", "running")
}

// A panel that is stopping still saves which task Proxmox answered with.
func TestMoveSavesTheAnswerWhileStopping(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.HoldTasks("qmigrate")
	r.move(t, servers.MoveInput{})
	ctx, cancel := context.WithCancel(context.Background())
	servers.SetMoveAfterPost(r.w, cancel)
	require.Error(t, r.w.Work(ctx, r.job))
	require.NotNil(t, r.row().Upid)
	require.Equal(t, servers.MoveAsked, r.row().Step)
	r.w = servers.NewMoveServerWorker(r.o)
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve2", "running")
	require.Equal(t, 1, r.migrations())
}

// watching runs the job of a move whose guest ignored the shutdown until it is watched for a late one.
func (r *moveRig) watching(t *testing.T, ctx context.Context) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- r.w.Work(ctx, r.job) }()
	require.Eventually(t, func() bool { return r.row().Failure != "" && r.srv().Status == server.StatusRunning }, 10*time.Second, 5*time.Millisecond)
	return done
}

func TestMoveLateShutdownAfterInterruption(t *testing.T) {
	for name, interrupt := range map[string]func(r *moveRig, stop func()){
		"panel restart": func(_ *moveRig, stop func()) { stop() },
		"failed read":   func(r *moveRig, _ func()) { r.App.PVE.FailNext("/status/current", http.StatusServiceUnavailable) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			r.o.ShutdownGrace = 20 * time.Second
			r.w = servers.NewMoveServerWorker(r.o)
			r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
			r.restart(t)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			done := r.watching(t, ctx)
			interrupt(r, stop)
			require.Error(t, <-done)
			require.Nil(t, r.row().FinishedAt)

			r.w = servers.NewMoveServerWorker(r.o)
			done = r.watching(t, context.Background())
			select {
			case err := <-done:
				t.Fatalf("the watch ended early: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			r.App.PVE.SetVMStatus(r.vmid, "stopped")
			require.NoError(t, <-done)
			r.stayed(t, "running", "did not shut down within")
			require.Equal(t, 1, r.powerCalls("pve1", "start"))
		})
	}
}

// An admin moves it in Proxmox while its guest still hasn't obeyed the shutdown.
func TestMoveLateShutdownOnAnotherNode(t *testing.T) {
	r := newMoveRig(t)
	r.o.ShutdownTimeout, r.o.ShutdownGrace = 10*time.Second, 10*time.Second
	r.w = servers.NewMoveServerWorker(r.o)
	r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
	r.restart(t)
	done := make(chan struct{})
	go func() { defer close(done); r.finish(t) }()
	require.Eventually(t, func() bool { return r.powerCalls("pve1", "shutdown") == 1 }, 10*time.Second, 5*time.Millisecond)
	r.App.PVE.MoveVM(r.vmid, "pve2")
	require.Eventually(t, func() bool { return r.row().Step >= servers.MoveISOIn && r.srv().Status == server.StatusRunning },
		10*time.Second, 5*time.Millisecond)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	<-done
	r.at(t, "pve2", "running")
	require.Equal(t, actions.StatusSuccess, r.result(t).Status)
	require.Equal(t, 1, r.powerCalls("pve2", "start"))
}

// Only a server that Nebla shut down is started again.
func TestMoveLeavesAServerOffThatItsOwnerSwitchedOff(t *testing.T) {
	setup := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.restart(t)
		return r
	}
	starts := func(r *moveRig) int { return r.powerCalls("pve1", "start") + r.powerCalls("pve2", "start") }
	t.Run("before the first look", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.finish(t)
		r.landed(t, "pve2", "off")
		require.Zero(t, r.powerCalls("pve1", "shutdown")+starts(r))
	})
	t.Run("the move fails", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.finish(t)
		r.stayed(t, "off", "copy failed")
		require.Zero(t, starts(r))
	})
	t.Run("while Proxmox is unreachable", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.SetDown(true)
		for r.job.Attempt = 1; r.job.Attempt < servers.MaxAttempts; r.job.Attempt++ {
			require.Error(t, r.w.Work(context.Background(), r.job))
		}
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		require.Equal(t, 5*time.Second, r.step(t))
		r.App.PVE.SetDown(false)
		r.finish(t)
		r.stayed(t, "off", "proxmox down")
		require.Zero(t, starts(r))
	})
	t.Run("the action ended early", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		require.NoError(t, actions.Fail(context.Background(), r.App.Ent, r.act, actions.CodeOrphaned, "lost"))
		r.finish(t)
		r.at(t, "pve1", "off")
		require.Zero(t, starts(r))
	})
	t.Run("moved in Proxmox", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.finish(t)
		r.at(t, "pve2", "off")
		require.Equal(t, actions.StatusSuccess, r.result(t).Status)
		require.Zero(t, starts(r))
	})
}

func TestMoveWontStartOnItsSourceAgain(t *testing.T) {
	r := newMoveRig(t)
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.restart(t)
	for range 3 {
		r.App.PVE.FailNext("/nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/status/start", http.StatusInternalServerError)
	}
	r.finish(t)
	r.at(t, "pve1", "off")
	r.failed(t, actions.CodeMoveFailedOff, "copy failed", "couldn't be started")
}

// An admin moves the server on as soon as it landed: that lock isn't an abandoned one.
func TestMoveWaitsForAnOnwardMigration(t *testing.T) {
	r := newMoveRig(t)
	r.addPVE3()
	r.move(t, servers.MoveInput{Node: "pve2"})
	r.step(t)
	vm, _ := r.App.PVE.VM(r.vmid)
	require.Equal(t, "pve2", vm.Node)
	r.App.PVE.HoldTasks("qmigrate")
	_, err := r.pc.Migrate(context.Background(), "pve2", r.vmid, pve.MigrateParams{Target: "pve3", Online: true, TargetStorage: "local-lvm"})
	require.NoError(t, err)
	for range 3 {
		require.Equal(t, 2*time.Second, r.step(t))
		require.NotContains(t, r.row().Note, "unlock")
	}
	r.App.PVE.ReleaseTasks("qmigrate")
	r.finish(t)
	r.landed(t, "pve3", "running")
	require.NotContains(t, r.row().Note, "unlock")
}

// lockedAt shuts the server down for a move, then has something else lock its VM just before the start on node.
func lockedAt(t *testing.T, node string) *moveRig {
	r := newMoveRig(t)
	if node == "pve2" {
		r.restart(t)
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n == servers.MoveISOIn {
				r.vm("lock", "backup")
			}
		})
		r.step(t)
		return r
	}
	// With its ISO in place, starting it is all that is left to undo.
	r.sharedISO()
	r.App.PVE.FailMigrate(r.vmid, "copy failed")
	r.restart(t)
	r.step(t)
	r.vm("lock", "backup")
	return r
}

func TestMoveStartWaitsForALock(t *testing.T) {
	for _, node := range []string{"pve1", "pve2"} {
		t.Run(node, func(t *testing.T) {
			r := lockedAt(t, node)
			for range 5 {
				require.Equal(t, 10*time.Second, r.step(t))
			}
			require.Contains(t, r.row().Note, "backup")
			require.Equal(t, server.StatusOff, r.srv().Status)
			require.LessOrEqual(t, r.powerCalls(node, "start"), 1, "waiting doesn't use up tries")
			since := r.row().LockWaitSince
			require.NotNil(t, since)

			r.w = servers.NewMoveServerWorker(r.o)
			require.Equal(t, 10*time.Second, r.step(t))
			require.Equal(t, since, r.row().LockWaitSince, "a panel restart doesn't start the wait over")

			r.vm("lock", "")
			r.finish(t)
			r.at(t, node, "running")
			if node == "pve1" {
				r.failed(t, actions.CodeMoveFailed, "copy failed")
			} else {
				require.Equal(t, actions.StatusSuccess, r.result(t).Status)
			}
			require.NotContains(t, r.row().Note, "backup")
		})
	}
}

func TestMoveLockNeverClears(t *testing.T) {
	expire := func(t *testing.T, r *moveRig) {
		t.Helper()
		require.NotNil(t, r.row().LockWaitSince)
		r.row().Update().SetLockWaitSince(time.Now().Add(-31 * time.Minute)).ExecX(context.Background())
	}
	for node, code := range map[string]string{"pve1": actions.CodeMoveFailedOff, "pve2": actions.CodeMoveNotStarted} {
		t.Run(node, func(t *testing.T) {
			r := lockedAt(t, node)
			r.step(t)
			expire(t, r)
			require.Zero(t, r.step(t))
			r.at(t, node, "off")
			r.failed(t, code, "backup")
			vm, _ := r.App.PVE.VM(r.vmid)
			require.Equal(t, "backup", vm.Config["lock"])
		})
	}
	t.Run("live, before its ISO is written", func(t *testing.T) {
		r := newMoveRig(t)
		r.move(t, servers.MoveInput{})
		r.step(t)
		r.vm("lock", "backup")
		require.Equal(t, 10*time.Second, r.step(t))
		r.lockWaited(4 * time.Minute)
		require.Equal(t, 10*time.Second, r.step(t))
		r.lockWaited(6 * time.Minute)
		require.Zero(t, r.step(t), "its owner can't do anything with it until then")
		require.Equal(t, actions.StatusSuccess, r.result(t).Status)
		require.True(t, r.row().IsoPending)
		require.Contains(t, r.row().Note, "backup")
		require.Equal(t, server.StatusRunning, r.srv().Status)
	})
	t.Run("undo, before its ISO is attached", func(t *testing.T) {
		r := newMoveRig(t)
		r.App.PVE.FailMigrate(r.vmid, "copy failed")
		r.restart(t)
		r.step(t)
		r.vm("lock", "snapshot")
		require.Equal(t, 10*time.Second, r.step(t))
		expire(t, r)
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveFailedOff, "copy failed", "snapshot")
		require.True(t, r.row().IsoPending)
		require.NotContains(t, r.row().Note, "qm unlock")
	})
}

func TestMoveShutdownRefused(t *testing.T) {
	t.Run("nothing to watch", func(t *testing.T) {
		r := newMoveRig(t)
		r.o.ShutdownGrace = 5 * time.Second
		r.w = servers.NewMoveServerWorker(r.o)
		r.restart(t)
		r.App.PVE.RefuseShutdown(r.vmid, func() {})
		began := time.Now()
		r.finish(t)
		require.Less(t, time.Since(began), 4*time.Second)
		r.stayed(t, "running", "VM.PowerMgmt")
	})
	t.Run("then its owner switches it off", func(t *testing.T) {
		r := newMoveRig(t)
		r.restart(t)
		r.App.PVE.RefuseShutdown(r.vmid, func() { r.App.PVE.SetDown(true) })
		require.Equal(t, 5*time.Second, r.step(t))
		require.Nil(t, r.row().ShutdownSentAt)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.SetDown(false)
		r.finish(t)
		r.stayed(t, "off", "VM.PowerMgmt")
		require.Zero(t, r.powerCalls("pve1", "start"))
	})
	t.Run("after one that may have been accepted", func(t *testing.T) {
		r := newMoveRig(t)
		r.restart(t)
		r.App.PVE.FailNext("/status/shutdown", http.StatusServiceUnavailable)
		require.Error(t, r.w.Work(context.Background(), r.job))
		require.NotNil(t, r.row().ShutdownSentAt)
		r.App.PVE.RefuseShutdown(r.vmid, func() { r.App.PVE.SetDown(true) })
		r.job.Attempt = 2
		require.Equal(t, 5*time.Second, r.step(t))
		require.NotNil(t, r.row().ShutdownSentAt)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.SetDown(false)
		r.finish(t)
		r.stayed(t, "running", "VM.PowerMgmt")
		require.Equal(t, 1, r.powerCalls("pve1", "start"))
	})
}

// startedDuringBackup checks a server that was started while a backup of it still runs, and stays up after it.
func (r *moveRig) startedDuringBackup(t *testing.T, node string) {
	t.Helper()
	vm, _ := r.App.PVE.VM(r.vmid)
	require.Equal(t, "running", vm.Status)
	require.Equal(t, "backup", vm.Config["lock"])
	require.Equal(t, 1, r.powerCalls(node, "start"))
}

// Proxmox runs a stopped VM without its guest while it backs it up. It can be started then, and stays up.
func TestMoveStartsDuringABackup(t *testing.T) {
	for _, node := range []string{"pve1", "pve2"} {
		t.Run(node, func(t *testing.T) {
			r := lockedAt(t, node)
			r.vm("lock", "")
			if node == "pve2" {
				servers.SetMoveAfterStep(r.w, func(n int) {
					if n == servers.MoveISOIn {
						r.App.PVE.BeginBackup(r.vmid)
					}
				})
			} else {
				r.App.PVE.BeginBackup(r.vmid)
			}
			require.Zero(t, r.step(t), "nothing left to wait for")
			r.startedDuringBackup(t, node)
			r.App.PVE.EndBackup(r.vmid)
			r.at(t, node, "running")
		})
		t.Run(node+", its ISO is out", func(t *testing.T) {
			r := newMoveRig(t)
			if node == "pve1" {
				r.App.PVE.FailMigrate(r.vmid, "copy failed")
			}
			r.restart(t)
			r.step(t)
			r.App.PVE.BeginBackup(r.vmid)
			for range 3 {
				require.Equal(t, 10*time.Second, r.step(t))
				r.startedDuringBackup(t, node)
				require.Equal(t, server.StatusRunning, r.srv().Status)
			}
			r.App.PVE.EndBackup(r.vmid)
			r.finish(t)
			if node == "pve1" {
				r.stayed(t, "running", "copy failed")
			} else {
				r.landed(t, node, "running")
			}
		})
	}
	t.Run("its owner switches it off again", func(t *testing.T) {
		r := newMoveRig(t)
		r.restart(t)
		r.step(t)
		r.App.PVE.BeginBackup(r.vmid)
		r.step(t)
		r.startedDuringBackup(t, "pve2")
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.EndBackup(r.vmid)
		r.finish(t)
		r.landed(t, "pve2", "off")
		require.Equal(t, 1, r.powerCalls("pve2", "start"))
	})
	t.Run("the guest had obeyed late", func(t *testing.T) {
		r := newMoveRig(t)
		r.o.ShutdownGrace = 20 * time.Second
		r.w = servers.NewMoveServerWorker(r.o)
		r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
		r.restart(t)
		done := r.watching(t, context.Background())
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		r.App.PVE.BeginBackup(r.vmid)
		require.NoError(t, <-done)
		r.App.PVE.EndBackup(r.vmid)
		r.stayed(t, "running", "did not shut down within")
	})
	t.Run("a server that is up needs no wait", func(t *testing.T) {
		r := newMoveRig(t)
		r.sharedISO()
		r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
		r.restart(t)
		done := r.watching(t, context.Background())
		r.App.PVE.BeginBackup(r.vmid)
		require.NoError(t, <-done)
		r.at(t, "pve1", "running")
		r.failed(t, actions.CodeMoveFailed, "did not shut down within")
	})
	t.Run("but it won't start", func(t *testing.T) {
		r := newMoveRig(t)
		r.restart(t)
		r.step(t)
		r.App.PVE.BeginBackup(r.vmid)
		for range 3 {
			r.App.PVE.FailNext("/nodes/pve2/qemu/"+strconv.Itoa(r.vmid)+"/status/start", http.StatusInternalServerError)
		}
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveNotStarted, "injected failure")
		require.Equal(t, server.StatusOff, r.srv().Status)
		require.True(t, r.row().IsoPending)
	})
}

// An off server that is backed up isn't asked to shut down, and isn't started after.
func TestMoveSendsNoShutdownDuringABackupOfAnOffServer(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	r.App.PVE.BeginBackup(r.vmid)
	require.Equal(t, 10*time.Second, r.step(t))
	require.Nil(t, r.row().LockWaitSince, "it waits as for a running action")
	// Between reading its lock and its power state.
	r.vm("lock", "")
	require.NotZero(t, r.step(t))
	require.Zero(t, r.migrations(), "Proxmox takes it for a running one")
	r.App.PVE.EndBackup(r.vmid)
	r.finish(t)
	r.landed(t, "pve2", "off")
	require.Zero(t, r.powerCalls("pve1", "shutdown")+r.powerCalls("pve2", "start"))
	require.Equal(t, server.StatusOff, r.srv().Status)
}

// Nebla shut the server down and then finds a lock before Proxmox was asked, or before it can be asked again.
func TestMoveGivesUpOnALockWhileOff(t *testing.T) {
	for _, asked := range []bool{false, true} {
		setup := func(t *testing.T, lock func(r *moveRig)) *moveRig {
			r := newMoveRig(t)
			r.restart(t)
			ctx, crash := context.WithCancel(context.Background())
			if asked {
				servers.SetMoveAfterAsked(r.w, crash)
			} else {
				servers.SetMoveAfterStep(r.w, func(n int) {
					if n == servers.MoveShutdown {
						crash()
					}
				})
			}
			require.Error(t, r.w.Work(ctx, r.job))
			require.Error(t, ctx.Err())
			require.Equal(t, asked, r.row().AskedAt != nil)
			r.w = servers.NewMoveServerWorker(r.o)
			lock(r)
			require.Equal(t, 10*time.Second, r.step(t))
			require.NotNil(t, r.row().LockWaitSince)
			return r
		}
		stale := func(r *moveRig) { r.vm("lock", "backup") }
		waited := func(r *moveRig, d time.Duration) {
			r.row().Update().SetLockWaitSince(time.Now().Add(-d)).ExecX(context.Background())
		}
		name := "asked " + strconv.FormatBool(asked)
		t.Run(name+", clears after giving up", func(t *testing.T) {
			r := setup(t, stale)
			waited(r, 6*time.Minute)
			require.Equal(t, 10*time.Second, r.step(t))
			require.Contains(t, r.row().Failure, "backup")
			r.vm("lock", "")
			r.finish(t)
			r.stayed(t, "running", "backup")
			require.Zero(t, r.migrations())
		})
		t.Run(name+", never clears", func(t *testing.T) {
			r := setup(t, stale)
			waited(r, 7*time.Hour)
			require.Zero(t, r.step(t))
			r.failed(t, actions.CodeMoveFailedOff, "backup")
			require.Equal(t, server.StatusOff, r.srv().Status)
			require.Equal(t, asked, r.row().IsoPending)
		})
		t.Run(name+", a long backup", func(t *testing.T) {
			r := setup(t, func(r *moveRig) { r.App.PVE.BeginBackup(r.vmid) })
			waited(r, 6*time.Minute)
			r.step(t)
			r.startedDuringBackup(t, "pve1")
			r.App.PVE.EndBackup(r.vmid)
			if r.row().FinishedAt == nil {
				r.finish(t)
			}
			r.stayed(t, "running", "backup")
			require.Zero(t, r.migrations())
		})
		t.Run(name+", clears in time", func(t *testing.T) {
			r := setup(t, stale)
			r.vm("lock", "")
			if asked {
				r.row().Update().SetAskedAt(time.Now().Add(-time.Minute)).ExecX(context.Background())
			}
			r.step(t)
			require.Nil(t, r.row().LockWaitSince, "the next lock gets its own time")
			r.finish(t)
			r.landed(t, "pve2", "running")
		})
	}
}

// The guest obeys while a backup of it runs, which keeps QEMU up without it. Nobody else starts it after the backup.
func TestMoveGuestFinishesShutdownDuringABackup(t *testing.T) {
	setup := func(t *testing.T, timeout time.Duration) *moveRig {
		r := newMoveRig(t)
		r.o.ShutdownTimeout, r.o.ShutdownGrace = timeout, 20*time.Second
		r.w = servers.NewMoveServerWorker(r.o)
		r.App.PVE.HangShutdown = map[int]bool{r.vmid: true}
		r.restart(t)
		return r
	}
	t.Run("after it was given up", func(t *testing.T) {
		r := setup(t, 60*time.Millisecond)
		done := r.watching(t, context.Background())
		r.App.PVE.BeginBackup(r.vmid)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("still taken for running")
		}
		r.startedDuringBackup(t, "pve1")
		r.App.PVE.EndBackup(r.vmid)
		r.stayed(t, "running", "did not shut down within")
	})
	t.Run("in time", func(t *testing.T) {
		r := setup(t, 5*time.Second)
		done := make(chan error, 1)
		go func() { done <- r.w.Work(context.Background(), r.job) }()
		require.Eventually(t, func() bool { return r.powerCalls("pve1", "shutdown") == 1 }, 10*time.Second, 5*time.Millisecond)
		r.App.PVE.BeginBackup(r.vmid)
		r.App.PVE.SetVMStatus(r.vmid, "stopped")
		var snooze *river.JobSnoozeError
		require.ErrorAs(t, <-done, &snooze)
		require.Equal(t, 10*time.Second, snooze.Duration)
		require.Equal(t, 10*time.Second, r.step(t))
		require.Equal(t, server.StatusOff, r.srv().Status)
		require.Zero(t, r.migrations(), "not while the backup runs")
		require.Zero(t, countCalls(r.ServerEnv, "PUT /nodes/pve1/qemu/"+strconv.Itoa(r.vmid)+"/config"))
		r.App.PVE.EndBackup(r.vmid)
		r.finish(t)
		r.landed(t, "pve2", "running")
		require.Equal(t, 1, r.migrations())
	})
}

// QEMU takes a moment to end after its guest has.
func TestMoveWaitsForTheVMToEnd(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	servers.SetMoveAfterStep(r.w, func(n int) {
		if n == servers.MoveShutdown {
			r.App.PVE.SetIdle(r.vmid, "shutdown")
		}
	})
	for range 3 {
		require.Equal(t, 2*time.Second, r.step(t))
	}
	require.Zero(t, r.migrations())
	r.App.PVE.SetIdle(r.vmid, "")
	r.finish(t)
	r.landed(t, "pve2", "running")
}

// migrateByHand has an admin migrate the VM in Proxmox, which goes on until the tasks are released.
func (r *moveRig) migrateByHand(t *testing.T, from, to string) {
	t.Helper()
	r.App.PVE.HoldTasks("qmigrate")
	vm, _ := r.App.PVE.VM(r.vmid)
	_, err := r.pc.Migrate(context.Background(), from, r.vmid,
		pve.MigrateParams{Target: to, Online: vm.Status == "running", TargetStorage: "local-lvm"})
	require.NoError(t, err)
}

// An admin migrates the server in Proxmox after Nebla shut it down. However long that takes, its lock isn't a stuck one.
func TestMoveWaitsForAnAdminsMigration(t *testing.T) {
	// setup stops a panel that shut the server down and hasn't asked Proxmox to move it.
	setup := func(t *testing.T) *moveRig {
		r := newMoveRig(t)
		r.addPVE3()
		r.needsRestart()
		r.move(t, servers.MoveInput{Node: "pve2", Running: "restart"})
		ctx, crash := context.WithCancel(context.Background())
		servers.SetMoveAfterStep(r.w, func(n int) {
			if n == servers.MoveISOOut {
				crash()
			}
		})
		require.Error(t, r.w.Work(ctx, r.job))
		require.Nil(t, r.row().AskedAt)
		r.w = servers.NewMoveServerWorker(r.o)
		return r
	}
	// waits checks that the move only waits, also when a lock was first seen long ago.
	waits := func(t *testing.T, r *moveRig) {
		t.Helper()
		for range 4 {
			require.NotZero(t, r.step(t))
			require.NotContains(t, r.row().Note, "unlock")
			require.Zero(t, r.powerCalls("pve1", "start"))
			r.row().Update().SetLockWaitSince(time.Now().Add(-7 * time.Hour)).ExecX(context.Background())
		}
	}
	for _, to := range []string{"pve2", "pve3"} {
		for _, undoing := range []bool{false, true} {
			t.Run(to+", undoing "+strconv.FormatBool(undoing), func(t *testing.T) {
				r := setup(t)
				if undoing {
					r.row().Update().SetFailure("given up").ExecX(context.Background())
				}
				r.migrateByHand(t, "pve1", to)
				waits(t, r)
				require.Equal(t, undoing, r.row().Failure != "")
				r.App.PVE.ReleaseTasks("qmigrate")
				r.finish(t)
				r.landed(t, to, "running")
				require.Equal(t, 1, r.powerCalls(to, "start"))
				require.Equal(t, 1, r.migrations(), "only the admin's")
			})
		}
	}
	t.Run("it fails", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.FailMigrate(r.vmid, "aborted")
		r.migrateByHand(t, "pve1", "pve3")
		waits(t, r)
		r.App.PVE.ReleaseTasks("qmigrate")
		r.finish(t)
		r.landed(t, "pve2", "running")
	})
	t.Run("it is killed", func(t *testing.T) {
		r := setup(t)
		r.migrateByHand(t, "pve1", "pve3")
		waits(t, r)
		r.App.PVE.ForgetTasks()
		r.finish(t)
		r.failed(t, actions.CodeMoveFailedOff, "qm unlock", "is off")
		require.Zero(t, r.powerCalls("pve1", "start"))
	})
	// It landed on pve2, and the task that takes it on to pve3 belongs to pve2 until it ends.
	t.Run("on from the target", func(t *testing.T) {
		r := setup(t)
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.migrateByHand(t, "pve2", "pve3")
		r.App.PVE.MoveVM(r.vmid, "pve3")
		waits(t, r)
		r.App.PVE.MoveVM(r.vmid, "pve2")
		r.App.PVE.ReleaseTasks("qmigrate")
		r.finish(t)
		r.landed(t, "pve3", "running")
	})
}

// Every new lock gets its own time, but a start that finds one each time still ends.
func TestMoveLockWaitStartsOver(t *testing.T) {
	long := func(r *moveRig) time.Time {
		r.row().Update().SetLockWaitSince(time.Now().Add(-29 * time.Minute)).ExecX(context.Background())
		return *r.row().LockWaitSince
	}
	t.Run("the start fails for another reason", func(t *testing.T) {
		r := lockedAt(t, "pve2")
		r.step(t)
		long(r)
		r.vm("lock", "")
		r.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("active") })
		require.Equal(t, 5*time.Second, r.step(t))
		require.Nil(t, r.row().LockWaitSince)
		r.server(func(u *ent.ServerUpdateOne) { u.SetRescueState("inactive") })
		r.vm("lock", "backup")
		require.Equal(t, 10*time.Second, r.step(t))
		require.WithinDuration(t, time.Now(), *r.row().LockWaitSince, time.Minute)
		r.vm("lock", "")
		r.finish(t)
		r.landed(t, "pve2", "running")
	})
	t.Run("the start finds a lock every time", func(t *testing.T) {
		r := newMoveRig(t)
		r.firewall(t)
		r.move(t, servers.MoveInput{Running: "restart"})
		// Between the look and the start.
		servers.SetSettleWait(t, func(context.Context, time.Duration) error { r.vm("lock", "backup"); return nil })
		r.step(t)
		require.Equal(t, 10*time.Second, r.step(t))
		since := long(r)
		for range 3 {
			r.vm("lock", "")
			require.Equal(t, 10*time.Second, r.step(t))
			require.True(t, since.Equal(*r.row().LockWaitSince))
		}
		r.row().Update().SetLockWaitSince(time.Now().Add(-31 * time.Minute)).ExecX(context.Background())
		r.vm("lock", "")
		require.Zero(t, r.step(t))
		r.failed(t, actions.CodeMoveNotStarted, "backup")
	})
}

// Proxmox refused the shutdown because of a lock, so Nebla isn't why the server goes off later.
func TestMoveShutdownFindsALock(t *testing.T) {
	r := newMoveRig(t)
	r.restart(t)
	r.App.PVE.RefuseShutdown(r.vmid, func() { r.vm("lock", "backup") })
	require.Error(t, r.w.Work(context.Background(), r.job))
	require.Nil(t, r.row().ShutdownSentAt)
	require.Equal(t, server.StatusRunning, r.srv().Status)
	r.App.PVE.SetVMStatus(r.vmid, "stopped")
	r.vm("lock", "")
	r.finish(t)
	r.landed(t, "pve2", "off")
	require.Zero(t, r.powerCalls("pve2", "start"))
}

// Every state the end of a move can find the server in. A server runs at the end if it ran or if Nebla had shut it down,
// except behind a stuck migration, where the end says so.
func TestMoveEndsFromEveryState(t *testing.T) {
	const (
		free     = "no lock"
		backup   = "backup"
		moving   = "migrate"
		deserted = "migrate without a task"
	)
	for _, landing := range []bool{true, false} {
		for _, sent := range []bool{true, false} {
			for _, power := range []string{"stopped", "running", "prelaunch", "shutdown"} {
				for _, lock := range []string{free, backup, moving, deserted} {
					end := map[bool]string{true: "land", false: "undo"}[landing]
					t.Run(end+"/shut down by nebla "+strconv.FormatBool(sent)+"/"+power+"/"+lock, func(t *testing.T) {
						t.Parallel()
						ctx := context.Background()
						r := newParallelRig(t)
						r.addPVE3()
						r.needsRestart()
						r.move(t, servers.MoveInput{Node: "pve2", Running: "restart"})
						r.vm("ide2", "none,media=cdrom")
						up, idle := power == "running", power == "prelaunch" || power == "shutdown"

						u := r.row().Update().SetIsoVolid(r.iso)
						at, next := "pve1", "pve2"
						if landing {
							at, next = "pve2", "pve3"
							r.App.PVE.MoveVM(r.vmid, at)
							u.SetStep(servers.MoveMoved).SetAskedAt(time.Now())
						} else {
							u.SetStep(servers.MoveISOOut).SetFailure("given up")
						}
						status := server.StatusOff
						if up {
							status = server.StatusRunning
						}
						if sent {
							u.SetShutdownSentAt(time.Now())
							if up {
								status = server.StatusStopping
							}
						}
						u.ExecX(ctx)
						r.server(func(u *ent.ServerUpdateOne) { u.SetStatus(status) })

						if !up && power != "shutdown" {
							r.App.PVE.SetVMStatus(r.vmid, "stopped")
						}
						release := func() {}
						switch {
						case lock == backup && power == "stopped":
							r.vm("lock", "backup")
							release = func() { r.vm("lock", "") }
						case lock == backup:
							r.App.PVE.BeginBackup(r.vmid)
							if power == "shutdown" {
								r.App.PVE.SetVMStatus(r.vmid, "stopped")
							}
							release = func() { r.App.PVE.EndBackup(r.vmid) }
						case lock == moving:
							if idle {
								r.App.PVE.SetVMStatus(r.vmid, "stopped")
							}
							r.migrateByHand(t, at, next)
							release = func() { r.App.PVE.ReleaseTasks("qmigrate") }
						case lock == deserted:
							r.vm("lock", "migrate")
						case idle:
							release = func() { r.App.PVE.SetIdle(r.vmid, "") }
						}
						if idle && lock != backup {
							r.App.PVE.SetIdle(r.vmid, power)
						}
						if lock != backup || power == "stopped" {
							seen, err := r.pc.PowerState(ctx, at, r.vmid)
							require.NoError(t, err)
							require.Equal(t, power, seen)
						}

						starts := func() int {
							return r.powerCalls("pve1", "start") + r.powerCalls("pve2", "start") + r.powerCalls("pve3", "start")
						}
						if lock == deserted {
							require.Equal(t, 5*time.Second, r.step(t))
							require.NotContains(t, r.row().Note, "unlock", "Proxmox can list a task late")
							r.idleFor(31 * time.Second)
							require.Zero(t, r.step(t), "nothing to wait for")
							require.Zero(t, starts())
							require.Contains(t, r.row().Note, "qm unlock")
							require.True(t, r.row().IsoPending)
							want := server.StatusOff
							if up {
								want = server.StatusRunning
							}
							require.Equal(t, want, r.srv().Status)
							require.Equal(t, at, r.srv().Node)
							switch off := sent && !up; {
							case landing && off:
								r.failed(t, actions.CodeMoveNotStarted, "is off")
							case landing:
								require.Equal(t, actions.StatusSuccess, r.result(t).Status)
							case off:
								r.failed(t, actions.CodeMoveFailedOff, "given up", "is off")
							case !up:
								r.failed(t, actions.CodeMoveFailedOff, "given up", "switched off")
							default:
								r.failed(t, actions.CodeMoveFailed, "given up")
							}
							return
						}

						for range 3 {
							if r.step(t) == 0 {
								break
							}
							require.NotContains(t, r.row().Note, "unlock")
						}
						want := 0
						if sent && idle && lock == backup {
							r.startedDuringBackup(t, at)
							want = 1
						}
						if free := lock == free && !idle; !free {
							require.Equal(t, want, starts(), "no other start before the VM is free")
							require.Nil(t, r.row().FinishedAt)
						}
						release()
						if r.row().FinishedAt == nil {
							r.finish(t)
						}
						want, status = 0, server.StatusOff
						if up || sent {
							status = server.StatusRunning
						}
						if sent && !up {
							want = 1
						}
						if lock == moving {
							at = next
						}
						require.Equal(t, want, starts())
						r.at(t, at, string(status))
						require.False(t, r.row().IsoPending)
						if landing || lock == moving {
							require.Equal(t, actions.StatusSuccess, r.result(t).Status)
						} else if status == server.StatusOff {
							r.failed(t, actions.CodeMoveFailedOff, "given up", "switched off")
						} else {
							r.failed(t, actions.CodeMoveFailed, "given up")
						}
					})
				}
			}
		}
	}
}
