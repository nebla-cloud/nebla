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

package osimages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/riverqueue/river"
)

const (
	checkInterval = 24 * time.Hour
	// checkTimeout leaves room for many slow distros; each entry has its own shorter limit.
	checkTimeout = 30 * time.Minute
	// storeTimeout is for saving the outcome, which may happen after the job's deadline.
	storeTimeout = 10 * time.Second
)

const appList = "app list"

// The errors a check stores for the admin, about the list named; details only go to the log.
const (
	checkUnreachable  = "could not reach the %s"
	checkBadSignature = "the %s has a bad signature"
	checkUnreadable   = "the %s could not be read"
	checkAhead        = "the %s is dated in the future; check this server's clock"
	checkOldKey       = "the %s is signed with a key that has been replaced"
)

// CheckArgs downloads the OS and app lists and compares ready templates with the distros' current images.
type CheckArgs struct{}

func (CheckArgs) Kind() string { return KindCheck }

// InsertOpts never retry; the next day is the retry.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueMaintenance, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByState: jobs.LiveStates}}
}

// CheckPeriodicJob runs the check at start and then daily.
func CheckPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(checkInterval),
		func() (river.JobArgs, *river.InsertOpts) { return CheckArgs{}, nil }, &river.PeriodicJobOpts{ID: KindCheck, RunOnStart: true})
}

// CheckNow queues a check; one already queued or running counts.
func (s *Service) CheckNow(ctx context.Context) error {
	j := s.jobs.Load()
	if j == nil {
		return errNoJobs
	}
	return db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		if _, err := j.InsertTx(ctx, tx, CheckArgs{}, nil); err != nil {
			return err
		}
		return audit.Record(ctx, etx, audit.Entry{Event: audit.OSCatalogCheck})
	})
}

// QueueCheck is CheckNow for a check nobody asked for, so it isn't audited.
func (s *Service) QueueCheck(ctx context.Context) error {
	j := s.jobs.Load()
	if j == nil {
		return errNoJobs
	}
	return db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, _ *ent.Client) error {
		_, err := j.InsertTx(ctx, tx, CheckArgs{}, nil)
		return err
	})
}

// checking reports whether a check is queued or running.
func (s *Service) checking(ctx context.Context) (bool, error) {
	states := make([]string, len(jobs.LiveStates))
	for i, st := range jobs.LiveStates {
		states[i] = string(st)
	}
	var ok bool
	err := s.o.SQL.QueryRowContext(ctx, `select exists (select 1 from river_job where kind = $1 and state::text = any($2))`,
		KindCheck, states).Scan(&ok)
	return ok, err
}

type CheckWorker struct {
	river.WorkerDefaults[CheckArgs]
	s *Service
}

func (*CheckWorker) Timeout(*river.Job[CheckArgs]) time.Duration { return checkTimeout }

func (w *CheckWorker) Work(ctx context.Context, _ *river.Job[CheckArgs]) error {
	return w.s.check(ctx)
}

// check records what failed and carries on, so one bad source doesn't stop the rest.
func (s *Service) check(ctx context.Context) error {
	online, err := settings.OSCatalogOnline(ctx, settings.New(s.o.Ent))
	if err != nil {
		return err
	}
	var failed string
	if online {
		if failed, err = s.downloadLists(ctx); err != nil {
			return err
		}
	}
	distro, err := s.checkTemplates(ctx)
	// A check queued by a change of the setting is dropped while this one runs, so act on the change here.
	if now, serr := settings.OSCatalogOnline(ctx, settings.New(s.o.Ent)); serr == nil && now != online {
		failed = ""
		if now {
			var derr error
			if failed, derr = s.downloadLists(ctx); derr != nil {
				err = errors.Join(err, derr)
			}
		}
	}
	if failed == "" {
		failed = distro
	}
	if err != nil {
		// Templates weren't checked, so only a failure is worth storing.
		if failed != "" {
			err = errors.Join(err, s.storeCheck(ctx, failed))
		}
		return err
	}
	return s.storeCheck(ctx, failed)
}

// storeCheck saves the outcome. A run past its deadline still counts; a cancelled one says nothing.
func (s *Service) storeCheck(ctx context.Context, failed string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	now := s.o.Now()
	v, err := json.Marshal(checkState{CheckedAt: &now, Error: failed})
	if err != nil {
		return err
	}
	return settings.New(s.o.Ent).SetString(ctx, keyCheck, string(v))
}

