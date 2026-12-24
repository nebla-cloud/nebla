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
	"net/http"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/mail"
)

func proof(token *string) string {
	if token == nil {
		return ""
	}
	return *token
}

// requireEmail hides the verification endpoints while no outgoing email is configured.
func (s *server) requireEmail(ctx context.Context) error {
	on, err := s.deps.MailSettings.Configured(ctx, s.deps.Ent)
	if err != nil {
		return err
	}
	if !on {
		return apierr.New(http.StatusNotFound, "not_found", "not found")
	}
	return nil
}

func (s *server) PostRequestVerification(ctx context.Context, req apigen.PostRequestVerificationRequestObject) (apigen.PostRequestVerificationResponseObject, error) {
	if err := s.requireEmail(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	email := auth.NormalizeEmail(b.Email)
	if !mail.ValidAddress(email) {
		return nil, invalidInput("Enter a valid email address.")
	}
	if !s.mailIPLimit.Allow(rlFrom(ctx).ip) || !s.mailLimit.Allow(email) {
		return nil, apierr.New(http.StatusTooManyRequests, "rate_limited", "Wait a minute before requesting another email.")
	}
	if b.Pending != nil && *b.Pending {
		if err := s.auth.ResendPending(ctx, email, proof(b.PreviousToken)); err != nil {
			return nil, err
		}
	} else {
		signup := s.deps.Ext.SelfSignupEnabled(ctx)
		invite := proof(b.InviteToken)
		if invite != "" {
			pv, err := s.projects.PreviewInvite(ctx, invite, signup)
			if err != nil {
				return nil, err
			}
			if pv.EmailDomainBlocked && pv.Email == email {
				return nil, auth.ErrEmailDomain
			}
			if !pv.CanCreateAccount || pv.Email != email {
				return nil, invalidInput("This invitation can’t be used for this email address.")
			}
		} else if !signup {
			return nil, apierr.New(http.StatusNotFound, "not_found", "not found")
		}
		if err := s.auth.RequestRegistration(ctx, email, invite); err != nil {
			return nil, err
		}
	}
	return apigen.PostRequestVerification204Response{}, nil
}

func (s *server) PostVerifyEmail(ctx context.Context, req apigen.PostVerifyEmailRequestObject) (apigen.PostVerifyEmailResponseObject, error) {
	if err := s.requireEmail(ctx); err != nil {
		return nil, err
	}
	if err := s.auth.ConfirmEmail(ctx, req.Body.Email, req.Body.Token); err != nil {
		return nil, err
	}
	return apigen.PostVerifyEmail204Response{}, nil
}
