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

package httpapi

import (
	"context"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/apigen"
)

const (
	incidentPage    = 50
	maxIncidentPage = 100
)

// apiAlert leaves out the email addresses unless emails is set.
func apiAlert(a alerts.Alert, emails bool) apigen.Alert {
	out := apigen.Alert{Id: a.ID, CreatedAt: a.CreatedAt, Name: a.Name, Metric: apigen.AlertMetric(a.Metric), Limit: a.Limit, ForMinutes: a.ForMinutes,
		Scope: apigen.AlertScope(a.Scope), Selector: a.Selector, Targets: a.Targets, Remind: apigen.AlertRemind(a.Remind),
		Recipients: make([]apigen.AlertRecipient, len(a.People)), Enabled: a.Enabled, Covered: a.Covered, ActiveCount: a.ActiveCount,
		Unreadable: make([]apigen.AlertUnreadable, len(a.Unreadable))}
	for i, u := range a.Unreadable {
		out.Unreadable[i] = apigen.AlertUnreadable{ServerId: u.ServerID, Name: u.Name, Reason: apigen.AlertUnreadableReason(u.Reason)}
	}
	for i, p := range a.People {
		out.Recipients[i] = apigen.AlertRecipient{Id: p.ID, Name: p.Name}
		if emails {
			out.Recipients[i].Email = &p.Email
		}
	}
	return out
}

func alertInput(in apigen.AlertInput) alerts.Input {
	return alerts.Input{Name: in.Name, Metric: alerts.Metric(in.Metric), Limit: in.Limit, ForMinutes: in.ForMinutes, Scope: string(in.Scope),
		Selector: deref(in.Selector), Targets: deref(in.Targets), Remind: string(in.Remind), Recipients: in.Recipients, Enabled: in.Enabled}
}

func apiIncident(i alerts.Incident) apigen.AlertIncident {
	out := apigen.AlertIncident{Id: i.ID, AlertId: i.AlertID, AlertName: i.AlertName, Metric: apigen.AlertMetric(i.Metric), Limit: i.LimitValue,
		ForMinutes: i.ForMinutes, Target: i.Target, TargetName: i.TargetName, Detail: i.Detail, Value: i.Value, Peak: i.Peak, PeakDetail: i.PeakDetail,
		StartedAt: i.StartedAt, EndedAt: i.EndedAt}
	if i.EndReason != nil {
		out.EndReason = new(apigen.AlertIncidentEndReason(*i.EndReason))
	}
	return out
}

func apiAlerts(as []alerts.Alert, emails bool) []apigen.Alert {
	out := make([]apigen.Alert, len(as))
	for i, a := range as {
		out[i] = apiAlert(a, emails)
	}
	return out
}

func (s *server) incidentList(ctx context.Context, projectID int64, p apigen.GetAlertIncidentsParams) (apigen.AlertIncidents, error) {
	out := apigen.AlertIncidents{Incidents: []apigen.AlertIncident{}}
	limit := incidentPage
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxIncidentPage {
		return out, invalidInput("limit must be 1 to 100")
	}
	rows, err := s.alerts.Incidents(ctx, projectID, p.Active, deref(p.ServerId), deref(p.Before), limit+1)
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextBefore = new(rows[limit-1].ID)
	}
	for _, i := range rows {
		out.Incidents = append(out.Incidents, apiIncident(i))
	}
	return out, nil
}

func (s *server) GetAlerts(ctx context.Context, _ apigen.GetAlertsRequestObject) (apigen.GetAlertsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	as, _, err := s.alerts.List(ctx, sc.ProjectID)
	if err != nil {
		return nil, err
	}
	return apigen.GetAlerts200JSONResponse{Alerts: apiAlerts(as, sc.CanWrite)}, nil
}

