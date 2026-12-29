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
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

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

func packed(t *testing.T, change func(doc map[string]any), list ...apps.App) []byte {
	t.Helper()
	b, err := apps.Pack(list)
	require.NoError(t, err)
	if change == nil {
		return b
	}
	var doc map[string]any
	require.NoError(t, json.Unmarshal(b, &doc))
	change(doc)
	b, err = json.Marshal(doc)
	require.NoError(t, err)
	return b
}

func TestPackBuiltin(t *testing.T) {
	l, err := apps.ParseList(packed(t, nil, apps.Builtin()...))
	require.NoError(t, err)
	require.Empty(t, l.Skipped)
	require.Equal(t, apps.Builtin(), l.Entries)
}

func TestParseListRefuses(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"an OS list": func(d map[string]any) { delete(d, "kind") },
		"other kind": func(d map[string]any) { d["kind"] = "os" },
		"schema":     func(d map[string]any) { d["schema"] = 2 },
		"serial":     func(d map[string]any) { d["serial"] = 0 },
		"empty":      func(d map[string]any) { d["entries"] = []any{} },
	} {
		_, err := apps.ParseList(packed(t, change, valid()))
		require.Error(t, err, name)
	}
	_, err := apps.ParseList(make([]byte, 1<<20+1))
	require.Error(t, err)
}

func TestListOver(t *testing.T) {
	named := func(key string, change func(*apps.App)) apps.App {
		a := valid()
		a.Key = key
		if change != nil {
			change(&a)
		}
		return a
	}
	bad := func(a *apps.App) { a.MinDiskGB = 0 }
	l, err := apps.ParseList(packed(t, nil, named("a", nil), named("a", nil), named("newer", bad),
		named("pulled", func(a *apps.App) { bad(a); a.Retired = true })))
	require.NoError(t, err)
	require.Len(t, l.Skipped, 3)
	var keys []string
	for _, a := range l.Over([]apps.App{named("a", nil), named("newer", nil), named("pulled", nil), named("deleted", nil)}) {
		require.NoError(t, a.Validate())
		keys = append(keys, a.Key)
	}
	require.Equal(t, []string{"a", "newer"}, keys, "the built-in app fills in only where this build can't use the entry")

	next, err := apps.ParseList(packed(t, nil, named("newer", nil)))
	require.NoError(t, err)
	require.ErrorContains(t, apps.CheckSuccessor(l, next), `"a" was deleted`)
	require.NoError(t, apps.CheckSuccessor(next, l))
}

func TestLoadRefuses(t *testing.T) {
	const meta = `{"name":"Demo","summary":"s","website":"https://example.com","os":[{"flavor":"debian","version":"13"}],"min_memory_mb":1,"min_disk_gb":1`
	load := func(meta string, script bool) error {
		dir := fstest.MapFS{"demo.json": {Data: []byte(meta)}}
		if script {
			dir["demo.sh"] = &fstest.MapFile{Data: []byte("#!/bin/bash\n")}
		}
		_, err := apps.Load(dir)
		return err
	}
	require.NoError(t, load(meta+"}", true))
	require.Error(t, load(meta+"}", false))
	require.ErrorContains(t, load(meta+`,"min_ram":1}`, true), "unknown field")
	require.ErrorContains(t, load(meta+`,"key":"other"}`, true), "file names")
}
