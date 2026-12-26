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

package audit

import (
	"context"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
	"github.com/nebla-cloud/nebla/internal/ent/predicate"
)

// Filter picks entries; zero values pick everything.
type Filter struct {
	// ProjectID limits entries to one project, as its owners may see them: without the IP address of a panel admin.
	ProjectID int64
	Events    []Event
	ActorKind string
	ActorID   int64
	Outcome   string
	// Since is inclusive, Until isn't.
	Since, Until time.Time
	// Before is the cursor: only entries with a smaller id.
	Before int64
}

func (f Filter) where() []predicate.AuditEntry {
	var out []predicate.AuditEntry
	if f.ProjectID != 0 {
		out = append(out, auditentry.ProjectID(f.ProjectID))
	}
	if len(f.Events) > 0 {
		names := make([]string, len(f.Events))
		for i, e := range f.Events {
			names[i] = string(e)
		}
		out = append(out, auditentry.EventIn(names...))
	}
	if f.ActorKind != "" {
		out = append(out, auditentry.ActorKindEQ(auditentry.ActorKind(f.ActorKind)))
	}
	if f.ActorID != 0 {
		out = append(out, auditentry.ActorID(f.ActorID))
	}
	if f.Outcome != "" {
		out = append(out, auditentry.OutcomeEQ(auditentry.Outcome(f.Outcome)))
	}
	if !f.Since.IsZero() {
		out = append(out, auditentry.CreatedAtGTE(f.Since))
	}
	if !f.Until.IsZero() {
		out = append(out, auditentry.CreatedAtLT(f.Until))
	}
	if f.Before != 0 {
		out = append(out, auditentry.IDLT(f.Before))
	}
	return out
}

// RowActor is the actor of a Row.
type RowActor struct {
	Kind string `json:"kind"`
	ID   *int64 `json:"id"`
	Name string `json:"name"`
}

// RowProject is the project of a Row.
type RowProject struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Row is an entry as people may see it; its JSON is the API's AuditEntry.
type Row struct {
	ID         int64       `json:"id"`
	CreatedAt  time.Time   `json:"created_at"`
	Event      Event       `json:"event"`
	Outcome    string      `json:"outcome"`
	Actor      RowActor    `json:"actor"`
	IP         *string     `json:"ip"`
	PanelAdmin bool        `json:"panel_admin"`
	Project    *RowProject `json:"project"`
	Resources  []Resource  `json:"resources"`
	Changes    []Change    `json:"changes"`
	ActionID   *int64      `json:"action_id"`
	ErrorCode  *string     `json:"error_code"`
}

// RowFor is e as the owners of projectID may see it, without the IP address of a panel admin; 0 is a panel admin's view.
func RowFor(e *ent.AuditEntry, projectID int64) Row {
	r := Row{ID: e.ID, CreatedAt: e.CreatedAt, Event: Event(e.Event), Outcome: string(e.Outcome),
		Actor: RowActor{Kind: string(e.ActorKind), ID: e.ActorID, Name: e.ActorName}, IP: e.IP, PanelAdmin: e.PanelAdmin,
		Resources: e.Resources, Changes: e.Changes, ActionID: e.ActionID, ErrorCode: e.ErrorCode}
	if e.ProjectID != nil {
		r.Project = &RowProject{ID: *e.ProjectID, Name: e.ProjectName}
	}
	if projectID != 0 && e.PanelAdmin {
		r.IP = nil
	}
	if r.Resources == nil {
		r.Resources = []Resource{}
	}
	if r.Changes == nil {
		r.Changes = []Change{}
	}
	return r
}

// List returns up to limit entries, newest first.
func List(ctx context.Context, db *ent.Client, f Filter, limit int) ([]Row, error) {
	es, err := db.AuditEntry.Query().Where(f.where()...).Order(ent.Desc(auditentry.FieldID)).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Row, len(es))
	for i, e := range es {
		out[i] = RowFor(e, f.ProjectID)
	}
	return out, nil
}

// DeleteOlderThan deletes entries from before cutoff, at most batch at a time, and returns how many.
func DeleteOlderThan(ctx context.Context, db *ent.Client, cutoff time.Time, batch int) (int, error) {
	total := 0
	for {
		res, err := db.ExecContext(ctx, `DELETE FROM audit_entries WHERE id IN
			(SELECT id FROM audit_entries WHERE created_at < $1 ORDER BY created_at LIMIT $2)`, cutoff, batch)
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
