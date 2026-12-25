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
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/session"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/ent/webauthncredential"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/sso"
)

// SSOSessionTTL is short so that removing someone at the provider ends their access within a day.
const SSOSessionTTL = 24 * time.Hour

var (
	// ErrSSORequired refuses members any other way in while only SSO is allowed.
	ErrSSORequired = apierr.New(http.StatusForbidden, "sso_required", "This panel only allows single sign-on.")

	errSSOConnected       = apierr.New(http.StatusConflict, "sso_already_connected", "That sign-in is already connected to another Nebla account.")
	errSSOMismatch        = apierr.New(http.StatusConflict, "sso_account_mismatch", "Your Nebla account is connected to a different sign-in.")
	errSSONoAccount       = apierr.New(http.StatusForbidden, "sso_no_account", "You don't have a Nebla account yet.")
	errSSOEmailMissing    = apierr.New(http.StatusUnprocessableEntity, "sso_email_missing", "The provider didn't send a usable email address.")
	errSSOEmailUnverified = apierr.New(http.StatusForbidden, "sso_email_unverified", "The provider doesn't say your email is verified.")
)

// ssoOnly reports whether the user must use SSO, reading through db.
func ssoOnly(ctx context.Context, db *ent.Client, admin bool) (bool, error) {
	if admin {
		return false, nil
	}
	return settings.SSOOnly(ctx, settings.New(db))
}

// SSOResult is a session token, or the user who has to confirm the connection first.
type SSOResult struct {
	Token   string
	Confirm int64
}

// SSOLogin signs in the account connected to id. Without one it creates an account when create is set, or asks the
// owner of an existing account with that email to confirm.
func (s *Service) SSOLogin(ctx context.Context, id sso.Identity, create bool) (SSOResult, error) {
	var out SSOResult
	var made, known *ent.User
	err := s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Query().Where(user.SSOIssuer(id.Issuer), user.SSOSubject(id.Subject)).ForShare().Only(ctx)
		if err == nil {
			known = u
			out.Token, err = s.startSession(ctx, tx, u, session.MethodSSO, nil)
			return err
		}
		if !ent.IsNotFound(err) {
			return err
		}
		email, err := validEmail(id.Email)
		if err != nil {
			return errSSOEmailMissing
		}
		if !id.EmailVerified {
			return errSSOEmailUnverified
		}
		u, err = tx.User.Query().Where(user.Email(email)).Only(ctx)
		if err == nil {
			known, out.Confirm = u, u.ID
			return ssoFree(u, id.Issuer)
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if !create {
			return errSSONoAccount
		}
		if err := CheckEmailDomain(ctx, tx, email); err != nil {
			return err
		}
		made, err = tx.User.Create().SetEmail(email).SetName(ssoName(id.Name, email)).SetPasswordHash("").
			SetSSOIssuer(id.Issuer).SetSSOSubject(id.Subject).Save(ctx)
		if err != nil {
			return mapCreateErr(err)
		}
		if err := recordSelf(ctx, tx, audit.UserCreate, made); err != nil {
			return err
		}
		out.Token, err = s.startSession(ctx, tx, made, session.MethodSSO, nil)
		return err
	})
	if err != nil {
		return SSOResult{}, s.refuseSignIn(ctx, known, session.MethodSSO, err)
	}
	if made != nil {
		if err := s.Registered(ctx, made.ID); err != nil {
			return SSOResult{}, err
		}
		s.Welcome(ctx, made.Email)
	}
	return out, nil
}

// SSOConnect checks whether a signed-in user may connect id. done means it already is.
func (s *Service) SSOConnect(ctx context.Context, userID int64, id sso.Identity) (done bool, err error) {
	owner, err := s.db.User.Query().Where(user.SSOIssuer(id.Issuer), user.SSOSubject(id.Subject)).OnlyID(ctx)
	if err == nil {
		if owner != userID {
			return false, errSSOConnected
		}
		return true, nil
	}
	if !ent.IsNotFound(err) {
		return false, err
	}
	u, err := s.db.User.Get(ctx, userID)
	if err != nil {
		return false, err
	}
	return false, ssoFree(u, id.Issuer)
}

