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
	"database/sql"
	"net/http"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/mail"
)

// limitReset spends one of this client's tries at the forgot and reset endpoints, which share them.
func (s *server) limitReset(ctx context.Context) error {
	if !s.resetLimit.Allow(s.clientIP(ctx)) {
		return apierr.New(http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later.")
	}
	return nil
}

// PostAuthPasswordForgot queues a reset mail. It never looks the address up, so the answer, the timing and the logs
// are the same whether or not there is an account; the job decides whether to send.
func (s *server) PostAuthPasswordForgot(ctx context.Context, req apigen.PostAuthPasswordForgotRequestObject) (apigen.PostAuthPasswordForgotResponseObject, error) {
	if err := s.limitReset(ctx); err != nil {
		return nil, err
	}
	on, err := s.deps.MailSettings.Enabled(ctx)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, apierr.New(http.StatusNotFound, "not_found", "not found")
	}
	email := auth.NormalizeEmail(req.Body.Email)
	if !mail.ValidAddress(email) {
		return nil, invalidInput("Enter a valid email address.")
	}
	if s.deps.Jobs == nil {
		return nil, apierr.New(http.StatusServiceUnavailable, "service_unavailable", "password reset is not running")
	}
	err = db.WithTx(ctx, s.deps.SQL, func(tx *sql.Tx, _ *ent.Client) error {
		_, err := s.deps.Jobs.InsertTx(ctx, tx, auth.ResetMailArgs{Email: email}, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return apigen.PostAuthPasswordForgot204Response{}, nil
}

// PostAuthPasswordReset sets the password and signs the account out everywhere. It leaves the person signed out.
func (s *server) PostAuthPasswordReset(ctx context.Context, req apigen.PostAuthPasswordResetRequestObject) (apigen.PostAuthPasswordResetResponseObject, error) {
	if err := s.limitReset(ctx); err != nil {
		return nil, err
	}
	if err := s.auth.ResetPassword(ctx, req.Body.Token, req.Body.Password); err != nil {
		return nil, err
	}
	return apigen.PostAuthPasswordReset204Response{}, nil
}
