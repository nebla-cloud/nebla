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

package servers

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
	"github.com/riverqueue/river"
)

// MoveInput is how an admin wants a server moved.
type MoveInput struct {
	// Node "" lets Nebla choose.
	Node string
	// Running is "live" or "restart". A running server needs it when it has to restart or has a firewall.
	Running string
	// Override allows a node that Nebla itself wouldn't choose.
	Override bool
	// Policy decides instead of Running when the server is moved as one of many.
	Policy *MovePolicy
}

// MovePolicy is what an admin allowed for all servers of a node. It is held against what is found when the move starts, so
// a change since the preview can't cause a restart that nobody agreed to.
type MovePolicy struct {
	// From is the node to empty; a server that is no longer there isn't moved.
	From string
	// Restart allows restarting a server that can't move while running.
	Restart bool
	// Firewall is live or restart, for running servers with a firewall; "" when nobody was asked.
	Firewall MoveHow
	// Started saves more in the transaction that starts the move. It runs under all of the move's locks.
	Started func(context.Context, *ent.Client, *ent.ServerMove) error
}

// running is what the policy says about a move to to, as MoveInput.Running does for a single one.
func (p *MovePolicy) running(to MoveTarget, firewall bool) string {
	switch {
	case to.How == MoveRestart && p.Restart:
		return string(MoveRestart)
	case to.How == MoveRestart || !firewall:
		return ""
	}
	return string(p.Firewall)
}

var errMoveChanged = apierr.New(http.StatusConflict, errLocked.Code, "The server changed while its move was being checked. Try again.")

// moveRefusal is "locked" when trying again later can help.
func moveRefusal(why string, passes bool) error {
	if why == moveBusy {
		return errLocked
	}
	if passes {
		return apierr.New(http.StatusConflict, errLocked.Code, why)
	}
	return apierr.New(http.StatusConflict, "move_blocked", why)
}

// moveShort is the refusal of a move that a node had too little free memory for. That changes with what runs there.
type moveShort struct{ error }

func (e moveShort) Unwrap() error { return e.error }

// Move starts moving a server to another node of its location. For admins only: the errors name nodes.
func (s *Service) Move(ctx context.Context, serverID int64, in MoveInput) (actions.Action, error) {
	var act actions.Action
	if in.Running != "" && in.Running != string(MoveLive) && in.Running != string(MoveRestart) {
		return act, invalid("running must be live or restart")
	}
	if s.o.Jobs == nil {
		return act, errNoJobs
	}
	before, err := s.o.Ent.Server.Get(ctx, serverID)
	if err != nil {
		return act, notFound(err)
	}
	loc, err := s.o.Catalog.GetLocation(ctx, before.LocationID)
	if err != nil {
		return act, err
	}
	if why, err := moveRefused(ctx, s.o.Ent, loc, before); err != nil || why != "" {
		return act, cmp.Or(err, moveRefusal(why, movePasses(why)))
	}
	site, err := s.readMoveSite(ctx, loc)
	if err != nil {
		return act, err
	}
	vm, err := s.readMoveVM(ctx, site, before)
	if err != nil {
		return act, moveUnreadable(err)
	}
	if p := in.Policy; p != nil && vm.node != "" && vm.node != p.From {
		// The reconciler has yet to notice.
		return act, errMoveChanged
	}
	actor := audit.ActorFrom(ctx)
	actor.PanelAdmin = true
	ctx = audit.WithActor(ctx, actor)
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		// Lock order: placement group, nodes, server.
		if g := before.PlacementGroupID; g != nil {
			if _, err := placementgroups.Lock(ctx, etx, before.ProjectID, strconv.FormatInt(*g, 10)); err != nil {
				var gone apierr.E
				if errors.As(err, &gone) {
					return errMoveChanged
				}
				return err
			}
		}
		loads, err := lockNodes(ctx, etx, loc.ID, site.disks)
		if err != nil {
			return err
		}
		row, err := LockServerRow(ctx, etx, before.ProjectID, serverID)
		if err != nil {
			return err
		}
		if row.Node != before.Node || row.Status != before.Status || !samePtr(row.Vmid, before.Vmid) ||
			!samePtr(row.PlacementGroupID, before.PlacementGroupID) {
			return errMoveChanged
		}
		check, err := s.checkMove(ctx, etx, site, vm, row, loads)
		if err != nil {
			return err
		}
		to, err := pickTarget(check, vm.node, in)
		if err != nil {
			return err
		}
		running := in.Running
		if in.Policy != nil {
			running = in.Policy.running(to, check.Firewall)
		}
		mode, err := moveMode(vm.running, to, check.Firewall, running)
		if err != nil {
			return err
		}
		act, err = s.o.Jobs.StartAction(ctx, tx, etx, row.ProjectID, KindMoveServer, []actions.Resource{{ID: row.ID, Type: ResourceType}},
			func(actionID int64) river.JobArgs { return MoveServerArgs{ServerID: row.ID, ActionID: actionID} }, nil)
		if err != nil {
			return err
		}
		m, err := etx.ServerMove.Create().SetServerID(row.ID).SetLocationID(loc.ID).SetActionID(act.ID).
			SetSource(vm.node).SetTarget(to.Name).SetMode(mode).SetWasRunning(vm.running).
			SetMemoryMB(row.MemoryMB).SetDiskGB(vm.diskGB(row)).SetDiskStorage(site.newStorage(vm, to.Name)).SetStep(moveReserved).Save(ctx)
		if err != nil {
			return err
		}
		if err := recordMove(ctx, etx, m, row, audit.Entry{Outcome: audit.Started}); err != nil {
			return err
		}
		if in.Policy != nil {
			return in.Policy.Started(ctx, etx, m)
		}
		return nil
	})
	if err != nil {
		return actions.Action{}, err
	}
	return act, nil
}

