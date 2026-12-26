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
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/ent/alertrecipient"
	"github.com/nebla-cloud/nebla/internal/mail"
)

// maxLines is how many servers, nodes or storages one email lists.
const maxLines = 20

// The kinds of alert email.
const (
	mailTriggered = "triggered"
	mailRecovered = "recovered"
	mailReminder  = "reminder"
)

// Inserter queues a job in the caller's transaction; jobs.Jobs is one.
type Inserter interface {
	InsertTx(ctx context.Context, tx *sql.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// noteworthy collects what one check changed for one alert.
type noteworthy struct {
	triggered, recovered []*ent.AlertIncident
	active               []int64 // incidents that were open before the check and still are
}

func remindEvery(r alert.Remind) time.Duration {
	switch r {
	case alert.RemindHourly:
		return time.Hour
	case alert.RemindDaily:
		return 24 * time.Hour
	}
	return 0
}

// notify queues the emails for one alert and one check: at most one of each kind per person.
func (c *Checker) notify(ctx context.Context, tx *sql.Tx, etx *ent.Client, a *ent.Alert, n noteworthy, at time.Time) error {
	remind, err := dueReminder(ctx, etx, a, n.active, at)
	if err != nil {
		return err
	}
	if len(n.triggered)+len(n.recovered)+len(remind) == 0 {
		return nil
	}
	people, err := etx.AlertRecipient.Query().Where(alertrecipient.AlertID(a.ID)).Order(alertrecipient.ByUserID()).All(ctx)
	if err != nil {
		return err
	}
	for _, part := range []struct {
		kind string
		of   []*ent.AlertIncident
	}{{mailTriggered, n.triggered}, {mailRecovered, n.recovered}, {mailReminder, remind}} {
		if len(part.of) == 0 {
			continue
		}
		args := mailArgs(a, part.kind, part.of)
		for _, p := range people {
			args.UserID = p.UserID
			if _, err := c.o.Jobs().InsertTx(ctx, tx, args, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// dueReminder returns every open incident among ids when one of them is due a reminder, and marks them all reminded.
func dueReminder(ctx context.Context, etx *ent.Client, a *ent.Alert, ids []int64, at time.Time) ([]*ent.AlertIncident, error) {
	every := remindEvery(a.Remind)
	if every == 0 || len(ids) == 0 {
		return nil, nil
	}
	rows, err := etx.AlertIncident.Query().Where(alertincident.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(rows, func(i *ent.AlertIncident) bool { return at.Sub(i.LastNotifiedAt) >= every-slack }) {
		return nil, nil
	}
	return rows, etx.AlertIncident.Update().Where(alertincident.IDIn(ids...)).SetLastNotifiedAt(at).Exec(ctx)
}

func mailArgs(a *ent.Alert, kind string, of []*ent.AlertIncident) MailArgs {
	of = slices.SortedFunc(slices.Values(of), func(x, y *ent.AlertIncident) int {
		return cmp.Or(cmp.Compare(y.Value, x.Value), cmp.Compare(x.TargetName, y.TargetName))
	})
	m := Metric(a.Metric)
	args := MailArgs{AlertID: a.ID, Mail: kind, Alert: a.Name, Metric: m, Limit: a.LimitValue, ForMinutes: a.ForMinutes,
		More: max(0, len(of)-maxLines)}
	for _, i := range of[:min(len(of), maxLines)] {
		args.Lines = append(args.Lines, mail.AlertLine{Name: i.TargetName, Value: m.Format(i.Value), Detail: i.Detail})
	}
	return args
}
