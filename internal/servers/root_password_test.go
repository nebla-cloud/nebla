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
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/openwall/yescrypt-go"
	"github.com/stretchr/testify/require"
)

// mailService is serverService with the box that seals emailed passwords.
func mailService(t *testing.T, e *testutil.ServerEnv) (*servers.Service, *crypto.Box) {
	t.Helper()
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	return servers.New(servers.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog,
		Projects: projects.New(e.App.Ent, projects.Options{}), Jobs: e.App.Jobs, Box: box}), box
}

func keyless(name string) servers.CreateInput {
	in := createIn(name, servers.IPChoice{New: true}, servers.IPChoice{})
	in.StartAfter = true
	return in
}

func requireHash(t *testing.T, hash, password string) {
	t.Helper()
	require.NotEmpty(t, hash)
	got, err := yescrypt.Hash([]byte(password), []byte(hash))
	require.NoError(t, err)
	require.Equal(t, hash, string(got))
}

func mails(t *testing.T, e *testutil.ServerEnv) []*ent.ServerPasswordMail {
	t.Helper()
	return e.App.Ent.ServerPasswordMail.Query().AllX(context.Background())
}

// buildKeyless creates a keyless server and runs its create job.
func buildKeyless(t *testing.T, e *testutil.ServerEnv, cw *servers.CreateServerWorker, start bool) (testutil.CreatedServer, servers.RootPassword) {
	t.Helper()
	ctx := context.Background()
	in := keyless("web")
	in.StartAfter = start
	c, err := serverService(e).CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.NoError(t, cw.Work(ctx, jobOf(queuedArgs[servers.CreateServerArgs](t, e, c.Action.ID), 1)))
	return testutil.CreatedServer{ServerID: c.Server.ID, ActionID: c.Action.ID}, c.Password
}

func userDataOf(t *testing.T, e *testutil.ServerEnv, id int64) string {
	t.Helper()
	return isoFiles(t, e, *srvRow(t, e, id).IsoVolid)["user-data"]
}

func power(t *testing.T, e *testutil.ServerEnv, id int64, op string) {
	t.Helper()
	a := startAction(t, e, id, op, nil)
	require.NoError(t, servers.NewPowerServerWorker(opts(e)).Work(context.Background(), jobOf(queuedArgs[servers.PowerServerArgs](t, e, a), 1)))
}

func rescueOp(t *testing.T, e *testutil.ServerEnv, id int64, op string, start bool) {
	t.Helper()
	a := startAction(t, e, id, op, map[string]any{"start": start})
	require.NoError(t, servers.NewRescueWorker(opts(e)).Work(context.Background(), jobOf(queuedArgs[servers.RescueArgs](t, e, a), 1)))
	waitOK(t, e, a)
}

func TestCreateKeylessReturnsPassword(t *testing.T) {
	e, cw := directEnv(t)
	s, pw := buildKeyless(t, e, cw, true)
	require.Regexp(t, passwordRE, pw.Value)
	require.False(t, pw.Emailed)
	require.Empty(t, mails(t, e))
	row := srvRow(t, e, s.ServerID)
	requireHash(t, row.RootPasswordHash, pw.Value)
	require.True(t, row.PasswordBooted)
	ud := userDataOf(t, e, s.ServerID)
	require.Contains(t, ud, row.RootPasswordHash)
	require.NotContains(t, ud, pw.Value)
}

func TestCreateKeylessEmailed(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	svc, box := mailService(t, e)
	user := e.App.CreateUser("maker@example.com", false)
	in := keyless("web")
	in.EmailUserID = user.ID
	c, err := svc.CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.Equal(t, servers.RootPassword{Emailed: true}, c.Password)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	require.Equal(t, c.Server.ID, rows[0].ServerID)
	require.Equal(t, c.Action.ID, rows[0].ActionID)
	require.Equal(t, user.ID, rows[0].UserID)
	plain, err := box.Open(rows[0].Sealed)
	require.NoError(t, err)
	require.Regexp(t, passwordRE, string(plain))
	requireHash(t, srvRow(t, e, c.Server.ID).RootPasswordHash, string(plain))
}

// The first insert collides on the MAC; the retry must leave one mail row that matches the hash.
func TestCreateKeylessMACCollision(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_, err := e.App.SQL.Exec(`create sequence mac_tries;
		create function mac_taken_once() returns trigger language plpgsql as $$ begin
			if nextval('mac_tries') = 1 then raise unique_violation using constraint = 'servers_mac_key'; end if;
			return new; end $$;
		create trigger mac_taken_once before insert on servers for each row execute function mac_taken_once()`)
	require.NoError(t, err)
	svc, box := mailService(t, e)
	in := keyless("web")
	in.EmailUserID = e.App.CreateUser("maker@example.com", false).ID
	c, err := svc.CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	var tries int
	require.NoError(t, e.App.SQL.QueryRow(`select last_value from mac_tries`).Scan(&tries))
	require.Equal(t, 2, tries)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	require.Equal(t, c.Action.ID, rows[0].ActionID)
	plain, err := box.Open(rows[0].Sealed)
	require.NoError(t, err)
	requireHash(t, srvRow(t, e, c.Server.ID).RootPasswordHash, string(plain))
}