// downloadLists saves the published OS and app lists that are newer. It returns what was wrong first, or an error if one couldn't be stored.
func (s *Service) downloadLists(ctx context.Context) (string, error) {
	failed, err := s.downloadList(ctx, s.o.ListURL, "OS list", s.saveList)
	appsFailed, appsErr := s.downloadList(ctx, s.appsURL(), appList, s.saveApps)
	if failed == "" {
		failed = appsFailed
	}
	return failed, errors.Join(err, appsErr)
}

func (s *Service) downloadList(ctx context.Context, url, name string, save func(context.Context, []byte, string) (bool, error)) (string, error) {
	hc := httpsOnly(s.o.HTTP)
	get := func(url string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return fetch(ctx, hc, url)
	}
	log := s.o.Logger.With("list", name)
	var err error
	// The two files are cached apart, so just after a publish they may not match; a second try settles it.
	for range 2 {
		file := "list"
		var body, sig []byte
		if body, err = get(url); err == nil {
			file = "signature"
			sig, err = get(url + ".sig")
		}
		if errors.Is(err, errNotFound) && file == "list" && name == appList {
			log.Info("no app list is published")
			return "", nil
		}
		if err != nil {
			log.Warn("could not download a list", "file", file, "err", err, "cause", transportCause(err))
			if errors.Is(err, errTooLarge) {
				return fmt.Sprintf(checkUnreadable, name), nil
			}
			return fmt.Sprintf(checkUnreachable, name), nil
		}
		_, err = save(ctx, body, strings.TrimSpace(string(sig)))
		if !errors.Is(err, ErrSignature) {
			break
		}
	}
	var failed string
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, ErrSignature):
		failed = checkBadSignature
	case errors.Is(err, errOldKey):
		failed = checkOldKey
	case errors.Is(err, errListAhead):
		failed = checkAhead
	case errors.Is(err, errBadList):
		failed = checkUnreadable
	default:
		return "", fmt.Errorf("save the %s: %w", name, err)
	}
	log.Warn("could not use a list", "err", err)
	return fmt.Sprintf(failed, name), nil
}

// checkTemplates resolves each entry with a ready template once; it returns the error to store for the first that failed.
func (s *Service) checkTemplates(ctx context.Context) (string, error) {
	entries, err := s.entries(ctx)
	if err != nil {
		return "", err
	}
	rows, err := s.o.Ent.CatalogBuild.Query().Where(catalogbuild.StatusEQ(catalogbuild.StatusReady), catalogbuild.ChecksumNotNil()).All(ctx)
	if err != nil {
		return "", err
	}
	byKey := map[string][]*ent.CatalogBuild{}
	for _, r := range rows {
		byKey[r.CatalogKey] = append(byKey[r.CatalogKey], r)
	}
	var failed string
	for _, e := range entries {
		if e.Retired || len(byKey[e.Key]) == 0 {
			continue
		}
		res, err := Resolve(ctx, s.o.HTTP, e)
		if err != nil {
			s.o.Logger.Warn("could not check for updates", "catalog_key", e.Key, "err", err, "cause", transportCause(err))
			if failed == "" {
				failed = fmt.Sprintf("could not check %s for updates", e.Description)
			}
			continue
		}
		for _, r := range byKey[e.Key] {
			// A build that ran meanwhile changed the row, so this result no longer applies to it.
			u := s.o.Ent.CatalogBuild.Update().Where(catalogbuild.ID(r.ID), catalogbuild.StatusEQ(catalogbuild.StatusReady),
				catalogbuild.Checksum(*r.Checksum)).SetCheckedAt(s.o.Now())
			if res.Checksum == *r.Checksum {
				u.ClearAvailableFile().ClearAvailableChecksum()
			} else {
				u.SetAvailableFile(res.File).SetAvailableChecksum(res.Checksum)
			}
			if err := u.Exec(ctx); err != nil {
				s.o.Logger.Warn("could not save the update check", "catalog_key", e.Key, "build_id", r.ID, "err", err)
				if failed == "" {
					failed = fmt.Sprintf("could not check %s for updates", e.Description)
				}
			}
		}
	}
	return failed, nil
}
