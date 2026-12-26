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

package alerts

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/jobs"
)

const (
	KindAll      = "alerts_all"
	KindLocation = "alerts_location"
	KindDisks    = "alerts_disks"
	KindCleanup  = "alerts_cleanup"
	// Interval is how often every location is checked.
	Interval = time.Minute
	// locationTimeout bounds one location's check so a hung Proxmox only holds its own job.
	locationTimeout = 45 * time.Second
	// disksTimeout ends reading a location's disks before the next round.
	disksTimeout = diskInterval - time.Minute

	cleanupInterval = 24 * time.Hour
	cleanupBatch    = 5000
	keepFor         = 30 * 24 * time.Hour
)

// AllArgs fans out one LocationArgs and one DisksArgs job per location.
type AllArgs struct{}

func (AllArgs) Kind() string { return KindAll }

func (AllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueAlerts, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByState: jobs.LiveStates}}
}

// LocationArgs checks one location; it is unique per location while queued or running.
type LocationArgs struct {
	LocationID int64 `json:"location_id"`
}

func (LocationArgs) Kind() string { return KindLocation }

func (LocationArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueAlerts, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: jobs.LiveStates}}
}

// DisksArgs reads the disks of one location's servers, at most once in every diskInterval.
type DisksArgs struct {
	LocationID int64 `json:"location_id"`
}

func (DisksArgs) Kind() string { return KindDisks }

func (DisksArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueAlertDisks, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: diskInterval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

// CleanupArgs is the daily job that deletes old incidents.
type CleanupArgs struct{}

func (CleanupArgs) Kind() string { return KindCleanup }

// InsertOpts allow one run per interval, even across restarts.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: cleanupInterval,
		ByState: append(slices.Clone(jobs.LiveStates), rivertype.JobStateCompleted)}}
}

// PeriodicJob schedules the fan-out every Interval.
func PeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(Interval),
		func() (river.JobArgs, *river.InsertOpts) { return AllArgs{}, nil }, &river.PeriodicJobOpts{ID: KindAll, RunOnStart: true})
}

func CleanupPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(cleanupInterval),
		func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil }, &river.PeriodicJobOpts{ID: KindCleanup, RunOnStart: true})
}

// ReleaseLost gives up the checks that were running when the panel was killed. They would keep new ones out until River
// rescues them, over an hour later. Call it before the job runner starts.
func ReleaseLost(ctx context.Context, sqlDB *sql.DB) error {
	_, err := sqlDB.ExecContext(ctx, `UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE state = 'running' AND kind IN ($1, $2, $3)`,
		KindAll, KindLocation, KindDisks)
	return err
}

// Register adds the alert workers.
func Register(w *river.Workers, c *Checker) {
	river.AddWorker(w, &allWorker{c: c})
	river.AddWorker(w, NewLocationWorker(c))
	river.AddWorker(w, &disksWorker{c: c})
	river.AddWorker(w, &cleanupWorker{db: c.o.Ent})
}

type allWorker struct {
	river.WorkerDefaults[AllArgs]
	c *Checker
}

func (w *allWorker) Work(ctx context.Context, _ *river.Job[AllArgs]) error {
	if err := w.c.CloseLost(ctx); err != nil {
		w.c.o.Logger.Warn("close lost alert incidents", "err", err)
	}
	ids, err := w.c.o.Ent.Location.Query().IDs(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	params := make([]river.InsertManyParams, 0, 2*len(ids))
	for _, id := range ids {
		params = append(params, river.InsertManyParams{Args: LocationArgs{LocationID: id}}, river.InsertManyParams{Args: DisksArgs{LocationID: id}})
	}
	_, err = river.ClientFromContext[pgx.Tx](ctx).InsertMany(ctx, params)
	return err
}

// LocationWorker checks one location's alerts.
type LocationWorker struct {
	river.WorkerDefaults[LocationArgs]
	c *Checker
}

func NewLocationWorker(c *Checker) *LocationWorker { return &LocationWorker{c: c} }

func (*LocationWorker) Timeout(*river.Job[LocationArgs]) time.Duration { return locationTimeout }

// Work logs a failed check instead of returning it; the next minute is the retry.
func (w *LocationWorker) Work(ctx context.Context, job *river.Job[LocationArgs]) error {
	if err := w.c.Run(ctx, job.Args.LocationID); err != nil {
		w.c.o.Logger.Warn("alert check failed", "location_id", job.Args.LocationID, "err", err)
	}
	return nil
}

// disksWorker reads one location's disks.
type disksWorker struct {
	river.WorkerDefaults[DisksArgs]
	c *Checker
}

func (*disksWorker) Timeout(*river.Job[DisksArgs]) time.Duration { return disksTimeout }

func (w *disksWorker) Work(ctx context.Context, job *river.Job[DisksArgs]) error {
	if err := w.c.ReadDisks(ctx, job.Args.LocationID); err != nil {
		w.c.o.Logger.Warn("reading server disks for alerts failed", "location_id", job.Args.LocationID, "err", err)
	}
	return nil
}

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	db *ent.Client
}

func (*cleanupWorker) Timeout(*river.Job[CleanupArgs]) time.Duration { return 10 * time.Minute }

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	_, err := Cleanup(ctx, w.db, cleanupBatch)
	return err
}

// Cleanup deletes incidents that ended over 30 days ago, batch at a time, and returns how many.
func Cleanup(ctx context.Context, client *ent.Client, batch int) (int, error) {
	cutoff, total := time.Now().Add(-keepFor), 0
	for {
		res, err := client.ExecContext(ctx, `DELETE FROM alert_incidents WHERE id IN
			(SELECT id FROM alert_incidents WHERE ended_at < $1 ORDER BY ended_at LIMIT $2)`, cutoff, batch)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += int(n)
		if int(n) < batch {
			return total, nil
		}
	}
}
