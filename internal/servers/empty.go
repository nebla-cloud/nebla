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
	"context"
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/nodeempty"
	"github.com/nebla-cloud/nebla/internal/ent/nodeemptyitem"
	"github.com/nebla-cloud/nebla/internal/ent/server"
)

// EmptyInput is what an admin allows while a node is emptied.
type EmptyInput struct {
	// Restart allows shutting down and starting again servers that can't move while running.
	Restart bool
	// Firewall is "restart" or "live"; required when a running server has a firewall.
	Firewall string
}

// EmptyRun is one run that empties a node. For admins only.
type EmptyRun struct {
	ID   int64
	Node string
	// Status is running, stopping, done, stopped or failed.
	Status string
	// Reason is why it failed or what holds it up.
	Reason    string
	Restart   bool
	Firewall  string
	StartedBy string
	Started   time.Time
	Finished  *time.Time
	Items     []EmptyItem
}

// EmptyItem is one server of a run.
type EmptyItem struct {
	// ServerID and ProjectID are 0 once the server is deleted.
	ServerID, ProjectID int64
	Name, Project       string
	// State is queued, waiting, moving, moved, skipped, failed or gone.
	State  string
	Reason string
	// Since is since when it is moving or waiting.
	Since *time.Time
	// To is the node of its move; "" when none was started.
	To string
}

func errEmptyRunning(node string) error {
	return apierr.New(http.StatusConflict, "empty_running", "Nebla is already emptying "+node)
}

// openEmpty is the location's unfinished run, or nil.
func (s *Service) openEmpty(ctx context.Context, locationID int64) (*ent.NodeEmpty, error) {
	run, err := s.o.Ent.NodeEmpty.Query().Where(nodeempty.LocationID(locationID), nodeempty.FinishedAtIsNil()).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return run, err
}

// StartEmpty switches a node off for new servers and starts moving its servers to others. For admins only.
func (s *Service) StartEmpty(ctx context.Context, locationID, nodeID int64, in EmptyInput) (EmptyRun, error) {
	firewall := nodeempty.FirewallNone
	switch in.Firewall {
	case "":
	case string(MoveLive):
		firewall = nodeempty.FirewallLive
	case string(MoveRestart):
		firewall = nodeempty.FirewallRestart
	default:
		return EmptyRun{}, invalid("firewall must be live or restart")
	}
	if s.o.Jobs == nil {
		return EmptyRun{}, errNoJobs
	}
	open, err := s.openEmpty(ctx, locationID)
	if err != nil {
		return EmptyRun{}, err
	}
	if open != nil {
		return EmptyRun{}, errEmptyRunning(open.Node)
	}
	check, err := s.CheckEmpty(ctx, locationID, nodeID)
	if err != nil {
		return EmptyRun{}, err
	}
	if check.Reason != "" {
		return EmptyRun{}, apierr.New(http.StatusConflict, "empty_blocked", check.Reason)
	}
	if in.Firewall == "" && slices.ContainsFunc(check.Servers, func(s EmptyServer) bool { return s.Firewall }) {
		return EmptyRun{}, apierr.New(http.StatusConflict, "move_choice_needed",
			"Running servers have a firewall, which can be late after a live move. Choose live or restart.")
	}
	var run *ent.NodeEmpty
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		n, err := etx.Node.Query().Where(node.ID(nodeID), node.LocationID(locationID)).Only(ctx)
		if err != nil {
			return notFound(err)
		}
		// The run before the node; a second run ends here.
		actor := audit.ActorFrom(ctx)
		run, err = etx.NodeEmpty.Create().SetLocationID(locationID).SetNode(n.Name).SetRestart(in.Restart).SetFirewall(firewall).
			SetActorKind(nodeempty.ActorKind(actor.Kind)).SetActorID(actor.ID).SetActorName(actor.Name).SetActorIP(actor.IP).Save(ctx)
		if ent.IsConstraintError(err) {
			return errEmptyRunning("a node of this location")
		}
		if err != nil {
			return err
		}
		if n, err = etx.Node.Query().Where(node.ID(nodeID)).ForUpdate().Only(ctx); err != nil {
			return notFound(err)
		}
		if err := etx.Node.UpdateOne(n).SetEnabled(false).Exec(ctx); err != nil {
			return err
		}
		// Those deleted since the check are left out.
		ids := make([]int64, len(check.Servers))
		for i, srv := range check.Servers {
			ids[i] = srv.ID
		}
		left, err := etx.Server.Query().Where(server.IDIn(ids...)).Order(server.ByID()).ForShare().IDs(ctx)
		if err != nil {
			return err
		}
		var items []*ent.NodeEmptyItemCreate
		for _, srv := range check.Servers {
			if slices.Contains(left, srv.ID) {
				items = append(items, etx.NodeEmptyItem.Create().SetEmptyID(run.ID).SetServerID(srv.ID).SetServerName(srv.Name).SetPosition(len(items)))
			}
		}
		if err := etx.NodeEmptyItem.CreateBulk(items...).Exec(ctx); err != nil {
			return err
		}
		res, err := s.o.Jobs.InsertTx(ctx, tx, EmptyNodeArgs{EmptyID: run.ID}, nil)
		if err != nil {
			return err
		}
		if run, err = run.Update().SetRiverJobID(res.Job.ID).Save(ctx); err != nil {
			return err
		}
		return recordEmpty(ctx, etx, run, audit.Entry{Event: audit.NodeEmpty, Outcome: audit.Started,
			Changes: audit.Diff("enabled", n.Enabled, false)})
	})
	if err != nil {
		return EmptyRun{}, err
	}
	return s.emptyRun(ctx, run)
}

