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

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/sdk/nebla"
)

func runningServer(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	if _, errOut, code := h.run(createArgs("web1")...); code != 0 {
		t.Fatalf("create: %d %q", code, errOut)
	}
	return h
}

func statusOf(t *testing.T, h *harness) string {
	t.Helper()
	out, _, code := h.run("server", "describe", "web1")
	if code != 0 {
		t.Fatalf("describe: %d", code)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "Status:") {
			return strings.TrimSpace(strings.TrimPrefix(l, "Status:"))
		}
	}
	t.Fatalf("no status in %q", out)
	return ""
}

func actionJSON(t *testing.T, h *harness, args ...string) nebla.Action {
	t.Helper()
	out, errOut, code := h.run(append([]string{"-o", "json", "server"}, args...)...)
	if code != 0 {
		t.Fatalf("%v: %d %q %q", args, code, out, errOut)
	}
	var a nebla.Action
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("%v: not an action: %v %q", args, err, out)
	}
	return a
}

func TestServerPowerCycle(t *testing.T) {
	h := runningServer(t)
	steps := []struct{ cmd, command, msg, status string }{
		{"poweroff", "stop_server", "powered off", "off"},
		{"poweron", "start_server", "powered on", "running"},
		{"reboot", "reboot_server", "rebooted", "running"},
		{"reset", "reset_server", "reset", "running"},
		{"shutdown", "shutdown_server", "shut down", "off"},
	}
	for _, s := range steps {
		if a := actionJSON(t, h, s.cmd, "web1"); a.Command != s.command || a.Status != nebla.ActionStatusSuccess {
			t.Fatalf("%s: command %q status %q", s.cmd, a.Command, a.Status)
		}
		if got := statusOf(t, h); got != s.status {
			t.Fatalf("after %s: status %q, want %q", s.cmd, got, s.status)
		}
	}
	for _, s := range []struct{ cmd, msg string }{{"poweron", "powered on"}, {"shutdown", "shut down"}} {
		out, errOut, code := h.run("server", s.cmd, "web1")
		if code != 0 || strings.TrimSpace(out) != "Server web1 "+s.msg {
			t.Fatalf("%s: %d %q %q", s.cmd, code, out, errOut)
		}
	}
}

func TestServerRebuild(t *testing.T) {
	h := runningServer(t)
	h.Env.Admin.CreateImage("debian", h.Env.Location, testutil.TemplateVMID)
	out, errOut, code := h.run("server", "rebuild", "web1", "--image", "debian")
	if code != 0 || !strings.HasSuffix(out, "\nServer web1 rebuilt from debian\n") {
		t.Fatalf("rebuild: %d %q %q", code, out, errOut)
	}
	out, _, _ = h.run("server", "describe", "web1")
	if !strings.Contains(out, "Image:") || !strings.Contains(out, "debian") {
		t.Fatalf("describe after rebuild: %q", out)
	}
	if a := actionJSON(t, h, "rebuild", "web1", "--image", "ubuntu"); a.Command != "rebuild_server" {
		t.Fatalf("command %q", a.Command)
	}
}

func TestServerRebuildRootPassword(t *testing.T) {
	h := runningServer(t)
	for _, extra := range [][]string{nil, {"--no-wait"}} {
		args := append([]string{"server", "rebuild", "web1", "--image", "ubuntu"}, extra...)
		out, errOut, code := h.run(args...)
		if code != 0 {
			t.Fatalf("rebuild: %d %q", code, errOut)
		}
		requirePasswordShown(t, out, errOut)
		waitRebuilt(t, h)
		out, errOut, code = h.run(append([]string{"-o", "json"}, args...)...)
		if code != 0 {
			t.Fatalf("rebuild: %d %q", code, errOut)
		}
		// Scripts read the action's fields at the top level.
		if doc := requirePasswordJSON(t, out, errOut); doc["command"] != "rebuild_server" || doc["id"] == nil {
			t.Fatalf("not an action: %q", out)
		}
		waitRebuilt(t, h)
	}
}

// waitRebuilt blocks until web1 is running again after a --no-wait rebuild.
func waitRebuilt(t *testing.T, h *harness) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); statusOf(t, h) != "running"; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("web1 did not finish rebuilding")
		}
	}
}

func TestServerRebuildRootPasswordSurvivesFailedWait(t *testing.T) {
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			h := newHarnessQueueOnly(t)
			h.Env.RunningServer("web1")
			stop := failRunningActions(t, h)
			out, errOut, code := h.run("-o", format, "server", "rebuild", "web1", "--image", "ubuntu")
			stop()
			if code != 1 {
				t.Fatalf("rebuild: %d %q", code, errOut)
			}
			if format == "json" {
				requirePasswordJSON(t, out, errOut)
				return
			}
			requirePasswordShown(t, out, errOut)
		})
	}
}

