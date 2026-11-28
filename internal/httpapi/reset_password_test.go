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

package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type resetPasswordResp struct {
	Action struct {
		Command  string  `json:"command"`
		Status   string  `json:"status"`
		Finished *string `json:"finished"`
	} `json:"action"`
	RootPassword string `json:"root_password"`
}

func newResetEnv(t *testing.T) (*testutil.ServerEnv, testutil.CreatedServer) {
	t.Helper()
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	s := e.RunningServer("web")
	e.App.PVE.SetVMConfig(100+int(s.ServerID), "agent", "1")
	return e, s
}

func TestResetServerPasswordHTTP(t *testing.T) {
	e, s := newResetEnv(t)
	out := decodeJSON[resetPasswordResp](t, e.App, e.C.Send(http.MethodPost, "/v1/servers/"+itoa(s.ServerID)+"/actions/reset_password", nil), http.StatusCreated)
	require.Equal(t, "reset_password", out.Action.Command)
	require.Equal(t, "success", out.Action.Status)
	require.NotNil(t, out.Action.Finished)
	require.NotEmpty(t, out.RootPassword)
	require.Equal(t, out.RootPassword, e.App.PVE.Passwords(100 + int(s.ServerID))["root"])
}

func TestResetServerPasswordErrors(t *testing.T) {
	e, s := newResetEnv(t)
	e.App.PVE.AgentDown = map[int]bool{100 + int(s.ServerID): true}
	res := e.C.Send(http.MethodPost, "/v1/servers/"+itoa(s.ServerID)+"/actions/reset_password", nil)
	body := e.App.Body(res)
	require.Equal(t, http.StatusConflict, res.StatusCode, body)
	require.Contains(t, body, `"agent_unavailable"`)
	require.Empty(t, e.App.PVE.Passwords(100 + int(s.ServerID))["root"])

	e.App.PVE.AgentDown = nil
	e.App.PVE.FailSetUserPassword(http.StatusInternalServerError)
	res = e.C.Send(http.MethodPost, "/v1/servers/"+itoa(s.ServerID)+"/actions/reset_password", nil)
	body = e.App.Body(res)
	require.NotEmpty(t, e.App.PVE.AttemptedPassword())
	require.NotContains(t, body, e.App.PVE.AttemptedPassword())

	res = e.C.Send(http.MethodPost, "/v1/servers/999999/actions/reset_password", nil)
	require.Equal(t, http.StatusNotFound, res.StatusCode)
}

func TestResetServerPasswordReadOnlyToken(t *testing.T) {
	e, s := newResetEnv(t)
	ro := e.App.TokenClient(e.Admin.CreateToken(e.Project, "read"))
	for _, name := range []string{"reboot", "reset_password"} {
		res := ro.Send(http.MethodPost, "/v1/servers/"+itoa(s.ServerID)+"/actions/"+name, nil)
		require.Equal(t, http.StatusForbidden, res.StatusCode, name)
		require.Equal(t, "forbidden", errCode(t, e.App, res), name)
	}
}
