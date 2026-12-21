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
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	nebmail "github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/testutil"
)

const (
	forgotPath = "/v1/auth/password/forgot"
	resetPath  = "/v1/auth/password/reset"
)

// resetApp starts an app whose workers send reset mail, and points the panel at a test SMTP server.
func resetApp(t *testing.T) *testutil.App {
	t.Helper()
	setup := func(w *river.Workers, d *httpapi.Deps, _ *fake.Server) {
		auth.RegisterResetJobs(w, auth.ResetJobOptions{Auth: auth.New(d.Ent, ext.Defaults(nil).Registration), Mail: d.MailSettings, BaseURL: d.Config.BaseURL})
	}
	return testutil.NewAppWithWorkers(t, setup)
}

func enableMail(t *testing.T, app *testutil.App) *mailtest.Server {
	t.Helper()
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	res := app.LoginAdmin().Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	require.Equal(t, http.StatusOK, res.StatusCode, app.Body(res))
	return srv
}

func resetJobs(t *testing.T, app *testutil.App) int {
	t.Helper()
	var n int
	require.NoError(t, app.SQL.QueryRowContext(t.Context(), `select count(*) from river_job where kind = 'password_reset_mail'`).Scan(&n))
	return n
}

// plainBody returns the decoded text/plain part of a raw message.
func plainBody(t *testing.T, raw string) string {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		require.NoError(t, err)
		if !strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") {
			continue
		}
		b, err := io.ReadAll(p) // NextPart already undoes quoted-printable
		require.NoError(t, err)
		return string(b)
	}
}

// A token may start with two hex digits, which a second quoted-printable decode would eat.
func TestPlainBodyDecodesOnce(t *testing.T) {
	const link = "https://panel.example.test/reset-password#token=AB12_xyz"
	srv := mailtest.Start(t, mailtest.Options{})
	c := nebmail.Config{Host: srv.Host(), Port: srv.Port(), Security: nebmail.EncryptionNone, From: "nebla@example.test"}
	require.NoError(t, nebmail.NewSMTP(c, "").Send(t.Context(), "a@example.test", nebmail.ResetLink(link)))
	require.Equal(t, link, mailedLink(t, srv, "a@example.test"))
}

var resetLinkRE = regexp.MustCompile(`https?://\S+`)

