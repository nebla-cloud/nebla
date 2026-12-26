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

	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
)

func apiGroupMembers(ms []placementgroups.Member) []apigen.PlacementGroupMember {
	out := make([]apigen.PlacementGroupMember, len(ms))
	for i, m := range ms {
		out[i] = apigen.PlacementGroupMember{Server: m.ServerID, Name: m.Name}
	}
	return out
}

func apiPlacementGroup(g placementgroups.Group) apigen.PlacementGroup {
	out := apigen.PlacementGroup{Id: g.ID, Name: g.Name, Labels: g.Labels, Servers: apiGroupMembers(g.Servers), Created: g.Created,
		Separated: len(g.Conflicts) == 0, Conflicts: make([][]apigen.PlacementGroupMember, len(g.Conflicts))}
	for i, c := range g.Conflicts {
		out.Conflicts[i] = apiGroupMembers(c)
	}
	return out
}

func (s *server) GetPlacementGroups(ctx context.Context, req apigen.GetPlacementGroupsRequestObject) (apigen.GetPlacementGroupsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	p := req.Params
	page, perPage := pageParams(p.Page, p.PerPage)
	gs, total, err := s.groups.List(ctx, sc.ProjectID, placementgroups.ListFilter{Name: deref(p.Name), LabelSelector: deref(p.LabelSelector)}, page, perPage)
	if err != nil {
		return nil, err
	}
	out := apigen.GetPlacementGroups200JSONResponse{PlacementGroups: make([]apigen.PlacementGroup, len(gs)), Meta: meta(page, perPage, total)}
	for i, g := range gs {
		out.PlacementGroups[i] = apiPlacementGroup(g)
	}
	return out, nil
}

func (s *server) PostPlacementGroups(ctx context.Context, req apigen.PostPlacementGroupsRequestObject) (apigen.PostPlacementGroupsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	in := placementgroups.CreateInput{Name: req.Body.Name}
	if req.Body.Labels != nil {
		in.Labels = *req.Body.Labels
	}
	g, err := s.groups.Create(ctx, sc.ProjectID, in)
	if err != nil {
		return nil, err
	}
	return apigen.PostPlacementGroups201JSONResponse{PlacementGroup: apiPlacementGroup(g)}, nil
}

func (s *server) GetPlacementGroup(ctx context.Context, req apigen.GetPlacementGroupRequestObject) (apigen.GetPlacementGroupResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	g, err := s.groups.Get(ctx, sc.ProjectID, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.GetPlacementGroup200JSONResponse(apiPlacementGroup(g)), nil
}

func (s *server) PutPlacementGroup(ctx context.Context, req apigen.PutPlacementGroupRequestObject) (apigen.PutPlacementGroupResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	in := placementgroups.UpdateInput{Name: req.Body.Name}
	if req.Body.Labels != nil {
		l := map[string]string(*req.Body.Labels)
		in.Labels = &l
	}
	g, err := s.groups.Update(ctx, sc.ProjectID, req.Id, in)
	if err != nil {
		return nil, err
	}
	return apigen.PutPlacementGroup200JSONResponse(apiPlacementGroup(g)), nil
}

func (s *server) DeletePlacementGroup(ctx context.Context, req apigen.DeletePlacementGroupRequestObject) (apigen.DeletePlacementGroupResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.groups.Delete(ctx, sc.ProjectID, req.Id); err != nil {
		return nil, err
	}
	return apigen.DeletePlacementGroup204Response{}, nil
}
