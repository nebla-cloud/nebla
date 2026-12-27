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

package actions_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

var codes = []string{actions.CodeFailed, actions.CodeTimedOut, actions.CodeUnreachable, actions.CodeServerMissing, actions.CodeServerGone, actions.CodeOrphaned, actions.CodeFirewallUnenforced, actions.CodePowerOffRequired, actions.CodeReleasePending,
	actions.CodeAgentDisabled, actions.CodeAgentUnavailable, actions.CodeAgentForbidden, actions.CodeUnsupportedOS,
	actions.CodeDownloadFailed, actions.CodeImageTooLarge, actions.CodeImageInvalid, actions.CodeChecksumMismatch, actions.CodeImportURLForbidden,
	actions.CodeImportUnavailable, actions.CodeQuotaExceeded, actions.CodeMoveFailed, actions.CodeMoveFailedOff,
	actions.CodeMoveNotStarted}

func TestMessageTable(t *testing.T) {
	commands := []string{"create_server", "delete_server", "rebuild_server", "change_server_type", "start_server",
		"stop_server", "shutdown_server", "reboot_server", "reset_server", "create_volume", "attach_volume", "detach_volume", "resize_volume", "delete_volume", "assign_floating_ip", "unassign_floating_ip", "delete_floating_ip",
		"something_new"}
	digit := regexp.MustCompile(`\d`)
	banned := []string{"vm", "vmid", "node", "storage", "proxmox", "pve", "template", "iso"}
	for _, cmd := range commands {
		for _, code := range codes {
			m := actions.Message(cmd, code)
			require.NotEmpty(t, m, "%s/%s", cmd, code)
			require.False(t, digit.MatchString(m), m)
			for _, w := range strings.Fields(strings.ToLower(strings.Trim(m, "."))) {
				require.NotContains(t, banned, strings.Trim(w, ".,'"), m)
			}
		}
	}
	require.Equal(t, "Couldn't reboot the server. Try again, or contact your admin.", actions.Message("reboot_server", "failed"))
	require.Equal(t, "The server no longer exists.", actions.Message("create_server", "server_gone"))
	require.Equal(t, "Couldn't attach the volume. Try again, or contact your admin.", actions.Message("attach_volume", "failed"))
	require.Equal(t, "Power off the server to attach the volume.", actions.Message("attach_volume", "power_off_required"))
	require.True(t, actions.ValidCode(actions.CodePowerOffRequired))
	require.Equal(t, "Couldn't complete the action. Try again, or contact your admin.", actions.Message("x", "failed"))
	require.Equal(t, actions.Message("delete_server", "failed"), actions.Message("delete_server", "pve_error"))
}

func TestResetPasswordMessages(t *testing.T) {
	want := map[string]string{
		"agent_disabled":    "Couldn't reset the root password because the guest agent was off for this server. It's on now. Power the server off and on once, then try again.",
		"agent_unavailable": "Couldn't reset the root password because the server's guest agent isn't responding. Install and start qemu-guest-agent on the server, then try again.",
		"agent_forbidden":   "Couldn't reset the root password because password reset isn't enabled at this server's location. Contact your admin.",
		"unsupported_os":    "Password reset isn't supported for Windows servers.",
	}
	for code, msg := range want {
		require.True(t, actions.ValidCode(code), code)
		require.Equal(t, msg, actions.Message("reset_password", code))
	}
}

func TestMoveMessages(t *testing.T) {
	require.Equal(t, "This server couldn't be moved. Nothing about it has changed.", actions.Message("move_server", actions.CodeMoveFailed))
	require.Equal(t, "This server couldn't be moved, and it is switched off now. Try starting it.", actions.Message("move_server", actions.CodeMoveFailedOff))
	require.Equal(t, "This server was moved but didn't start. Try starting it.", actions.Message("move_server", actions.CodeMoveNotStarted))
	require.Equal(t, "Couldn't move the server because the server's machine is missing. Contact your admin.",
		actions.Message("move_server", actions.CodeServerMissing))
}

func TestFailHidesDetail(t *testing.T) {
	ctx := context.Background()
	c := testutil.NewEnt(t)
	pid := project(t, c)
	a, err := actions.Create(ctx, c, pid, "reboot_server", nil)
	require.NoError(t, err)
	detail := "reboot: vm 4242 on pve-node-7 local-lvm: HTTP 500"
	require.NoError(t, actions.Fail(ctx, c, a.ID, actions.CodeTimedOut, detail))
	got := mustGet(t, c, pid, a.ID)
	require.Equal(t, &actions.Error{Code: "timed_out", Message: actions.Message("reboot_server", "timed_out"), Detail: detail}, got.Error)
	require.NotContains(t, got.Error.Message, "4242")
}

func TestLegacyCodeReadsAsFailed(t *testing.T) {
	ctx := context.Background()
	c := testutil.NewEnt(t)
	pid := project(t, c)
	a, err := actions.Create(ctx, c, pid, "create_server", nil)
	require.NoError(t, err)
	require.NoError(t, actions.Fail(ctx, c, a.ID, "pve_error", "clone: boom 4242"))
	got := mustGet(t, c, pid, a.ID)
	require.Equal(t, actions.CodeFailed, got.Error.Code)
	require.Equal(t, actions.Message("create_server", "failed"), got.Error.Message)
	require.Equal(t, "clone: boom 4242", got.Error.Detail)
}

func TestGetAnyAndListAll(t *testing.T) {
	ctx := context.Background()
	c := testutil.NewEnt(t)
	p1, p2 := project(t, c), project(t, c)
	a1, err := actions.Create(ctx, c, p1, "x", nil)
	require.NoError(t, err)
	a2, err := actions.Create(ctx, c, p2, "x", nil)
	require.NoError(t, err)

	all, total, err := actions.ListAll(ctx, c, nil, actions.ListFilter{}, 1, 50)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, []int64{a2.ID, a1.ID}, []int64{all[0].ID, all[1].ID})

	one, total, err := actions.ListAll(ctx, c, &p1, actions.ListFilter{}, 1, 50)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, a1.ID, one[0].ID)

	got, err := actions.GetAny(ctx, c, a2.ID)
	require.NoError(t, err)
	require.Equal(t, p2, got.ProjectID)
	_, err = actions.GetAny(ctx, c, a2.ID+100)
	require.Error(t, err)
}

func TestFirewallUnenforcedMessage(t *testing.T) {
	require.True(t, actions.ValidCode(actions.CodeFirewallUnenforced))
	require.Equal(t, "Firewall rules couldn't be enforced at this location; contact the administrator.",
		actions.Message("apply_firewalls", actions.CodeFirewallUnenforced))
	require.Equal(t, "Couldn't apply the firewall rules. Try again, or contact your admin.", actions.Message("apply_firewalls", actions.CodeFailed))
}

func TestReleasePendingMessage(t *testing.T) {
	require.Equal(t, "Couldn't assign the floating IP because the address is still being released from the previous server. It will finish on its own; try again later.", actions.Message("assign_floating_ip", actions.CodeReleasePending))
}

func TestShutdownTimeoutMessage(t *testing.T) {
	require.Equal(t, "The server didn't shut down within 3 minutes, so no snapshot was taken. It's still running. Power it off and try again.",
		actions.Message("create_snapshot", actions.CodeShutdownTimeout))
}
