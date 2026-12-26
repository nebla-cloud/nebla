// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// PlacementGroupServer is a server in a placement group.
type PlacementGroupServer struct {
	Name string `json:"name"`
	// Server is the server id.
	Server int64 `json:"server"`
}

// PlacementGroup is a set of servers that never share a host.
type PlacementGroup struct {
	// Conflicts lists the servers that share a host, one list per host.
	Conflicts [][]PlacementGroupServer `json:"conflicts"`
	Created   time.Time                `json:"created"`
	ID        int64                    `json:"id"`
	Labels    map[string]string        `json:"labels"`
	Name      string                   `json:"name"`
	// Separated is false when servers share a host because one was moved outside Nebla.
	Separated bool                   `json:"separated"`
	Servers   []PlacementGroupServer `json:"servers"`
}

func placementGroupServersFromWire(ws []wire.PlacementGroupMember) []PlacementGroupServer {
	return mapSlice(ws, func(m wire.PlacementGroupMember) PlacementGroupServer {
		return PlacementGroupServer{Server: m.Server, Name: m.Name}
	})
}

func placementGroupFromWire(w wire.PlacementGroup) PlacementGroup {
	return PlacementGroup{
		ID: w.ID, Name: w.Name, Labels: map[string]string(w.Labels), Created: w.Created, Separated: w.Separated,
		Servers: placementGroupServersFromWire(w.Servers), Conflicts: mapSlice(w.Conflicts, placementGroupServersFromWire),
	}
}

// PlacementGroupCreateOpts creates a placement group.
type PlacementGroupCreateOpts struct {
	Name   string
	Labels map[string]string
}

// PlacementGroupUpdateOpts changes a placement group; nil fields are not sent, and a non-nil empty Labels clears them.
type PlacementGroupUpdateOpts struct {
	Name   *string
	Labels *map[string]string
}

// PlacementGroupListOpts filters a list of placement groups.
type PlacementGroupListOpts struct {
	ListOpts
	Name          string
	LabelSelector string
}

func (o PlacementGroupListOpts) values() url.Values {
	q := o.ListOpts.values()
	setIf(q, "name", o.Name)
	setIf(q, "label_selector", o.LabelSelector)
	return q
}

type placementGroupCreateBody struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

type placementGroupUpdateBody struct {
	Name   *string            `json:"name,omitempty"`
	Labels *map[string]string `json:"labels,omitempty"`
}

// PlacementGroupsService works with placement groups.
type PlacementGroupsService struct{ c *Client }

func placementGroupPath(id int64) string {
	return "/placement_groups/" + strconv.FormatInt(id, 10)
}

// List returns one page of placement groups.
func (s *PlacementGroupsService) List(ctx context.Context, opts PlacementGroupListOpts) ([]PlacementGroup, Meta, error) {
	return listPage(ctx, s.c, "/placement_groups", opts.values(), "placement_groups", placementGroupFromWire)
}

// All returns every placement group matching opts.
func (s *PlacementGroupsService) All(ctx context.Context, opts PlacementGroupListOpts) ([]PlacementGroup, error) {
	return listAll(ctx, s.c, "/placement_groups", opts.values(), "placement_groups", placementGroupFromWire)
}

// Get returns one placement group.
func (s *PlacementGroupsService) Get(ctx context.Context, id int64) (*PlacementGroup, error) {
	var w wire.PlacementGroup
	if err := s.c.do(ctx, "GET", placementGroupPath(id), nil, nil, &w); err != nil {
		return nil, err
	}
	g := placementGroupFromWire(w)
	return &g, nil
}

// GetByName returns the placement group with exactly this name.
func (s *PlacementGroupsService) GetByName(ctx context.Context, name string) (*PlacementGroup, error) {
	all := func(ctx context.Context) ([]PlacementGroup, error) {
		return s.All(ctx, PlacementGroupListOpts{Name: name})
	}
	return getByName(ctx, all, name, func(g PlacementGroup) string { return g.Name }, "placement group")
}

// Create creates a placement group.
func (s *PlacementGroupsService) Create(ctx context.Context, opts PlacementGroupCreateOpts) (*PlacementGroup, error) {
	var w struct {
		PlacementGroup wire.PlacementGroup `json:"placement_group"`
	}
	if err := s.c.do(ctx, "POST", "/placement_groups", nil, placementGroupCreateBody(opts), &w); err != nil {
		return nil, err
	}
	g := placementGroupFromWire(w.PlacementGroup)
	return &g, nil
}

// Update renames a placement group or replaces its labels.
func (s *PlacementGroupsService) Update(ctx context.Context, id int64, opts PlacementGroupUpdateOpts) (*PlacementGroup, error) {
	opts.Labels = clearable(opts.Labels)
	var w wire.PlacementGroup
	if err := s.c.do(ctx, "PUT", placementGroupPath(id), nil, placementGroupUpdateBody(opts), &w); err != nil {
		return nil, err
	}
	g := placementGroupFromWire(w)
	return &g, nil
}

// Delete deletes a placement group; its servers stay.
func (s *PlacementGroupsService) Delete(ctx context.Context, id int64) error {
	return s.c.do(ctx, "DELETE", placementGroupPath(id), nil, nil, nil)
}