func TestCreateNilBoxReturns(t *testing.T) {
	e := newEnv(t)
	in := keyless("web")
	in.EmailUserID = e.App.CreateUser("maker@example.com", false).ID
	c, err := serverService(e).CreateWithPassword(context.Background(), e.Project, in)
	require.NoError(t, err)
	require.Regexp(t, passwordRE, c.Password.Value)
	require.False(t, c.Password.Emailed)
	require.Empty(t, mails(t, e))
}

func TestCreateWithKeyNoPassword(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.App.Ent.SSHKey.Create().SetProjectID(e.Project).SetName("laptop").SetPublicKey("ssh-ed25519 AAAA laptop").SetFingerprint("fp").SaveX(ctx)
	svc, _ := mailService(t, e)
	in := keyless("web")
	in.SSHKeys = []string{"laptop"}
	in.EmailUserID = e.App.CreateUser("maker@example.com", false).ID
	c, err := svc.CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.Zero(t, c.Password)
	require.Empty(t, srvRow(t, e, c.Server.ID).RootPasswordHash)
	require.Empty(t, mails(t, e))
	require.False(t, c.Server.RebuildSetsPassword)
}

func TestCreateUserDataLoginNoPassword(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	in := keyless("web")
	in.UserData = "#cloud-config\nssh_authorized_keys: [ssh-ed25519 AAAA me]\n"
	c, err := serverService(e).CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.Zero(t, c.Password)
	require.Empty(t, srvRow(t, e, c.Server.ID).RootPasswordHash)
	require.False(t, c.Server.RebuildSetsPassword)

	in = keyless("script")
	in.UserData = "#!/bin/sh\necho hi\n"
	c, err = serverService(e).CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.NotEmpty(t, c.Password.Value)
	require.True(t, c.Server.RebuildSetsPassword)
}

func TestRootPasswordPrintsRedacted(t *testing.T) {
	c := servers.Created{Password: servers.RootPassword{Value: "s3cret"}}
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		require.NotContains(t, fmt.Sprintf(f, c.Password), "s3cret", f)
		require.NotContains(t, fmt.Sprintf(f, c), "s3cret", f)
	}
}

func TestBumpAfterStartDropsHash(t *testing.T) {
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, true)
	hash := srvRow(t, e, s.ServerID).RootPasswordHash
	require.True(t, syncNow(t, opts(e), s.ServerID, true))
	require.Equal(t, genVolid(s.ServerID, 2), *srvRow(t, e, s.ServerID).IsoVolid)
	require.NotContains(t, userDataOf(t, e, s.ServerID), hash)
	require.Empty(t, srvRow(t, e, s.ServerID).RootPasswordHash)
}

func TestBumpBeforeStartKeepsHash(t *testing.T) {
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, false)
	row := srvRow(t, e, s.ServerID)
	require.False(t, row.PasswordBooted)
	hash := row.RootPasswordHash
	require.True(t, syncNow(t, opts(e), s.ServerID, true))
	require.Contains(t, userDataOf(t, e, s.ServerID), hash)
	require.Equal(t, hash, srvRow(t, e, s.ServerID).RootPasswordHash)

	power(t, e, s.ServerID, "poweron")
	require.True(t, srvRow(t, e, s.ServerID).PasswordBooted)
	require.True(t, syncNow(t, opts(e), s.ServerID, true))
	require.NotContains(t, userDataOf(t, e, s.ServerID), hash)
	require.Empty(t, srvRow(t, e, s.ServerID).RootPasswordHash)
}

// The server starts between the bump's ISO upload and its save.
func TestBumpRacingStartDropsHash(t *testing.T) {
	ctx := context.Background()
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, false)
	hash := srvRow(t, e, s.ServerID).RootPasswordHash
	servers.SetISOBeforeUpdate(t, func(id int64) { e.App.Ent.Server.UpdateOneID(id).SetPasswordBooted(true).ExecX(ctx) })
	_, err := servers.SyncISO(ctx, opts(e), s.ServerID, true)
	require.Error(t, err)
	require.True(t, syncNow(t, opts(e), s.ServerID, true))
	require.NotContains(t, userDataOf(t, e, s.ServerID), hash)
	require.Empty(t, srvRow(t, e, s.ServerID).RootPasswordHash)
}

