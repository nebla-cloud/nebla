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
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/ent/alertstate"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/serverdiskreading"
	"github.com/nebla-cloud/nebla/internal/labels"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
)

// readTimeout bounds the Proxmox read, leaving time to save afterwards.
const readTimeout = 30 * time.Second

type CheckerOptions struct {
	SQL     *sql.DB
	Ent     *ent.Client
	Logger  *slog.Logger
	Proxmox func(ctx context.Context, locationID int64) (pve.Client, error)
	Jobs    func() Inserter  // where emails are queued
	Now     func() time.Time // time.Now when nil
}

// Checker compares what a location is using with the alerts that cover it.
type Checker struct {
	o CheckerOptions

	mu sync.Mutex
	// last holds each location's previous counters by VMID. Losing them costs one reading.
	last map[int64]map[int]pve.VMUsage
}

func NewChecker(o CheckerOptions) *Checker {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Checker{o: o, last: map[int64]map[int]pve.VMUsage{}}
}

// target is one thing an alert can cover.
type target struct {
	key, name string
	project   int64 // 0 for the nodes and storages of the panel's own alerts
	labels    map[string]string
	stopped   bool // its incidents close, and it isn't measured
	figures   map[Metric]*float64
	disk      diskReading
	unread    *Unread // set only for pages
}

func serverKey(id int64) string { return "server:" + strconv.FormatInt(id, 10) }

// Run checks one location. When Proxmox can't be read it still closes what no longer applies, then returns the error.
func (c *Checker) Run(ctx context.Context, locationID int64) error {
	watched, err := c.watched(ctx, locationID)
	if err != nil || !watched {
		return err
	}
	now, readErr := c.read(ctx, locationID)
	at := c.o.Now()
	err = db.WithTx(ctx, c.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		return c.save(ctx, tx, etx, locationID, now, at)
	})
	return errors.Join(readErr, err)
}

