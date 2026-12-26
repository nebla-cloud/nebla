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

// Package placementgroups manages groups of servers that never share a host. The servers package keeps the rule itself.
package placementgroups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/placementgroup"
	"github.com/nebla-cloud/nebla/internal/ent/predicate"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/labels"
	"github.com/nebla-cloud/nebla/internal/projects"
)

const (
	// ResourceType names placement groups in the audit log.
	ResourceType = "placement_group"
	// MaxPerProject is a fixed limit, not a quota.
	MaxPerProject = 50
	maxLabels     = 64
)

var (
	errNotFound  = apierr.New(http.StatusNotFound, "not_found", "placement group not found")
	errNameTaken = apierr.New(http.StatusConflict, "uniqueness_error", "placement group name is already taken")
	errLimit     = apierr.New(http.StatusUnprocessableEntity, "limit_exceeded", fmt.Sprintf("A project can have at most %d placement groups.", MaxPerProject))

	nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Options struct {
	SQL *sql.DB
	Ent *ent.Client
}

type Service struct{ o Options }

func New(o Options) *Service { return &Service{o: o} }

// Group is a placement group as the project sees it.
type Group struct {
	ID      int64
	Name    string
	Labels  map[string]string
	Servers []Member
	// Conflicts has one entry per host that holds more than one of the group's servers; empty means separated.
	Conflicts [][]Member
	Created   time.Time
}

// Member is a server in a group.
type Member struct {
	ServerID int64
	Name     string
}

type CreateInput struct {
	Name   string
	Labels map[string]string
}

// UpdateInput changes only the non-nil fields.
type UpdateInput struct {
	Name   *string
	Labels *map[string]string
}

type ListFilter struct{ Name, LabelSelector string }

func invalid(format string, a ...any) error {
	return apierr.New(http.StatusUnprocessableEntity, "invalid_input", fmt.Sprintf(format, a...))
}

func notFound(err error) error {
	if ent.IsNotFound(err) {
		return errNotFound
	}
	return err
}

func writeErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.ConstraintName == "placement_groups_project_name_key" {
		return errNameTaken
	}
	return notFound(err)
}

func validName(n string) error {
	if !nameRE.MatchString(n) {
		return invalid("name must match %s", nameRE)
	}
	return nil
}

func validLabels(l map[string]string) error {
	if len(l) > maxLabels {
		return invalid("at most %d labels", maxLabels)
	}
	for k, v := range l {
		if !labels.KeyRE.MatchString(k) {
			return invalid("label key %q must match %s", k, labels.KeyRE)
		}
		if !labels.ValueRE.MatchString(v) {
			return invalid("label value %q must match %s", v, labels.ValueRE)
		}
	}
	return nil
}

// HoldsNode matches servers that take up their node: placed, and not an error server without a VM.
func HoldsNode() predicate.Server {
	return server.And(server.NodeNEQ(""), server.Or(server.StatusNEQ(server.StatusError), server.VmidNotNil()))
}

// find is the query for one of the project's groups by id.
func find(c *ent.Client, projectID, id int64) *ent.PlacementGroupQuery {
	return c.PlacementGroup.Query().Where(placementgroup.ID(id), placementgroup.ProjectID(projectID)).Unique(false)
}

// Lock finds the project's group by id, then by name, and keeps it from being deleted until tx ends.
func Lock(ctx context.Context, tx *ent.Client, projectID int64, ref string) (*ent.PlacementGroup, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		row, err := find(tx, projectID, id).ForShare().Only(ctx)
		if !ent.IsNotFound(err) {
			return row, err
		}
	}
	row, err := tx.PlacementGroup.Query().Where(placementgroup.Name(ref), placementgroup.ProjectID(projectID)).Unique(false).ForShare().Only(ctx)
	return row, notFound(err)
}

func (s *Service) Create(ctx context.Context, projectID int64, in CreateInput) (Group, error) {
	if err := validName(in.Name); err != nil {
		return Group{}, err
	}
	if err := validLabels(in.Labels); err != nil {
		return Group{}, err
	}
	lbls := in.Labels
	if lbls == nil {
		lbls = map[string]string{}
	}
	var row *ent.PlacementGroup
	err := db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		if err := projects.LockProject(ctx, etx, projectID); err != nil {
			return err
		}
		n, err := etx.PlacementGroup.Query().Where(placementgroup.ProjectID(projectID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxPerProject {
			return errLimit
		}
		if row, err = etx.PlacementGroup.Create().SetProjectID(projectID).SetName(in.Name).SetLabels(lbls).Save(ctx); err != nil {
			return writeErr(err)
		}
		return audit.RecordChange(ctx, etx, audit.PlacementGroupCreate, projectID, resource(row))
	})
	if err != nil {
		return Group{}, err
	}
	return s.one(ctx, row)
}

func resource(g *ent.PlacementGroup) audit.Resource {
	return audit.Resource{Type: ResourceType, ID: g.ID, Name: g.Name}
}

func (s *Service) Get(ctx context.Context, projectID, id int64) (Group, error) {
	row, err := find(s.o.Ent, projectID, id).Only(ctx)
	if err != nil {
		return Group{}, notFound(err)
	}
	return s.one(ctx, row)
}