func TestSyncWithoutBumpKeepsHash(t *testing.T) {
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, true)
	before := isoFiles(t, e, *srvRow(t, e, s.ServerID).IsoVolid)
	assignFloating(t, e, s.ServerID, "10.0.0.15")
	require.True(t, syncNow(t, opts(e), s.ServerID, false))
	row := srvRow(t, e, s.ServerID)
	require.Equal(t, genVolid(s.ServerID, 2), *row.IsoVolid)
	after := isoFiles(t, e, *row.IsoVolid)
	require.NotEmpty(t, row.RootPasswordHash)
	require.Contains(t, after["user-data"], row.RootPasswordHash)
	require.Equal(t, instanceID(t, before), instanceID(t, after))
}

func TestRescueEnterKeepsHash(t *testing.T) {
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, false)
	id := s.ServerID
	vmid := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(vmid)
	e.App.PVE.SetNodeVersion(vm.Node, "9.3.1")
	e.App.PVE.SetVMConfig(vmid, "onboot", "1")
	e.App.PVE.SetVMConfig(vmid, "boot", "order=scsi0;net0")
	hash := srvRow(t, e, id).RootPasswordHash

	rescueOp(t, e, id, "enter_rescue", true)
	require.Equal(t, servers.StatusRunning, status(t, e, id))
	require.False(t, srvRow(t, e, id).PasswordBooted)
	power(t, e, id, "reboot")
	require.False(t, srvRow(t, e, id).PasswordBooted, "a reboot in rescue mode boots rescue again")

	rescueOp(t, e, id, "exit_rescue", false)
	row := srvRow(t, e, id)
	require.False(t, row.PasswordBooted)
	require.Equal(t, hash, row.RootPasswordHash)

	rescueOp(t, e, id, "enter_rescue", true)
	rescueOp(t, e, id, "exit_rescue", true)
	require.Equal(t, servers.StatusRunning, status(t, e, id))
	require.True(t, srvRow(t, e, id).PasswordBooted)
}

// keylessRebuildEnv is rebuildEnv with the server's first password hash.
func keylessRebuildEnv(t *testing.T) (*testutil.ServerEnv, testutil.CreatedServer, *servers.RebuildServerWorker, string) {
	t.Helper()
	e, s, w := rebuildEnv(t)
	hash := srvRow(t, e, s.ServerID).RootPasswordHash
	require.NotEmpty(t, hash)
	return e, s, w, hash
}

func TestRebuildKeylessNewPassword(t *testing.T) {
	ctx := context.Background()
	e, s, w, old := keylessRebuildEnv(t)
	a, pw, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	require.Regexp(t, passwordRE, pw.Value)
	row := srvRow(t, e, s.ServerID)
	require.Equal(t, old, row.RootPasswordHash, "the old VM keeps its hash until the swap")
	requireHash(t, row.RebuildPasswordHash, pw.Value)

	servers.SetRebuildAfterStep(w, func(n int) {
		if n == servers.StepSwap {
			require.False(t, srvRow(t, e, s.ServerID).PasswordBooted, "the new VM hasn't started")
		}
	})
	row = finishRebuild(t, e, w, queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
	require.NotEqual(t, old, row.RootPasswordHash)
	requireHash(t, row.RootPasswordHash, pw.Value)
	require.Empty(t, row.RebuildPasswordHash)
	require.True(t, row.PasswordBooted)
	ud := userDataOf(t, e, s.ServerID)
	require.Contains(t, ud, row.RootPasswordHash)
	require.NotContains(t, ud, old)
}

func TestRebuildKeylessEmailed(t *testing.T) {
	ctx := context.Background()
	e, s, _, _ := keylessRebuildEnv(t)
	svc, box := mailService(t, e)
	user := e.App.CreateUser("maker@example.com", false)
	a, pw, err := svc.Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian", EmailUserID: user.ID})
	require.NoError(t, err)
	require.Equal(t, servers.RootPassword{Emailed: true}, pw)
	rows := mails(t, e)
	require.Len(t, rows, 1)
	require.Equal(t, a.ID, rows[0].ActionID)
	require.Equal(t, user.ID, rows[0].UserID)
	plain, err := box.Open(rows[0].Sealed)
	require.NoError(t, err)
	requireHash(t, srvRow(t, e, s.ServerID).RebuildPasswordHash, string(plain))
}

func TestRebuildWithKeyClearsHash(t *testing.T) {
	ctx := context.Background()
	e, s, w, _ := keylessRebuildEnv(t)
	e.App.Ent.Server.UpdateOneID(s.ServerID).SetSSHKeys([]string{"ssh-ed25519 AAAA me"}).SetRebuildPasswordHash("stale").ExecX(ctx)
	a, pw, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	require.Zero(t, pw)
	require.Empty(t, srvRow(t, e, s.ServerID).RebuildPasswordHash)
	row := finishRebuild(t, e, w, queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
	require.Empty(t, row.RootPasswordHash)
}

func TestRebuildFailureKeepsOldHash(t *testing.T) {
	ctx := context.Background()
	e, s, w, old := keylessRebuildEnv(t)
	a, _, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	e.App.PVE.FailNext("/resize", http.StatusInternalServerError)
	require.Error(t, w.Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, a.ID), 1)))
	row := srvRow(t, e, s.ServerID)
	require.Equal(t, old, row.RootPasswordHash)
	require.Empty(t, row.RebuildPasswordHash)
	require.True(t, row.PasswordBooted)
}

