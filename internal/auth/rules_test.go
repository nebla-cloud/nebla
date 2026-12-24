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

package auth_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/session"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

func (e adminEnv) rule(t *testing.T, r settings.TwoFactorRule) {
	t.Helper()
	require.NoError(t, settings.New(e.db).SetString(context.Background(), settings.KeyRequireTwoFactor, string(r)))
}

func (e adminEnv) held(t *testing.T, tok string) bool {
	t.Helper()
	u, err := e.svc.UserFromSession(context.Background(), tok)
	require.NoError(t, err)
	return u.SetupRequired
}

func TestTwoFactorRuleHoldsSessions(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t)
	admin, member := e.user(t, "admin@example.com", true), e.user(t, "member@example.com", false)
	// Both sessions start before the rule does.
	at, mt := e.session(t, admin.ID), e.session(t, member.ID)
	for _, c := range []struct {
		rule          settings.TwoFactorRule
		admin, member bool
	}{{settings.TwoFactorOff, false, false}, {settings.TwoFactorAdmins, true, false}, {settings.TwoFactorEveryone, true, true}} {
		e.rule(t, c.rule)
		require.Equal(t, c.admin, e.held(t, at), "admin, %s", c.rule)
		require.Equal(t, c.member, e.held(t, mt), "member, %s", c.rule)
	}

	secret, _, err := e.svc.EnrollTOTP(ctx, member.ID, pw)
	require.NoError(t, err)
	code, _ := totp.GenerateCode(secret, time.Now())
	require.NoError(t, e.svc.VerifyTOTP(ctx, member.ID, code, mt))
	require.False(t, e.held(t, mt))

	requireCode(t, e.svc.DisableTOTP(ctx, member.ID, code, pw, mt), http.StatusForbidden, "two_factor_required")
	require.False(t, e.held(t, mt), "still on")
	e.rule(t, settings.TwoFactorAdmins)
	require.NoError(t, e.svc.DisableTOTP(ctx, member.ID, code, pw, mt), "the rule doesn't cover members")
}

func TestAdminResetHoldsAgain(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t)
	admin, member := e.user(t, "admin@example.com", true), e.user(t, "member@example.com", false)
	secret, _, err := e.svc.EnrollTOTP(ctx, member.ID, pw)
	require.NoError(t, err)
	code, _ := totp.GenerateCode(secret, time.Now())
	require.NoError(t, e.svc.VerifyTOTP(ctx, member.ID, code, ""))
	e.rule(t, settings.TwoFactorEveryone)
	require.NoError(t, e.svc.AdminResetTOTP(ctx, admin.ID, member.ID))
	tok, err := e.svc.Login(ctx, "member@example.com", pw, "")
	require.NoError(t, err)
	require.True(t, e.held(t, tok))
}

func TestUnreadableRuleRefusesSession(t *testing.T) {
	e := newAdminEnv(t)
	u := e.user(t, "a@example.com", false)
	tok := e.session(t, u.ID)
	e.rule(t, "sometimes")
	_, err := e.svc.UserFromSession(context.Background(), tok)
	require.Error(t, err)
}

func TestPasskeySessionMeetsRule(t *testing.T) {
	ctx := context.Background()
	e := newPKEnv(t, pkOrigin)
	u := e.user(t, "a@example.com")
	a := testutil.NewAuthenticator(pkOrigin, icloudAAGUID)
	e.register(t, u.ID, a)
	id, opts, err := e.pk.BeginLogin(ctx, rpName)
	require.NoError(t, err)
	_, tok, err := e.pk.FinishLogin(ctx, id, a.Assert(opts))
	require.NoError(t, err)
	require.NoError(t, settings.New(e.db).SetString(ctx, settings.KeyRequireTwoFactor, string(settings.TwoFactorEveryone)))
	got, err := e.svc.UserFromSession(ctx, tok)
	require.NoError(t, err)
	require.False(t, got.SetupRequired)
	require.Equal(t, 1, e.db.Session.Query().Where(session.MethodEQ(session.MethodPasskey)).CountX(ctx))

	// The same person signing in with their password still needs an authenticator app.
	tok, err = e.svc.Login(ctx, "a@example.com", pw, "")
	require.NoError(t, err)
	got, err = e.svc.UserFromSession(ctx, tok)
	require.NoError(t, err)
	require.True(t, got.SetupRequired)
}

func TestSignupDomains(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t)
	old := e.user(t, "old@other.example", false)
	st := settings.New(e.db)
	require.NoError(t, settings.SetSignupDomains(ctx, st, []string{"example.com"}))

	_, err := e.svc.Signup(ctx, "New@Example.com", pw, "N", "")
	require.NoError(t, err)
	for _, email := range []string{"a@other.example", "a@mail.example.com", "a@notexample.com"} {
		_, err = e.svc.Signup(ctx, email, pw, "N", "")
		requireCode(t, err, http.StatusUnprocessableEntity, "email_domain_not_allowed")
		_, err = e.svc.AdminCreateUser(ctx, email, pw, "N", true)
		requireCode(t, err, http.StatusUnprocessableEntity, "email_domain_not_allowed")
	}
	_, err = e.svc.Login(ctx, old.Email, pw, "")
	require.NoError(t, err, "existing accounts keep working")

	require.NoError(t, st.SetString(ctx, settings.KeySignupDomains, "null"))
	_, err = e.svc.Signup(ctx, "b@example.com", pw, "N", "")
	require.Error(t, err, "an unreadable list refuses everyone")
	require.NoError(t, settings.SetSignupDomains(ctx, st, []string{}))
	_, err = e.svc.Signup(ctx, "b@other.example", pw, "N", "")
	require.NoError(t, err, "empty allows any")
}
