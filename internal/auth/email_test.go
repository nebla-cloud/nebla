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
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/stretchr/testify/require"
)

type countingSender struct {
	mu   sync.Mutex
	sent int
}

func (c *countingSender) Send(context.Context, string, mail.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent++
	return nil
}

func TestGateErrorDoesNotSkipProof(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	admin := e.user(t, "admin@example.com", true)
	u := e.user(t, "u@example.com", false)
	kept := e.session(t, u.ID)
	var sender countingSender
	var logs bytes.Buffer
	gateErr := errors.New("settings are down")
	e.svc.EnableEmail(&sender, "https://panel.example.test", slog.New(slog.NewTextHandler(&logs, nil)),
		func(context.Context, *ent.Client) (bool, error) { return false, gateErr })

	_, err := e.svc.Signup(ctx, "new@example.com", pw, "New", "")
	require.ErrorIs(t, err, gateErr)
	_, err = e.svc.AdminCreateUser(ctx, "new@example.com", pw, "New", false)
	require.ErrorIs(t, err, gateErr)
	require.Equal(t, 2, e.db.User.Query().CountX(ctx), "no user is created")

	_, err = e.svc.AdminUpdateUser(ctx, admin.ID, u.ID, "Renamed", "changed@example.com", false, "")
	require.ErrorIs(t, err, gateErr)
	row := e.db.User.GetX(ctx, u.ID)
	require.Equal(t, "u@example.com", row.Email)
	require.Equal(t, "U", row.Name)
	require.True(t, e.live(t, kept))

	tok, err := e.svc.Login(ctx, u.Email, pw, "")
	require.ErrorIs(t, err, gateErr)
	require.Empty(t, tok)
	require.Equal(t, 1, e.db.Session.Query().CountX(ctx), "no session is created")
	require.Zero(t, e.db.EmailVerification.Query().CountX(ctx))

	// Notices run after commit: a gate error is logged and the notice skipped.
	require.Empty(t, logs.String())
	e.svc.Notify(ctx, u.Email, mail.PasswordChanged)
	require.Contains(t, logs.String(), gateErr.Error())
	logs.Reset()
	e.svc.Welcome(ctx, u.Email)
	require.Contains(t, logs.String(), gateErr.Error())
	logs.Reset()
	require.NoError(t, e.svc.AdminResetTOTP(ctx, admin.ID, u.ID))
	require.Contains(t, logs.String(), gateErr.Error())
	require.Zero(t, sender.sent)
}

// The gate is asked once per transaction, through that transaction's client, and its answer is live.
func TestGateRunsOnceInsideTheTransaction(t *testing.T) {
	ctx := t.Context()
	e := newAdminEnv(t)
	admin := e.user(t, "admin@example.com", true)
	u := e.user(t, "u@example.com", false)
	var sender countingSender
	var on bool
	var inTx, outside int
	e.svc.EnableEmail(&sender, "https://panel.example.test", slog.New(slog.DiscardHandler),
		func(_ context.Context, db *ent.Client) (bool, error) {
			if db == e.db {
				outside++
			} else {
				inTx++
			}
			return on, nil
		})
	check := func(wantOutside int, op func() error) {
		t.Helper()
		inTx, outside = 0, 0
		require.NoError(t, op())
		require.Equal(t, 1, inTx)
		require.Equal(t, wantOutside, outside)
	}
	create := func(email string) func() error {
		return func() error { _, err := e.svc.AdminCreateUser(ctx, email, pw, "N", false); return err }
	}
	update := func(email string) func() error {
		return func() error {
			_, err := e.svc.AdminUpdateUser(ctx, admin.ID, u.ID, "U", email, false, "")
			return err
		}
	}
	login := func(email string) error { _, err := e.svc.Login(ctx, email, pw, ""); return err }

	// Signup's welcome notice asks again after commit.
	check(1, func() error { _, err := e.svc.Signup(ctx, "s@example.com", pw, "S", ""); return err })
	check(0, create("off@example.com"))
	check(0, func() error { return login("off@example.com") })
	check(0, update("moved@example.com"))
	require.Equal(t, "moved@example.com", e.db.User.GetX(ctx, u.ID).Email)
	require.Zero(t, sender.sent)

	on = true
	_, err := e.svc.Signup(ctx, "t@example.com", pw, "T", "")
	requireCode(t, err, 422, "invalid_input")
	check(0, create("on@example.com"))
	require.Equal(t, 1, sender.sent)
	requireCode(t, login("on@example.com"), 403, "email_verification_required")
	check(0, update("staged@example.com"))
	require.Equal(t, "moved@example.com", e.db.User.GetX(ctx, u.ID).Email)
	require.Equal(t, 2, sender.sent)

	// Turning email off again lets a user pending activation in.
	on = false
	check(0, func() error { return login("on@example.com") })
}
