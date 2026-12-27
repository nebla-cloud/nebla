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
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/servers"
)

func apiNodeServer(s servers.NodeServer) apigen.AdminNodeServer {
	out := apigen.AdminNodeServer{Id: s.ID, Name: s.Name, Status: s.Status, MemoryMb: s.MemoryMB, DiskGb: s.DiskGB}
	out.Project.Id, out.Project.Name = s.ProjectID, s.ProjectName
	if g := s.PlacementGroup; g != nil {
		out.PlacementGroup = &struct {
			Id   int64  `json:"id"`
			Name string `json:"name"`
		}{Id: g.ID, Name: g.Name}
	}
	if m := s.Move; m != nil {
		out.Move = &struct {
			ActionId int64                            `json:"action_id"`
			Finished *time.Time                       `json:"finished"`
			From     string                           `json:"from"`
			Id       int64                            `json:"id"`
			Note     string                           `json:"note"`
			Started  time.Time                        `json:"started"`
			Status   apigen.AdminNodeServerMoveStatus `json:"status"`
			To       string                           `json:"to"`
		}{Id: m.ID, ActionId: m.ActionID, Status: apigen.AdminNodeServerMoveStatus(m.Status), From: m.From, To: m.To,
			Started: m.Started, Finished: m.Finished, Note: m.Note}
	}
	return out
}

func apiMoveCheck(c servers.MoveCheck) apigen.MoveCheck {
	out := apigen.MoveCheck{How: apigen.MoveHow(c.How), Reason: c.Reason, RestartReason: c.RestartReason, Firewall: c.Firewall, Pause: apigen.MoveCheckPause(c.Pause),
		Node: c.Node, Targets: make([]apigen.MoveTarget, len(c.Targets)), Notes: append([]string{}, c.Notes...)}
	for i, t := range c.Targets {
		out.Targets[i] = apigen.MoveTarget{Name: t.Name, Ok: t.OK, NeedsOverride: t.NeedsOverride, How: apigen.MoveHow(t.How), Reason: t.Reason, RestartReason: t.RestartReason,
			Pause: apigen.MoveTargetPause(t.Pause), Notes: append([]string{}, t.Notes...)}
	}
	return out
}

func (s *server) GetAdminLocationNodeServers(ctx context.Context, req apigen.GetAdminLocationNodeServersRequestObject) (apigen.GetAdminLocationNodeServersResponseObject, error) {
	page, perPage := pageParams(req.Params.Page, req.Params.PerPage)
	rows, total, err := s.servers.NodeServers(ctx, req.Id, req.NodeId, page, perPage)
	if err != nil {
		return nil, err
	}
	out := apigen.GetAdminLocationNodeServers200JSONResponse{Servers: make([]apigen.AdminNodeServer, len(rows)), Meta: meta(page, perPage, total)}
	for i, r := range rows {
		out.Servers[i] = apiNodeServer(r)
	}
	return out, nil
}

func (s *server) GetAdminServerMove(ctx context.Context, req apigen.GetAdminServerMoveRequestObject) (apigen.GetAdminServerMoveResponseObject, error) {
	c, err := s.servers.CheckMove(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminServerMove200JSONResponse(apiMoveCheck(c)), nil
}

func (s *server) PostAdminServerMove(ctx context.Context, req apigen.PostAdminServerMoveRequestObject) (apigen.PostAdminServerMoveResponseObject, error) {
	b := req.Body
	act, err := s.servers.Move(ctx, req.Id, servers.MoveInput{Node: deref(b.Node), Running: string(deref(b.Running)), Override: deref(b.Override)})
	if err != nil {
		return nil, err
	}
	// Read again for the project's name.
	if act, err = actions.GetAny(ctx, s.deps.Ent, act.ID); err != nil {
		return nil, err
	}
	return apigen.PostAdminServerMove201JSONResponse{Action: apiAdminAction(act)}, nil
}
