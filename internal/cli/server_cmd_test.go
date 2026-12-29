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
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/sdk/nebla"
)

func createArgs(name string, extra ...string) []string {
	return append([]string{"server", "create", "--name", name, "--type", "small", "--image", "ubuntu", "--location", "eu-1"}, extra...)
}

func TestServerCreateWaits(t *testing.T) {
	h := newHarness(t)
	out, errOut, code := h.run(createArgs("web1")...)
	if code != 0 || !strings.Contains(out, "Server ") || !strings.Contains(out, " created") || !strings.Contains(out, "IPv4: 10.0.0.10") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	out, _, code = h.run("server", "list")
	if code != 0 || !strings.Contains(out, "web1") || !strings.Contains(out, "running") {
		t.Fatalf("list: %d %q", code, out)
	}
}

func TestServerCreateJSONIsClean(t *testing.T) {
	h := newHarness(t)
	out, errOut, code := h.run(append([]string{"-o", "json"}, createArgs("web1")...)...)
	if code != 0 {
		t.Fatalf("create: %d %q", code, errOut)
	}
	var doc struct {
		Server      nebla.Server   `json:"server"`
		Action      nebla.Action   `json:"action"`
		NextActions []nebla.Action `json:"next_actions"`
	}
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&doc); err != nil || dec.More() {
		t.Fatalf("stdout is not one JSON document: %v %q", err, out)
	}
	if doc.Server.Status != "running" || doc.Action.Status != nebla.ActionStatusSuccess {
		t.Fatalf("got server %q action %q", doc.Server.Status, doc.Action.Status)
	}
	for _, a := range doc.NextActions {
		if a.Status != nebla.ActionStatusSuccess {
			t.Fatalf("next action %d is %q", a.ID, a.Status)
		}
	}
	if !strings.Contains(errOut, "Waiting for") {
		t.Fatalf("no progress on stderr: %q", errOut)
	}
}

func TestServerCreateNoWait(t *testing.T) {
	h := newHarnessQueueOnly(t)
	out, errOut, code := h.run(createArgs("web1", "--no-wait")...)
	if code != 0 || !strings.Contains(out, "is being created (action ") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	out, _, _ = h.run("server", "list")
	if strings.Contains(out, "running") {
		t.Fatalf("server should not be running yet: %q", out)
	}
}

func TestServerCreateUnknownImage(t *testing.T) {
	h := newHarness(t)
	args := createArgs("web1")
	args[7] = "nope"
	out, errOut, code := h.run(args...)
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "error: ") {
		t.Fatalf("got %d %q %q", code, out, errOut)
	}
}