func samePtr[T comparable](a, b *T) bool { return a == b || a != nil && b != nil && *a == *b }

// pickTarget is the node the admin named, or Nebla's choice.
func pickTarget(check MoveCheck, source string, in MoveInput) (MoveTarget, error) {
	if len(check.Targets) == 0 || in.Node == "" && check.Node == "" {
		err := moveRefusal(check.Reason, check.Passes)
		if slices.ContainsFunc(check.Targets, func(t MoveTarget) bool { return t.Reason == rejectMemory }) {
			err = moveShort{err}
		}
		return MoveTarget{}, err
	}
	want := cmp.Or(in.Node, check.Node)
	no := func(code, why string) (MoveTarget, error) {
		return MoveTarget{}, apierr.New(http.StatusUnprocessableEntity, code, why)
	}
	if want == source {
		return no("move_target_unavailable", "The server is already on "+want)
	}
	i := slices.IndexFunc(check.Targets, func(t MoveTarget) bool { return t.Name == want })
	if i < 0 {
		return no("move_target_unavailable", "This location has no node "+want)
	}
	t := check.Targets[i]
	switch {
	case t.NeedsOverride && !in.Override:
		return no("move_override_needed", want+": "+t.Reason)
	case !t.OK && !t.NeedsOverride:
		return no("move_target_unavailable", want+": "+t.Reason)
	}
	return t, nil
}

const moveFirewallChoice = "The server's firewall can be late after a live move. Choose live or restart."

// moveMode is how the server goes to its target. A restart always needs the admin's word, and is done whenever they ask for it.
func moveMode(running bool, to MoveTarget, firewall bool, choice string) (servermove.Mode, error) {
	needed := func(why string) error { return apierr.New(http.StatusConflict, "move_choice_needed", why) }
	switch {
	case !running:
		return servermove.ModeOff, nil
	case choice == string(MoveRestart):
		return servermove.ModeRestart, nil
	case to.How == MoveRestart:
		return "", needed("The server has to restart to move to " + to.Name + ": " + to.RestartReason)
	case firewall && choice == "":
		return "", needed(moveFirewallChoice)
	}
	return servermove.ModeLive, nil
}

// recordMove adds the panel-wide audit entry of a move, which unlike the project's names the nodes.
func recordMove(ctx context.Context, tx *ent.Client, m *ent.ServerMove, row *ent.Server, e audit.Entry) error {
	e.Event, e.ActionID = audit.NodeMoveServer, m.ActionID
	e.Resources = []audit.Resource{{Type: ResourceType, ID: row.ID, Name: row.Name}}
	e.Changes = audit.Diff("node", m.Source, m.Target)
	return audit.Record(ctx, tx, e)
}
