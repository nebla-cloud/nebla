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

package retention_test

import (
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/audit/retention"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

func seed(t *testing.T, c *ent.Client, age time.Duration, n int) {
	t.Helper()
	b := make([]*ent.AuditEntryCreate, n)
	for i := range b {
		b[i] = c.AuditEntry.Create().SetCreatedAt(time.Now().Add(-age)).SetEvent("server.create").SetActorKind("system").SetActorName("Nebla").
			SetResources([]audit.Resource{}).SetChanges([]audit.Change{})
	}
	c.AuditEntry.CreateBulk(b...).ExecX(t.Context())
}

const day = 24 * time.Hour

func TestRun(t *testing.T) {
	c := testutil.NewEnt(t)
	st := settings.New(c)
	count := func() int { return c.AuditEntry.Query().CountX(t.Context()) }
	seed(t, c, 366*day, 25)
	seed(t, c, 364*day, 2)

	require.NoError(t, st.SetString(t.Context(), settings.KeyAuditRetentionDays, "soon"))
	_, err := retention.Run(t.Context(), c, 10)
	require.Error(t, err)
	require.Equal(t, 27, count(), "an unreadable setting deletes nothing")

	require.NoError(t, st.SetString(t.Context(), settings.KeyAuditRetentionDays, "0"))
	_, err = retention.Run(t.Context(), c, 10)
	require.NoError(t, err)
	require.Equal(t, 27, count(), "0 keeps everything")

	require.NoError(t, st.Delete(t.Context(), settings.KeyAuditRetentionDays))
	n, err := retention.Run(t.Context(), c, 10)
	require.NoError(t, err)
	require.Equal(t, 25, n, "a year by default, in as many batches as it takes")
	require.Equal(t, 2, count())
}

func TestJob(t *testing.T) {
	pool := testutil.NewDB(t)
	c, sqlDB := db.NewEnt(pool)
	t.Cleanup(func() { c.Close() })
	seed(t, c, 400*day, 3)
	w := river.NewWorkers()
	retention.Register(w, c)
	j := testutil.StartJobs(t, pool, sqlDB, w)
	tx, err := sqlDB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	res, err := j.InsertTx(t.Context(), tx, retention.Args{}, nil)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, "maintenance", res.Job.Queue)
	require.Equal(t, rivertype.JobStateCompleted, testutil.WaitJob(t, j, res.Job.ID).State)
	require.Zero(t, c.AuditEntry.Query().CountX(t.Context()))
	require.NotNil(t, retention.PeriodicJob())
}
