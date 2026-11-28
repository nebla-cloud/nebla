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
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/reconcile"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

var passwordRE = regexp.MustCompile(`^[A-HJ-NP-Za-km-z2-9]{5}(-[A-HJ-NP-Za-km-z2-9]{5}){3}$`)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type resetEnv struct {
	*testutil.ServerEnv
	svc  *servers.Service
	logs *lockedBuf
	srv  testutil.CreatedServer
	vmid int
}

// newResetEnv has a running server whose guest agent is on.
func newResetEnv(t *testing.T) *resetEnv {
	t.Helper()
	e := newEnv(t)
	logs := &lockedBuf{}
	svc := servers.New(servers.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	srv := e.RunningServer("web")
	vmid := 100 + int(srv.ServerID)
	e.App.PVE.SetVMConfig(vmid, "agent", "1")
	return &resetEnv{ServerEnv: e, svc: svc, logs: logs, srv: srv, vmid: vmid}
}

func (e *resetEnv) reset(ctx context.Context) (actions.Action, string, error) {
	return e.svc.ResetPassword(ctx, e.Project, e.srv.ServerID)
}

func (e *resetEnv) assertNoPassword(t *testing.T, pw string, act actions.Action) {
	t.Helper()
	require.NotEmpty(t, pw)
	require.NotContains(t, e.logs.String(), pw)
	for _, c := range e.App.PVE.Calls() {
		require.NotContains(t, c, pw)
	}
	row, err := e.App.Ent.Action.Get(context.Background(), act.ID)
	require.NoError(t, err)
	if row.ErrorMessage != nil {
		require.NotContains(t, *row.ErrorMessage, pw)
	}
	if act.Error != nil {
		require.NotContains(t, act.Error.Message+act.Error.Detail, pw)
	}
}

func (e *resetEnv) configWrites() int {
	n := 0
	for _, c := range e.App.PVE.Calls() {
		if !strings.HasPrefix(c, "GET ") && strings.HasSuffix(c, "/config") {
			n++
		}
	}
	return n
}

func requireResetErr(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.Equal(t, status, ae.Status)
	require.Equal(t, code, ae.Code)
}

func TestResetPasswordSuccess(t *testing.T) {
	e := newResetEnv(t)
	act, pw, err := e.reset(context.Background())
	require.NoError(t, err)
	require.Equal(t, "reset_password", act.Command)
	require.Equal(t, "success", act.Status)
	require.Equal(t, 100, act.Progress)
	require.NotNil(t, act.Finished)
	require.Regexp(t, passwordRE, pw)
	require.Equal(t, pw, e.App.PVE.Passwords(e.vmid)["root"])
	e.assertNoPassword(t, pw, act)
	require.NotContains(t, e.logs.String(), "already settled")
}

func TestResetPasswordWindows(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetVMConfig(e.vmid, "ostype", "win11")
	act, pw, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusConflict, "unsupported_os")
	require.Empty(t, pw)
	require.Equal(t, "error", act.Status)
	require.Equal(t, "unsupported_os", act.Error.Code)
	require.Empty(t, e.App.PVE.Passwords(e.vmid))
}

func TestResetPasswordAgentOff(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetVMConfig(e.vmid, "agent", "")
	act, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusConflict, "agent_disabled")
	require.Equal(t, "agent_disabled", act.Error.Code)
	pc, err := e.App.Catalog.ProxmoxFor(context.Background(), e.Location)
	require.NoError(t, err)
	cfg, err := pc.Config(context.Background(), "pve1", e.vmid)
	require.NoError(t, err)
	require.Equal(t, "1", cfg["agent"])
	require.Empty(t, e.App.PVE.Passwords(e.vmid))
}

func TestResetPasswordAgentPendingStillDisabled(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetVMConfig(e.vmid, "agent", "")
	_, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusConflict, "agent_disabled")
	writes := e.configWrites()
	require.Positive(t, writes)
	act, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusConflict, "agent_disabled")
	require.Equal(t, "agent_disabled", act.Error.Code)
	require.Equal(t, writes, e.configWrites())
}

func TestResetPasswordAgentDown(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.AgentDown = map[int]bool{e.vmid: true}
	act, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusConflict, "agent_unavailable")
	require.Equal(t, "agent_unavailable", act.Error.Code)
}

func TestResetPasswordForbiddenFlag(t *testing.T) {
	e := newResetEnv(t)
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetPasswordResetOk(false).Exec(context.Background()))
	before := len(e.App.PVE.Calls())
	act, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusForbidden, "agent_forbidden")
	require.Equal(t, "agent_forbidden", act.Error.Code)
	for _, c := range e.App.PVE.Calls()[before:] {
		require.NotContains(t, c, "/agent/")
	}
}

func TestResetPasswordForbidden403(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.DenyGuestAgent = true
	act, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusForbidden, "agent_forbidden")
	require.Equal(t, "agent_forbidden", act.Error.Code)
}