// mailedLink waits for a message to to and returns the reset link in it.
func mailedLink(t *testing.T, srv *mailtest.Server, to string) string {
	t.Helper()
	var link string
	require.Eventually(t, func() bool {
		for _, m := range srv.Messages() {
			if m.To == to {
				link = resetLinkRE.FindString(plainBody(t, m.Data))
				return link != ""
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	return link
}

func postForgot(app *testutil.App, email, host string) *http.Response {
	req := newJSONRequest(app, forgotPath, map[string]string{"email": email})
	if host != "" {
		req.Host = host
	}
	return app.Do(req)
}

func newJSONRequest(app *testutil.App, path string, body any) *http.Request {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, app.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestForgotSameForKnownAndUnknown(t *testing.T) {
	app := resetApp(t)
	enableMail(t, app)
	app.CreateUser("known@example.test", false)
	var heads []http.Header
	for _, email := range []string{"known@example.test", "nobody@example.test"} {
		res := postForgot(app, email, "")
		require.Equal(t, http.StatusNoContent, res.StatusCode)
		require.Empty(t, app.Body(res))
		h := res.Header.Clone()
		h.Del("Date")
		for k := range h {
			if strings.HasPrefix(k, "Ratelimit-") {
				h.Del(k)
			}
		}
		heads = append(heads, h)
	}
	require.Equal(t, heads[0], heads[1])
	require.Equal(t, 2, resetJobs(t, app))
}

func TestForgotNotConfigured(t *testing.T) {
	app := resetApp(t)
	app.CreateUser("known@example.test", false)
	for _, email := range []string{"known@example.test", "nobody@example.test"} {
		res := postForgot(app, email, "")
		require.Equal(t, http.StatusNotFound, res.StatusCode)
		require.Contains(t, app.Body(res), "not_found")
	}
	require.Zero(t, resetJobs(t, app))
}

func TestForgotDatabaseError(t *testing.T) {
	app := resetApp(t)
	enableMail(t, app)
	app.CreateUser("known@example.test", false)
	_, err := app.SQL.ExecContext(t.Context(), `alter table settings rename to settings_gone`)
	require.NoError(t, err)
	for _, email := range []string{"known@example.test", "nobody@example.test"} {
		res := postForgot(app, email, "")
		require.Equal(t, http.StatusInternalServerError, res.StatusCode)
		require.JSONEq(t, `{"error":{"code":"internal_error","message":"internal error"}}`, app.Body(res))
	}
	require.Zero(t, resetJobs(t, app))
}

func TestForgotInvalidEmail(t *testing.T) {
	app := resetApp(t)
	enableMail(t, app)
	for _, email := range []string{"nope", strings.Repeat("a", 250) + "@example.test"} {
		res := postForgot(app, email, "")
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
		require.Contains(t, app.Body(res), "invalid_input")
	}
	require.Zero(t, resetJobs(t, app))
}

func TestForgotIgnoresHostHeader(t *testing.T) {
	app := resetApp(t)
	srv := enableMail(t, app)
	app.CreateUser("known@example.test", false)
	res := postForgot(app, "known@example.test", "evil.example")
	require.Equal(t, http.StatusNoContent, res.StatusCode)
	require.True(t, strings.HasPrefix(mailedLink(t, srv, "known@example.test"), app.URL+"/reset-password#token="))
}

func TestForgotAndResetShareLimit(t *testing.T) {
	for _, forgotCalls := range []int{6, 10} {
		app := resetApp(t)
		enableMail(t, app)
		for range forgotCalls {
			res := postForgot(app, "nobody@example.test", "")
			require.Equal(t, http.StatusNoContent, res.StatusCode)
		}
		for range 10 - forgotCalls {
			res := app.PostJSON(resetPath, map[string]string{"token": "junk", "password": testutil.Password})
			require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
		}
		res := postForgot(app, "nobody@example.test", "")
		require.Equal(t, http.StatusTooManyRequests, res.StatusCode)
		require.Contains(t, app.Body(res), "rate_limited")
		res = app.PostJSON(resetPath, map[string]string{"token": "junk", "password": testutil.Password})
		require.Equal(t, http.StatusTooManyRequests, res.StatusCode)
		require.Contains(t, app.Body(res), "rate_limited")
	}
}

func TestResetEndToEnd(t *testing.T) {
	app := resetApp(t)
	srv := enableMail(t, app)
	app.CreateUser("known@example.test", false)
	old := app.Login("known@example.test")
	require.Equal(t, http.StatusOK, old.Get("/v1/me").StatusCode)

	require.Equal(t, http.StatusNoContent, postForgot(app, "known@example.test", "").StatusCode)
	link, err := url.Parse(mailedLink(t, srv, "known@example.test"))
	require.NoError(t, err)
	values, err := url.ParseQuery(link.Fragment)
	require.NoError(t, err)
	token := values.Get("token")
	require.NotEmpty(t, token)

	const password = "a-brand-new-password"
	res := app.PostJSON(resetPath, map[string]string{"token": token, "password": password})
	require.Equal(t, http.StatusNoContent, res.StatusCode, app.Body(res))
	require.Empty(t, res.Header.Values("Set-Cookie"))

	require.Equal(t, http.StatusUnauthorized, old.Get("/v1/me").StatusCode)
	res = app.PostJSON("/v1/auth/login", map[string]string{"email": "known@example.test", "password": password})
	require.Equal(t, http.StatusOK, res.StatusCode)
	res = app.PostJSON(resetPath, map[string]string{"token": token, "password": password})
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode)
	require.Contains(t, app.Body(res), "invalid_reset_token")
}
