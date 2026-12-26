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
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/project"
)

// eventTopic is shared with the audit entries about changes to alerts.
const eventTopic = "alert"

// eventBody is what webhooks get when an alert triggers or recovers.
type eventBody struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	CreatedAt time.Time         `json:"created_at"`
	Project   *audit.RowProject `json:"project"` // nil for the panel's own alerts
	Alert     eventAlert        `json:"alert"`
	Resource  eventResource     `json:"resource"`
	Value     float64           `json:"value"`
	StartedAt time.Time         `json:"started_at"`
	EndedAt   *time.Time        `json:"ended_at"`
}

type eventAlert struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Metric     Metric `json:"metric"`
	Limit      int    `json:"limit"`
	Unit       string `json:"unit"`
	ForMinutes int    `json:"for_minutes"`
}

type eventResource struct {
	Type   string  `json:"type"`
	ID     *int64  `json:"id"`     // nil for nodes and storages, which only have a target
	Target string  `json:"target"` // as in the API
	Name   string  `json:"name"`
	Detail *string `json:"detail"`
}

// publish saves what one check changed for one alert for every webhook that follows alerts, one message per target.
func publish(ctx context.Context, etx *ent.Client, a *ent.Alert, n noteworthy, at time.Time) error {
	if len(n.triggered)+len(n.recovered) == 0 {
		return nil
	}
	to, err := audit.Followers(ctx, etx, a.ProjectID, eventTopic)
	if err != nil || len(to) == 0 {
		return err
	}
	var of *audit.RowProject
	if a.ProjectID != nil {
		p, err := etx.Project.Query().Where(project.ID(*a.ProjectID)).Select(project.FieldName).Only(ctx)
		if err != nil {
			return err
		}
		of = &audit.RowProject{ID: *a.ProjectID, Name: p.Name}
	}
	for _, part := range []struct {
		kind string
		of   []*ent.AlertIncident
	}{{mailTriggered, n.triggered}, {mailRecovered, n.recovered}} {
		for _, i := range part.of {
			m := audit.Message{ID: fmt.Sprintf("alr_%d_%s", i.ID, part.kind), Event: eventTopic + "." + part.kind}
			if m.Body, err = audit.Encode(bodyOf(m, of, a, i, at)); err != nil {
				return err
			}
			for _, f := range to {
				if err := audit.Deliver(ctx, etx, f.ID, m); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func bodyOf(m audit.Message, of *audit.RowProject, a *ent.Alert, i *ent.AlertIncident, at time.Time) eventBody {
	metric := Metric(a.Metric)
	b := eventBody{ID: m.ID, Type: m.Event, CreatedAt: eventTime(at), Project: of,
		Alert:    eventAlert{ID: a.ID, Name: a.Name, Metric: metric, Limit: a.LimitValue, Unit: metric.Unit(), ForMinutes: a.ForMinutes},
		Resource: eventResource{Type: metric.noun(), Target: i.Target, Name: i.TargetName},
		Value:    i.Value, StartedAt: eventTime(i.StartedAt)}
	if id, err := strconv.ParseInt(strings.TrimPrefix(i.Target, ServerCPU.prefix()), 10, 64); err == nil {
		b.Resource.ID = &id
	}
	if i.Detail != "" {
		b.Resource.Detail = &i.Detail
	}
	if i.EndedAt != nil {
		b.EndedAt = new(eventTime(*i.EndedAt))
	}
	return b
}

// eventTime writes a time as the API does; the database keeps microseconds.
func eventTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }
