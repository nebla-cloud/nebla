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

// Package auth handles accounts, passwords, sessions and TOTP.
package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/session"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/sso"
)

type User struct {
	ID          int64
	Email       string
	Name        string
	IsAdmin     bool
	TOTPEnabled bool
	// SetupRequired holds the session until the user sets up two-factor; only UserFromSession fills it in.
	SetupRequired bool
	HasPassword   bool
	SSOConnected  bool
}

func toUser(u *ent.User) User {
	return User{ID: u.ID, Email: u.Email, Name: u.Name, IsAdmin: u.IsAdmin, TOTPEnabled: u.TotpEnabled,
		HasPassword: u.PasswordHash != "", SSOConnected: u.SSOIssuer != nil}
}

type Service struct {
	email *emailService
	db    *ent.Client
	reg   ext.Registration
	// dummyHash keeps unknown-email logins as slow as real ones.
	dummyHash string
}

func New(db *ent.Client, reg ext.Registration) *Service {
	h, _ := HashPassword(context.Background(), "nebla-dummy-password")
	return &Service{db: db, reg: reg, dummyHash: h}
}

var (
	errInvalidCreds = apierr.New(http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
	errUnauthorized = apierr.New(http.StatusUnauthorized, "unauthorized", "authentication required")
	errInvalidCode  = apierr.New(http.StatusUnauthorized, "invalid_code", "invalid verification code")
)

// NormalizeEmail trims and lowercases an email for lookups and rate-limit keys.
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func validate(email, pw, name string) (string, error) {
	email, err := validEmail(email)
	if err != nil {
		return "", err
	}
	if err := validPassword(pw); err != nil {
		return "", err
	}
	if err := validName(name); err != nil {
		return "", err
	}
	return email, nil
}

func validEmail(email string) (string, error) {
	email = NormalizeEmail(email)
	if !mail.ValidAddress(email) {
		return "", apierr.New(http.StatusUnprocessableEntity, "invalid_input", "a valid email is required")
	}
	return email, nil
}

func validPassword(pw string) error {
	if len(pw) < MinPasswordLen {
		return apierr.New(http.StatusUnprocessableEntity, "invalid_input", "password must be at least 10 characters")
	}
	return nil
}

func validName(name string) error {
	if strings.TrimSpace(name) == "" {
		return apierr.New(http.StatusUnprocessableEntity, "invalid_input", "name is required")
	}
	return nil
}

// Setup creates the first admin; it fails with already_setup once any user exists.
func (s *Service) Setup(ctx context.Context, email, pw, name string) (User, error) {
	email, err := validate(email, pw, name)
	if err != nil {
		return User{}, err
	}
	hash, err := HashPassword(ctx, pw)
	if err != nil {
		return User{}, err
	}
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "select pg_advisory_xact_lock(4001)"); err != nil {
		return User{}, err
	}
	n, err := tx.User.Query().Count(ctx)
	if err != nil {
		return User{}, err
	}
	if n > 0 {
		return User{}, apierr.New(http.StatusConflict, "already_setup", "setup has already been completed")
	}
	row, err := tx.User.Create().SetEmail(email).SetName(name).SetPasswordHash(hash).SetIsAdmin(true).Save(ctx)
	if err != nil {
		return User{}, mapCreateErr(err)
	}
	if err := recordSelf(ctx, tx.Client(), audit.UserCreate, row, audit.Diff("is_admin", false, true)); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	if err := s.reg.OnUserCreated(ctx, row.ID); err != nil {
		return User{}, err
	}
	return toUser(row), nil
}

// SetupRequired reports whether no user exists yet.
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	n, err := s.db.User.Query().Count(ctx)
	return n == 0, err
}

// CreateUser creates an account and fires the registration hook.
func (s *Service) CreateUser(ctx context.Context, email, pw, name string, admin bool) (User, error) {
	var u User
	err := s.inTx(ctx, func(tx *ent.Client) error {
		row, err := s.createUser(ctx, tx, email, pw, name, admin)
		if err != nil {
			return err
		}
		u = toUser(row)
		return recordUser(ctx, tx, audit.UserCreate, row, audit.Diff("is_admin", false, admin))
	})
	if err != nil {
		return User{}, err
	}
	if err := s.Registered(ctx, u.ID); err != nil {
		return User{}, err
	}
	return u, nil
}