func (s *Service) List(ctx context.Context, projectID int64, f ListFilter, page, perPage int) ([]Group, int, error) {
	preds, err := labelSelector(f.LabelSelector)
	if err != nil {
		return nil, 0, err
	}
	q := s.o.Ent.PlacementGroup.Query().Where(placementgroup.ProjectID(projectID)).Where(preds...)
	if f.Name != "" {
		q = q.Where(placementgroup.Name(f.Name))
	}
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	page, perPage = max(page, 1), max(perPage, 1)
	rows, err := q.Order(placementgroup.ByID()).Offset((page - 1) * perPage).Limit(perPage).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	out, err := s.hydrate(ctx, rows)
	return out, total, err
}

func (s *Service) one(ctx context.Context, row *ent.PlacementGroup) (Group, error) {
	out, err := s.hydrate(ctx, []*ent.PlacementGroup{row})
	if err != nil {
		return Group{}, err
	}
	return out[0], nil
}

func (s *Service) hydrate(ctx context.Context, rows []*ent.PlacementGroup) ([]Group, error) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	srvs, err := s.o.Ent.Server.Query().Where(server.PlacementGroupIDIn(ids...)).Order(server.ByID()).
		Select(server.FieldName, server.FieldPlacementGroupID, server.FieldLocationID, server.FieldNode, server.FieldStatus, server.FieldVmid).All(ctx)
	if err != nil {
		return nil, err
	}
	type host struct {
		location int64
		node     string
	}
	members := map[int64][]Member{}
	hosts := map[int64]map[host][]Member{}
	order := map[int64][]host{}
	for _, v := range srvs {
		g, m := *v.PlacementGroupID, Member{ServerID: v.ID, Name: v.Name}
		members[g] = append(members[g], m)
		// The same rule as HoldsNode.
		if v.Node == "" || v.Status == server.StatusError && v.Vmid == nil {
			continue
		}
		h := host{v.LocationID, v.Node}
		if hosts[g] == nil {
			hosts[g] = map[host][]Member{}
		}
		if hosts[g][h] == nil {
			order[g] = append(order[g], h)
		}
		hosts[g][h] = append(hosts[g][h], m)
	}
	out := make([]Group, len(rows))
	for i, r := range rows {
		g := Group{ID: r.ID, Name: r.Name, Labels: r.Labels, Servers: members[r.ID], Conflicts: [][]Member{}, Created: r.CreatedAt}
		if g.Servers == nil {
			g.Servers = []Member{}
		}
		if g.Labels == nil {
			g.Labels = map[string]string{}
		}
		for _, h := range order[r.ID] {
			if ms := hosts[r.ID][h]; len(ms) > 1 {
				g.Conflicts = append(g.Conflicts, ms)
			}
		}
		out[i] = g
	}
	return out, nil
}

// Update changes the name and labels.
func (s *Service) Update(ctx context.Context, projectID, id int64, in UpdateInput) (Group, error) {
	if in.Name != nil {
		if err := validName(*in.Name); err != nil {
			return Group{}, err
		}
	}
	if in.Labels != nil {
		if err := validLabels(*in.Labels); err != nil {
			return Group{}, err
		}
	}
	var row *ent.PlacementGroup
	err := db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		old, err := find(etx, projectID, id).ForUpdate().Only(ctx)
		if err != nil {
			return notFound(err)
		}
		u := old.Update()
		if in.Name != nil {
			u.SetName(*in.Name)
		}
		if in.Labels != nil {
			lbls := *in.Labels
			if lbls == nil {
				lbls = map[string]string{}
			}
			u.SetLabels(lbls)
		}
		if row, err = u.Save(ctx); err != nil {
			return writeErr(err)
		}
		return audit.RecordChange(ctx, etx, audit.PlacementGroupUpdate, projectID, resource(row),
			audit.Diff("name", old.Name, row.Name), audit.Diff("labels", old.Labels, row.Labels))
	})
	if err != nil {
		return Group{}, err
	}
	return s.one(ctx, row)
}

// Delete removes the group; its servers stay, in no group.
func (s *Service) Delete(ctx context.Context, projectID, id int64) error {
	return db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		row, err := find(etx, projectID, id).ForUpdate().Only(ctx)
		if err != nil {
			return notFound(err)
		}
		if err := audit.RecordChange(ctx, etx, audit.PlacementGroupDelete, projectID, resource(row)); err != nil {
			return err
		}
		return etx.PlacementGroup.DeleteOne(row).Exec(ctx)
	})
}

func labelsContain(k, v string) predicate.PlacementGroup {
	doc, _ := json.Marshal(map[string]string{k: v})
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.Ident(s.C(placementgroup.FieldLabels)).WriteString(" @> ").Arg(string(doc)).WriteString("::jsonb")
		}))
	}
}

func labelsHave(k string) predicate.PlacementGroup {
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) {
			b.WriteString("jsonb_exists(").Ident(s.C(placementgroup.FieldLabels)).Comma().Arg(k).WriteString(")")
		}))
	}
}

// labelSelector converts the shared selector terms into placement group predicates.
func labelSelector(sel string) ([]predicate.PlacementGroup, error) {
	if strings.TrimSpace(sel) == "" {
		return nil, nil
	}
	terms, err := labels.Parse(sel)
	if err != nil {
		return nil, err
	}
	out := make([]predicate.PlacementGroup, 0, len(terms))
	for _, term := range terms {
		switch term.Op {
		case labels.Has:
			out = append(out, labelsHave(term.Key))
		case labels.Lacks:
			out = append(out, placementgroup.Not(labelsHave(term.Key)))
		case labels.Eq:
			out = append(out, labelsContain(term.Key, term.Value))
		case labels.Ne:
			out = append(out, placementgroup.Not(labelsContain(term.Key, term.Value)))
		}
	}
	return out, nil
}
