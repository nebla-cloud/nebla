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
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	ev "github.com/nebla-cloud/nebla/internal/ent/emailverification"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/mail"
)

var errVerification = apierr.New(http.StatusUnprocessableEntity, "invalid_input", "This verification link is invalid or expired. Request a new one.")

// EmailGate reports whether outgoing email is configured right now, reading through db. New
// accounts need inbox proof while it is. An error means unknown, never off.
type EmailGate func(ctx context.Context, db *ent.Client) (bool, error)

type emailService struct {
	sender mail.Sender
	base   string
	log    *slog.Logger
	on     EmailGate
}

// EnableEmail requires inbox proof for new accounts whenever on says so. Call before serving requests.
func (s *Service) EnableEmail(sender mail.Sender, base string, log *slog.Logger, on EmailGate) {
	s.email = &emailService{sender, strings.TrimRight(base, "/"), log, on}
}

// emailOn asks the gate through db, which inside a transaction is that transaction's client.
// Callers must fail on an error, and ask once per transaction so it can't see two answers.
func (s *Service) emailOn(ctx context.Context, db *ent.Client) (bool, error) {
	if s.email == nil {
		return false, nil
	}
	return s.email.on(ctx, db)
}

// noticesOn is emailOn for notices about committed changes: an error is logged and the notice skipped.
func (s *Service) noticesOn(ctx context.Context) bool {
	on, err := s.emailOn(ctx, s.db)
	if err != nil {
		s.email.log.Warn("account notification skipped", "err", err)
		return false
	}
	return on
}

func (s *Service) Notify(ctx context.Context, to string, event mail.Event) {
	if s.noticesOn(ctx) {
		s.email.notify(ctx, to, mail.Security(event, time.Now().UTC().Format("2 Jan 2006, 15:04 MST")))
	}
}

func (s *Service) Welcome(ctx context.Context, to string) {
	if s.noticesOn(ctx) {
		s.email.notify(ctx, to, mail.Welcome(s.email.base))
	}
}

func (e *emailService) notify(ctx context.Context, to string, msg mail.Message) {
	if err := e.sender.Send(ctx, to, msg); err != nil {
		e.log.Warn("account notification failed", "err", err)
	}
}

func issue(ctx context.Context, db *ent.Client, email string, purpose ev.Purpose, uid *int64, invite string) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	q := db.EmailVerification.Create().SetID(hash).SetEmail(email).SetPurpose(purpose).
		SetNillableUserID(uid).SetExpiresAt(time.Now().Add(24 * time.Hour))
	if invite != "" {
		q.SetInviteHash(hashToken(invite))
	}
	return token, q.Exec(ctx)
}

// RequestRegistration sends proof only to the address that will own the account.
func (s *Service) RequestRegistration(ctx context.Context, email, invite string) error {
	if only, err := ssoOnly(ctx, s.db, false); err != nil {
		return err
	} else if only {
		return ErrSSORequired
	}
	if err := CheckEmailDomain(ctx, s.db, email); err != nil {
		return err
	}
	exists, err := s.db.User.Query().Where(user.Email(email)).Exist(ctx)
	if err != nil {
		return err
	}
	if exists {
		return apierr.New(http.StatusConflict, "email_taken", "That email is already registered.")
	}
	if _, err := s.db.EmailVerification.Delete().Where(ev.PurposeEQ(ev.PurposeRegister), ev.ExpiresAtLTE(time.Now())).Exec(ctx); err != nil {
		return err
	}
	token, err := issue(ctx, s.db, email, ev.PurposeRegister, nil, invite)
	if err != nil {
		return err
	}
	path := "/signup"
	if invite != "" {
		path = "/invite/" + url.PathEscape(invite)
	}
	link := s.email.base + path + "#token=" + token + "&email=" + url.QueryEscape(email)
	if err := s.email.sendProof(ctx, email, mail.Verification(link, false)); err != nil {
		if cleanupErr := s.db.EmailVerification.DeleteOneID(hashToken(token)).Exec(ctx); cleanupErr != nil {
			s.email.log.Warn("discard failed verification email", "err", cleanupErr)
		}
		return err
	}
	return nil
}

func (e *emailService) sendProof(ctx context.Context, to string, m mail.Message) error {
	if err := e.sender.Send(ctx, to, m); err != nil {
		e.log.Warn("verification email failed", "err", err)
		return apierr.New(http.StatusServiceUnavailable, "service_unavailable", "Couldn’t send the verification email. Try again later.")
	}
	return nil
}

// RegisterTx redeems proof in the same transaction as the user and any membership.
func (s *Service) RegisterTx(ctx context.Context, tx *ent.Client, email, pw, name, invite, proof string) (User, error) {
	if only, err := ssoOnly(ctx, tx, false); err != nil {
		return User{}, err
	} else if only {
		return User{}, ErrSSORequired
	}
	on, err := s.emailOn(ctx, tx)
	if err != nil {
		return User{}, err
	}
	if on {
		q := tx.EmailVerification.Delete().Where(ev.ID(hashToken(proof)), ev.Email(NormalizeEmail(email)),
			ev.PurposeEQ(ev.PurposeRegister), ev.ExpiresAtGT(time.Now()))
		if invite != "" {
			q.Where(ev.InviteHash(hashToken(invite)))
		} else {
			q.Where(ev.InviteHashIsNil())
		}
		n, err := q.Exec(ctx)
		if err != nil {
			return User{}, err
		}
		if n != 1 {
			return User{}, errVerification
		}
	}
	row, err := s.createUser(ctx, tx, email, pw, name, false)
	if err != nil {
		return User{}, err
	}
	return toUser(row), recordSelf(ctx, tx, audit.UserCreate, row)
}

