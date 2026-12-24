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
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/pve"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enterRescue asks for rescue mode with workers running. A finished build still has its seed ISO sync to do, and
// Nebla answers locked for the moment that takes.
func enterRescue(t *testing.T, e *testutil.ServerEnv, id int64) *http.Response {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		res := act(e, id, "enter_rescue", map[string]any{})
		if res.StatusCode != http.StatusConflict {
			return res
		}
		raw := body(t, res)
		if !strings.Contains(raw, `"locked"`) || time.Now().After(deadline) {
			require.Fail(t, "enter_rescue refused", raw)
		}
	}
}

func startRescue(t *testing.T, e *testutil.ServerEnv, id int64) int64 {
	t.Helper()
	out, _ := expect[actionBody](t, enterRescue(t, e, id), http.StatusCreated)
	return out.Action.ID
}

func TestRescueLifecycle(t *testing.T) {
	e := workerEnv(t, nil)
	s := e.CreateServer("broken", nil)
	waitOK(t, e, s.ActionID)
	id := s.ServerID
	vmid := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(vmid)
	e.App.PVE.SetNodeVersion(vm.Node, "9.3.1")
	e.App.PVE.SetVMConfig(vmid, "onboot", "1")
	e.App.PVE.SetVMConfig(vmid, "boot", "order=scsi0;net0")
	res := enterRescue(t, e, id)
	require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	out, _ := expect[struct {
		actionBody
		Password string `json:"rescue_password"`
	}](t, res, http.StatusCreated)
	require.NotEmpty(t, out.Password)
	waitOK(t, e, out.Action.ID)
	row, err := e.App.Ent.Server.Get(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, "active", row.RescueState)
	require.Nil(t, row.RescueSession.SeedInput)
	after, _ := e.App.PVE.VM(vmid)
	require.Equal(t, "order=sata0", after.Config["boot"])
	require.Equal(t, vm.Config["scsi0"], after.Config["scsi0"])
	require.Equal(t, vm.Config["ide2"], after.Config["ide2"])
	expectErr(t, act(e, id, "enter_rescue", map[string]any{}), 409, "rescue_active")
	expectErr(t, act(e, id, "reset_password", nil), 409, "rescue_active")
	waitOK(t, e, startAction(t, e, id, "reboot", nil))
	waitOK(t, e, startAction(t, e, id, "exit_rescue", map[string]any{"start": false}))
	vm2, _ := e.App.PVE.VM(vmid)
	require.Equal(t, "order=scsi0;net0", vm2.Config["boot"])
	require.Equal(t, "1", vm2.Config["onboot"])
	require.Empty(t, vm2.Config["sata0"])
	require.Empty(t, vm2.Config["sata1"])
	require.Equal(t, servers.StatusOff, status(t, e, id))
}

// Interrupt the real worker after each successful PUT, before it sees the
// reply. Every attempt reloads the journal from PostgreSQL.
type interruptedClient struct {
	pve.Client
	cancel context.CancelFunc
	writes int
	lost   bool
}

