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

package mailsettings_test

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func box(t *testing.T, fill string) *crypto.Box {
	t.Helper()
	b, err := crypto.NewBox([]byte(strings.Repeat(fill, 32)))
	require.NoError(t, err)
	return b
}

func envFor(srv *mailtest.Server) *mail.Config {
	return &mail.Config{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionNone,
		Username: "envuser", Password: "env-secret", From: "env@example.test", Opportunistic: true}
}

func inputFor(srv *mailtest.Server) mailsettings.Input {
	return mailsettings.Input{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionNone, From: "panel@example.test"}
}

func newService(t *testing.T, db *ent.Client, b *crypto.Box, env *mail.Config) *mailsettings.Service {
	t.Helper()
	return mailsettings.New(mailsettings.Options{Settings: settings.New(db), Box: b, Env: env, BaseURL: "https://panel.example.test"})
}

func ptr(s string) *string { return &s }

func requireCode(t *testing.T, err error, code string, name ...string) apierr.E {
	t.Helper()
	var e apierr.E
	require.True(t, errors.As(err, &e), "%v got %v", name, err)
	require.Equal(t, code, e.Code, name)
	return e
}

func enabled(t *testing.T, s *mailsettings.Service) bool {
	t.Helper()
	on, err := s.Enabled(context.Background())
	require.NoError(t, err)
	return on
}

func TestPrecedence(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	envSrv := mailtest.Start(t, mailtest.Options{Auth: true})
	panelSrv := mailtest.Start(t, mailtest.Options{})
	msg := mail.TestEmail()

	none := newService(t, db, box(t, "k"), nil)
	require.NoError(t, none.Send(ctx, "a@example.test", msg))
	require.False(t, enabled(t, none))
	v, err := none.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourceNone, v.Source)

	svc := newService(t, db, box(t, "k"), envFor(envSrv))
	v, err = svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourceEnv, v.Source)
	require.True(t, v.EnvAvailable)
	require.True(t, v.PasswordSet)
	require.True(t, enabled(t, svc))
	require.NoError(t, svc.Send(ctx, "a@example.test", msg))
	require.Len(t, envSrv.Messages(), 1)
	require.Equal(t, []string{"envuser:env-secret"}, envSrv.Auths())

	require.NoError(t, svc.Save(ctx, inputFor(panelSrv)))
	v, err = svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourcePanel, v.Source)
	require.Equal(t, panelSrv.Port(), v.Port)
	require.NoError(t, svc.Send(ctx, "b@example.test", msg))
	require.Len(t, panelSrv.Messages(), 1)
	require.Equal(t, "panel@example.test", panelSrv.Messages()[0].From)
	require.Len(t, envSrv.Messages(), 1)
	configured, err := svc.Configured(ctx, db)
	require.NoError(t, err)
	require.True(t, configured)

	require.NoError(t, svc.Remove(ctx))
	v, err = svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourceEnv, v.Source)
	require.NoError(t, svc.Send(ctx, "c@example.test", msg))
	require.Len(t, envSrv.Messages(), 2)
	require.Len(t, panelSrv.Messages(), 1)
}

func TestPasswordIsSealed(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	svc := newService(t, db, box(t, "k"), nil)
	in := inputFor(srv)
	in.Username, in.Password = "user", ptr("hunter2-secret")
	require.NoError(t, svc.Save(ctx, in))

	raw, ok, err := settings.New(db).Lookup(ctx, mailsettings.Key)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotContains(t, raw, "hunter2-secret")
	require.NotContains(t, raw, base64Of("hunter2-secret"))
	v, err := svc.View(ctx)
	require.NoError(t, err)
	require.True(t, v.PasswordSet)

	require.NoError(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
	require.Equal(t, []string{"user:hunter2-secret"}, srv.Auths())
}

func TestSaveWithoutBoxCannotStorePassword(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{})
	svc := newService(t, db, nil, nil)
	in := inputFor(srv)
	in.Username, in.Password = "user", ptr("pw")
	require.Error(t, svc.Save(ctx, in))
	_, ok, err := settings.New(db).Lookup(ctx, mailsettings.Key)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, svc.Save(ctx, inputFor(srv)))
}

func TestInvalidInput(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, testutil.NewEnt(t), box(t, "k"), nil)
	err := svc.Save(ctx, mailsettings.Input{Host: " ", Port: 25, Security: mail.EncryptionNone})
	requireCode(t, err, "invalid_input")
	err = svc.Test(ctx, mailsettings.Input{Host: "127.0.0.1", Port: 25, Security: mail.EncryptionNone}, "not an address")
	requireCode(t, err, "invalid_input")
}

