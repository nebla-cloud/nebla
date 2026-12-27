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

package actions

import (
	"context"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/auditentry"
)

// events names each command in the audit log; TestEveryCommandHasAnEvent keeps it equal to verbs.
var events = map[string]audit.Event{
	"enter_rescue":         audit.ServerEnterRescue,
	"exit_rescue":          audit.ServerExitRescue,
	"create_server":        audit.ServerCreate,
	"delete_server":        audit.ServerDelete,
	"rebuild_server":       audit.ServerRebuild,
	"change_server_type":   audit.ServerChangeType,
	"start_server":         audit.ServerStart,
	"stop_server":          audit.ServerStop,
	"shutdown_server":      audit.ServerShutdown,
	"reboot_server":        audit.ServerReboot,
	"reset_server":         audit.ServerReset,
	"reset_password":       audit.ServerResetPassword,
	"move_server":          audit.ServerMove,
	"apply_firewalls":      audit.ServerSyncFirewalls,
	"attach_to_network":    audit.ServerAttachNetwork,
	"detach_from_network":  audit.ServerDetachNetwork,
	"create_volume":        audit.VolumeCreate,
	"attach_volume":        audit.VolumeAttach,
	"detach_volume":        audit.VolumeDetach,
	"resize_volume":        audit.VolumeResize,
	"delete_volume":        audit.VolumeDelete,
	"assign_floating_ip":   audit.FloatingIPAssign,
	"unassign_floating_ip": audit.FloatingIPUnassign,
	"delete_floating_ip":   audit.FloatingIPDelete,
	"create_backup":        audit.BackupCreate,
	"restore_backup":       audit.BackupRestore,
	"delete_backup":        audit.BackupDelete,
	"assign_primary_ip":    audit.PrimaryIPAssign,
	"unassign_primary_ip":  audit.PrimaryIPUnassign,
	"create_snapshot":      audit.SnapshotCreate,
	"import_snapshot":      audit.SnapshotImport,
	"delete_snapshot":      audit.SnapshotDelete,
}

func eventFor(command string) audit.Event {
	if e, ok := events[command]; ok {
		return e
	}
	return audit.ActionRun
}

func recordStarted(ctx context.Context, tx *ent.Client, a *ent.Action) error {
	res := make([]audit.Resource, len(a.Resources))
	for i, r := range a.Resources {
		res[i] = audit.Resource{Type: r.Type, ID: r.ID}
	}
	return audit.Record(ctx, tx, audit.Entry{Event: eventFor(a.Command), Outcome: audit.Started, ProjectID: a.ProjectID,
		Resources: res, ActionID: a.ID})
}

// RecordFinished audits an action that tx just finished. Succeed and Fail call it; SQL that finishes actions must too.
// Who and what come from the started entry, because by now the caller is a worker and the resource may be gone.
func RecordFinished(ctx context.Context, tx *ent.Client, id int64) error {
	a, err := tx.Action.Query().Where(action.ID(id)).Only(ctx)
	if err != nil {
		return err
	}
	e := audit.Entry{Event: eventFor(a.Command), Outcome: audit.Succeeded, ProjectID: a.ProjectID, ActionID: id}
	if a.Status == action.StatusError {
		e.Outcome = audit.Failed
		if a.ErrorCode != nil {
			e.ErrorCode = normalizeCode(*a.ErrorCode)
		}
	}
	started, err := startedEntry(ctx, tx, id)
	switch {
	case ent.IsNotFound(err):
		// The action began before the audit log existed.
		for _, r := range a.Resources {
			e.Resources = append(e.Resources, audit.Resource{Type: r.Type, ID: r.ID})
		}
		e.Actor = &audit.Actor{Kind: audit.KindSystem, Name: audit.SystemName}
	case err != nil:
		return err
	default:
		e.Resources = started.Resources
		e.Actor = new(actorOf(started))
	}
	return audit.Record(ctx, tx, e)
}

func startedEntry(ctx context.Context, tx *ent.Client, id int64) (*ent.AuditEntry, error) {
	return tx.AuditEntry.Query().
		Where(auditentry.ActionID(id), auditentry.OutcomeEQ(auditentry.OutcomeStarted)).Order(ent.Asc(auditentry.FieldID)).First(ctx)
}

func actorOf(e *ent.AuditEntry) audit.Actor {
	a := audit.Actor{Kind: string(e.ActorKind), Name: e.ActorName, PanelAdmin: e.PanelAdmin}
	if e.ActorID != nil {
		a.ID = *e.ActorID
	}
	if e.IP != nil {
		a.IP = *e.IP
	}
	return a
}

// WithStarter returns ctx acting as whoever started the action, for what a worker changes along the way.
func WithStarter(ctx context.Context, tx *ent.Client, id int64) (context.Context, error) {
	e, err := startedEntry(ctx, tx, id)
	if ent.IsNotFound(err) {
		return ctx, nil
	}
	if err != nil {
		return nil, err
	}
	return audit.WithActor(ctx, actorOf(e)), nil
}