// createUser inserts a user in tx; the caller records it, and calls Registered after commit.
func (s *Service) createUser(ctx context.Context, tx *ent.Client, email, pw, name string, admin bool) (*ent.User, error) {
	email, err := validate(email, pw, name)
	if err != nil {
		return nil, err
	}
	if err := CheckEmailDomain(ctx, tx, email); err != nil {
		return nil, err
	}
	hash, err := HashPassword(ctx, pw)
	if err != nil {
		return nil, err
	}
	row, err := tx.User.Create().SetEmail(email).SetName(name).SetPasswordHash(hash).SetIsAdmin(admin).Save(ctx)
	if err != nil {
		return nil, mapCreateErr(err)
	}
	return row, nil
}

// Registered fires the registration hook for a newly committed user.
func (s *Service) Registered(ctx context.Context, userID int64) error {
	return s.reg.OnUserCreated(ctx, userID)
}

// ListUsers returns one page of users ordered by id, plus the total count.
func (s *Service) ListUsers(ctx context.Context, page, perPage int) ([]User, int, error) {
	total, err := s.db.User.Query().Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.User.Query().Order(user.ByID()).Offset((page - 1) * perPage).Limit(perPage).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = toUser(r)
	}
	return out, total, nil
}

func mapCreateErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return apierr.New(http.StatusConflict, "email_taken", "That email is already registered.")
	}
	return err
}

// Login verifies credentials (and the TOTP code when enabled) and returns a session token.
func (s *Service) Login(ctx context.Context, email, pw, code string) (string, error) {
	u, err := s.db.User.Query().Where(user.Email(NormalizeEmail(email))).Only(ctx)
	if ent.IsNotFound(err) {
		VerifyPassword(ctx, s.dummyHash, pw)
		return "", s.refuseSignIn(ctx, nil, session.MethodPassword, errInvalidCreds)
	}
	if err != nil {
		return "", err
	}
	return s.passwordSession(ctx, u, pw, code, nil)
}

// passwordSession checks u's password and code, then starts a session and makes the connection, if any.
func (s *Service) passwordSession(ctx context.Context, u *ent.User, pw, code string, connect *sso.Pending) (string, error) {
	tok, err := s.checkPassword(ctx, u, pw, code, connect)
	if err != nil {
		return "", s.refuseSignIn(ctx, u, session.MethodPassword, err)
	}
	return tok, nil
}

func (s *Service) checkPassword(ctx context.Context, u *ent.User, pw, code string, connect *sso.Pending) (string, error) {
	if u.PasswordHash == "" {
		VerifyPassword(ctx, s.dummyHash, pw)
		return "", errInvalidCreds
	}
	if !VerifyPassword(ctx, u.PasswordHash, pw) {
		return "", errInvalidCreds
	}
	if u.TotpEnabled {
		if code == "" {
			return "", apierr.New(http.StatusUnauthorized, "totp_required", "a TOTP code is required")
		}
		if u.TotpSecret == nil || !validTOTP(*u.TotpSecret, code) {
			return "", signInFailure{errInvalidCreds, errInvalidCode.Code}
		}
	}
	var tok string
	err := s.inTx(ctx, func(tx *ent.Client) error {
		// Re-read under lock so a password or TOTP change that committed meanwhile wins.
		cur, err := tx.User.Query().Where(user.ID(u.ID)).ForUpdate().Only(ctx)
		if ent.IsNotFound(err) {
			return errInvalidCreds
		}
		if err != nil {
			return err
		}
		if cur.Email != u.Email || cur.PasswordHash != u.PasswordHash || cur.TotpEnabled != u.TotpEnabled || !sameSecret(cur.TotpSecret, u.TotpSecret) {
			return errInvalidCreds
		}
		tok, err = s.startSession(ctx, tx, cur, session.MethodPassword, connect)
		return err
	})
	return tok, err
}