func TestPasswordReuse(t *testing.T) {
	ctx := context.Background()
	other := mailtest.Start(t, mailtest.Options{Auth: true})
	for _, source := range []string{"panel", "env"} {
		t.Run(source, func(t *testing.T) {
			db := testutil.NewEnt(t)
			srv := mailtest.Start(t, mailtest.Options{Auth: true})
			base := mailsettings.Input{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionNone, Username: "user", From: "a@example.test"}
			var svc *mailsettings.Service
			if source == "panel" {
				svc = newService(t, db, box(t, "k"), nil)
				saved := base
				saved.Password = ptr("saved-secret")
				require.NoError(t, svc.Save(ctx, saved))
			} else {
				svc = newService(t, db, box(t, "k"), &mail.Config{Host: srv.Host(), Port: srv.Port(),
					Security: mail.EncryptionNone, Username: "user", Password: "saved-secret", Opportunistic: true})
			}
			changes := map[string]func(*mailsettings.Input){
				"host":     func(in *mailsettings.Input) { in.Host = "localhost" },
				"port":     func(in *mailsettings.Input) { in.Port = other.Port() },
				"security": func(in *mailsettings.Input) { in.Security = mail.EncryptionStartTLS },
				"username": func(in *mailsettings.Input) { in.Username = "someone" },
			}
			connsBefore := srv.Conns()
			for name, change := range changes {
				in := base
				change(&in)
				requireCode(t, svc.Save(ctx, in), "password_required", name)
				e := requireCode(t, svc.Test(ctx, in, "to@example.test"), "password_required", name)
				require.Equal(t, "Enter the password again to use a different mail server or username.", e.Msg, name)
			}
			require.Zero(t, other.Conns())
			require.Equal(t, connsBefore, srv.Conns(), "no connection for a rejected change")

			// A changed From alone reuses the password, and trimming makes spaces irrelevant.
			in := base
			in.From = "changed@example.test"
			in.Host = " " + in.Host + " "
			require.NoError(t, svc.Test(ctx, in, "to@example.test"))
			require.Equal(t, []string{"user:saved-secret"}, srv.Auths())
			require.NoError(t, svc.Save(ctx, in))

			// Saved config is strict even when the password came from env.
			v, err := svc.View(ctx)
			require.NoError(t, err)
			require.Equal(t, mailsettings.SourcePanel, v.Source)
			require.True(t, v.PasswordSet)
			require.Equal(t, "changed@example.test", v.From)

			// An explicit empty password clears it; a changed server with no saved password needs none.
			cleared := base
			cleared.Password = ptr("")
			require.NoError(t, svc.Save(ctx, cleared))
			v, err = svc.View(ctx)
			require.NoError(t, err)
			require.False(t, v.PasswordSet)
			moved := base
			moved.Host = "localhost"
			require.NoError(t, svc.Save(ctx, moved))
		})
	}
}

func TestEnvReuseIsStrict(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{Auth: true}) // no STARTTLS offered
	env := &mail.Config{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionStartTLS, Username: "u", Password: "p", Opportunistic: true}
	svc := newService(t, db, box(t, "k"), env)
	require.NoError(t, svc.Send(ctx, "a@example.test", mail.TestEmail()), "env stays opportunistic")
	in := mailsettings.Input{Host: srv.Host(), Port: srv.Port(), Security: mail.EncryptionStartTLS, Username: "u"}
	err := svc.Test(ctx, in, "a@example.test")
	requireCode(t, err, "mail_failed")
	require.Contains(t, err.Error(), "STARTTLS")
}

func TestUnreadableRow(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	envSrv := mailtest.Start(t, mailtest.Options{})
	in := inputFor(srv)
	in.Username, in.Password = "user", ptr("saved-secret")
	require.NoError(t, newService(t, db, box(t, "a"), nil).Save(ctx, in))

	svc := newService(t, db, box(t, "b"), envFor(envSrv))
	require.Error(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
	require.Empty(t, envSrv.Messages())
	require.Zero(t, envSrv.Conns())
	require.False(t, enabled(t, svc))
	configured, err := svc.Configured(ctx, db)
	require.NoError(t, err)
	require.True(t, configured)
	v, err := svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourcePanel, v.Source)
	require.True(t, v.NeedsPassword)
	require.Equal(t, srv.Host(), v.Host)

	// Saving without a password cannot reuse the unreadable one.
	e := requireCode(t, svc.Save(ctx, in2(in, nil)), "password_required")
	require.Equal(t, "The saved password can't be read. Enter it again.", e.Msg)
	// A typed password repairs the row.
	require.NoError(t, svc.Save(ctx, in2(in, ptr("fresh"))))
	require.True(t, enabled(t, svc))
	require.NoError(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
	require.Equal(t, []string{"user:fresh"}, srv.Auths())

	// So does dropping the username.
	require.NoError(t, newService(t, db, box(t, "a"), nil).Save(ctx, in2(in, ptr("x"))))
	other := newService(t, db, box(t, "b"), nil)
	require.False(t, enabled(t, other))
	noUser := inputFor(srv)
	require.NoError(t, other.Save(ctx, noUser))
	require.True(t, enabled(t, other))
}

func in2(in mailsettings.Input, pw *string) mailsettings.Input {
	in.Password = pw
	return in
}

func TestRowWithoutPasswordSurvivesKeyChange(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{})
	require.NoError(t, newService(t, db, box(t, "a"), nil).Save(ctx, inputFor(srv)))
	svc := newService(t, db, box(t, "b"), nil)
	require.True(t, enabled(t, svc))
	v, err := svc.View(ctx)
	require.NoError(t, err)
	require.False(t, v.NeedsPassword)
}