func (s *Service) Signup(ctx context.Context, email, pw, name, proof string) (User, error) {
	var u User
	err := s.inTx(ctx, func(tx *ent.Client) error {
		var err error
		u, err = s.RegisterTx(ctx, tx, email, pw, name, "", proof)
		return err
	})
	if err != nil {
		return User{}, err
	}
	if err := s.Registered(ctx, u.ID); err != nil {
		return User{}, err
	}
	s.Welcome(ctx, u.Email)
	return u, nil
}

func (e *emailService) pending(email, token string, change bool) mail.Message {
	return mail.Verification(e.base+"/verify-email#token="+token+"&email="+url.QueryEscape(email), change)
}

// AdminCreateUser stores the activation requirement before the new password can be used.
func (s *Service) AdminCreateUser(ctx context.Context, email, pw, name string, admin bool) (User, error) {
	var u User
	var token string
	err := s.inTx(ctx, func(tx *ent.Client) error {
		on, err := s.emailOn(ctx, tx)
		if err != nil {
			return err
		}
		row, err := s.createUser(ctx, tx, email, pw, name, admin)
		if err != nil {
			return err
		}
		u = toUser(row)
		if err := recordUser(ctx, tx, audit.UserCreate, row, audit.Diff("is_admin", false, admin)); err != nil || !on {
			return err
		}
		token, err = issue(ctx, tx, u.Email, ev.PurposeActivate, &u.ID, "")
		return err
	})
	if err != nil {
		return User{}, err
	}
	if err := s.Registered(ctx, u.ID); err != nil {
		return User{}, err
	}
	if token != "" {
		s.email.notify(ctx, u.Email, s.email.pending(u.Email, token, false))
	}
	return u, nil
}

func (s *Service) checkActivation(ctx context.Context, tx *ent.Client, uid int64) error {
	on, err := s.emailOn(ctx, tx)
	if err != nil || !on {
		return err
	}
	pending, err := tx.EmailVerification.Query().Where(ev.UserID(uid), ev.PurposeEQ(ev.PurposeActivate)).Exist(ctx)
	if err != nil {
		return err
	}
	if pending {
		return apierr.New(http.StatusForbidden, "email_verification_required", "Verify your email before logging in.")
	}
	return nil
}

// stageAddress runs under the user's row lock. An inactive account must stay inactive when corrected.
func stageAddress(ctx context.Context, tx *ent.Client, u *ent.User, email string) (string, bool, error) {
	exists, err := tx.User.Query().Where(user.Email(email)).Exist(ctx)
	if err != nil {
		return "", false, err
	}
	if exists {
		return "", false, apierr.New(http.StatusConflict, "email_taken", "That email is already registered.")
	}
	activate, err := tx.EmailVerification.Query().Where(ev.UserID(u.ID), ev.PurposeEQ(ev.PurposeActivate)).Exist(ctx)
	if err != nil {
		return "", false, err
	}
	if _, err := tx.EmailVerification.Delete().Where(ev.UserID(u.ID)).Exec(ctx); err != nil {
		return "", false, err
	}
	purpose := ev.PurposeChange
	if activate {
		purpose = ev.PurposeActivate
	}
	token, err := issue(ctx, tx, email, purpose, &u.ID, "")
	return token, activate, err
}

func (s *Service) ResendPending(ctx context.Context, email, previous string) error {
	var token string
	var change bool
	err := s.inTx(ctx, func(tx *ent.Client) error {
		q := tx.EmailVerification.Query().Where(ev.Email(email), ev.UserIDNotNil())
		if previous != "" {
			q.Where(ev.ID(hashToken(previous)))
		} else {
			// A user trying to log in may have lost the original activation email.
			q.Where(ev.PurposeEQ(ev.PurposeActivate))
		}
		v, err := q.ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.EmailVerification.DeleteOne(v).Exec(ctx); err != nil {
			return err
		}
		change = v.Purpose == ev.PurposeChange
		token, err = issue(ctx, tx, email, v.Purpose, v.UserID, "")
		return err
	})
	if err != nil || token == "" {
		return err
	}
	return s.email.sendProof(ctx, email, s.email.pending(email, token, change))
}

func (s *Service) ConfirmEmail(ctx context.Context, email, token string) error {
	v, err := s.db.EmailVerification.Query().Where(ev.ID(hashToken(token)), ev.Email(NormalizeEmail(email)), ev.UserIDNotNil()).Only(ctx)
	if ent.IsNotFound(err) {
		return errVerification
	}
	if err != nil {
		return err
	}
	var old string
	err = s.inTx(ctx, func(tx *ent.Client) error {
		u, err := LockUser(ctx, tx, *v.UserID)
		if err != nil {
			return err
		}
		n, err := tx.EmailVerification.Delete().Where(ev.ID(v.ID), ev.ExpiresAtGT(time.Now())).Exec(ctx)
		if err != nil {
			return err
		}
		if n != 1 {
			return errVerification
		}
		if v.Purpose == ev.PurposeActivate {
			if u.Email != v.Email {
				return errVerification
			}
			return recordSelf(ctx, tx, audit.UserEmailVerify, u)
		}
		old = u.Email
		if err := tx.User.UpdateOneID(u.ID).SetEmail(v.Email).Exec(ctx); err != nil {
			return mapCreateErr(err)
		}
		u.Email = v.Email
		if err := recordSelf(ctx, tx, audit.UserEmailVerify, u, audit.Diff("email", old, u.Email)); err != nil {
			return err
		}
		if err := deleteResets(ctx, tx, u.ID); err != nil {
			return err
		}
		return RevokeSessions(ctx, tx, u.ID)
	})
	if err != nil {
		return err
	}
	if old != "" {
		s.Notify(ctx, old, mail.EmailChanged)
	} else {
		s.Welcome(ctx, v.Email)
	}
	return nil
}