func (c *interruptedClient) SetConfigDigest(ctx context.Context, node string, id int, patch map[string]string, digest string) error {
	if err := c.Client.SetConfigDigest(ctx, node, id, patch, digest); err != nil {
		return err
	}
	c.writes++
	if c.lost {
		return io.ErrUnexpectedEOF
	}
	c.cancel()
	return context.Canceled
}
func TestRescueWorkerReplay(t *testing.T) {
	for _, lost := range []bool{true, false} {
		t.Run(map[bool]string{true: "lost_reply", false: "worker_killed"}[lost], func(t *testing.T) {
			ctx := context.Background()
			e, w := directEnv(t)
			id := builtServer(t, e, w, "recover").ServerID
			vmid := vmidOf(t, e, id)
			vm, _ := e.App.PVE.VM(vmid)
			e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
			e.App.PVE.SetVMConfig(vmid, "onboot", "1")
			e.App.PVE.SetVMConfig(vmid, "boot", "order=scsi0;net0")
			pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
			require.NoError(t, err)
			hook := &interruptedClient{Client: pc, lost: lost}
			o := opts(e)
			o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return hook }})
			for _, op := range []string{"enter_rescue", "exit_rescue"} {
				action := startAction(t, e, id, op, map[string]any{})
				args := queuedArgs[servers.RescueArgs](t, e, action)
				for i := 0; i < 5; i++ {
					run, cancel := context.WithCancel(ctx)
					hook.cancel = cancel
					err := servers.NewRescueWorker(o).Work(run, jobOf(args, 1))
					cancel()
					actual, _ := e.App.PVE.VM(vmid)
					require.Equal(t, vm.Config["scsi0"], actual.Config["scsi0"])
					require.Equal(t, vm.Config["ide2"], actual.Config["ide2"])
					if err == nil {
						break
					}
					require.ErrorIs(t, err, context.Canceled)
					require.Equal(t, "stopped", actual.Status)
				}
				waitOK(t, e, action)
			}
			require.Equal(t, 6, hook.writes)
			actual, _ := e.App.PVE.VM(vmid)
			require.Equal(t, "1", actual.Config["onboot"])
			require.Equal(t, "order=scsi0;net0", actual.Config["boot"])
			require.Equal(t, "running", actual.Status)
		})
	}
}
func TestRescueRefusesChangedBoot(t *testing.T) {
	for _, key := range []string{"sata0", "boot"} {
		t.Run(key, func(t *testing.T) {
			e := workerEnv(t, nil)
			s := e.CreateServer("repair", nil)
			waitOK(t, e, s.ActionID)
			id := s.ServerID
			vmid := vmidOf(t, e, id)
			vm, _ := e.App.PVE.VM(vmid)
			e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
			waitOK(t, e, startRescue(t, e, id))
			waitOK(t, e, startAction(t, e, id, "poweroff", nil))
			pc, err := e.App.Catalog.ProxmoxFor(context.Background(), e.Location)
			require.NoError(t, err)
			if key == "sata0" {
				require.NoError(t, pc.SetConfigDigest(context.Background(), vm.Node, vmid, map[string]string{"delete": "sata0"}, ""))
			} else {
				e.App.PVE.SetVMConfig(vmid, "boot", "order=scsi0")
			}
			a := testutil.WaitAction(t, e.App.Ent, startAction(t, e, id, "poweron", nil))
			require.NotNil(t, a.Error)
			require.Equal(t, "rescue_config_conflict", a.Error.Code)
			a = testutil.WaitAction(t, e.App.Ent, startAction(t, e, id, "exit_rescue", map[string]any{}))
			require.NotNil(t, a.Error)
			require.Equal(t, "rescue_config_conflict", a.Error.Code)
			actual, _ := e.App.PVE.VM(vmid)
			require.Equal(t, "stopped", actual.Status)
			require.Equal(t, vm.Config["scsi0"], actual.Config["scsi0"])
		})
	}
}

func TestRescuePreflight(t *testing.T) {
	e := workerEnv(t, nil)
	s := e.CreateServer("preflight", nil)
	waitOK(t, e, s.ActionID)
	id := s.ServerID
	v := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(v)
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	ro := e.App.TokenClient(e.Admin.CreateToken(e.Project, "read"))
	expectErr(t, ro.Send(http.MethodPost, spath(id)+"/actions/enter_rescue", map[string]any{}), 403, "forbidden")
	expectErr(t, act(e, id, "enter_rescue", map[string]any{"ssh_keys": []int64{987654}}), 422, "invalid_input")
	expectErr(t, act(e, id, "exit_rescue", map[string]any{}), 409, "rescue_inactive")
	failed := func(code string) {
		t.Helper()
		a := testutil.WaitAction(t, e.App.Ent, startRescue(t, e, id))
		require.NotNil(t, a.Error)
		require.Equal(t, code, a.Error.Code)
		actual, _ := e.App.PVE.VM(v)
		require.Equal(t, "running", actual.Status)
		require.Equal(t, vm.Config["scsi0"], actual.Config["scsi0"])
		require.Empty(t, actual.Config["sata1"])
		row := e.App.Ent.Server.GetX(context.Background(), id)
		require.Nil(t, row.RescueSession)
		require.Equal(t, "inactive", row.RescueState)
	}
	for _, version := range []string{"8.4.1", "9.4.0"} {
		e.App.PVE.SetNodeVersion(vm.Node, version)
		failed("rescue_unsupported")
	}
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	e.App.PVE.SetHAManaged(v, true)
	failed("rescue_unsupported")
	e.App.PVE.SetHAManaged(v, false)
	e.App.PVE.SetVMConfig(v, "memory", "64")
	failed("rescue_unsupported")
	e.App.PVE.SetVMConfig(v, "memory", vm.Config["memory"])
	e.App.PVE.SetVMConfig(v, "bios", "ovmf")
	failed("rescue_unsupported")
	e.App.PVE.SetVMConfig(v, "bios", "seabios")
	e.App.PVE.FailDownload("nebla-rescue")
	failed("rescue_media_unavailable")
}

