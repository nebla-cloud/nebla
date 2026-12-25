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
package audit_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

var bg = context.Background()

func record(t *testing.T, sqlDB *sql.DB, ctx context.Context, e audit.Entry) {
	t.Helper()
	require.NoError(t, db.WithTx(ctx, sqlDB, func(_ *sql.Tx, tx *ent.Client) error { return audit.Record(ctx, tx, e) }))
}

func TestRecordNeedsTx(t *testing.T) {
	c := testutil.NewEnt(t)
	require.ErrorIs(t, audit.Record(bg, c, audit.Entry{Event: audit.ServerUpdate}), audit.ErrNoTx)
	require.Zero(t, c.AuditEntry.Query().CountX(bg))
}

func TestRecordRollsBack(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	boom := errors.New("boom")
	err := db.WithTx(bg, sqlDB, func(_ *sql.Tx, tx *ent.Client) error {
		require.NoError(t, audit.Record(bg, tx, audit.Entry{Event: audit.ServerUpdate}))
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.Zero(t, c.AuditEntry.Query().CountX(bg))
}

func TestRecordFillsNames(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	p := c.Project.Create().SetName("shop").SaveX(bg)
	k := c.SSHKey.Create().SetProjectID(p.ID).SetName("laptop").SetPublicKey("k").SetFingerprint("f").SaveX(bg)
	record(t, sqlDB, bg, audit.Entry{Event: audit.SSHKeyDelete, ProjectID: p.ID, Resources: []audit.Resource{
		{Type: "ssh_key", ID: k.ID}, {Type: "ssh_key", ID: 999}, {Type: "user", ID: 5, Name: "given"}}})
	e := c.AuditEntry.Query().OnlyX(bg)
	require.Equal(t, "shop", e.ProjectName)
	require.Equal(t, "succeeded", string(e.Outcome))
	require.Equal(t, []audit.Resource{{Type: "ssh_key", ID: k.ID, Name: "laptop"}, {Type: "ssh_key", ID: 999},
		{Type: "user", ID: 5, Name: "given"}}, e.Resources)
}

// Every type in the lookup table must name a real table and column.
func TestNameLookupsAreValidSQL(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	var res []audit.Resource
	for _, typ := range audit.NamedTypes() {
		res = append(res, audit.Resource{Type: typ, ID: 1})
	}
	require.NotEmpty(t, res)
	record(t, sqlDB, bg, audit.Entry{Event: audit.ServerUpdate, Resources: res})
	require.Len(t, c.AuditEntry.Query().OnlyX(bg).Resources, len(res))
}

func TestActorDefaultsToSystem(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	record(t, sqlDB, bg, audit.Entry{Event: audit.ServerUpdate})
	ctx := audit.WithActor(bg, audit.Actor{Kind: audit.KindUser, ID: 7, Name: "jo@example.com", IP: "203.0.113.9", PanelAdmin: true})
	record(t, sqlDB, ctx, audit.Entry{Event: audit.ServerUpdate})
	es := c.AuditEntry.Query().Order(ent.Asc("id")).AllX(bg)
	require.Equal(t, "system", string(es[0].ActorKind))
	require.Equal(t, "Nebla", es[0].ActorName)
	require.Nil(t, es[0].IP)
	require.Nil(t, es[0].ActorID)
	require.Equal(t, "user", string(es[1].ActorKind))
	require.EqualValues(t, 7, *es[1].ActorID)
	require.Equal(t, "203.0.113.9", *es[1].IP)
	require.True(t, es[1].PanelAdmin)
}

func TestEntriesOutliveProjectAndUser(t *testing.T) {
	c, sqlDB := testutil.NewEntSQL(t)
	p := c.Project.Create().SetName("shop").SaveX(bg)
	u := c.User.Create().SetEmail("jo@example.com").SetName("Jo").SetPasswordHash("x").SaveX(bg)
	record(t, sqlDB, audit.WithActor(bg, audit.Actor{Kind: audit.KindUser, ID: u.ID, Name: u.Email}),
		audit.Entry{Event: audit.ProjectUpdate, ProjectID: p.ID})
	c.Project.DeleteOne(p).ExecX(bg)
	c.User.DeleteOne(u).ExecX(bg)
	e := c.AuditEntry.Query().OnlyX(bg)
	require.Equal(t, "shop", e.ProjectName)
	require.Equal(t, "jo@example.com", e.ActorName)
	require.Equal(t, p.ID, *e.ProjectID)
}

func TestDiff(t *testing.T) {
	require.Empty(t, audit.Diff("name", "a", "a"))
	require.Empty(t, audit.Diff("labels", map[string]string{"a": "b"}, map[string]string{"a": "b"}))
	require.Empty(t, audit.Diff("labels", map[string]string(nil), map[string]string{}))
	require.Equal(t, []audit.Change{{Field: "name", Old: "a", New: "b"}}, audit.Diff("name", "a", "b"))
	b, err := json.Marshal(audit.SecretChanged("password"))
	require.NoError(t, err)
	require.JSONEq(t, `{"field":"password","secret":true}`, string(b))
	b, err = json.Marshal(audit.Diff("delete_protected", true, false))
	require.NoError(t, err)
	require.JSONEq(t, `[{"field":"delete_protected","old":true,"new":false}]`, string(b))
}

func TestEventsAreUnique(t *testing.T) {
	seen := map[audit.Event]bool{}
	for _, e := range audit.Events() {
		require.Regexp(t, `^[a-z_]+\.[a-z_]+$`, string(e))
		require.False(t, seen[e], e)
		seen[e] = true
	}
}