func sameSecret(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// NewSession starts a password session for an existing user.
func (s *Service) NewSession(ctx context.Context, userID int64) (tok string, err error) {
	err = s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Get(ctx, userID)
		if err != nil {
			return err
		}
		tok, err = createSession(ctx, tx, u, session.MethodPassword)
		return err
	})
	return tok, err
}

// createSession inserts u's session in tx and records the sign-in.
func createSession(ctx context.Context, tx *ent.Client, u *ent.User, method session.Method) (string, error) {
	tok, hash, err := newToken()
	if err != nil {
		return "", err
	}
	ttl := SessionTTL
	if method == session.MethodSSO {
		ttl = SSOSessionTTL
	}
	err = tx.Session.Create().SetID(hash).SetUserID(u.ID).SetMethod(method).SetExpiresAt(time.Now().Add(ttl)).Exec(ctx)
	if err != nil {
		return "", err
	}
	return tok, recordSelf(ctx, tx, audit.SessionLogin, u, audit.Diff("method", nil, string(method)))
}

func (s *Service) Logout(ctx context.Context, token string) error {
	id := session.ID(hashToken(token))
	return s.inTx(ctx, func(tx *ent.Client) error {
		row, err := tx.Session.Query().Where(id).WithUser().Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if n, err := tx.Session.Delete().Where(id).Exec(ctx); err != nil || n == 0 {
			return err
		}
		return recordSelf(ctx, tx, audit.SessionLogout, row.Edges.User)
	})
}

func (s *Service) UserFromSession(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, errUnauthorized
	}
	row, err := s.db.Session.Query().Where(session.ID(hashToken(token)), sessionLive).WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return User{}, errUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	u := toUser(row.Edges.User)
	if row.Method != session.MethodSSO {
		if only, err := ssoOnly(ctx, s.db, u.IsAdmin); err != nil {
			return User{}, err
		} else if only {
			return User{}, errUnauthorized
		}
	}
	if !u.TOTPEnabled && row.Method == session.MethodPassword {
		if u.SetupRequired, err = twoFactorRequired(ctx, s.db, u.IsAdmin); err != nil {
			return User{}, err
		}
	}
	return u, nil
}

// sessionLive checks expiry against the database clock.
func sessionLive(s *entsql.Selector) {
	s.Where(entsql.ExprP(s.C(session.FieldExpiresAt) + " > now()"))
}

// EnrollTOTP stores a pending secret and returns it with its otpauth URL.
func (s *Service) EnrollTOTP(ctx context.Context, userID int64, password string) (secret, url string, err error) {
	u, err := s.db.User.Get(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if !VerifyPassword(ctx, u.PasswordHash, password) {
		return "", "", errInvalidCreds
	}
	if u.TotpEnabled {
		return "", "", apierr.New(http.StatusConflict, "totp_already_enabled", "TOTP is already enabled")
	}
	key, err := generateTOTP(u.Email)
	if err != nil {
		return "", "", err
	}
	if err := s.db.User.UpdateOneID(userID).SetTotpPendingSecret(key.Secret()).Exec(ctx); err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// VerifyTOTP activates the pending secret when code is valid and revokes the user's other sessions.
func (s *Service) VerifyTOTP(ctx context.Context, userID int64, code, keepToken string) error {
	return s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Query().Where(user.ID(userID)).ForUpdate().Only(ctx)
		if err != nil {
			return err
		}
		if u.TotpPendingSecret == nil {
			return apierr.New(http.StatusUnprocessableEntity, "totp_not_enrolled", "start enrollment first")
		}
		if !validTOTP(*u.TotpPendingSecret, code) {
			return errInvalidCode
		}
		err = tx.User.UpdateOneID(userID).
			Modify(func(u *entsql.UpdateBuilder) { u.Set(user.FieldTotpSecret, entsql.Expr(user.FieldTotpPendingSecret)) }).
			ClearTotpPendingSecret().SetTotpEnabled(true).Exec(ctx)
		if err != nil {
			return err
		}
		if err := recordUser(ctx, tx, audit.UserTOTPEnable, u); err != nil {
			return err
		}
		return revokeOtherSessions(ctx, tx, userID, keepToken)
	})
}

