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

package webhooks

import (
	"context"
	"slices"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	cleanupKind     = "webhook_deliveries_cleanup"
	cleanupInterval = 24 * time.Hour
	cleanupBatch    = 5000
	keepFor         = 30 * 24 * time.Hour
)

// CleanupArgs is the daily job that deletes deliveries older than 30 days.
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return cleanupKind }

// InsertOpts allow one run per interval, even across restarts.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: cleanupInterval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(cleanupInterval),
		func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil },
		&river.PeriodicJobOpts{ID: cleanupKind, RunOnStart: true})
}

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	db *ent.Client
}

func RegisterCleanup(w *river.Workers, db *ent.Client) { river.AddWorker(w, &cleanupWorker{db: db}) }

func (*cleanupWorker) Timeout(*river.Job[CleanupArgs]) time.Duration { return 10 * time.Minute }

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	_, err := Cleanup(ctx, w.db, cleanupBatch)
	return err
}

// Cleanup deletes old deliveries, batch at a time, and returns how many.
func Cleanup(ctx context.Context, db *ent.Client, batch int) (int, error) {
	cutoff, total := time.Now().Add(-keepFor), 0
	for {
		res, err := db.ExecContext(ctx, `DELETE FROM webhook_deliveries WHERE id IN
			(SELECT id FROM webhook_deliveries WHERE created_at < $1 ORDER BY created_at LIMIT $2)`, cutoff, batch)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += int(n)
		if n < int64(batch) {
			return total, nil
		}
	}
}
