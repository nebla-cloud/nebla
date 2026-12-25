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

// Package retention deletes audit log entries that are older than the admin's setting.
package retention

import (
	"context"
	"slices"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	kind      = "audit_log_retention"
	interval  = 24 * time.Hour
	batchSize = 5000
)

// Args is the daily job.
type Args struct{}

func (Args) Kind() string { return kind }

// InsertOpts allow one run per interval, even across restarts.
func (Args) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: interval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

func PeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(interval),
		func() (river.JobArgs, *river.InsertOpts) { return Args{}, nil },
		&river.PeriodicJobOpts{ID: kind, RunOnStart: true})
}

type worker struct {
	river.WorkerDefaults[Args]
	db *ent.Client
}

func Register(w *river.Workers, db *ent.Client) { river.AddWorker(w, &worker{db: db}) }

func (*worker) Timeout(*river.Job[Args]) time.Duration { return 10 * time.Minute }

func (w *worker) Work(ctx context.Context, _ *river.Job[Args]) error {
	_, err := Run(ctx, w.db, batchSize)
	return err
}

// Run deletes what is too old, batch entries at a time, and returns how many.
func Run(ctx context.Context, db *ent.Client, batch int) (int, error) {
	days, err := settings.AuditRetentionDays(ctx, settings.New(db))
	if err != nil || days == 0 {
		return 0, err
	}
	return audit.DeleteOlderThan(ctx, db, time.Now().AddDate(0, 0, -days), batch)
}