func TestRescueSeedCleanupAndCache(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t, nil)
	s := e.CreateServer("cache", nil)
	waitOK(t, e, s.ActionID)
	id := s.ServerID
	vmid := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(vmid)
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	var live, seed string
	for range 2 {
		waitOK(t, e, startRescue(t, e, id))
		row := e.App.Ent.Server.GetX(ctx, id)
		if live != "" {
			require.Equal(t, live, row.RescueSession.Live)
			require.NotEqual(t, seed, row.RescueSession.Seed)
		}
		live, seed = row.RescueSession.Live, row.RescueSession.Seed
		waitOK(t, e, startAction(t, e, id, "exit_rescue", map[string]any{}))
		require.NoError(t, servers.CleanupRescueSeeds(ctx, e.App.Ent, pc, e.Location))
		require.Equal(t, 1, e.App.Ent.RescueMedia.Query().CountX(ctx))
		require.Equal(t, live, e.App.Ent.RescueMedia.Query().OnlyX(ctx).Volid)
	}
	require.Len(t, e.App.PVE.Downloads(), 1)
}

type powerFault struct {
	pve.Client
	fault   string
	cancel  context.CancelFunc
	stopped func()
	start   pve.UPID
}

func (c *powerFault) VMs(ctx context.Context) ([]pve.VM, error) {
	rows, err := c.Client.VMs(ctx)
	if c.fault == "lag" && c.start != "" {
		for i := range rows {
			rows[i].Status = "stopped"
		}
	}
	return rows, err
}
func (c *powerFault) Shutdown(ctx context.Context, n string, v int, d time.Duration) (pve.UPID, error) {
	switch c.fault {
	case "595":
		return "", &pve.Error{Status: 595}
	case "503":
		return "", &pve.Error{Status: 503, Message: "service unavailable"}
	case "dial":
		return "", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	case "unknown":
		return "", io.ErrUnexpectedEOF
	}
	up, err := c.Client.Shutdown(ctx, n, v, d)
	if c.fault == "cancel" {
		c.cancel()
	}
	return up, err
}
func (c *powerFault) Power(ctx context.Context, n string, v int, op pve.PowerOp) (pve.UPID, error) {
	up, err := c.Client.Power(ctx, n, v, op)
	if op == pve.PowerStart && err == nil {
		c.start = up
		if c.fault == "lost" {
			if err = c.Client.WaitTask(ctx, n, up); err != nil {
				return "", err
			}
			return "", io.ErrUnexpectedEOF
		}
	}
	return up, err
}
func (c *powerFault) WaitTask(ctx context.Context, n string, up pve.UPID) error {
	err := c.Client.WaitTask(ctx, n, up)
	if err == nil && up == c.start && c.fault == "stopped" {
		c.stopped()
	}
	return err
}
func TestRescuePowerFaults(t *testing.T) {
	for _, fault := range []string{"595", "503", "dial", "cancel", "lost", "lag", "unknown", "stopped"} {
		t.Run(fault, func(t *testing.T) {
			e, w := directEnv(t)
			id := builtServer(t, e, w, "broken").ServerID
			v := vmidOf(t, e, id)
			vm, _ := e.App.PVE.VM(v)
			e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
			require.NoError(t, err)
			hook := &powerFault{Client: pc, fault: fault, cancel: cancel, stopped: func() { e.App.PVE.SetVMStatus(v, "stopped") }}
			o := opts(e)
			o.PowerWait = 200 * time.Millisecond
			o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return hook }})
			aid := startAction(t, e, id, "enter_rescue", map[string]any{})
			args := queuedArgs[servers.RescueArgs](t, e, aid)
			err = servers.NewRescueWorker(o).Work(ctx, jobOf(args, servers.MaxAttempts))
			if fault == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
			}
			ctx = context.Background()
			row := e.App.Ent.Server.GetX(ctx, id)
			switch fault {
			case "595", "503", "dial":
				require.Equal(t, "inactive", row.RescueState)
			case "unknown":
				require.Equal(t, "recovery_required", row.RescueState)
				require.Equal(t, "shutdown", row.RescueSession.Intent)
			case "cancel":
				require.NotEmpty(t, row.RescueSession.UPID)
			case "lost", "lag":
				require.Equal(t, "active", row.RescueState)
			case "stopped":
				require.Empty(t, row.RescueSession.UPID)
				require.Empty(t, row.RescueSession.Intent)
				require.Equal(t, "recovery_required", row.RescueState)
				hook.fault = ""
				a := startAction(t, e, id, "exit_rescue", map[string]any{})
				require.NoError(t, servers.NewRescueWorker(o).Work(ctx, jobOf(queuedArgs[servers.RescueArgs](t, e, a), 1)))
				waitOK(t, e, a)
			}
		})
	}
}