// watched reports whether anything in the location is under an alert.
func (c *Checker) watched(ctx context.Context, locationID int64) (bool, error) {
	var yes bool
	err := c.o.SQL.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM alert_states WHERE location_id = $1)
		OR EXISTS (SELECT 1 FROM alerts WHERE enabled AND project_id IS NULL)
		OR EXISTS (SELECT 1 FROM alerts a JOIN servers s ON s.project_id = a.project_id WHERE a.enabled AND s.location_id = $1)`,
		locationID).Scan(&yes)
	return yes, err
}

// vmReading is a VM with its figures in the alerts' units.
type vmReading struct {
	pve.VM
	figures map[Metric]*float64
}

// look is what one read of a location gave.
type look struct {
	vms   map[int]vmReading // the running ones, by VMID
	usage pve.Usage
}

// read looks at the location; it returns nil when that fails.
func (c *Checker) read(ctx context.Context, locationID int64) (*look, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	pc, err := c.o.Proxmox(ctx, locationID)
	if err != nil {
		return nil, err
	}
	usage, err := pc.Usage(ctx)
	if err != nil {
		return nil, err
	}
	out, cur := make(map[int]vmReading, len(usage.VMs)), make(map[int]pve.VMUsage, len(usage.VMs))
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := c.last[locationID]
	for _, v := range usage.VMs {
		if v.Status != "running" {
			continue
		}
		cur[v.VMID] = v
		p := prev[v.VMID]
		if p.Tags != v.Tags { // another VM took the VMID
			p = pve.VMUsage{}
		}
		out[v.VMID] = vmReading{VM: v.VM, figures: serverFigures(p, v)}
	}
	c.last[locationID] = cur
	return &look{vms: out, usage: usage}, nil
}

// serverFigures turns a reading, and the one before it, into the alerts' units.
func serverFigures(prev, cur pve.VMUsage) map[Metric]*float64 {
	// The uptime comes with the counters, so it times them better than the clock does.
	elapsed := time.Duration(cur.Uptime-prev.Uptime) * time.Second
	rate := func(p, v *float64, perUnit float64) *float64 {
		if elapsed > maxGap {
			return nil
		}
		return scale(Rate(p, v, prev.Uptime, cur.Uptime, elapsed), 1/perUnit)
	}
	const bytesPerMbit, bytesPerMB = 1e6 / 8, 1e6
	return map[Metric]*float64{
		ServerCPU:        scale(cur.CPU, 100),
		ServerMemory:     percent(cur.Mem, cur.MaxMem),
		ServerNetworkIn:  rate(prev.NetIn, cur.NetIn, bytesPerMbit),
		ServerNetworkOut: rate(prev.NetOut, cur.NetOut, bytesPerMbit),
		ServerDiskRead:   rate(prev.DiskRead, cur.DiskRead, bytesPerMB),
		ServerDiskWrite:  rate(prev.DiskWrite, cur.DiskWrite, bytesPerMB),
	}
}

func scale(v *float64, by float64) *float64 {
	if v == nil {
		return nil
	}
	return new(*v * by)
}

func percent(used, total *float64) *float64 {
	if used == nil || total == nil || *total <= 0 {
		return nil
	}
	return new(*used / *total * 100)
}

// serverTargets lists the location's servers with the figures of the VMs that are theirs.
func (c *Checker) serverTargets(ctx context.Context, etx *ent.Client, locationID int64, vms map[int]vmReading) ([]target, error) {
	rows, err := etx.Server.Query().Where(server.LocationID(locationID)).
		Select(server.FieldID, server.FieldProjectID, server.FieldName, server.FieldVmid, server.FieldStatus, server.FieldLabels).All(ctx)
	if err != nil {
		return nil, err
	}
	disks, err := diskReadings(ctx, etx, rows)
	if err != nil {
		return nil, err
	}
	var ended []int64
	out := make([]target, len(rows))
	for i, s := range rows {
		t := target{key: serverKey(s.ID), name: s.Name, project: s.ProjectID, labels: s.Labels}
		switch s.Status {
		case server.StatusOff, server.StatusMissing, server.StatusError:
			t.stopped = true
			if _, ok := disks[s.ID]; ok {
				ended = append(ended, s.ID)
			}
		case server.StatusRunning:
			if s.Vmid == nil {
				break
			}
			if v, ok := vms[*s.Vmid]; ok && servers.OwnedBy(v.VM, s.ID) {
				t.figures, t.disk = v.figures, disks[s.ID]
			}
		}
		out[i] = t
	}
	if len(ended) > 0 { // what was read before a stop says nothing about the server once it runs again
		_, err = etx.ServerDiskReading.Delete().Where(serverdiskreading.ServerIDIn(ended...)).Exec(ctx)
	}
	return out, err
}

// save applies the readings to every alert that covers the location. The alerts are read and locked here, after the
// Proxmox call, so one changed in the meantime is checked with its new rule. now is nil when Proxmox couldn't be read.
func (c *Checker) save(ctx context.Context, tx *sql.Tx, etx *ent.Client, locationID int64, now *look, at time.Time) error {
	loc, err := etx.Location.Query().Where(location.ID(locationID)).Select(location.FieldName).Only(ctx)
	if ent.IsNotFound(err) {
		return nil // deleted since; CloseLost ends its incidents
	}
	if err != nil {
		return err
	}
	var vms map[int]vmReading
	byProject := map[int64][]target{}
	if now != nil { // without a reading nobody knows which nodes there are, so the panel's alerts wait
		vms = now.vms
		byProject[0] = panelTargets(locationID, loc.Name, now.usage)
	}
	targets, err := c.serverTargets(ctx, etx, locationID, vms)
	if err != nil {
		return err
	}
	for _, t := range targets {
		byProject[t.project] = append(byProject[t.project], t)
	}
	projects := make([]int64, 0, len(byProject))
	for id := range byProject {
		projects = append(projects, id)
	}
	q := etx.Alert.Query()
	if now == nil {
		q.Where(alert.ProjectIDNotNil())
	}
	rows, err := q.
		Where(alert.Enabled(true),
			alert.Or(alert.ProjectIDIsNil(), alert.ProjectIDIn(projects...), alert.HasStatesWith(alertstate.LocationID(locationID)))).
		Order(alert.ByID()).ForShare().All(ctx)
	if err != nil {
		return err
	}
	stateRows, err := etx.AlertState.Query().Where(alertstate.LocationID(locationID)).All(ctx)
	if err != nil {
		return err
	}
	states := map[int64]map[string]*ent.AlertState{}
	for _, s := range stateRows {
		if states[s.AlertID] == nil {
			states[s.AlertID] = map[string]*ent.AlertState{}
		}
		states[s.AlertID][s.Target] = s
	}
	for _, a := range rows {
		covers, err := scopeOf(a)
		if err != nil {
			c.o.Logger.Error("alert can't be checked", "alert_id", a.ID, "err", err)
			continue
		}
		n, err := checkAlert(ctx, etx, a, covers, byProject[deref(a.ProjectID)], states[a.ID], locationID, at)
		if err == nil && now != nil { // nobody is reminded of what can't be confirmed
			if err = publish(ctx, etx, a, n, at); err == nil {
				err = c.notify(ctx, tx, etx, a, n, at)
			}
		}
		if err != nil {
			return fmt.Errorf("alert %d: %w", a.ID, err)
		}
	}
	return nil
}

func deref(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

// scopeOf returns which targets of its own project the alert covers.
func scopeOf(a *ent.Alert) (func(target) bool, error) {
	kind := Metric(a.Metric).prefix()
	switch a.Scope {
	case alert.ScopeLabel:
		sel, err := labels.Parse(a.Selector)
		return func(t target) bool { return sel.Matches(t.labels) }, err
	case alert.ScopeChosen:
		return func(t target) bool { return slices.Contains(a.Targets, t.key) }, nil
	}
	return func(t target) bool { return strings.HasPrefix(t.key, kind) }, nil
}

func ruleOf(a *ent.Alert) Rule {
	return Rule{Metric: Metric(a.Metric), Limit: a.LimitValue, For: time.Duration(a.ForMinutes) * time.Minute}
}

func stateOf(row *ent.AlertState) State {
	if row == nil {
		return State{Phase: OK}
	}
	return State{Phase: Phase(row.Phase), Since: row.Since, LastSeen: row.LastSeen, UnderSince: row.UnderSince, Value: row.Value}
}

// checkAlert steps one alert over the targets of its project in this location. It consumes states.
func checkAlert(ctx context.Context, etx *ent.Client, a *ent.Alert, covers func(target) bool, targets []target,
	states map[string]*ent.AlertState, locationID int64, at time.Time) (noteworthy, error) {
	var out noteworthy
	rule := ruleOf(a)
	exists := map[string]bool{}
	for _, t := range targets {
		exists[t.key] = true
		if !covers(t) {
			continue
		}
		row := states[t.key]
		delete(states, t.key)
		if t.stopped {
			if err := closeState(ctx, etx, row, alertincident.EndReasonStopped, at); err != nil {
				return out, err
			}
			continue
		}
		value, when, detail, change := t.figures[rule.Metric], at, "", None
		if rule.Metric == ServerDiskFull {
			value, when, detail = t.disk.percent, t.disk.at, t.disk.mount
			// It is read less often than it is checked: each reading counts once, and not for long.
			if at.Sub(when) > diskFresh || row != nil && !when.After(row.LastSeen) {
				value = nil
			}
		}
		if value != nil {
			var next State
			next, change = Step(rule, stateOf(row), value, when)
			incident, err := saveStep(ctx, etx, a, t, detail, locationID, row, next, change)
			if err != nil {
				return out, err
			}
			switch change {
			case Triggered:
				out.triggered = append(out.triggered, incident)
			case Recovered:
				out.recovered = append(out.recovered, incident)
			}
		}
		// Only what this check saw above the limit: a reminder says it still is.
		if change == None && row != nil && row.IncidentID != nil && value != nil && *value > float64(rule.Limit) {
			out.active = append(out.active, *row.IncidentID)
		}
	}
	for key, row := range states {
		why := alertincident.EndReasonDeleted
		if exists[key] {
			why = alertincident.EndReasonNoLongerMatches
		}
		if err := closeState(ctx, etx, row, why, at); err != nil {
			return out, err
		}
	}
	return out, nil
}

// saveStep stores the outcome of one step, and returns the incident it opened or ended. row is nil when nothing was remembered.
func saveStep(ctx context.Context, etx *ent.Client, a *ent.Alert, t target, detail string, locationID int64, row *ent.AlertState, next State, change Change) (*ent.AlertIncident, error) {
	var changed *ent.AlertIncident
	if next.Phase == OK {
		if row == nil {
			return nil, nil
		}
		if change == Recovered {
			var err error
			if changed, err = etx.AlertIncident.UpdateOneID(*row.IncidentID).SetValue(next.Value).SetDetail(detail).SetEndedAt(next.LastSeen).
				SetEndReason(alertincident.EndReasonRecovered).Save(ctx); err != nil {
				return nil, err
			}
		}
		return changed, etx.AlertState.DeleteOne(row).Exec(ctx)
	}
	var incident *int64
	switch {
	case change == Triggered:
		var err error
		if changed, err = etx.AlertIncident.Create().SetAlertID(a.ID).SetNillableProjectID(a.ProjectID).SetAlertName(a.Name).SetMetric(a.Metric).
			SetLimitValue(a.LimitValue).SetForMinutes(a.ForMinutes).SetTarget(t.key).SetTargetName(t.name).SetDetail(detail).SetPeakDetail(detail).
			SetValue(next.Value).SetPeak(next.Value).SetStartedAt(next.Since).SetLastNotifiedAt(next.LastSeen).Save(ctx); err != nil {
			return nil, err
		}
		incident = &changed.ID
	case row != nil && row.IncidentID != nil:
		incident = row.IncidentID
		if _, err := etx.ExecContext(ctx, `UPDATE alert_incidents SET value = $1, detail = $3, peak = GREATEST(peak, $1),
			peak_detail = CASE WHEN $1 > peak THEN $3 ELSE peak_detail END WHERE id = $2`, next.Value, *incident, detail); err != nil {
			return nil, err
		}
	}
	if row == nil {
		return changed, etx.AlertState.Create().SetAlertID(a.ID).SetTarget(t.key).SetLocationID(locationID).SetPhase(alertstate.Phase(next.Phase)).
			SetSince(next.Since).SetLastSeen(next.LastSeen).SetNillableUnderSince(next.UnderSince).SetValue(next.Value).
			SetNillableIncidentID(incident).Exec(ctx)
	}
	u := etx.AlertState.UpdateOne(row).SetPhase(alertstate.Phase(next.Phase)).SetSince(next.Since).SetLastSeen(next.LastSeen).
		SetValue(next.Value).SetNillableIncidentID(incident)
	if next.UnderSince == nil {
		u.ClearUnderSince()
	} else {
		u.SetUnderSince(*next.UnderSince)
	}
	return changed, u.Exec(ctx)
}

// closeState forgets a target, ending its incident for a reason nobody is emailed about.
func closeState(ctx context.Context, etx *ent.Client, row *ent.AlertState, why alertincident.EndReason, at time.Time) error {
	if row == nil {
		return nil
	}
	if row.IncidentID != nil {
		err := etx.AlertIncident.UpdateOneID(*row.IncidentID).SetEndedAt(at).SetEndReason(why).Exec(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
	}
	return etx.AlertState.DeleteOne(row).Exec(ctx)
}

// CloseLost ends open incidents that no state tracks any more, such as those of a deleted location.
func (c *Checker) CloseLost(ctx context.Context) error {
	_, err := c.o.SQL.ExecContext(ctx, `UPDATE alert_incidents i SET ended_at = $1, end_reason = 'deleted'
		WHERE i.ended_at IS NULL AND NOT EXISTS (SELECT 1 FROM alert_states s WHERE s.incident_id = i.id)`, c.o.Now())
	return err
}