// ssoFree refuses an account already connected to someone else at the same provider.
func ssoFree(u *ent.User, issuer string) error {
	if u.SSOIssuer != nil && *u.SSOIssuer == issuer {
		return errSSOMismatch
	}
	return nil
}

func ssoName(name, email string) string {
	if name = strings.TrimSpace(name); name == "" {
		name, _, _ = strings.Cut(email, "@")
	}
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	for len(name) > 100 {
		r := []rune(name)
		name = string(r[:len(r)-1])
	}
	return name
}

// SSOConfirmation describes the account a pending connection is for.
type SSOConfirmation struct {
	Email                    string
	HasPassword, HasPasskeys bool
}

func (s *Service) SSOConfirmation(ctx context.Context, p sso.Pending) (SSOConfirmation, error) {
	u, err := s.db.User.Get(ctx, p.UserID)
	if ent.IsNotFound(err) {
		return SSOConfirmation{}, sso.ErrExpired
	}
	if err != nil {
		return SSOConfirmation{}, err
	}
	n, err := s.db.WebauthnCredential.Query().Where(webauthncredential.UserID(u.ID)).Exist(ctx)
	return SSOConfirmation{Email: u.Email, HasPassword: u.PasswordHash != "", HasPasskeys: n}, err
}

// ConnectWithPassword connects p after its owner's password, and code when two-factor is on, and signs them in.
func (s *Service) ConnectWithPassword(ctx context.Context, p sso.Pending, pw, code string) (string, error) {
	u, err := s.db.User.Get(ctx, p.UserID)
	if ent.IsNotFound(err) {
		return "", sso.ErrExpired
	}
	if err != nil {
		return "", err
	}
	tok, err := s.passwordSession(ctx, u, pw, code, &p)
	if err == nil {
		s.Notify(ctx, u.Email, mail.SSOConnected)
	}
	return tok, err
}

// ConnectWithPasskey is ConnectWithPassword for one of the owner's passkeys.
func (p *Passkeys) ConnectWithPasskey(ctx context.Context, pending sso.Pending, challengeID string, credential json.RawMessage) (string, error) {
	u, tok, err := p.finishLogin(ctx, challengeID, credential, &pending)
	if err == nil {
		p.svc.Notify(ctx, u.Email, mail.SSOConnected)
	}
	return tok, err
}

// startSession is the last step of every login, with u's row locked in tx. With connect it also connects the account.
func (s *Service) startSession(ctx context.Context, tx *ent.Client, u *ent.User, method session.Method, connect *sso.Pending) (string, error) {
	if err := s.checkActivation(ctx, tx, u.ID); err != nil {
		return "", err
	}
	if connect != nil {
		if u.ID != connect.UserID {
			return "", errPasskeyFailed
		}
		if err := ssoFree(u, connect.Issuer); err != nil {
			return "", err
		}
		err := tx.User.UpdateOneID(u.ID).SetSSOIssuer(connect.Issuer).SetSSOSubject(connect.Subject).Exec(ctx)
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			return "", errSSOConnected
		}
		if err != nil {
			return "", err
		}
		if err := recordSelf(ctx, tx, audit.UserSSOConnect, u); err != nil {
			return "", err
		}
		method = session.MethodSSO
	}
	if method != session.MethodSSO {
		if only, err := ssoOnly(ctx, tx, u.IsAdmin); err != nil {
			return "", err
		} else if only {
			return "", ErrSSORequired
		}
	}
	return createSession(ctx, tx, u, method)
}

// AdminDisconnectSSO removes another user's connection and signs them out.
func (s *Service) AdminDisconnectSSO(ctx context.Context, actorID, userID int64) error {
	return s.adminSignInChange(ctx, actorID, userID, mail.SSODisconnected, func(tx *ent.Client, u *ent.User) error {
		if err := tx.User.UpdateOneID(userID).ClearSSOIssuer().ClearSSOSubject().Exec(ctx); err != nil {
			return err
		}
		return recordUser(ctx, tx, audit.UserSSODisconnect, u)
	})
}
