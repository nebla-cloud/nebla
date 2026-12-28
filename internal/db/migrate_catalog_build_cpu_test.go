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

func TestCatalogBuildCPUMigration(t *testing.T) {
	ctx := context.Background()
	pool := testutil.NewDB(t)
	sqlDB := db.SQL(pool)
	t.Cleanup(func() { sqlDB.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("migrations"))
	require.NoError(t, err)
	var prev, last int64
	for _, s := range p.ListSources() {
		if strings.HasSuffix(s.Path, "_catalog_build_cpu.sql") {
			prev = last
		}
		last = s.Version
	}
	require.NotZero(t, prev, "catalog_build_cpu migration missing")
	_, err = p.DownTo(ctx, prev)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `insert into locations (name, pve_url, token_id, token_secret, disk_storage, iso_storage)
		values ('eu-1', 'https://pve', 't', '\x00', 'local', 'local')`)
	require.NoError(t, err)
	for _, key := range []string{"rocky-9", "rocky-10", "alma-9", "alma-10", "debian-13"} {
		_, err = pool.Exec(ctx, `insert into catalog_builds (catalog_key, location_id, status, vmid)
			values ($1, (select id from locations), 'ready', 9000)`, key)
		require.NoError(t, err)
	}
	// Never built, so there is no template to describe.
	_, err = pool.Exec(ctx, `insert into catalog_builds (catalog_key, location_id, node, status)
		values ('alma-10', (select id from locations), 'pve2', 'failed')`)
	require.NoError(t, err)

	cpus := func() map[string]string {
		rows, err := pool.Query(ctx, `select catalog_key || node, cpu from catalog_builds`)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var k, v string
			require.NoError(t, rows.Scan(&k, &v))
			out[k] = v
		}
		require.NoError(t, rows.Err())
		return out
	}
	want := map[string]string{"rocky-9": "", "rocky-10": "x86-64-v3", "alma-9": "", "alma-10": "x86-64-v3",
		"alma-10pve2": "", "debian-13": ""}
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, want, cpus())

	_, err = p.DownTo(ctx, prev)
	require.NoError(t, err)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, want, cpus())
}