// startFault starts the VM but reports that it failed.
type startFault struct{ pve.Client }

func (c startFault) Power(ctx context.Context, node string, vmid int, op pve.PowerOp) (pve.UPID, error) {
	up, err := c.Client.Power(ctx, node, vmid, op)
	if err != nil || op != pve.PowerStart {
		return up, err
	}
	if err := c.WaitTask(ctx, node, up); err != nil {
		return "", err
	}
	return "", &pve.Error{Status: http.StatusInternalServerError, Message: "start failed"}
}

func TestRebuildFailureWithNewVMRunningMarksBooted(t *testing.T) {
	ctx := context.Background()
	e, s, _, _ := keylessRebuildEnv(t)
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	o := opts(e)
	o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return startFault{pc} }})
	a, pw, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	require.Error(t, servers.NewRebuildServerWorker(o).Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, a.ID), 1)))
	got, err := actions.Get(ctx, e.App.Ent, e.Project, a.ID)
	require.NoError(t, err)
	require.Equal(t, actions.StatusError, got.Status)
	row := srvRow(t, e, s.ServerID)
	require.Equal(t, servers.StatusRunning, string(row.Status))
	requireHash(t, row.RootPasswordHash, pw.Value)
	require.True(t, row.PasswordBooted)
}

// ownSnapshot records a snapshot of the server as it is now; booted is whether its disk had been booted.
func ownSnapshot(t *testing.T, e *testutil.ServerEnv, id int64, booted bool) {
	t.Helper()
	addSnapshot(t, e, "gold", "pve1", 10, func(c *ent.SnapshotCreate) {
		c.SetServerID(id).SetInstanceGeneration(1).SetNetworkFingerprint(fingerprintOf(t, e, id)).SetPasswordBooted(booted)
	})
}

// rebuildGold queues a rebuild from the server's own snapshot.
func rebuildGold(t *testing.T, e *testutil.ServerEnv, id int64) (servers.RebuildServerArgs, servers.RootPassword) {
	t.Helper()
	a, pw, err := serverService(e).Rebuild(context.Background(), e.Project, id, servers.RebuildSource{Snapshot: "gold"})
	require.NoError(t, err)
	return queuedArgs[servers.RebuildServerArgs](t, e, a.ID), pw
}

// requirePassword checks that the row holds hash and that its ISO carries the same; "" means neither has one.
func requirePassword(t *testing.T, e *testutil.ServerEnv, id int64, hash string) {
	t.Helper()
	row := srvRow(t, e, id)
	require.Equal(t, hash, row.RootPasswordHash)
	require.Empty(t, row.RebuildPasswordHash)
	if hash == "" {
		require.NotContains(t, userDataOf(t, e, id), "nebla-root-password")
		return
	}
	require.Contains(t, userDataOf(t, e, id), hash)
}

func TestRebuildSnapshotPassword(t *testing.T) {
	for _, tc := range []struct{ pinned, diskBooted, fresh bool }{
		{pinned: true, diskBooted: true},
		{pinned: true, diskBooted: false, fresh: true},
		{pinned: false, diskBooted: true, fresh: true},
		{pinned: false, diskBooted: false, fresh: true},
	} {
		// The server's own flag must not matter.
		for _, booted := range []bool{true, false} {
			t.Run(fmt.Sprintf("pinned=%t disk=%t server=%t", tc.pinned, tc.diskBooted, booted), func(t *testing.T) {
				e, cw := directEnv(t)
				s, _ := buildKeyless(t, e, cw, false)
				id := s.ServerID
				e.App.Ent.Server.UpdateOneID(id).SetPasswordBooted(booted).ExecX(context.Background())
				ownSnapshot(t, e, id, tc.diskBooted)
				if !tc.pinned {
					assignFloating(t, e, id, "10.0.0.15")
				}
				args, pw := rebuildGold(t, e, id)
				require.Equal(t, tc.pinned, args.InstanceGeneration > 0)
				row := finishRebuild(t, e, servers.NewRebuildServerWorker(opts(e)), args)
				if tc.fresh {
					requireHash(t, row.RootPasswordHash, pw.Value)
				} else {
					require.Zero(t, pw)
					require.Empty(t, row.RootPasswordHash)
				}
				requirePassword(t, e, id, row.RootPasswordHash)
				require.Equal(t, !tc.fresh, row.PasswordBooted)
			})
		}
	}
}