func TestServerCreateBadLabel(t *testing.T) {
	h := newHarness(t)
	_, errOut, code := h.run(createArgs("web1", "--label", "x")...)
	if code != 1 || !strings.Contains(errOut, `invalid label "x": want key=value`) {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func TestServerDescribeAndRename(t *testing.T) {
	h := newHarness(t)
	if _, e, code := h.run(createArgs("web1", "--label", "env=prod")...); code != 0 {
		t.Fatal(e)
	}
	out, _, code := h.run("server", "describe", "web1")
	for _, want := range []string{"Location:", "eu-1", "Type:", "small (2 cores, 2 GB, 20 GB)", "env=prod"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("describe missing %q: %d %q", want, code, out)
		}
	}
	out, errOut, code := h.run("server", "rename", "web1", "web2")
	if code != 0 || !strings.Contains(out, "Server web1 renamed to web2") {
		t.Fatalf("rename: %d %q %q", code, out, errOut)
	}
	if _, e, code := h.run("server", "describe", "web2"); code != 0 {
		t.Fatal(e)
	}
	_, errOut, code = h.run("server", "describe", "web1")
	if code != 1 || !strings.Contains(errOut, `server "web1" not found`) {
		t.Fatalf("describe old: %d %q", code, errOut)
	}
}

func TestServerListFilters(t *testing.T) {
	h := newHarness(t)
	if _, e, code := h.run(createArgs("web1", "--label", "env=prod")...); code != 0 {
		t.Fatal(e)
	}
	if _, e, code := h.run(createArgs("web2")...); code != 0 {
		t.Fatal(e)
	}
	out, _, code := h.run("server", "list", "--selector", "env=prod")
	if code != 0 || !strings.Contains(out, "web1") || strings.Contains(out, "web2") {
		t.Fatalf("selector: %d %q", code, out)
	}
	out, _, code = h.run("server", "list", "--status", "running", "--no-header")
	if code != 0 || !strings.Contains(out, "web1") || !strings.Contains(out, "web2") {
		t.Fatalf("status: %d %q", code, out)
	}
	out, _, code = h.run("server", "list", "--status", "off")
	if code != 0 || strings.Contains(out, "web1") {
		t.Fatalf("status off: %d %q", code, out)
	}
}

func TestServerDelete(t *testing.T) {
	h := newHarness(t)
	if _, e, code := h.run(createArgs("web1")...); code != 0 {
		t.Fatal(e)
	}
	out, errOut, code := h.run("server", "delete", "web1")
	if code != 0 || !strings.Contains(out, "Server web1 deleted") {
		t.Fatalf("delete: %d %q %q", code, out, errOut)
	}
	out, _, code = h.run("server", "list", "--no-header")
	if code != 0 || strings.TrimSpace(out) != "" {
		t.Fatalf("list: %d %q", code, out)
	}
}

// failRunningActions fails the first running action that shows up, until the returned stop is called.
func failRunningActions(t *testing.T, h *harness) (stop func()) {
	t.Helper()
	ctx := context.Background()
	quit := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			ids, _ := h.Env.App.Ent.Action.Query().Where(action.StatusEQ(action.StatusRunning)).IDs(ctx)
			if len(ids) > 0 {
				for _, id := range ids {
					_ = actions.Fail(ctx, h.Env.App.Ent, id, actions.CodeFailed, "boom")
				}
				return
			}
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	return func() { close(quit); <-finished }
}

func TestServerCreateWaitFailureNamesServer(t *testing.T) {
	h := newHarnessQueueOnly(t)
	stop := failRunningActions(t, h)
	_, errOut, code := h.run(createArgs("web1")...)
	stop()
	if code != 1 || !regexp.MustCompile(`server \d+ was created, but:`).MatchString(errOut) || !strings.Contains(errOut, "Couldn't create the server") {
		t.Fatalf("got %d %q", code, errOut)
	}
}

const shownOnce = "Shown once. Save it now.\n"

var rootPasswordLine = regexp.MustCompile(`(?m)^Root password: \S+$`)

// requirePasswordShown checks table output has the password once, warned about before any waiting.
func requirePasswordShown(t *testing.T, out, errOut string) {
	t.Helper()
	if len(rootPasswordLine.FindAllString(out, -1)) != 1 || strings.Count(errOut, shownOnce) != 1 || waitedBefore(errOut, shownOnce) {
		t.Fatalf("password not shown first: %q %q", out, errOut)
	}
}

func waitedBefore(errOut, s string) bool {
	i := strings.Index(errOut, "Waiting for")
	return i >= 0 && i < strings.Index(errOut, s)
}

// requirePasswordJSON checks stdout is one JSON object with a root password and nothing else mentions it.
func requirePasswordJSON(t *testing.T, out, errOut string) map[string]any {
	t.Helper()
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&doc); err != nil || dec.More() {
		t.Fatalf("stdout is not one JSON document: %v %q %q", err, out, errOut)
	}
	pw, _ := doc["root_password"].(string)
	if pw == "" || doc["root_password_emailed"] != false || strings.Contains(errOut, pw) || strings.Contains(errOut, shownOnce) {
		t.Fatalf("bad password output: %q %q", out, errOut)
	}
	return doc
}

func TestServerCreateRootPassword(t *testing.T) {
	for name, extra := range map[string][]string{"wait": nil, "no wait": {"--no-wait"}} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			out, errOut, code := h.run(createArgs("web1", extra...)...)
			if code != 0 {
				t.Fatalf("create: %d %q", code, errOut)
			}
			requirePasswordShown(t, out, errOut)
			if !strings.HasPrefix(out, "Root password: ") {
				t.Fatalf("password not first: %q", out)
			}
			out, errOut, code = h.run(append([]string{"-o", "json"}, createArgs("web2", extra...)...)...)
			if code != 0 {
				t.Fatalf("create: %d %q", code, errOut)
			}
			requirePasswordJSON(t, out, errOut)
		})
	}
}

func TestServerCreateRootPasswordSurvivesFailedWait(t *testing.T) {
	h := newHarnessQueueOnly(t)
	stop := failRunningActions(t, h)
	out, errOut, code := h.run(createArgs("web1")...)
	stop()
	if code != 1 {
		t.Fatalf("create: %d %q", code, errOut)
	}
	requirePasswordShown(t, out, errOut)

	stop = failRunningActions(t, h)
	out, errOut, code = h.run(append([]string{"-o", "json"}, createArgs("web2")...)...)
	stop()
	if code != 1 || !strings.Contains(errOut, "was created, but:") {
		t.Fatalf("create: %d %q", code, errOut)
	}
	requirePasswordJSON(t, out, errOut)
}

func TestServerCreateWithSSHKeyPrintsNoPassword(t *testing.T) {
	h := newHarness(t)
	addCLISSHKey(t, h)
	out, errOut, code := h.run(createArgs("web1", "--ssh-key", "laptop")...)
	if code != 0 || strings.Contains(out, "password") || strings.Contains(errOut, "Shown once") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	out, errOut, code = h.run("server", "rebuild", "web1", "--image", "ubuntu")
	if code != 0 || strings.Contains(out, "password") || strings.Contains(errOut, "Shown once") {
		t.Fatalf("rebuild: %d %q %q", code, out, errOut)
	}
}

func addCLISSHKey(t *testing.T, h *harness) {
	t.Helper()
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEitjHs2CVYuPRJOo7j82cP3igjHJ0mw8PdzbkSu+IJr test"
	if _, errOut, code := h.run("ssh-key", "create", "--name", "laptop", "--public-key", key); code != 0 {
		t.Fatalf("ssh key: %d %q", code, errOut)
	}
}
