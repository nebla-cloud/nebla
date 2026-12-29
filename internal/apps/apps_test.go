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

package apps_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/stretchr/testify/require"
)

func valid() apps.App {
	return apps.App{Key: "demo", Name: "Demo", Summary: "A demo", Website: "https://example.com", OS: []apps.OS{{Flavor: "debian", Version: "13"}},
		MinMemoryMB: 1024, MinDiskGB: 10, Port: 443, Username: "admin", Script: "#!/bin/bash\ntrue\n"}
}

func TestValidate(t *testing.T) {
	require.NoError(t, valid().Validate())
	for name, change := range map[string]func(*apps.App){
		"key":      func(a *apps.App) { a.Key = "../x" },
		"name":     func(a *apps.App) { a.Name = " " },
		"website":  func(a *apps.App) { a.Website = "javascript:alert(1)" },
		"os":       func(a *apps.App) { a.OS = nil },
		"memory":   func(a *apps.App) { a.MinMemoryMB = 0 },
		"port":     func(a *apps.App) { a.Port = 70000 },
		"username": func(a *apps.App) { a.Username = "a b" },
		"script":   func(a *apps.App) { a.Script = "echo hi" },
		"long":     func(a *apps.App) { a.Script += strings.Repeat("#", apps.MaxScript) },
	} {
		a := valid()
		change(&a)
		require.Error(t, a.Validate(), name)
	}
}

func TestFindSkipsRetired(t *testing.T) {
	a := valid()
	_, ok := apps.Find([]apps.App{a}, "demo")
	require.True(t, ok)
	a.Retired = true
	_, ok = apps.Find([]apps.App{a}, "demo")
	require.False(t, ok)
}

func TestBuiltinScripts(t *testing.T) {
	require.NotEmpty(t, apps.Builtin())
	for _, a := range apps.Builtin() {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(a.Script)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s: %s", a.Key, out)
		require.Contains(t, a.Script, "\nset -euo pipefail\n", a.Key)
		require.Equal(t, a.Username != "", strings.Contains(a.Script, "NEBLA_APP_PASSWORD"), a.Key)
	}
}
