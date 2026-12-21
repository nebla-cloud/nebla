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
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestRescueLifecycle(t *testing.T) {
	e := workerEnv(t, nil)
	s := e.CreateServer("broken", nil)
	waitOK(t, e, s.ActionID)
	id := s.ServerID
	vmid := vmidOf(t, e, id)
	vm, _ := e.App.PVE.VM(vmid)
	e.App.PVE.SetNodeVersion(vm.Node, "9.2.32")
	e.App.PVE.SetVMConfig(vmid, "onboot", "1")
	e.App.PVE.SetVMConfig(vmid, "boot", "order=scsi0;net0")
	res := act(e, id, "enter_rescue", map[string]any{})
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
