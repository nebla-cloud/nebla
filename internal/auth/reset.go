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
	"net/http"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/passwordreset"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/mail"
)

// ResetTTL is how long a password reset link works; mail.ResetLink states it too.
const ResetTTL = time.Hour

var ErrInvalidReset = apierr.New(http.StatusUnprocessableEntity, "invalid_reset_token", "This link has expired or was already used.")

// CreateReset issues a reset token for the account at email and returns the address to mail it to, both empty when
// there is no such account. Earlier tokens stay valid, so asking again can't cancel someone's link.
func (s *Service) CreateReset(ctx context.Context, email string) (token, to string, err error) {
	err = s.inTx(ctx, func(tx *ent.Client) error {
		// Postgres re-checks the email after waiting for the row lock, so an address that just changed finds nobody.
		u, err := tx.User.Query().Where(user.Email(NormalizeEmail(email))).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		// A member's password is no use while only SSO is allowed.
		if only, err := ssoOnly(ctx, tx, u.IsAdmin); err != nil || only {
			return err
		}
		tok, hash, err := newToken()
		if err != nil {
			return err
		}
		token, to = tok, u.Email
		return tx.PasswordReset.Create().SetID(hash).SetUserID(u.ID).SetExpiresAt(time.Now().Add(ResetTTL)).Exec(ctx)
	})
	if err != nil {
		return "", "", err
	}
	return token, to, nil
}

// ResetPassword redeems token once, sets the password and signs the user out everywhere. Two-factor, passkeys, API
// tokens and a pending activation stay as they are.
func (s *Service) ResetPassword(ctx context.Context, token, password string) error {
	if err := validPassword(password); err != nil {
		return err
	}
	// Checked before hashing so junk tokens cost no argon2 work; the transaction below decides.
	id := hashToken(token)
	row, err := s.db.PasswordReset.Query().Where(passwordreset.ID(id), resetLive).Only(ctx)
	if ent.IsNotFound(err) {
		return ErrInvalidReset
	}
	if err != nil {
		return err
	}
	hash, err := HashPassword(ctx, password)
	if err != nil {
		return err
	}
	var email string
	err = s.inTx(ctx, func(tx *ent.Client) error {
		u, err := LockUser(ctx, tx, row.UserID)
		if errors.Is(err, errUserNotFound) {
			return ErrInvalidReset
		}
		if err != nil {
			return err
		}
		email = u.Email
		n, err := tx.PasswordReset.Delete().Where(passwordreset.ID(id), resetLive).Exec(ctx)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrInvalidReset
		}
		if err := tx.User.UpdateOneID(u.ID).SetPasswordHash(hash).Exec(ctx); err != nil {
			return err
		}
		if err := deleteResets(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := recordSelf(ctx, tx, audit.UserPasswordReset, u, secretChanged("password")); err != nil {
			return err
		}
		return RevokeSessions(ctx, tx, u.ID)
	})
	if err != nil {
		return err
	}
	s.Notify(ctx, email, mail.PasswordChanged)
	return nil
}

// resetLive checks expiry against the database clock.
func resetLive(s *entsql.Selector) {
	s.Where(entsql.ExprP(s.C(passwordreset.FieldExpiresAt) + " > now()"))
}

// deleteResets makes the user's reset links useless. The caller holds the user's row lock.
func deleteResets(ctx context.Context, tx *ent.Client, userID int64) error {
	_, err := tx.PasswordReset.Delete().Where(passwordreset.UserID(userID)).Exec(ctx)
	return err
}

// deleteExpiredResets takes no user locks, so it skips rows a reset or account change holds instead of waiting on
// them: two transactions deleting the same user's rows in different orders would deadlock.
func (s *Service) deleteExpiredResets(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM password_resets WHERE token_hash IN
		(SELECT token_hash FROM password_resets WHERE expires_at <= now() FOR UPDATE SKIP LOCKED)`)
	return err
}
