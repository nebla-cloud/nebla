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
// Package audit records who changed what, in the same transaction as the change itself.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
	"github.com/nebla-cloud/nebla/internal/ent/schema"
)

const (
	KindUser   = "user"
	KindToken  = "token"
	KindSystem = "system"
	SystemName = "Nebla"

	Succeeded = "succeeded"
	Started   = "started"
	Failed    = "failed"
)

// Actor is who made a change.
type Actor struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id,omitempty"`
	// Name is a user's email, a token's name, or "Nebla" for the system.
	Name string `json:"name"`
	IP   string `json:"ip,omitempty"`
	// PanelAdmin is set when acting through an admin route.
	PanelAdmin bool `json:"panel_admin,omitempty"`
}

type actorKey struct{}

func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the system actor when the context has none, as in background jobs.
func ActorFrom(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorKey{}).(Actor); ok {
		return a
	}
	return Actor{Kind: KindSystem, Name: SystemName}
}

// As is the context's actor under another identity: same IP and route, but this user or token.
func As(ctx context.Context, kind string, id int64, name string) Actor {
	a := ActorFrom(ctx)
	a.Kind, a.ID, a.Name = kind, id, name
	return a
}

// UnknownAccount is someone who tried to sign in to an account that doesn't exist.
func UnknownAccount(ctx context.Context) Actor { return As(ctx, KindUser, 0, "Unknown account") }

type (
	Resource = schema.AuditResource
	Change   = schema.AuditChange
)

// Diff returns the change to one field, or nothing when old and new are the same.
func Diff(field string, old, new any) []Change {
	if reflect.DeepEqual(old, new) || sameJSON(old, new) || (empty(old) && empty(new)) {
		return nil
	}
	return []Change{{Field: field, Old: old, New: new}}
}

func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

// empty treats a nil map or slice like an empty one.
func empty(v any) bool {
	r := reflect.ValueOf(v)
	return (r.Kind() == reflect.Map || r.Kind() == reflect.Slice) && r.Len() == 0
}

// Created is the changes that made something new: there were no old values.
func Created(changes ...[]Change) []Change {
	out := slices.Concat(changes...)
	for i := range out {
		out[i].Old = nil
	}
	return out
}

// SecretChanged says that a secret changed without its value.
func SecretChanged(field string) Change { return Change{Field: field, Secret: true} }

type Entry struct {
	Event Event
	// Outcome is Succeeded when empty.
	Outcome string
	// ProjectID is 0 for panel-wide events.
	ProjectID int64
	// Resources with an empty Name are named by looking them up.
	Resources []Resource
	Changes   []Change
	ActionID  int64
	ErrorCode string
	// Actor overrides the context's.
	Actor *Actor
}

// RecordChange is Record for the usual case: something was done to one resource.
func RecordChange(ctx context.Context, tx *ent.Client, ev Event, projectID int64, r Resource, changes ...[]Change) error {
	return Record(ctx, tx, Entry{Event: ev, ProjectID: projectID, Resources: []Resource{r}, Changes: slices.Concat(changes...)})
}

// ErrNoTx refuses an entry that could be saved without its change, or the other way round.
var ErrNoTx = errors.New("audit: Record needs a transaction")

// Record saves an entry through tx, the transaction that makes the change.
func Record(ctx context.Context, tx *ent.Client, e Entry) error { return RecordFor(ctx, tx, e, 0) }

// RecordFor is Record that also sends the entry to one webhook of e's project, whatever topics it follows.
func RecordFor(ctx context.Context, tx *ent.Client, e Entry, webhookID int64) error {
	if own, err := tx.Tx(ctx); err == nil {
		_ = own.Rollback()
		return ErrNoTx
	} else if !errors.Is(err, ent.ErrTxStarted) {
		return err
	}
	a := ActorFrom(ctx)
	if e.Actor != nil {
		a = *e.Actor
	}
	if e.Outcome == "" {
		e.Outcome = Succeeded
	}
	res := make([]Resource, len(e.Resources))
	for i, r := range e.Resources {
		if r.Name == "" {
			var err error
			if r.Name, err = lookupName(ctx, tx, r.Type, r.ID); err != nil {
				return fmt.Errorf("audit: name %s %d: %w", r.Type, r.ID, err)
			}
		}
		res[i] = r
	}
	if e.Changes == nil {
		e.Changes = []Change{}
	}
	c := tx.AuditEntry.Create().SetEvent(string(e.Event)).SetOutcome(auditentry.Outcome(e.Outcome)).
		SetActorKind(auditentry.ActorKind(a.Kind)).SetActorName(a.Name).SetPanelAdmin(a.PanelAdmin).
		SetResources(res).SetChanges(e.Changes)
	if a.ID != 0 {
		c.SetActorID(a.ID)
	}
	if a.IP != "" {
		c.SetIP(a.IP)
	}
	if e.ProjectID != 0 {
		name, err := lookupName(ctx, tx, "project", e.ProjectID)
		if err != nil {
			return fmt.Errorf("audit: name project %d: %w", e.ProjectID, err)
		}
		c.SetProjectID(e.ProjectID).SetProjectName(name)
	}
	if e.ActionID != 0 {
		c.SetActionID(e.ActionID)
	}
	if e.ErrorCode != "" {
		c.SetErrorCode(e.ErrorCode)
	}
	saved, err := c.Save(ctx)
	if err != nil {
		return fmt.Errorf("audit: record %s: %w", e.Event, err)
	}
	if err := queueDeliveries(ctx, tx, saved); err != nil {
		return fmt.Errorf("audit: webhooks for %s: %w", e.Event, err)
	}
	if webhookID == 0 {
		return nil
	}
	return queueDelivery(ctx, tx, saved, webhookID, e.ProjectID)
}