// A server rebuilt while off and put back on a disk that had booted must not get the rebuild's password there.
func TestBumpAfterReturningToBootedDisk(t *testing.T) {
	ctx := context.Background()
	e, s, w, _ := keylessRebuildEnv(t)
	id := s.ServerID
	ownSnapshot(t, e, id, true)
	power(t, e, id, "poweroff")
	a, pw, err := serverService(e).Rebuild(ctx, e.Project, id, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	row := finishRebuild(t, e, w, queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
	requireHash(t, row.RootPasswordHash, pw.Value)
	require.False(t, row.PasswordBooted)

	args, _ := rebuildGold(t, e, id)
	require.Equal(t, 1, args.InstanceGeneration)
	finishRebuild(t, e, w, args)
	require.True(t, syncNow(t, opts(e), id, true))
	requirePassword(t, e, id, "")
}

func TestRebuildPasswordAfterDroppedPin(t *testing.T) {
	for _, diskBooted := range []bool{true, false} {
		// resumed changes the network only after a first attempt wrote the pinned ISO.
		for _, resumed := range []bool{false, true} {
			t.Run(fmt.Sprintf("disk=%t resumed=%t", diskBooted, resumed), func(t *testing.T) {
				e, cw := directEnv(t)
				s, _ := buildKeyless(t, e, cw, false)
				ownSnapshot(t, e, s.ServerID, diskBooted)
				args, pw := rebuildGold(t, e, s.ServerID)
				require.Equal(t, 1, args.InstanceGeneration)
				w := servers.NewRebuildServerWorker(opts(e))
				if resumed {
					ctx, crash := context.WithCancel(context.Background())
					servers.SetRebuildAfterStep(w, func(n int) {
						if n == servers.StepFirewall {
							crash()
						}
					})
					require.Error(t, w.Work(ctx, jobOf(args, 1)))
					servers.SetRebuildAfterStep(w, nil)
				}
				assignFloating(t, e, s.ServerID, "10.0.0.15")
				row := finishRebuild(t, e, w, args)
				require.Equal(t, 2, row.InstanceGeneration, "the pin was dropped")
				if diskBooted {
					require.Empty(t, row.RootPasswordHash)
				} else {
					requireHash(t, row.RootPasswordHash, pw.Value)
				}
				requirePassword(t, e, s.ServerID, row.RootPasswordHash)
				require.Equal(t, diskBooted, row.PasswordBooted)
			})
		}
	}
}

func TestRestorePassword(t *testing.T) {
	for _, pinned := range []bool{true, false} {
		for _, diskBooted := range []bool{true, false} {
			// resumed interrupts the job between the ISO and the swap.
			for _, resumed := range []bool{false, true} {
				t.Run(fmt.Sprintf("pinned=%t disk=%t resumed=%t", pinned, diskBooted, resumed), func(t *testing.T) {
					ctx := context.Background()
					e := newRestoreEnv(t)
					id := e.s.ServerID
					e.App.PVE.SetVMStatus(vmidOf(t, e.ServerEnv, id), "stopped")
					// The server's own flag is the opposite: only the backup's counts.
					e.App.Ent.Server.UpdateOneID(id).SetStatus(server.StatusOff).SetPasswordBooted(!diskBooted).ExecX(ctx)
					want := ""
					if !diskBooted {
						want = srvRow(t, e.ServerEnv, id).RootPasswordHash
						require.NotEmpty(t, want)
					}
					fp := ""
					if pinned {
						fp = e.sameNet(t)
					}
					b := e.backUp(t, fp).Update().SetPasswordBooted(diskBooted).SaveX(ctx)
					_, j := e.request(t, b, 1)
					require.Equal(t, pinned, j.Args.InstanceGeneration > 0)
					if resumed {
						run, crash := context.WithCancel(ctx)
						servers.SetRestoreAfterStep(e.w, func(n int) {
							if n == servers.StepFirewall {
								crash()
							}
						})
						require.Error(t, e.w.Work(run, j))
						servers.SetRestoreAfterStep(e.w, nil)
					}
					require.NoError(t, e.w.Work(ctx, j))
					requirePassword(t, e.ServerEnv, id, want)
					require.Equal(t, diskBooted, srvRow(t, e.ServerEnv, id).PasswordBooted)
				})
			}
		}
	}
}

// lostAfterStart refuses the start and then stops answering.
type lostAfterStart struct {
	pve.Client
	lost bool
}

func (c *lostAfterStart) Power(ctx context.Context, node string, vmid int, op pve.PowerOp) (pve.UPID, error) {
	if op != pve.PowerStart {
		return c.Client.Power(ctx, node, vmid, op)
	}
	c.lost = true
	return "", &pve.Error{Status: http.StatusInternalServerError, Message: "start failed"}
}

func (c *lostAfterStart) VMs(ctx context.Context) ([]pve.VM, error) {
	if c.lost {
		return nil, &pve.Error{Status: http.StatusBadGateway}
	}
	return c.Client.VMs(ctx)
}

func TestRebuildFailureWithUnknownPowerKeepsUnbooted(t *testing.T) {
	ctx := context.Background()
	e, s, _, _ := keylessRebuildEnv(t)
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	hook := &lostAfterStart{Client: pc}
	o := opts(e)
	o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return hook }})
	a, _, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	require.Error(t, servers.NewRebuildServerWorker(o).Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, a.ID), 1)))
	row := srvRow(t, e, s.ServerID)
	require.Equal(t, servers.StatusRunning, string(row.Status), "the fallback")
	require.False(t, row.PasswordBooted)
}

