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
	"github.com/nebla-cloud/nebla/internal/webhooks"
)

const (
	deliveryPage    = 50
	maxDeliveryPage = 100
)

func apiWebhook(w webhooks.Webhook) apigen.Webhook {
	out := apigen.Webhook{Id: w.ID, CreatedAt: w.CreatedAt, Name: w.Name, Url: w.URL, Topics: make([]apigen.AuditTopic, len(w.Topics)),
		Status: apigen.WebhookStatus(w.Status), NeedsSecret: w.NeedsSecret}
	for i, t := range w.Topics {
		out.Topics[i] = apigen.AuditTopic(t)
	}
	if w.PausedReason != "" {
		out.PausedReason = new(apigen.WebhookPausedReason(w.PausedReason))
	}
	if w.LastDelivery != nil {
		out.LastDelivery = new(apiDelivery(*w.LastDelivery))
	}
	return out
}

func apiDelivery(d webhooks.Delivery) apigen.WebhookDelivery {
	out := apigen.WebhookDelivery{Id: d.ID, CreatedAt: d.CreatedAt, Event: d.Event, Status: apigen.WebhookDeliveryStatus(d.Status),
		Attempts: d.Attempts, LastAttemptAt: d.LastAttemptAt, NextAttemptAt: d.NextAttemptAt, ResponseCode: d.ResponseCode}
	if d.Error != "" {
		out.Error = new(apigen.WebhookDeliveryError(d.Error))
	}
	return out
}

func webhookInput(in apigen.WebhookInput) webhooks.Input {
	out := webhooks.Input{Name: in.Name, URL: in.Url}
	for _, t := range in.Topics {
		out.Topics = append(out.Topics, string(t))
	}
	return out
}

func (s *server) webhookList(ctx context.Context, projectID int64) (apigen.Webhooks, error) {
	ws, err := s.webhooks.List(ctx, projectID)
	out := apigen.Webhooks{Webhooks: make([]apigen.Webhook, len(ws))}
	for i, w := range ws {
		out.Webhooks[i] = apiWebhook(w)
	}
	return out, err
}

func (s *server) webhookDeliveries(ctx context.Context, projectID, id int64, p apigen.GetAdminWebhookDeliveriesParams) (apigen.WebhookDeliveries, error) {
	out := apigen.WebhookDeliveries{Deliveries: []apigen.WebhookDelivery{}}
	limit := deliveryPage
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxDeliveryPage {
		return out, invalidInput("limit must be 1 to 100")
	}
	ds, err := s.webhooks.Deliveries(ctx, projectID, id, deref(p.Before), limit+1)
	if err != nil {
		return out, err
	}
	if len(ds) > limit {
		ds = ds[:limit]
		out.NextBefore = new(ds[limit-1].ID)
	}
	for _, d := range ds {
		out.Deliveries = append(out.Deliveries, apiDelivery(d))
	}
	return out, nil
}

