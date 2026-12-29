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

package db_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestServerPasswordBootedMigration(t *testing.T) {
	ctx := context.Background()
	pool := testutil.NewDB(t)
	sqlDB := db.SQL(pool)
	t.Cleanup(func() { sqlDB.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("migrations"))
	require.NoError(t, err)
	var prev, last int64
	for _, s := range p.ListSources() {
		if strings.HasSuffix(s.Path, "_server_root_password.sql") {
			prev = last
		}
		last = s.Version
	}
	require.NotZero(t, prev, "server_root_password migration missing")
	_, err = p.DownTo(ctx, prev)
	require.NoError(t, err)
	m := &primaryMigration{pool: pool, goose: p, ctx: ctx}
	s := m.seedBase(t)
	old := m.server(t, s, s.projA, "old", "running", 1)
	off := m.server(t, s, s.projA, "off", "off", 1)
	m.exec(t, `insert into snapshots (project_id, location_id, name, labels, size_gb) values ($1, $2, 'gold', '{}', 10)`, s.projA, s.loc)
	m.exec(t, `insert into backups (project_id, server_id, location_id, storage, node, kind, instance_generation)
		values ($1, $2, $3, 'pbs', 'pve1', 'manual', 1)`, s.projA, old, s.loc)

	_, err = p.Up(ctx)
	require.NoError(t, err)
	booted := func(id int64) (b bool) {
		require.NoError(t, pool.QueryRow(ctx, `select password_booted from servers where id = $1`, id).Scan(&b))
		return b
	}
	require.True(t, booted(old))
	require.True(t, booted(off))
	require.Equal(t, 1, m.count(t, `select count(*) from snapshots where password_booted`))
	require.Equal(t, 1, m.count(t, `select count(*) from backups where password_booted`))
	require.False(t, booted(m.server(t, s, s.projA, "new", "initializing", 1)), "a new server hasn't started")
}