// The installed system starts on exit but is off again before the job ends.
func TestRescueExitStoppedAfterStartMarksBooted(t *testing.T) {
	ctx := context.Background()
	e, cw := directEnv(t)
	s, _ := buildKeyless(t, e, cw, false)
	id := s.ServerID
	vmid := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(vmid)
	e.App.PVE.SetNodeVersion(vm.Node, "9.3.1")
	pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
	require.NoError(t, err)
	hook := &powerFault{Client: pc, stopped: func() { e.App.PVE.SetVMStatus(vmid, "stopped") }}
	o := opts(e)
	o.Catalog = catalog.New(o.SQL, o.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), NewClient: func(pve.Conn) pve.Client { return hook }})
	work := func(op string, start bool) {
		a := startAction(t, e, id, op, map[string]any{"start": start})
		require.NoError(t, servers.NewRescueWorker(o).Work(ctx, jobOf(queuedArgs[servers.RescueArgs](t, e, a), 1)))
	}
	work("enter_rescue", true)
	require.False(t, srvRow(t, e, id).PasswordBooted)
	hook.fault = "stopped"
	work("exit_rescue", true)
	row := srvRow(t, e, id)
	require.Equal(t, servers.StatusOff, string(row.Status))
	require.True(t, row.PasswordBooted)
}

func TestPasswordNeverPersisted(t *testing.T) {
	ctx := context.Background()
	e, s, _, _ := keylessRebuildEnv(t)
	svc := serverService(e)
	c, err := svc.CreateWithPassword(ctx, e.Project, keyless("db"))
	require.NoError(t, err)
	_, pw, err := svc.Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
	require.NoError(t, err)
	for _, q := range []string{`select string_agg(s::text, ' ') from servers s`, `select string_agg(j::text || j.args::text, ' ') from river_job j`,
		`select string_agg(a::text, ' ') from actions a`} {
		var all string
		require.NoError(t, e.App.SQL.QueryRow(q).Scan(&all))
		require.NotEmpty(t, strings.TrimSpace(all))
		for _, v := range []string{c.Password.Value, pw.Value} {
			require.NotEmpty(t, v)
			require.NotContains(t, all, v, q)
		}
	}
}

// addTestKey adds an SSH key to the project and returns its name.
func addTestKey(t *testing.T, e *testutil.ServerEnv) string {
	t.Helper()
	e.App.Ent.SSHKey.Create().SetProjectID(e.Project).SetName("laptop").SetPublicKey("ssh-ed25519 AAAA me").SetFingerprint("fp").SaveX(context.Background())
	return "laptop"
}

// requireCleared checks whether the server's ISO turns off a root login the disk may carry; it never sets a password.
func requireCleared(t *testing.T, e *testutil.ServerEnv, id int64, want bool) {
	t.Helper()
	ud := userDataOf(t, e, id)
	require.Equal(t, want, strings.Contains(ud, "00-nebla.conf"), ud)
	require.NotContains(t, ud, "PermitRootLogin yes")
	require.NotContains(t, ud, "nebla-root-password")
}