type inventoryProbe struct {
	pve.Client
	check func()
}

func (p inventoryProbe) VMs(ctx context.Context) ([]pve.VM, error) {
	p.check()
	return p.Client.VMs(ctx)
}

func TestRescueLocationAndLoss(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t, nil)
	s := e.CreateServer("loss", nil)
	waitOK(t, e, s.ActionID)
	id := s.ServerID
	v := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(v)
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	waitOK(t, e, startRescue(t, e, id))
	row := e.App.Ent.Server.GetX(ctx, id)
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	e.App.PVE.SetVMStatus(v, "unknown")
	assert.Error(t, servers.ObserveRescue(ctx, e.App.Ent, pc, row))
	assert.Equal(t, "active", e.App.Ent.Server.GetX(ctx, id).RescueState)
	e.App.PVE.SetVMStatus(v, "running")
	require.NoError(t, servers.ObserveRescue(ctx, e.App.Ent, pc, row))
	var until time.Time
	require.NoError(t, e.App.SQL.QueryRowContext(ctx, "update servers set iso_lease_until=now()-interval '1 minute' where id=$1 returning iso_lease_until", id).Scan(&until))
	assert.Error(t, servers.RenewISO(ctx, e.App.SQL, id, until))
	in := testutil.LocationInput(e.App.PVE, "loss")
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetPveURL("https://old.invalid").Exec(ctx))
	e.App.PVE.SetVMConfig(v, "vmgenid", "replica")
	_, err = e.App.Catalog.UpdateLocation(ctx, e.Location, in)
	require.Error(t, err)
	e.App.PVE.SetVMConfig(v, "vmgenid", vm.Config["vmgenid"])
	e.App.PVE.SetVMConfig(v, "net0", "virtio=02:00:00:00:00:01")
	_, err = e.App.Catalog.UpdateLocation(ctx, e.Location, in)
	require.Error(t, err)
	e.App.PVE.SetVMConfig(v, "net0", vm.Config["net0"])
	_, err = e.App.Catalog.UpdateLocation(ctx, e.Location, in)
	assert.NoError(t, err)
	checked := false
	probe := inventoryProbe{pc, func() {
		_, err := e.App.SQL.ExecContext(ctx, "select id from servers where id=$1 for update nowait", id)
		require.NoError(t, err)
		checked = true
	}}
	cat := catalog.New(e.App.SQL, e.App.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return probe }})
	svc := servers.New(servers.Options{Ent: e.App.Ent, SQL: e.App.SQL, Catalog: cat, Jobs: e.App.Jobs})
	_, err = svc.Delete(ctx, e.Project, id)
	require.Error(t, err)
	require.True(t, checked)
	e.App.PVE.HideVM(v, true)
	filtered := e.C.Send("DELETE", spath(id), nil)
	filtered.Body.Close()
	require.Equal(t, 409, filtered.StatusCode)
	e.App.PVE.HideVM(v, false)
	e.App.PVE.DeleteVM(v)
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetPveURL("https://old.invalid").Exec(ctx))
	_, err = e.App.Catalog.UpdateLocation(ctx, e.Location, in)
	require.Error(t, err)
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetPveURL(in.PVE.URL).Exec(ctx))
	e.App.PVE.SetPermissions("/vms", map[string]int{})
	denied := e.C.Send("DELETE", spath(id), nil)
	denied.Body.Close()
	require.Equal(t, 409, denied.StatusCode)
	e.App.PVE.SetPermissions("/vms", nil)
	e.App.PVE.SetNodeOffline(vm.Node, true)
	res := e.C.Send("DELETE", spath(id), nil)
	res.Body.Close()
	assert.Equal(t, 409, res.StatusCode)
	e.App.PVE.SetNodeOffline(vm.Node, false)
	res = e.C.Send("DELETE", spath(id), nil)
	res.Body.Close()
	assert.Equal(t, 200, res.StatusCode)
}