// SetName updates the user's display name.
func (s *Service) SetName(ctx context.Context, userID int64, name string) (User, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return User{}, apierr.New(http.StatusUnprocessableEntity, "invalid_input", "name must be 1-100 characters")
	}
	var out User
	err := s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Query().Where(user.ID(userID)).ForUpdate().Only(ctx)
		if err != nil {
			return err
		}
		row, err := tx.User.UpdateOneID(userID).SetName(name).Save(ctx)
		if err != nil {
			return err
		}
		out = toUser(row)
		return recordUser(ctx, tx, audit.UserUpdate, row, audit.Diff("name", u.Name, row.Name))
	})
	return out, err
}

// ChangePassword sets a new password given the current one and revokes the user's reset links and other sessions.
func (s *Service) ChangePassword(ctx context.Context, userID int64, current, next, keepToken string) error {
	return s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Query().Where(user.ID(userID)).ForUpdate().Only(ctx)
		if err != nil {
			return err
		}
		if !VerifyPassword(ctx, u.PasswordHash, current) {
			return errInvalidCreds
		}
		if len(next) < MinPasswordLen {
			return apierr.New(http.StatusUnprocessableEntity, "invalid_input", "password must be at least 10 characters")
		}
		hash, err := HashPassword(ctx, next)
		if err != nil {
			return err
		}
		if err := tx.User.UpdateOneID(userID).SetPasswordHash(hash).Exec(ctx); err != nil {
			return err
		}
		if err := deleteResets(ctx, tx, userID); err != nil {
			return err
		}
		if err := recordUser(ctx, tx, audit.UserPasswordChange, u, secretChanged("password")); err != nil {
			return err
		}
		return revokeOtherSessions(ctx, tx, userID, keepToken)
	})
}

// inTx runs fn in a transaction, committing only when it returns nil.
func (s *Service) inTx(ctx context.Context, fn func(tx *ent.Client) error) error {
	tx, err := s.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx.Client()); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeSessions deletes all of the user's sessions through db.
func RevokeSessions(ctx context.Context, db *ent.Client, userID int64) error {
	return revokeOtherSessions(ctx, db, userID, "")
}

// revokeOtherSessions deletes all of the user's sessions except the one for keepToken (none kept when empty).
func revokeOtherSessions(ctx context.Context, db *ent.Client, userID int64, keepToken string) error {
	del := db.Session.Delete().Where(session.UserID(userID))
	if keepToken != "" {
		del = del.Where(session.IDNEQ(hashToken(keepToken)))
	}
	_, err := del.Exec(ctx)
	return err
}

// DisableTOTP turns TOTP off given the code and password, and revokes the user's other sessions.
func (s *Service) DisableTOTP(ctx context.Context, userID int64, code, password, keepToken string) error {
	return s.inTx(ctx, func(tx *ent.Client) error {
		u, err := tx.User.Query().Where(user.ID(userID)).ForUpdate().Only(ctx)
		if err != nil {
			return err
		}
		if !VerifyPassword(ctx, u.PasswordHash, password) {
			return errInvalidCreds
		}
		if !u.TotpEnabled || u.TotpSecret == nil || !validTOTP(*u.TotpSecret, code) {
			return errInvalidCode
		}
		if on, err := twoFactorRequired(ctx, tx, u.IsAdmin); err != nil {
			return err
		} else if on {
			return errTwoFactorRequired
		}
		if err := tx.User.UpdateOneID(userID).ClearTotpSecret().ClearTotpPendingSecret().SetTotpEnabled(false).Exec(ctx); err != nil {
			return err
		}
		if err := recordUser(ctx, tx, audit.UserTOTPDisable, u); err != nil {
			return err
		}
		return revokeOtherSessions(ctx, tx, userID, keepToken)
	})
}