func TestCreateKeyedFromSnapshotClearsRootLogin(t *testing.T) {
	ctx := context.Background()
	create := func(t *testing.T, e *testutil.ServerEnv, cw *servers.CreateServerWorker, in servers.CreateInput) int64 {
		t.Helper()
		c, err := serverService(e).CreateWithPassword(ctx, e.Project, in)
		require.NoError(t, err)
		require.NoError(t, cw.Work(ctx, jobOf(queuedArgs[servers.CreateServerArgs](t, e, c.Action.ID), 1)))
		return c.Server.ID
	}
	t.Run("snapshot", func(t *testing.T) {
		e, cw := directEnv(t)
		snap := addSnapshot(t, e, "gold", "pve1", 10)
		in := snapIn("gold")
		in.SSHKeys, in.StartAfter = []string{addTestKey(t, e)}, false
		id := create(t, e, cw, in)
		requireCleared(t, e, id, true)

		// Still so when the snapshot is gone and the IPs change before the first boot.
		e.App.Ent.Snapshot.DeleteOneID(snap.ID).ExecX(ctx)
		assignFloating(t, e, id, "10.0.0.15")
		require.True(t, syncNow(t, opts(e), id, false))
		requireCleared(t, e, id, true)

		power(t, e, id, "poweron")
		for _, bump := range []bool{false, true} {
			assignFloating(t, e, id, map[bool]string{false: "10.0.0.16", true: "10.0.0.17"}[bump])
			require.True(t, syncNow(t, opts(e), id, bump))
			requireCleared(t, e, id, false)
		}
	})
	t.Run("own login", func(t *testing.T) {
		e, cw := directEnv(t)
		addSnapshot(t, e, "gold", "pve1", 10)
		in := snapIn("gold")
		in.UserData = "#cloud-config\nssh_pwauth: true\n"
		requireCleared(t, e, create(t, e, cw, in), true)
	})
	t.Run("keyless", func(t *testing.T) {
		e, cw := directEnv(t)
		addSnapshot(t, e, "gold", "pve1", 10)
		id := create(t, e, cw, snapIn("gold"))
		requirePassword(t, e, id, srvRow(t, e, id).RootPasswordHash)
		require.Contains(t, userDataOf(t, e, id), "PermitRootLogin yes")
	})
	t.Run("image", func(t *testing.T) {
		e, cw := directEnv(t)
		in := keyless("web")
		in.SSHKeys = []string{addTestKey(t, e)}
		id := create(t, e, cw, in)
		requireCleared(t, e, id, false)
		require.Empty(t, srvRow(t, e, id).RootPasswordHash)
	})
}

func TestRebuildKeyedClearsRootLogin(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                       string
		pinned, diskBooted, change bool
		want                       bool
	}{
		{name: "unpinned", diskBooted: true, want: true},
		{name: "pinned", pinned: true, diskBooted: true},
		{name: "pinned before its first boot", pinned: true, want: true},
		{name: "pin dropped", pinned: true, diskBooted: true, change: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, cw := directEnv(t)
			s, _ := buildKeyless(t, e, cw, false)
			id := s.ServerID
			e.App.Ent.Server.UpdateOneID(id).SetSSHKeys([]string{"ssh-ed25519 AAAA me"}).ExecX(ctx)
			ownSnapshot(t, e, id, tc.diskBooted)
			if !tc.pinned {
				assignFloating(t, e, id, "10.0.0.15")
			}
			args, pw := rebuildGold(t, e, id)
			require.Zero(t, pw)
			require.Equal(t, tc.pinned, args.InstanceGeneration > 0)
			if tc.change {
				assignFloating(t, e, id, "10.0.0.16")
			}
			finishRebuild(t, e, servers.NewRebuildServerWorker(opts(e)), args)
			requireCleared(t, e, id, tc.want)

			// The server is still off, so an IP change must not lose it.
			assignFloating(t, e, id, "10.0.0.17")
			require.True(t, syncNow(t, opts(e), id, false))
			requireCleared(t, e, id, tc.want)
		})
	}
	t.Run("image", func(t *testing.T) {
		e, s, w, _ := keylessRebuildEnv(t)
		e.App.Ent.Server.UpdateOneID(s.ServerID).SetSSHKeys([]string{"ssh-ed25519 AAAA me"}).ExecX(ctx)
		a, _, err := serverService(e).Rebuild(ctx, e.Project, s.ServerID, servers.RebuildSource{Image: "debian"})
		require.NoError(t, err)
		finishRebuild(t, e, w, queuedArgs[servers.RebuildServerArgs](t, e, a.ID))
		requireCleared(t, e, s.ServerID, false)
	})
}

