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
	"log"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

func TestNodeServersQueriesDontGrowWithRows(t *testing.T) {
	m := newMoveEnv(t)
	ctx := context.Background()
	n := m.App.Ent.Node.Query().Where(node.Name("pve1")).OnlyX(ctx)
	// The debug client logs one line per query.
	var logged bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(old) })
	svc := servers.New(servers.Options{SQL: m.App.SQL, Ent: m.App.Ent.Debug(), Catalog: m.App.Catalog,
		Projects: projects.New(m.App.Ent, projects.Options{}), Jobs: m.App.Jobs})
	queries := func(rows int) int {
		logged.Reset()
		got, total, err := svc.NodeServers(ctx, m.Location, n.ID, 1, 25)
		require.NoError(t, err)
		require.Equal(t, rows, total)
		require.Len(t, got, rows)
		return strings.Count(logged.String(), "driver.Query")
	}
	move := func(id int64) {
		m.App.Ent.ServerMove.Create().SetServerID(id).SetLocationID(m.Location).SetActionID(id).SetSource("pve1").SetTarget("pve2").
			SetMode("live").SetMemoryMB(1).SetDiskGB(1).ExecX(ctx)
	}
	move(m.id)
	one := queries(1)
	require.NotZero(t, one)
	for _, name := range []string{"db", "cache"} {
		move(m.RunningServer(name).ServerID)
	}
	require.Equal(t, one, queries(3))
}