func (s *server) GetProjectWebhooks(ctx context.Context, req apigen.GetProjectWebhooksRequestObject) (apigen.GetProjectWebhooksResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	out, err := s.webhookList(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.GetProjectWebhooks200JSONResponse(out), nil
}

func (s *server) PostProjectWebhooks(ctx context.Context, req apigen.PostProjectWebhooksRequestObject) (apigen.PostProjectWebhooksResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	w, secret, err := s.webhooks.Create(ctx, req.Id, webhookInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PostProjectWebhooks201JSONResponse{Webhook: apiWebhook(w), Secret: secret}, nil
}

func (s *server) PutProjectWebhook(ctx context.Context, req apigen.PutProjectWebhookRequestObject) (apigen.PutProjectWebhookResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	w, err := s.webhooks.Update(ctx, req.Id, req.WebhookId, webhookInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PutProjectWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) DeleteProjectWebhook(ctx context.Context, req apigen.DeleteProjectWebhookRequestObject) (apigen.DeleteProjectWebhookResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	err := s.webhooks.Delete(ctx, req.Id, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.DeleteProjectWebhook204Response{}, nil
}

func (s *server) PauseProjectWebhook(ctx context.Context, req apigen.PauseProjectWebhookRequestObject) (apigen.PauseProjectWebhookResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	w, err := s.webhooks.SetPaused(ctx, req.Id, req.WebhookId, true)
	if err != nil {
		return nil, err
	}
	return apigen.PauseProjectWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) ResumeProjectWebhook(ctx context.Context, req apigen.ResumeProjectWebhookRequestObject) (apigen.ResumeProjectWebhookResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	w, err := s.webhooks.SetPaused(ctx, req.Id, req.WebhookId, false)
	if err != nil {
		return nil, err
	}
	return apigen.ResumeProjectWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) RotateProjectWebhookSecret(ctx context.Context, req apigen.RotateProjectWebhookSecretRequestObject) (apigen.RotateProjectWebhookSecretResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	secret, err := s.webhooks.RotateSecret(ctx, req.Id, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.RotateProjectWebhookSecret200JSONResponse{Secret: secret}, nil
}

func (s *server) TestProjectWebhook(ctx context.Context, req apigen.TestProjectWebhookRequestObject) (apigen.TestProjectWebhookResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	d, err := s.webhooks.Test(ctx, req.Id, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.TestProjectWebhook202JSONResponse(apiDelivery(d)), nil
}

func (s *server) GetProjectWebhookDeliveries(ctx context.Context, req apigen.GetProjectWebhookDeliveriesRequestObject) (apigen.GetProjectWebhookDeliveriesResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	out, err := s.webhookDeliveries(ctx, req.Id, req.WebhookId, apigen.GetAdminWebhookDeliveriesParams(req.Params))
	if err != nil {
		return nil, err
	}
	return apigen.GetProjectWebhookDeliveries200JSONResponse(out), nil
}

func (s *server) ResendProjectWebhookDelivery(ctx context.Context, req apigen.ResendProjectWebhookDeliveryRequestObject) (apigen.ResendProjectWebhookDeliveryResponseObject, error) {
	if err := s.projects.RequireOwner(ctx, userID(ctx), req.Id); err != nil {
		return nil, err
	}
	d, err := s.webhooks.Resend(ctx, req.Id, req.WebhookId, req.DeliveryId)
	if err != nil {
		return nil, err
	}
	return apigen.ResendProjectWebhookDelivery202JSONResponse(apiDelivery(d)), nil
}

func (s *server) GetAdminWebhooks(ctx context.Context, req apigen.GetAdminWebhooksRequestObject) (apigen.GetAdminWebhooksResponseObject, error) {
	out, err := s.webhookList(ctx, 0)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminWebhooks200JSONResponse(out), nil
}

func (s *server) PostAdminWebhooks(ctx context.Context, req apigen.PostAdminWebhooksRequestObject) (apigen.PostAdminWebhooksResponseObject, error) {
	w, secret, err := s.webhooks.Create(ctx, 0, webhookInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PostAdminWebhooks201JSONResponse{Webhook: apiWebhook(w), Secret: secret}, nil
}

func (s *server) PutAdminWebhook(ctx context.Context, req apigen.PutAdminWebhookRequestObject) (apigen.PutAdminWebhookResponseObject, error) {
	w, err := s.webhooks.Update(ctx, 0, req.WebhookId, webhookInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return apigen.PutAdminWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) DeleteAdminWebhook(ctx context.Context, req apigen.DeleteAdminWebhookRequestObject) (apigen.DeleteAdminWebhookResponseObject, error) {
	err := s.webhooks.Delete(ctx, 0, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.DeleteAdminWebhook204Response{}, nil
}

func (s *server) PauseAdminWebhook(ctx context.Context, req apigen.PauseAdminWebhookRequestObject) (apigen.PauseAdminWebhookResponseObject, error) {
	w, err := s.webhooks.SetPaused(ctx, 0, req.WebhookId, true)
	if err != nil {
		return nil, err
	}
	return apigen.PauseAdminWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) ResumeAdminWebhook(ctx context.Context, req apigen.ResumeAdminWebhookRequestObject) (apigen.ResumeAdminWebhookResponseObject, error) {
	w, err := s.webhooks.SetPaused(ctx, 0, req.WebhookId, false)
	if err != nil {
		return nil, err
	}
	return apigen.ResumeAdminWebhook200JSONResponse(apiWebhook(w)), nil
}

func (s *server) RotateAdminWebhookSecret(ctx context.Context, req apigen.RotateAdminWebhookSecretRequestObject) (apigen.RotateAdminWebhookSecretResponseObject, error) {
	secret, err := s.webhooks.RotateSecret(ctx, 0, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.RotateAdminWebhookSecret200JSONResponse{Secret: secret}, nil
}

func (s *server) TestAdminWebhook(ctx context.Context, req apigen.TestAdminWebhookRequestObject) (apigen.TestAdminWebhookResponseObject, error) {
	d, err := s.webhooks.Test(ctx, 0, req.WebhookId)
	if err != nil {
		return nil, err
	}
	return apigen.TestAdminWebhook202JSONResponse(apiDelivery(d)), nil
}

func (s *server) GetAdminWebhookDeliveries(ctx context.Context, req apigen.GetAdminWebhookDeliveriesRequestObject) (apigen.GetAdminWebhookDeliveriesResponseObject, error) {
	out, err := s.webhookDeliveries(ctx, 0, req.WebhookId, req.Params)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminWebhookDeliveries200JSONResponse(out), nil
}

func (s *server) ResendAdminWebhookDelivery(ctx context.Context, req apigen.ResendAdminWebhookDeliveryRequestObject) (apigen.ResendAdminWebhookDeliveryResponseObject, error) {
	d, err := s.webhooks.Resend(ctx, 0, req.WebhookId, req.DeliveryId)
	if err != nil {
		return nil, err
	}
	return apigen.ResendAdminWebhookDelivery202JSONResponse(apiDelivery(d)), nil
}
