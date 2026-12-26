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
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/ent/server"
)

func TestPlacementGroupCommands(t *testing.T) {
	h := newFIPHarness(t)
	if out, errOut, code := h.run("placement-group", "create", "--name", "db", "--label", "env=prod"); code != 0 || out != "Placement group db created\n" {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	out, _, code := h.run("placement-group", "list", "-l", "env=prod")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 {
		t.Fatalf("list: %d %q", code, out)
	}
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "ID NAME SERVERS SEPARATED" {
		t.Fatalf("header %q", got)
	}
	if f := strings.Fields(lines[1]); f[1] != "db" || f[2] != "0" || f[3] != "yes" {
		t.Fatalf("row %q", lines[1])
	}
	if out, errOut, code := h.run("placement-group", "update", "db"); code == 0 || !strings.Contains(errOut, "nothing to update") {
		t.Fatalf("empty update: %d %q %q", code, out, errOut)
	}
	if out, errOut, code := h.run("placement-group", "update", "db", "--name", "data"); code != 0 || out != "Placement group data updated\n" {
		t.Fatalf("update: %d %q %q", code, out, errOut)
	}
	if out, errOut, code := h.run("placement-group", "delete", "data"); code != 0 || out != "Placement group data deleted\n" {
		t.Fatalf("delete: %d %q %q", code, out, errOut)
	}
	if out, _, _ := h.run("placement-group", "list"); strings.Contains(out, "data") {
		t.Fatalf("still listed: %q", out)
	}
}

func TestServerPlacementGroupCommands(t *testing.T) {
	h := newFIPHarness(t)
	h.Env.RunningServer("db-1")
	if _, errOut, code := h.run("placement-group", "create", "--name", "db"); code != 0 {
		t.Fatal(errOut)
	}
	if out, errOut, code := h.run("server", "add-to-placement-group", "db-1", "--placement-group", "db"); code != 0 || out != "Server db-1 added to placement group db\n" {
		t.Fatalf("join: %d %q %q", code, out, errOut)
	}
	out, _, code := h.run("server", "describe", "db-1")
	if code != 0 || !strings.Contains(strings.Join(strings.Fields(out), " "), "Placement group: db ") {
		t.Fatalf("server describe: %d %q", code, out)
	}
	if out, errOut, code := h.run("server", "remove-from-placement-group", "db-1"); code != 0 || out != "Server db-1 removed from placement group db\n" {
		t.Fatalf("leave: %d %q %q", code, out, errOut)
	}
	if _, errOut, code := h.run("server", "remove-from-placement-group", "db-1"); code == 0 || !strings.Contains(errOut, "server db-1 is not in a placement group") {
		t.Fatalf("leave twice: %d %q", code, errOut)
	}
}

func TestPlacementGroupNotSeparatedOutput(t *testing.T) {
	h := newFIPHarness(t)
	a, b := h.Env.RunningServer("db-1"), h.Env.RunningServer("db-2")
	if _, errOut, code := h.run("placement-group", "create", "--name", "db"); code != 0 {
		t.Fatal(errOut)
	}
	// Both are on pve1, as after a move by hand in Proxmox.
	ctx := context.Background()
	gid := h.Env.App.Ent.PlacementGroup.Query().OnlyX(ctx).ID
	h.Env.App.Ent.Server.Update().Where(server.IDIn(a.ServerID, b.ServerID)).SetPlacementGroupID(gid).ExecX(ctx)

	out, _, code := h.run("placement-group", "list")
	if code != 0 || !strings.Contains(out, "no: db-1 and db-2 share a host") {
		t.Fatalf("list: %d %q", code, out)
	}
	out, _, code = h.run("placement-group", "describe", "db")
	if flat := strings.Join(strings.Fields(out), " "); code != 0 || !strings.Contains(flat, "Separated: no: db-1 and db-2 share a host") || !strings.Contains(flat, "Servers: db-1, db-2") {
		t.Fatalf("describe: %d %q", code, out)
	}
}