// StopEmpty ends a node's run after the server that is moving now. A run that has ended meanwhile is returned as it is.
func (s *Service) StopEmpty(ctx context.Context, locationID, nodeID int64) (EmptyRun, error) {
	run, err := s.lastEmpty(ctx, locationID, nodeID)
	if err != nil {
		return EmptyRun{}, err
	}
	if run == nil {
		return EmptyRun{}, notFound(&ent.NotFoundError{})
	}
	err = db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		if run, err = etx.NodeEmpty.Query().Where(nodeempty.ID(run.ID)).ForUpdate().Only(ctx); err != nil {
			return notFound(err)
		}
		if run.Status != nodeempty.StatusRunning {
			return nil
		}
		if run, err = run.Update().SetStatus(nodeempty.StatusStopping).Save(ctx); err != nil {
			return err
		}
		return recordEmpty(ctx, etx, run, audit.Entry{Event: audit.NodeEmptyStop})
	})
	if err != nil {
		return EmptyRun{}, err
	}
	return s.emptyRun(ctx, run)
}

// LastEmpty is the node's open run or else its last one; nil when there was none.
func (s *Service) LastEmpty(ctx context.Context, locationID, nodeID int64) (*EmptyRun, error) {
	run, err := s.lastEmpty(ctx, locationID, nodeID)
	if err != nil || run == nil {
		return nil, err
	}
	out, err := s.emptyRun(ctx, run)
	return &out, err
}

func (s *Service) lastEmpty(ctx context.Context, locationID, nodeID int64) (*ent.NodeEmpty, error) {
	n, err := s.o.Ent.Node.Query().Where(node.ID(nodeID), node.LocationID(locationID)).Only(ctx)
	if err != nil {
		return nil, notFound(err)
	}
	run, err := s.o.Ent.NodeEmpty.Query().Where(nodeempty.LocationID(locationID), nodeempty.Node(n.Name)).
		Order(ent.Desc(nodeempty.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return run, err
}

func (s *Service) emptyRun(ctx context.Context, run *ent.NodeEmpty) (EmptyRun, error) {
	items, err := s.o.Ent.NodeEmptyItem.Query().Where(nodeemptyitem.EmptyID(run.ID)).Order(nodeemptyitem.ByPosition()).
		WithMove().WithServer(func(q *ent.ServerQuery) { q.WithProject() }).All(ctx)
	if err != nil {
		return EmptyRun{}, err
	}
	out := EmptyRun{ID: run.ID, Node: run.Node, Status: string(run.Status), Reason: run.Reason, Restart: run.Restart, StartedBy: run.ActorName,
		Started: run.CreatedAt, Finished: run.FinishedAt, Items: make([]EmptyItem, len(items))}
	if run.Firewall != nodeempty.FirewallNone {
		out.Firewall = string(run.Firewall)
	}
	for i, it := range items {
		e := EmptyItem{Name: it.ServerName, State: string(it.State), Reason: it.Reason}
		if srv := it.Edges.Server; srv != nil {
			e.ServerID, e.Name, e.ProjectID, e.Project = srv.ID, srv.Name, srv.ProjectID, srv.Edges.Project.Name
		}
		if it.State == nodeemptyitem.StateWaiting {
			e.Since = it.WaitingSince
		}
		if m := it.Edges.Move; m != nil {
			e.To = m.Target
			if it.State == nodeemptyitem.StateMoving {
				e.Since = &m.CreatedAt
			}
		}
		out.Items[i] = e
	}
	return out, nil
}

// recordEmpty adds a panel-wide audit entry about a run.
func recordEmpty(ctx context.Context, tx *ent.Client, run *ent.NodeEmpty, e audit.Entry) error {
	res := audit.Resource{Type: "node", Name: run.Node}
	id, err := tx.Node.Query().Where(node.LocationID(run.LocationID), node.Name(run.Node)).OnlyID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	res.ID = id
	e.Resources = []audit.Resource{res, {Type: "location", ID: run.LocationID}}
	return audit.Record(ctx, tx, e)
}
