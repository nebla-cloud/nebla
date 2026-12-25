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
	"database/sql"
	"errors"
	"testing"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

var jo = audit.Actor{Kind: audit.KindUser, ID: 7, Name: "jo@example.com", IP: "203.0.113.9", PanelAdmin: true}

func entries(c *ent.Client) []*ent.AuditEntry {
	return c.AuditEntry.Query().Order(ent.Asc("id")).AllX(context.Background())
}

func TestActionEntries(t *testing.T) {
	bg := context.Background()
	c := testutil.NewEnt(t)
	pid := project(t, c)
	key := c.SSHKey.Create().SetProjectID(pid).SetName("web-1").SetPublicKey("k").SetFingerprint("f").SaveX(bg)
	res := []actions.Resource{{ID: key.ID, Type: "ssh_key"}}
	ctx := audit.WithActor(bg, jo)
	ok, err := actions.Create(ctx, c, pid, "delete_server", res)
	require.NoError(t, err)
	bad, err := actions.Create(ctx, c, pid, "create_backup", res)
	require.NoError(t, err)
	// The name must come from the start: the row may be gone by the end.
	c.SSHKey.DeleteOne(key).ExecX(bg)
	require.NoError(t, actions.Succeed(bg, c, ok.ID))
	require.NoError(t, actions.Succeed(bg, c, ok.ID))
	require.NoError(t, actions.Fail(bg, c, bad.ID, actions.CodeTimedOut, "secret detail"))

	es := entries(c)
	require.Len(t, es, 4)
	want := []struct{ event, outcome string }{{"server.delete", "started"}, {"backup.create", "started"},
		{"server.delete", "succeeded"}, {"backup.create", "failed"}}
	for i, e := range es {
		require.Equal(t, want[i].event, e.Event)
		require.Equal(t, want[i].outcome, string(e.Outcome))
		require.Equal(t, jo.Name, e.ActorName)
		require.EqualValues(t, jo.ID, *e.ActorID)
		require.Equal(t, jo.IP, *e.IP)
		require.True(t, e.PanelAdmin)
		require.Equal(t, pid, *e.ProjectID)
		require.Equal(t, []audit.Resource{{Type: "ssh_key", ID: key.ID, Name: "web-1"}}, e.Resources)
	}
	require.Equal(t, ok.ID, *es[2].ActionID)
	require.Equal(t, actions.CodeTimedOut, *es[3].ErrorCode)
	require.Nil(t, es[2].ErrorCode)
}

func TestFinishWithoutStartedEntry(t *testing.T) {
	bg := context.Background()
	c := testutil.NewEnt(t)
	pid := project(t, c)
	a, err := actions.Create(audit.WithActor(bg, jo), c, pid, "stop_server", nil)
	require.NoError(t, err)
	c.AuditEntry.Delete().ExecX(bg)
	require.NoError(t, actions.Succeed(bg, c, a.ID))
	es := entries(c)
	require.Len(t, es, 1)
	require.Equal(t, "server.stop", es[0].Event)
	require.Equal(t, "Nebla", es[0].ActorName)
	require.Equal(t, a.ID, *es[0].ActionID)
}

func TestRolledBackActionLeavesNoEntry(t *testing.T) {
	bg := context.Background()
	c, sqlDB := testutil.NewEntSQL(t)
	pid := project(t, c)
	boom := errors.New("quota")
	require.ErrorIs(t, db.WithTx(bg, sqlDB, func(_ *sql.Tx, tx *ent.Client) error {
		_, err := actions.Create(bg, tx, pid, "create_server", nil)
		require.NoError(t, err)
		return boom
	}), boom)
	require.Empty(t, entries(c))
}
