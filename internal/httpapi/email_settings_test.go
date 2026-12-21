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

package httpapi_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const emailSettingsPath = "/v1/admin/settings/email"

type emailSettingsJSON struct {
	Source       string `json:"source"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Security     string `json:"security"`
	Username     string `json:"username"`
	From         string `json:"from"`
	PasswordSet  bool   `json:"password_set"`
	EnvAvailable bool   `json:"env_available"`
	NeedsPass    bool   `json:"needs_password"`
}

func emailInput(srv *mailtest.Server) map[string]any {
	return map[string]any{"host": srv.Host(), "port": srv.Port(), "security": "none", "username": "mailer", "from": "panel@example.test",
		"password": "s3cret-value"}
}

func TestEmailSettingsAdminOnly(t *testing.T) {
	app := testutil.NewApp(t)
	app.CreateUser("admin@example.com", true)
	app.CreateUser("u@example.com", false)
	u := app.Login("u@example.com")
	tok := app.TokenClient(u.CreateToken(u.CreateProject("Web"), "read_write"))
	anon := app.NewClient()
	body := map[string]any{"host": "mail.example.test", "port": 587, "security": "starttls", "username": "", "from": ""}
	ops := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, emailSettingsPath, nil},
		{http.MethodPut, emailSettingsPath, body},
		{http.MethodDelete, emailSettingsPath, nil},
		{http.MethodPost, emailSettingsPath + "/test", body},
	}
	for _, op := range ops {
		res := u.Send(op.method, op.path, op.body)
		require.Equal(t, http.StatusForbidden, res.StatusCode, "%s %s", op.method, op.path)
		res.Body.Close()
		res = tok.Send(op.method, op.path, op.body)
		require.Equal(t, http.StatusUnauthorized, res.StatusCode, "token %s %s", op.method, op.path)
		res.Body.Close()
		res = anon.Send(op.method, op.path, op.body)
		require.Equal(t, http.StatusUnauthorized, res.StatusCode, "anonymous %s %s", op.method, op.path)
		res.Body.Close()
	}
}

func TestEmailSettingsRoundTrip(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{Auth: true})

	res := admin.Get(emailSettingsPath)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.JSONEq(t, `{"source":"none","host":"","port":587,"security":"starttls","username":"","from":"","password_set":false,"env_available":false,"needs_password":false}`,
		app.Body(res))

	res = admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	raw := app.Body(res)
	require.Equal(t, http.StatusOK, res.StatusCode, raw)
	require.NotContains(t, raw, "s3cret-value")
	saved := decodeBody[emailSettingsJSON](t, raw)
	require.Equal(t, emailSettingsJSON{Source: "panel", Host: srv.Host(), Port: srv.Port(), Security: "none", Username: "mailer",
		From: "panel@example.test", PasswordSet: true}, saved)

	res = admin.Get(emailSettingsPath)
	raw = app.Body(res)
	require.NotContains(t, raw, "s3cret-value")
	require.Equal(t, saved, decodeBody[emailSettingsJSON](t, raw))

	res = admin.Send(http.MethodDelete, emailSettingsPath, nil)
	require.Equal(t, http.StatusNoContent, res.StatusCode)
	res.Body.Close()
	res = admin.Get(emailSettingsPath)
	require.Equal(t, "none", decodeBody[emailSettingsJSON](t, app.Body(res)).Source)
}

func TestEmailSettingsInvalidInput(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	for name, in := range map[string]map[string]any{
		"security": {"host": "mail.example.test", "port": 587, "security": "ssl", "username": "", "from": ""},
		"port":     {"host": "mail.example.test", "port": 70000, "security": "tls", "username": "", "from": ""},
		"host":     {"host": "", "port": 587, "security": "tls", "username": "", "from": ""},
	} {
		res := admin.Send(http.MethodPut, emailSettingsPath, in)
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		require.Equal(t, "invalid_input", errCode(t, app, res), name)
	}
}

func TestEmailSettingsTestSendsToCaller(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{Auth: true})

	res := admin.Send(http.MethodPost, emailSettingsPath+"/test", emailInput(srv))
	require.Equal(t, http.StatusNoContent, res.StatusCode, app.Body(res))
	res.Body.Close()
	msgs := srv.Messages()
	require.Len(t, msgs, 1)
	require.Equal(t, "admin@example.com", msgs[0].To)
	require.Equal(t, []string{"mailer:s3cret-value"}, srv.Auths())

	res = admin.Get(emailSettingsPath)
	require.Equal(t, "none", decodeBody[emailSettingsJSON](t, app.Body(res)).Source, "testing does not save")

	bad := emailInput(srv)
	bad["port"] = 1
	res = admin.Send(http.MethodPost, emailSettingsPath+"/test", bad)
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Equal(t, "mail_failed", errCode(t, app, res))
}

func TestEmailSettingsTestHidesCredentials(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	for name, tc := range map[string]struct {
		opts mailtest.Options
		want string
	}{
		"no AUTH": {mailtest.Options{EchoUnknown: true}, "does not offer AUTH"},
		"refused": {mailtest.Options{Auth: true, RejectAuth: 535}, "code 535"},
	} {
		res := admin.Send(http.MethodPost, emailSettingsPath+"/test", emailInput(mailtest.Start(t, tc.opts)))
		raw := app.Body(res)
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, name)
		require.Contains(t, raw, "mail_failed", name)
		require.Contains(t, raw, tc.want, name)
		require.NotContains(t, raw, "s3cret-value", name)
		require.NotContains(t, raw, base64.StdEncoding.EncodeToString([]byte("\x00mailer\x00s3cret-value")), name)
	}
}

func TestEmailSettingsInternalErrorIsGeneric(t *testing.T) {
	app := testutil.NewApp(t, func(d *httpapi.Deps) { d.Config.SecretKey = []byte("short") })
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{})
	res := admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	raw := app.Body(res)
	require.Equal(t, http.StatusInternalServerError, res.StatusCode, raw)
	require.JSONEq(t, `{"error":{"code":"internal_error","message":"internal error"}}`, raw)
}

func TestManifestPasswordResetEnabled(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{})
	enabled := func() bool {
		t.Helper()
		res := app.Get("/v1/ui/manifest")
		require.Equal(t, http.StatusOK, res.StatusCode)
		return decodeBody[struct {
			Enabled bool `json:"password_reset_enabled"`
		}](t, app.Body(res)).Enabled
	}
	require.False(t, enabled())

	in := emailInput(srv)
	delete(in, "password")
	in["username"] = ""
	res := admin.Send(http.MethodPut, emailSettingsPath, in)
	require.Equal(t, http.StatusOK, res.StatusCode, app.Body(res))
	res.Body.Close()
	require.True(t, enabled())

	require.NoError(t, settings.New(app.Ent).SetString(context.Background(), mailsettings.Key, "{not json"))
	require.False(t, enabled(), "an unreadable row is not usable")
}

func TestManifestReportsMailSettingsError(t *testing.T) {
	closed := testutil.NewEnt(t)
	require.NoError(t, closed.Close())
	app := testutil.NewApp(t, func(d *httpapi.Deps) {
		d.MailSettings = mailsettings.New(mailsettings.Options{Settings: settings.New(closed)})
	})
	res := app.Get("/v1/ui/manifest")
	require.Equal(t, http.StatusInternalServerError, res.StatusCode)
	require.Contains(t, app.Body(res), "internal_error")
}

func TestInviteUsesPanelSettings(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	res := admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	require.Equal(t, http.StatusOK, res.StatusCode, app.Body(res))
	res.Body.Close()

	admin.Invite(admin.CreateProject("p"), "new@example.test", "member")
	msgs := srv.Messages()
	require.Len(t, msgs, 1)
	require.Equal(t, "new@example.test", msgs[0].To)
	require.True(t, strings.Contains(msgs[0].Data, "invite"), msgs[0].Data)
}