func TestStaleRescueWorker(t *testing.T) {
	ctx := context.Background()
	e, w := directEnv(t)
	id := builtServer(t, e, w, "stale").ServerID
	a := startAction(t, e, id, "enter_rescue", map[string]any{})
	args := queuedArgs[servers.RescueArgs](t, e, a)
	release, ok, err := db.TryAdvisoryLock(ctx, e.App.SQL, "rescue-server", strconv.FormatInt(id, 10))
	require.NoError(t, err)
	require.True(t, ok)
	func() {
		defer release()
		var snooze *rivertype.JobSnoozeError
		require.ErrorAs(t, servers.NewPowerServerWorker(opts(e)).Work(ctx, jobOf(servers.PowerServerArgs{ServerID: id, Op: pve.PowerStart}, 1)), &snooze)
		require.ErrorAs(t, servers.NewRescueWorker(opts(e)).Work(ctx, jobOf(args, 1)), &snooze)
	}()
	stale := e.App.Ent.Server.GetX(ctx, id)
	row := e.App.Ent.Server.GetX(ctx, id)
	row.RescueSession.Attempt = 2
	require.NoError(t, row.Update().SetRescueSession(row.RescueSession).Exec(ctx))
	require.Error(t, servers.SaveRescue(ctx, opts(e), stale))
	require.Error(t, servers.NewRescueWorker(opts(e)).Work(ctx, jobOf(args, 1)))
}

func TestExitAfterStoppedNormalStart(t *testing.T) {
	for _, start := range []bool{false, true} {
		t.Run(strconv.FormatBool(start), func(t *testing.T) {
			ctx := context.Background()
			e, w := directEnv(t)
			id := builtServer(t, e, w, "interrupted").ServerID
			v := vmidOf(t, e, id)
			vm, _ := e.App.PVE.VM(v)
			e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
			pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
			require.NoError(t, err)
			hook := &powerFault{Client: pc, stopped: func() { e.App.PVE.SetVMStatus(v, "stopped") }}
			o := opts(e)
			o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return hook }})
			work := func(op string, body map[string]any) int64 {
				a := startAction(t, e, id, op, body)
				require.NoError(t, servers.NewRescueWorker(o).Work(ctx, jobOf(queuedArgs[servers.RescueArgs](t, e, a), 1)))
				return a
			}
			waitOK(t, e, work("enter_rescue", map[string]any{}))
			hook.fault = "stopped"
			work("exit_rescue", map[string]any{"start": true})
			row := e.App.Ent.Server.GetX(ctx, id)
			require.Equal(t, "recovery_required", row.RescueState)
			require.Equal(t, "started", row.RescueSession.Step)
			require.Empty(t, row.RescueSession.Intent)
			require.Empty(t, row.RescueSession.UPID)
			hook.fault = ""
			waitOK(t, e, work("exit_rescue", map[string]any{"start": start}))
			got, _ := e.App.PVE.VM(v)
			require.Equal(t, map[bool]string{true: "running", false: "stopped"}[start], got.Status)
			require.Equal(t, vm.Config["scsi0"], got.Config["scsi0"])
			require.Empty(t, got.Config["sata0"])
		})
	}
}

func TestExitAlreadyNormal(t *testing.T) {
	ctx := context.Background()
	e, w := directEnv(t)
	id := builtServer(t, e, w, "original").ServerID
	v := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(v)
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	e.App.PVE.SetVMConfig(v, "onboot", "1")
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	cfg, err := pc.Config(ctx, vm.Node, v)
	require.NoError(t, err)
	j := &rm.Session{ID: "test", VMID: v, Node: vm.Node, Step: "stopped", Original: rm.Snapshot(cfg), Before: rm.Snapshot(cfg)}
	e.App.Ent.Server.UpdateOneID(id).SetRescueState(rm.Recovery).SetRescueSession(j).ExecX(ctx)
	a := startAction(t, e, id, "exit_rescue", map[string]any{})
	require.NoError(t, servers.NewRescueWorker(opts(e)).Work(ctx, jobOf(queuedArgs[servers.RescueArgs](t, e, a), 1)))
	waitOK(t, e, a)
}
