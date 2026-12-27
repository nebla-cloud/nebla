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
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Review every new direct PVE power call, including dynamic operations.
func TestPowerPaths(t *testing.T) {
	found := map[string]int{}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "ent" || d.Name() == "web" || d.Name() == ".git" || d.Name() == ".claude" || d.Name() == "sdk") {
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if ok && (sel.Sel.Name == "Power" || sel.Sel.Name == "Reboot") {
					found[file.Name.Name+"."+fn.Name.Name+"."+sel.Sel.Name]++
				}
				return true
			})
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"cli.serverActionCmds.Reboot": 1, "httpapi.power.Power": 1, "servers.startVM.Power": 1, "servers.issue.Power": 1, "servers.start.Power": 1, "servers.task.Power": 1, "servers.task.Reboot": 1, "snapshots.power.Power": 1, "servers.destroyVM.Power": 1}, found)
}
