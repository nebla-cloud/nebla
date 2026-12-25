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

package auth

import (
	"context"
	"errors"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/session"
)

func userResource(u *ent.User) audit.Resource {
	return audit.Resource{Type: "user", ID: u.ID, Name: u.Email}
}

// recordUser saves a change to u's account by whoever made the request.
func recordUser(ctx context.Context, tx *ent.Client, ev audit.Event, u *ent.User, changes ...[]audit.Change) error {
	return audit.RecordChange(ctx, tx, ev, 0, userResource(u), changes...)
}

// recordSelf is recordUser for people who aren't signed in yet, such as while signing up or following an emailed link.
func recordSelf(ctx context.Context, tx *ent.Client, ev audit.Event, u *ent.User, changes ...[]audit.Change) error {
	return recordUser(audit.WithActor(ctx, audit.As(ctx, audit.KindUser, u.ID, u.Email)), tx, ev, u, changes...)
}

func secretChanged(field string) []audit.Change {
	return []audit.Change{audit.SecretChanged(field)}
}

// signInFailure is a refusal whose real reason goes only in the audit log.
type signInFailure struct {
	error
	code string
}

func (e signInFailure) Unwrap() error { return e.error }

// refuseSignIn records why a sign-in was refused and returns the error for the response. u is nil when there is no such
// account; what was typed isn't recorded, because it can be a password. Known and unknown accounts cost one entry each.
func (s *Service) refuseSignIn(ctx context.Context, u *ent.User, method session.Method, err error) error {
	var e apierr.E
	if !errors.As(err, &e) || e.Code == "totp_required" {
		return err
	}
	code := e.Code
	var f signInFailure
	if errors.As(err, &f) {
		err, code = f.error, f.code
	}
	who := audit.UnknownAccount(ctx)
	var res []audit.Resource
	if u != nil {
		who = audit.As(ctx, audit.KindUser, u.ID, u.Email)
		res = []audit.Resource{userResource(u)}
	}
	recErr := s.inTx(ctx, func(tx *ent.Client) error {
		return audit.Record(ctx, tx, audit.Entry{Event: audit.SessionLogin, Outcome: audit.Failed, ErrorCode: code, Actor: &who,
			Resources: res, Changes: audit.Diff("method", nil, string(method))})
	})
	if recErr != nil {
		return recErr
	}
	return err
}