func TestMalformedRowIsUnreadable(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	envSrv := mailtest.Start(t, mailtest.Options{})
	require.NoError(t, settings.New(db).SetString(ctx, mailsettings.Key, "{not json"))
	svc := newService(t, db, box(t, "a"), envFor(envSrv))
	require.Error(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
	require.Zero(t, envSrv.Conns())
	require.False(t, enabled(t, svc))
	v, err := svc.View(ctx)
	require.NoError(t, err)
	require.Equal(t, mailsettings.SourcePanel, v.Source)
	require.True(t, v.NeedsPassword)
	configured, err := svc.Configured(ctx, db)
	require.NoError(t, err)
	require.True(t, configured)
	require.NoError(t, svc.Save(ctx, inputFor(envSrv)))
	require.True(t, enabled(t, svc))
}

func TestLookupErrorDoesNotUseEnv(t *testing.T) {
	db := testutil.NewEnt(t)
	envSrv := mailtest.Start(t, mailtest.Options{})
	svc := newService(t, db, box(t, "a"), envFor(envSrv))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
	_, err := svc.Configured(ctx, db)
	require.Error(t, err)
	_, err = svc.View(ctx)
	require.Error(t, err)
	_, err = svc.Enabled(ctx)
	require.Error(t, err)
	require.Zero(t, envSrv.Conns())
}

func TestTestSavesNothing(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	svc := newService(t, db, box(t, "a"), nil)
	srv := mailtest.Start(t, mailtest.Options{})
	require.NoError(t, svc.Test(ctx, inputFor(srv), "to@example.test"))
	require.Len(t, srv.Messages(), 1)
	require.Equal(t, "to@example.test", srv.Messages()[0].To)
	_, ok, err := settings.New(db).Lookup(ctx, mailsettings.Key)
	require.NoError(t, err)
	require.False(t, ok)

	bad := mailtest.Start(t, mailtest.Options{RejectRcpt: "550 no such user"})
	err = svc.Test(ctx, inputFor(bad), "to@example.test")
	e := requireCode(t, err, "mail_failed")
	require.Equal(t, 422, e.Status)
	require.Contains(t, e.Msg, "no such user")
	require.NotContains(t, e.Msg, "mail:")
}

func base64Of(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestMalformedRowRepair(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewEnt(t)
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	store := settings.New(db)
	svc := newService(t, db, box(t, "a"), nil)
	require.NoError(t, store.SetString(ctx, mailsettings.Key, "{not json"))

	in := inputFor(srv)
	in.Username = "user"
	e := requireCode(t, svc.Save(ctx, in), "password_required")
	require.Equal(t, "The saved password can't be read. Enter it again.", e.Msg)
	requireCode(t, svc.Test(ctx, in, "to@example.test"), "password_required")
	raw, _, err := store.Lookup(ctx, mailsettings.Key)
	require.NoError(t, err)
	require.Equal(t, "{not json", raw)
	require.Zero(t, srv.Conns())
	require.False(t, enabled(t, svc))

	in.Password = ptr("typed")
	require.NoError(t, svc.Save(ctx, in))
	require.True(t, enabled(t, svc))

	require.NoError(t, store.SetString(ctx, mailsettings.Key, "{not json"))
	require.NoError(t, svc.Save(ctx, inputFor(srv)))
	require.True(t, enabled(t, svc))
}

func TestUnusableRowIsUnreadable(t *testing.T) {
	for _, raw := range []string{"null", "{}"} {
		t.Run(raw, func(t *testing.T) {
			ctx := context.Background()
			db := testutil.NewEnt(t)
			envSrv := mailtest.Start(t, mailtest.Options{Auth: true})
			require.NoError(t, settings.New(db).SetString(ctx, mailsettings.Key, raw))
			svc := newService(t, db, box(t, "a"), envFor(envSrv))
			require.False(t, enabled(t, svc))
			configured, err := svc.Configured(ctx, db)
			require.NoError(t, err)
			require.True(t, configured)
			require.Error(t, svc.Send(ctx, "a@example.test", mail.TestEmail()))
			require.Zero(t, envSrv.Conns())
			v, err := svc.View(ctx)
			require.NoError(t, err)
			require.Equal(t, mailsettings.SourcePanel, v.Source)
			require.True(t, v.NeedsPassword)
		})
	}
}