func TestResetPasswordSetPasswordFailureLeaksNothing(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.FailSetUserPassword(http.StatusInternalServerError)
	act, pw, err := e.reset(context.Background())
	require.Empty(t, pw)
	attempted := e.App.PVE.AttemptedPassword()
	require.Regexp(t, passwordRE, attempted)
	var ae apierr.E
	require.ErrorAs(t, err, &ae)
	require.NotContains(t, ae.Msg+ae.Code, attempted)
	require.Equal(t, "error", act.Status)
	require.Equal(t, "failed", act.Error.Code)
	require.Equal(t, "set user password: status 500", act.Error.Detail)
	e.assertNoPassword(t, attempted, act)
	require.Empty(t, e.App.PVE.Passwords(e.vmid))
}

func TestResetPasswordUnreachable(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetDown(true)
	act, pw, err := e.reset(context.Background())
	require.Empty(t, pw)
	require.Error(t, err)
	require.Equal(t, "error", act.Status)
	require.Equal(t, "unreachable", act.Error.Code)
	requireResetErr(t, err, http.StatusServiceUnavailable, "pve_unreachable")
	e.assertNoPassword(t, "unused-"+strings.Repeat("x", 8), act)
}

func TestResetPasswordNotRunning(t *testing.T) {
	e := newResetEnv(t)
	ctx := context.Background()
	require.NoError(t, e.App.Ent.Server.UpdateOneID(e.srv.ServerID).SetStatus(server.StatusOff).Exec(ctx))
	_, _, err := e.reset(ctx)
	requireResetErr(t, err, http.StatusConflict, "server_not_running")
	n, err := e.App.Ent.Action.Query().Count(ctx)
	require.NoError(t, err)
	before := n

	require.NoError(t, e.App.Ent.Server.UpdateOneID(e.srv.ServerID).SetStatus(server.StatusRunning).Exec(ctx))
	_, err = actions.Create(ctx, e.App.Ent, e.Project, "reboot_server", []actions.Resource{{ID: e.srv.ServerID, Type: servers.ResourceType}})
	require.NoError(t, err)
	_, _, err = e.reset(ctx)
	requireResetErr(t, err, http.StatusConflict, "locked")
	n, err = e.App.Ent.Action.Query().Count(ctx)
	require.NoError(t, err)
	require.Equal(t, before+1, n)
}

func TestResetPasswordVMStopped(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetVMStatus(e.vmid, "stopped")
	act, pw, err := e.reset(context.Background())
	require.Empty(t, pw)
	requireResetErr(t, err, http.StatusConflict, "server_not_running")
	require.Equal(t, "error", act.Status)
	require.Equal(t, "failed", act.Error.Code)
	require.Equal(t, "vm is not running", act.Error.Detail)
}

func TestResetPasswordRateLimit(t *testing.T) {
	e := newResetEnv(t)
	for range 5 {
		_, _, err := e.reset(context.Background())
		require.NoError(t, err)
	}
	_, _, err := e.reset(context.Background())
	requireResetErr(t, err, http.StatusTooManyRequests, "rate_limited")
}

func TestResetPasswordCanceledRequestStillFinishes(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetAgentDelay(300 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	act, pw, err := e.reset(ctx)
	require.NoError(t, err)
	require.Equal(t, "success", act.Status)
	require.Equal(t, pw, e.App.PVE.Passwords(e.vmid)["root"])
	row, err := e.App.Ent.Action.Get(context.Background(), act.ID)
	require.NoError(t, err)
	require.Equal(t, "success", string(row.Status))
}

func TestResetPasswordSurvivesRescue(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.SetAgentDelay(500 * time.Millisecond)
	r := reconcile.New(reconcile.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog, Logger: slog.New(slog.DiscardHandler)})
	type result struct {
		act actions.Action
		pw  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		a, pw, err := e.reset(context.Background())
		done <- result{a, pw, err}
	}()
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, r.RescueAll(context.Background()))
	_, err := e.App.Jobs.FailOrphanedActions(context.Background())
	require.NoError(t, err)
	res := <-done
	require.NoError(t, res.err)
	require.Equal(t, "success", res.act.Status)
	require.Equal(t, res.pw, e.App.PVE.Passwords(e.vmid)["root"])
}

func TestGeneratePassword(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		pw, err := servers.GeneratePassword()
		require.NoError(t, err)
		require.Regexp(t, passwordRE, pw)
		require.False(t, seen[pw])
		seen[pw] = true
	}
}

func TestResetPasswordSettleFailureStillReturnsAction(t *testing.T) {
	e := newResetEnv(t)
	act, _, err := e.reset(context.Background())
	require.NoError(t, err)
	require.NoError(t, e.App.Ent.Close())
	done := e.svc.SettleSuccess(context.Background(), e.Project, actions.Action{ID: act.ID, Command: act.Command, Status: "running"})
	require.Equal(t, "success", done.Status)
	require.Equal(t, 100, done.Progress)
	require.NotNil(t, done.Finished)
	require.Contains(t, e.logs.String(), "settle action")
	require.Contains(t, e.logs.String(), "action_id")
}

func TestResetPasswordFailureDetailTrimmed(t *testing.T) {
	e := newResetEnv(t)
	e.App.PVE.AgentDown = map[int]bool{e.vmid: true}
	act, _, err := e.reset(context.Background())
	require.Error(t, err)
	require.Equal(t, strings.TrimSpace(act.Error.Detail), act.Error.Detail)
	require.NotEmpty(t, act.Error.Detail)
}