func TestRestoreKeyedClearsRootLogin(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ pinned, keyed, want bool }{
		{pinned: false, keyed: true, want: true},
		{pinned: true, keyed: true},
		// The password on the disk stays the way in.
		{pinned: false, keyed: false},
	} {
		t.Run(fmt.Sprintf("pinned=%t keyed=%t", tc.pinned, tc.keyed), func(t *testing.T) {
			e := newRestoreEnv(t)
			id := e.s.ServerID
			e.App.PVE.SetVMStatus(vmidOf(t, e.ServerEnv, id), "stopped")
			u := e.App.Ent.Server.UpdateOneID(id).SetStatus(server.StatusOff)
			if tc.keyed {
				u.SetSSHKeys([]string{"ssh-ed25519 AAAA me"})
			}
			u.ExecX(ctx)
			fp := ""
			if tc.pinned {
				fp = e.sameNet(t)
			}
			_, j := e.request(t, e.backUp(t, fp).Update().SetPasswordBooted(true).SaveX(ctx), 1)
			require.NoError(t, e.w.Work(ctx, j))
			requireCleared(t, e.ServerEnv, id, tc.want)

			assignFloating(t, e.ServerEnv, id, "10.0.0.15")
			require.True(t, syncNow(t, opts(e.ServerEnv), id, false))
			requireCleared(t, e.ServerEnv, id, tc.want)
			power(t, e.ServerEnv, id, "poweron")
			assignFloating(t, e.ServerEnv, id, "10.0.0.16")
			require.True(t, syncNow(t, opts(e.ServerEnv), id, false))
			requireCleared(t, e.ServerEnv, id, false)
		})
	}
}

// Jobs queued before disk_unbooted existed count as booted.
func TestOldSwapJobsCountAsBooted(t *testing.T) {
	ctx := context.Background()
	t.Run("rebuild", func(t *testing.T) {
		e, cw := directEnv(t)
		s, _ := buildKeyless(t, e, cw, false)
		ownSnapshot(t, e, s.ServerID, true)
		args, _ := rebuildGold(t, e, s.ServerID)
		old := servers.RebuildServerArgs{ServerID: args.ServerID, ActionID: args.ActionID, ImageID: args.ImageID, SnapshotID: args.SnapshotID,
			OSFlavor: args.OSFlavor, OSVersion: args.OSVersion, TemplateVMID: args.TemplateVMID, InstanceGeneration: args.InstanceGeneration, KeepFingerprint: args.KeepFingerprint}
		require.True(t, finishRebuild(t, e, servers.NewRebuildServerWorker(opts(e)), old).PasswordBooted)
	})
	t.Run("restore", func(t *testing.T) {
		e := newRestoreEnv(t)
		e.App.PVE.SetVMStatus(vmidOf(t, e.ServerEnv, e.s.ServerID), "stopped")
		e.App.Ent.Server.UpdateOneID(e.s.ServerID).SetStatus(server.StatusOff).ExecX(ctx)
		_, j := e.request(t, e.backUp(t, e.sameNet(t)), 1)
		j.Args = servers.RestoreServerArgs{ServerID: j.Args.ServerID, ActionID: j.Args.ActionID, BackupID: j.Args.BackupID, Archive: j.Args.Archive,
			InstanceGeneration: j.Args.InstanceGeneration}
		require.NoError(t, e.w.Work(ctx, j))
		require.True(t, srvRow(t, e.ServerEnv, e.s.ServerID).PasswordBooted)
	})
}

// Once the create is committed, a failed read must not lose the password.
func TestCreateKeepsPasswordWhenReadFails(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	logs := &lockedBuf{}
	svc := servers.New(servers.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog, Projects: projects.New(e.App.Ent, projects.Options{}),
		Jobs: e.App.Jobs, Logger: slog.New(slog.NewTextHandler(logs, nil))})
	good, err := svc.CreateWithPassword(ctx, e.Project, keyless("good"))
	require.NoError(t, err)
	testutil.FailReadsAfterCreate(t, e.App, "bad", ent.TypeServer)

	c, err := svc.CreateWithPassword(ctx, e.Project, keyless("bad"))
	require.NoError(t, err)
	require.Regexp(t, passwordRE, c.Password.Value)
	require.Contains(t, logs.String(), "read a new server")
	require.NotContains(t, logs.String(), c.Password.Value)
	require.NotZero(t, c.Action.ID)
	want := good.Server
	want.ID, want.Name, want.Node, want.CreatedAt = c.Server.ID, "bad", c.Server.Node, c.Server.CreatedAt
	want.IPv4, want.IPv4ID = c.Server.IPv4, c.Server.IPv4ID
	want.Firewalls = nil
	c.Server.Firewalls = nil
	require.Equal(t, want, c.Server)
	require.NotZero(t, c.Server.ID)
	require.True(t, c.Server.IPv4.IsValid())
	require.NotZero(t, c.Server.IPv4ID)
}