func (s *server) PostAlerts(ctx context.Context, req apigen.PostAlertsRequestObject) (apigen.PostAlertsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.alerts.Create(ctx, sc.ProjectID, alertInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PostAlerts201JSONResponse(apiAlert(a, true)), nil
}

func (s *server) GetAlert(ctx context.Context, req apigen.GetAlertRequestObject) (apigen.GetAlertResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.alerts.Get(ctx, sc.ProjectID, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.GetAlert200JSONResponse(apiAlert(a, sc.CanWrite)), nil
}

func (s *server) PutAlert(ctx context.Context, req apigen.PutAlertRequestObject) (apigen.PutAlertResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.alerts.Update(ctx, sc.ProjectID, req.Id, alertInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PutAlert200JSONResponse(apiAlert(a, true)), nil
}

func (s *server) DeleteAlert(ctx context.Context, req apigen.DeleteAlertRequestObject) (apigen.DeleteAlertResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.alerts.Delete(ctx, sc.ProjectID, req.Id); err != nil {
		return nil, err
	}
	return apigen.DeleteAlert204Response{}, nil
}

func (s *server) GetAlertIncidents(ctx context.Context, req apigen.GetAlertIncidentsRequestObject) (apigen.GetAlertIncidentsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.incidentList(ctx, sc.ProjectID, req.Params)
	if err != nil {
		return nil, err
	}
	return apigen.GetAlertIncidents200JSONResponse(out), nil
}

func (s *server) GetAdminAlerts(ctx context.Context, _ apigen.GetAdminAlertsRequestObject) (apigen.GetAdminAlertsResponseObject, error) {
	as, unreachable, err := s.alerts.List(ctx, 0)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminAlerts200JSONResponse{Alerts: apiAlerts(as, true), Unreachable: append([]string{}, unreachable...)}, nil
}

func (s *server) PostAdminAlerts(ctx context.Context, req apigen.PostAdminAlertsRequestObject) (apigen.PostAdminAlertsResponseObject, error) {
	out, err := s.alerts.Create(ctx, 0, alertInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PostAdminAlerts201JSONResponse(apiAlert(out, true)), nil
}

func (s *server) GetAdminAlert(ctx context.Context, req apigen.GetAdminAlertRequestObject) (apigen.GetAdminAlertResponseObject, error) {
	out, err := s.alerts.Get(ctx, 0, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminAlert200JSONResponse(apiAlert(out, true)), nil
}

func (s *server) PutAdminAlert(ctx context.Context, req apigen.PutAdminAlertRequestObject) (apigen.PutAdminAlertResponseObject, error) {
	out, err := s.alerts.Update(ctx, 0, req.Id, alertInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PutAdminAlert200JSONResponse(apiAlert(out, true)), nil
}

func (s *server) GetAdminAlertIncidents(ctx context.Context, req apigen.GetAdminAlertIncidentsRequestObject) (apigen.GetAdminAlertIncidentsResponseObject, error) {
	out, err := s.incidentList(ctx, 0, apigen.GetAlertIncidentsParams{Active: req.Params.Active, Before: req.Params.Before, Limit: req.Params.Limit})
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminAlertIncidents200JSONResponse(out), nil
}

func (s *server) DeleteAdminAlert(ctx context.Context, req apigen.DeleteAdminAlertRequestObject) (apigen.DeleteAdminAlertResponseObject, error) {
	if err := s.alerts.Delete(ctx, 0, req.Id); err != nil {
		return nil, err
	}
	return apigen.DeleteAdminAlert204Response{}, nil
}

func (s *server) GetAdminAlertTargets(ctx context.Context, _ apigen.GetAdminAlertTargetsRequestObject) (apigen.GetAdminAlertTargetsResponseObject, error) {
	all, unreachable, err := s.alerts.Targets(ctx)
	if err != nil {
		return nil, err
	}
	out := apigen.AlertTargets{Targets: make([]apigen.AlertTarget, len(all)), Unreachable: append([]string{}, unreachable...)}
	for i, t := range all {
		out.Targets[i] = apigen.AlertTarget{Target: t.Key, Kind: apigen.AlertTargetKind(t.Kind), Name: t.Name, Location: t.Location}
	}
	return apigen.GetAdminAlertTargets200JSONResponse(out), nil
}
