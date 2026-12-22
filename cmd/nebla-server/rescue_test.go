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

package main

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestRescueMaintenance(t *testing.T) {
	ctx := context.Background()
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	id := e.RunningServer("broken").ServerID
	j := &rm.Session{ID: "matching", ActionID: 12, Intent: "start", Step: "normal", SeedInput: &rm.Seed{Hash: "never-print"}}
	require.NoError(t, e.App.Ent.Server.UpdateOneID(id).SetRescueState(rm.Recovery).SetRescueSession(j).Exec(ctx))
	args := []string{"--server", fmt.Sprint(id)}
	var out bytes.Buffer
	run := func() error { return rescueMaintenance(ctx, e.App.SQL, args, &out, e.App.Catalog) }
	require.NoError(t, run())
	require.NotContains(t, out.String(), "never-print")
	args = append(args, "--ack", "--session", "matching", "--intent", "start", "--action", "12", "--actor", "operator", "--reason", "lost reply")
	require.Error(t, run())
	args = append(args, "--evidence", "task completed")
	require.NoError(t, run())
	require.Error(t, run())
	row := e.App.Ent.Server.GetX(ctx, id)
	require.Equal(t, rm.Recovery, row.RescueState)
	require.Empty(t, row.RescueSession.Intent)
	row.RescueSession.Intent = "start"
	row.RescueSession.UPID = "task-42"
	row.Update().SetRescueSession(row.RescueSession).ExecX(ctx)
	require.Error(t, run())
	args = append(args, "--upid", "task-42")
	require.NoError(t, run())
	args = []string{"--abandon", "--server", fmt.Sprint(id), "--session", "matching", "--action", "12", "--actor", "operator", "--reason", "node lost"}
	require.Error(t, run())
	args = append(args, "--evidence", "inventory 42")
	require.Error(t, run())
	e.App.PVE.DeleteVM(*row.Vmid)
	require.NoError(t, run())
	row = e.App.Ent.Server.GetX(ctx, id)
	require.Nil(t, row.Vmid)
	require.Nil(t, row.RescueSession)
	require.Equal(t, "missing", string(row.Status))
}
