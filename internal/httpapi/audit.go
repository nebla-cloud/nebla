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
	"net/http"
	"slices"
	"time"

	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
)

const (
	auditPage    = 50
	maxAuditPage = 100
)

// auditQuery is the filters the list and the export share.
type auditQuery struct {
	event        *[]string
	kind         *apigen.AuditActorKind
	actorID      *int64
	outcome      *apigen.AuditOutcome
	since, until *time.Time
}

// filter checks the query; projectID is 0 for the panel's log.
func (q auditQuery) filter(projectID int64) (audit.Filter, error) {
	f := audit.Filter{ProjectID: projectID, ActorKind: string(deref(q.kind)), ActorID: deref(q.actorID), Outcome: string(deref(q.outcome)),
		Since: deref(q.since), Until: deref(q.until)}
	if q.kind != nil && !q.kind.Valid() {
		return f, invalidInput("actor_kind must be user, token or system")
	}
	if q.outcome != nil && !q.outcome.Valid() {
		return f, invalidInput("outcome must be succeeded, started or failed")
	}
	for _, e := range deref(q.event) {
		if !slices.Contains(audit.Events(), audit.Event(e)) {
			return f, invalidInput("event must be an event name like server.create")
		}
		f.Events = append(f.Events, audit.Event(e))
	}
	return f, nil
}

func (s *server) auditLog(ctx context.Context, projectID int64, p apigen.GetAdminAuditLogParams) (apigen.AuditLog, error) {
	out := apigen.AuditLog{Entries: []apigen.AuditEntry{}}
	f, err := auditQuery{p.Event, p.ActorKind, p.ActorId, p.Outcome, p.Since, p.Until}.filter(projectID)
	if err != nil {
		return out, err
	}
	f.Before = deref(p.Before)
	limit := auditPage
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxAuditPage {
		return out, invalidInput("limit must be 1 to 100")
	}
	rows, err := audit.List(ctx, s.deps.Ent, f, limit+1)
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextBefore = new(rows[limit-1].ID)
	}
	for _, r := range rows {
		out.Entries = append(out.Entries, apiAuditEntry(r))
	}
	return out, nil
}

func apiAuditEntry(r audit.Row) apigen.AuditEntry {
	e := apigen.AuditEntry{Id: r.ID, CreatedAt: r.CreatedAt, Event: apigen.AuditEvent(r.Event), Outcome: apigen.AuditOutcome(r.Outcome),
		Actor: apigen.AuditActor{Kind: apigen.AuditActorKind(r.Actor.Kind), Id: r.Actor.ID, Name: r.Actor.Name}, Ip: r.IP, PanelAdmin: r.PanelAdmin,
		Resources: make([]apigen.AuditResource, len(r.Resources)), Changes: make([]apigen.AuditChange, len(r.Changes)),
		ActionId: r.ActionID, ErrorCode: r.ErrorCode}
	if r.Project != nil {
		e.Project = &apigen.AuditProject{Id: r.Project.ID, Name: r.Project.Name}
	}
	for i, x := range r.Resources {
		e.Resources[i] = apigen.AuditResource{Type: x.Type, Id: x.ID, Name: x.Name}
	}
	for i, c := range r.Changes {
		e.Changes[i] = apigen.AuditChange{Field: c.Field, Old: c.Old, New: c.New}
		if c.Secret {
			e.Changes[i].Secret = new(true)
		}
	}
	return e
}

// auditExport records the export and returns the response that streams it.
func (s *server) auditExport(ctx context.Context, projectID int64, p apigen.GetAdminAuditLogExportParams) (*auditFile, error) {
	if !p.Format.Valid() {
		return nil, invalidInput("format must be csv or jsonl")
	}
	f, err := auditQuery{p.Event, p.ActorKind, p.ActorId, p.Outcome, p.Since, p.Until}.filter(projectID)
	if err != nil {
		return nil, err
	}
	filters := slices.Concat(
		audit.Diff("format", nil, string(p.Format)),
		audit.Diff("event", nil, f.Events),
		audit.Diff("actor_kind", "", f.ActorKind),
		audit.Diff("actor_id", int64(0), f.ActorID),
		audit.Diff("outcome", "", f.Outcome),
		audit.Diff("since", time.Time{}, f.Since),
		audit.Diff("until", time.Time{}, f.Until))
	err = db.InTx(ctx, s.deps.Ent, func(tx *ent.Client) error {
		return audit.Record(ctx, tx, audit.Entry{Event: audit.AuditLogExport, ProjectID: projectID, Changes: audit.Created(filters)})
	})
	if err != nil {
		return nil, err
	}
	return &auditFile{s: s, ctx: ctx, filter: f, format: string(p.Format)}, nil
}

// auditFile streams an export. The generated response would need a pipe, and would end a failed one like a finished one.
type auditFile struct {
	s      *server
	ctx    context.Context
	filter audit.Filter
	format string
}

func (a *auditFile) write(w http.ResponseWriter) error {
	// The server's ReadTimeout would otherwise cancel the request while a long file is still being sent.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "application/jsonl")
	if a.format == audit.CSV {
		h.Set("Content-Type", "text/csv; charset=utf-8")
	}
	h.Set("Content-Disposition", `attachment; filename="nebla-audit-`+time.Now().UTC().Format(time.DateOnly)+"."+a.format+`"`)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := audit.Export(a.ctx, a.s.deps.Ent, a.filter, a.format, w); err != nil {
		if a.ctx.Err() == nil {
			a.s.log.Error("audit log export", "err", err)
		}
		// Too late for an error response: break the connection, so the file doesn't pass for a complete one.
		panic(http.ErrAbortHandler)
	}
	return nil
}

func (a *auditFile) VisitGetAdminAuditLogExportResponse(w http.ResponseWriter) error {
	return a.write(w)
}

func (a *auditFile) VisitGetProjectAuditLogExportResponse(w http.ResponseWriter) error {
	return a.write(w)
}

func (s *server) GetAdminAuditLog(ctx context.Context, req apigen.GetAdminAuditLogRequestObject) (apigen.GetAdminAuditLogResponseObject, error) {
	out, err := s.auditLog(ctx, 0, req.Params)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminAuditLog200JSONResponse(out), nil
}

func (s *server) GetProjectAuditLog(ctx context.Context, req apigen.GetProjectAuditLogRequestObject) (apigen.GetProjectAuditLogResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	out, err := s.auditLog(ctx, req.Id, apigen.GetAdminAuditLogParams(req.Params))
	if err != nil {
		return nil, err
	}
	return apigen.GetProjectAuditLog200JSONResponse(out), nil
}

func (s *server) GetAdminAuditLogExport(ctx context.Context, req apigen.GetAdminAuditLogExportRequestObject) (apigen.GetAdminAuditLogExportResponseObject, error) {
	f, err := s.auditExport(ctx, 0, req.Params)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *server) GetProjectAuditLogExport(ctx context.Context, req apigen.GetProjectAuditLogExportRequestObject) (apigen.GetProjectAuditLogExportResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	f, err := s.auditExport(ctx, req.Id, apigen.GetAdminAuditLogExportParams(req.Params))
	if err != nil {
		return nil, err
	}
	return f, nil
}