func TestChangeTypeNeedsStopped(t *testing.T) {
	h := runningServer(t)
	h.Env.Admin.CreateServerType("medium", 4, 4096, 40)
	out, errOut, code := h.run("server", "change-type", "web1", "--type", "medium")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "error: ") {
		t.Fatalf("running: %d %q %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "the server must be stopped") {
		t.Fatalf("409 message not shown: %q", errOut)
	}
	if _, errOut, code = h.run("server", "poweroff", "web1"); code != 0 {
		t.Fatalf("poweroff: %d %q", code, errOut)
	}
	out, errOut, code = h.run("server", "change-type", "web1", "--type", "medium", "--upgrade-disk")
	if code != 0 || strings.TrimSpace(out) != "Server web1 changed to medium" {
		t.Fatalf("change-type: %d %q %q", code, out, errOut)
	}
	out, _, _ = h.run("server", "describe", "web1")
	if !strings.Contains(out, "medium") {
		t.Fatalf("describe: %q", out)
	}
}

func TestActionCommandNoWait(t *testing.T) {
	h := runningServer(t)
	out, errOut, code := h.run("-o", "json", "server", "poweroff", "web1", "--no-wait")
	if code != 0 {
		t.Fatalf("poweroff: %d %q", code, errOut)
	}
	var a nebla.Action
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("not an action: %v %q", err, out)
	}
	if a.Status != nebla.ActionStatusRunning && a.Status != nebla.ActionStatusSuccess {
		t.Fatalf("status %q", a.Status)
	}
}

func resetPasswordServer(t *testing.T) (*harness, int) {
	t.Helper()
	h := runningServer(t)
	vmid := *h.Env.App.Ent.Server.Query().OnlyX(context.Background()).Vmid
	h.Env.App.PVE.SetVMConfig(vmid, "agent", "1")
	return h, vmid
}

func TestServerResetPasswordConfirms(t *testing.T) {
	h, vmid := resetPasswordServer(t)
	_, errOut, code := h.runEnv(nil, "n\n", "server", "reset-password", "web1")
	if code == 0 || !strings.Contains(errOut, "Reset the root password of web1? The old password stops working.") {
		t.Fatalf("declined: %d %q", code, errOut)
	}
	if h.Env.App.PVE.Passwords(vmid)["root"] != "" {
		t.Fatal("declined reset changed the password")
	}
}

func TestServerResetPasswordText(t *testing.T) {
	h, vmid := resetPasswordServer(t)
	out, errOut, code := h.run("server", "reset-password", "web1", "--yes")
	if code != 0 {
		t.Fatalf("reset: %d %q %q", code, out, errOut)
	}
	pw := h.Env.App.PVE.Passwords(vmid)["root"]
	if pw == "" || out != "Root password: "+pw+"\n" {
		t.Fatalf("stdout %q, password %q", out, pw)
	}
	if !strings.Contains(errOut, "Shown once. Save it now.") || strings.Contains(errOut, pw) {
		t.Fatalf("stderr %q", errOut)
	}
}

func TestServerResetPasswordJSON(t *testing.T) {
	h, _ := resetPasswordServer(t)
	out, errOut, code := h.run("-o", "json", "server", "reset-password", "web1", "-y")
	if code != 0 {
		t.Fatalf("reset: %d %q", code, errOut)
	}
	var v struct {
		Action       nebla.Action `json:"action"`
		RootPassword string       `json:"root_password"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.RootPassword == "" || v.Action.Command != "reset_password" {
		t.Fatalf("%v %q", err, out)
	}
	if !strings.Contains(out, `"root_password"`) {
		t.Fatalf("no root_password key: %q", out)
	}
}

func TestServerResetPasswordError(t *testing.T) {
	h, vmid := resetPasswordServer(t)
	h.Env.App.PVE.AgentDown = map[int]bool{vmid: true}
	out, errOut, code := h.run("server", "reset-password", "web1", "--yes")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "error: ") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestServerRescue(t *testing.T) {
	h := runningServer(t)
	row := h.Env.App.Ent.Server.Query().OnlyX(context.Background())
	h.Env.App.PVE.SetNodeVersion(row.Node, "9.2.32")
	if _, _, code := h.runEnv(nil, "n\n", "server", "enter-rescue", "web1"); code == 0 {
		t.Fatal("declined rescue succeeded")
	}
	out, errOut, code := h.run("server", "enter-rescue", "web1", "--yes")
	if code != 0 || strings.Count(out, "Root console password (shown once)") != 1 || strings.Contains(errOut, "Root console password") {
		t.Fatalf("entry failed, exit %d", code)
	}
	if _, _, code = h.run("server", "exit-rescue", "web1", "--no-start", "--yes"); code != 0 {
		t.Fatalf("exit failed, exit %d", code)
	}
	if statusOf(t, h) != "off" {
		t.Fatal("server started despite --no-start")
	}
}
