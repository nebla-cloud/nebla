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

// ownSnapshot records a snapshot of the server as it is now.
func ownSnapshot(t *testing.T, e *testutil.ServerEnv, id int64) {
	t.Helper()
	addSnapshot(t, e, "gold", "pve1", 10, func(c *ent.SnapshotCreate) {
		c.SetServerID(id).SetInstanceGeneration(1).SetNetworkFingerprint(fingerprintOf(t, e, id))
	})
}

// queuePinned queues a rebuild from the server's own snapshot that keeps its instance-id.
func queuePinned(t *testing.T, e *testutil.ServerEnv, id int64) servers.RebuildServerArgs {
	t.Helper()
	a, pw, err := serverService(e).Rebuild(context.Background(), e.Project, id, servers.RebuildSource{Snapshot: "gold"})
	require.NoError(t, err)
	require.Zero(t, pw, "no new password")
	args := queuedArgs[servers.RebuildServerArgs](t, e, a.ID)
	require.Equal(t, 1, args.InstanceGeneration)
	return args
}

// requirePassword checks that the row holds hash and that its ISO carries the same; "" means neither has one.
func requirePassword(t *testing.T, e *testutil.ServerEnv, id int64, hash string) {
	t.Helper()
	row := srvRow(t, e, id)
	require.Equal(t, hash, row.RootPasswordHash)
	require.Empty(t, row.RebuildPasswordHash)
	if hash == "" {
		require.NotContains(t, userDataOf(t, e, id), "chpasswd")
		return
	}
	require.Contains(t, userDataOf(t, e, id), hash)
}

func TestRebuildOwnSnapshotNeverStartedKeepsPassword(t *testing.T) {
	e, cw := directEnv(t)
	s, pw := buildKeyless(t, e, cw, false)
	hash := srvRow(t, e, s.ServerID).RootPasswordHash
	ownSnapshot(t, e, s.ServerID)
	row := finishRebuild(t, e, servers.NewRebuildServerWorker(opts(e)), queuePinned(t, e, s.ServerID))
	require.Equal(t, 1, row.InstanceGeneration)
	requirePassword(t, e, s.ServerID, hash)
	requireHash(t, row.RootPasswordHash, pw.Value)
	require.False(t, row.PasswordBooted)
}

func TestRebuildOwnSnapshotStartedKeepsPassword(t *testing.T) {
	e, s, w, hash := keylessRebuildEnv(t)
	ownSnapshot(t, e, s.ServerID)
	servers.SetRebuildAfterStep(w, func(n int) {
		if n == servers.StepSwap {
			require.True(t, srvRow(t, e, s.ServerID).PasswordBooted, "the swap leaves it alone")
		}
	})
	row := finishRebuild(t, e, w, queuePinned(t, e, s.ServerID))
	requirePassword(t, e, s.ServerID, hash)
	require.True(t, row.PasswordBooted)

	require.True(t, syncNow(t, opts(e), s.ServerID, true))
	requirePassword(t, e, s.ServerID, "")
}

func TestRebuildPasswordAfterDroppedPin(t *testing.T) {
	for _, started := range []bool{true, false} {
		// resumed changes the network only after a first attempt wrote the pinned ISO.
		for _, resumed := range []bool{false, true} {
			t.Run(fmt.Sprintf("started=%t resumed=%t", started, resumed), func(t *testing.T) {
				e, cw := directEnv(t)
				s, _ := buildKeyless(t, e, cw, started)
				want := ""
				if !started {
					want = srvRow(t, e, s.ServerID).RootPasswordHash
				}
				ownSnapshot(t, e, s.ServerID)
				args := queuePinned(t, e, s.ServerID)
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
				requirePassword(t, e, s.ServerID, want)
				require.Equal(t, started, row.PasswordBooted)
			})
		}
	}
}

func TestRestorePassword(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		pinned, booted, kept bool
	}{
		{"pinned, started", true, true, true},
		{"pinned, never started", true, false, true},
		{"new instance, started", false, true, false},
		{"new instance, never started", false, false, true},
	} {
		// resumed interrupts the job between the ISO and the swap.
		for _, resumed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, resumed=%t", tc.name, resumed), func(t *testing.T) {
				ctx := context.Background()
				e := newRestoreEnv(t)
				id := e.s.ServerID
				e.App.PVE.SetVMStatus(vmidOf(t, e.ServerEnv, id), "stopped")
				e.App.Ent.Server.UpdateOneID(id).SetStatus(server.StatusOff).SetPasswordBooted(tc.booted).ExecX(ctx)
				want := ""
				if tc.kept {
					want = srvRow(t, e.ServerEnv, id).RootPasswordHash
					require.NotEmpty(t, want)
				}
				fp := ""
				if tc.pinned {
					fp = e.sameNet(t)
				}
				_, j := e.request(t, e.backUp(t, fp), 1)
				require.Equal(t, tc.pinned, j.Args.InstanceGeneration > 0)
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
				require.Equal(t, tc.pinned && tc.booted, srvRow(t, e.ServerEnv, id).PasswordBooted)
			})
		}
	}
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
