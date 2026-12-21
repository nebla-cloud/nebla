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
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

type inbox struct {
	mu       sync.Mutex
	emails   []string
	messages []mail.Message
}

func (i *inbox) Send(_ context.Context, to string, m mail.Message) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.emails = append(i.emails, to)
	i.messages = append(i.messages, m)
	return nil
}

func (i *inbox) config(d *httpapi.Deps) {
	d.Config.SMTPURL = "smtp://mail.example.test"
	d.Mail = i
}

func (i *inbox) last(t *testing.T, to string) mail.Message {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	require.NotEmpty(t, i.messages)
	require.Equal(t, to, i.emails[len(i.emails)-1])
	return i.messages[len(i.messages)-1]
}

func (i *inbox) token(t *testing.T, to string) string {
	t.Helper()
	u, err := url.Parse(i.last(t, to).URL)
	require.NoError(t, err)
	values, err := url.ParseQuery(u.Fragment)
	require.NoError(t, err)
	require.NotEmpty(t, values.Get("token"))
	return values.Get("token")
}

func TestEmailSignup(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	enableSelfSignup(t, app)
	const email = "guest@example.test"
	creds := map[string]string{"email": email, "password": testutil.Password, "name": "Guest"}
	require.Equal(t, 422, app.PostJSON("/v1/signup", creds).StatusCode)
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email}).StatusCode)
	token := in.token(t, email)
	creds["verification_token"] = token
	creds["email"] = "another@example.test"
	require.Equal(t, 422, app.PostJSON("/v1/signup", creds).StatusCode)
	creds["email"] = email
	res := app.PostJSON("/v1/signup", creds)
	require.Equal(t, 201, res.StatusCode, app.Body(res))
	require.NotEmpty(t, res.Cookies())
	require.Equal(t, "Welcome to Nebla", in.last(t, email).Title)
	require.Equal(t, 422, app.PostJSON("/v1/signup", creds).StatusCode)
}

func TestEmailInviteAndAccess(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	owner := app.LoginAdmin()
	project := owner.CreateProject("hexy-lab")
	const email = "guest@example.test"
	invite := owner.Invite(project, email, "member")
	require.Contains(t, in.last(t, email).URL, invite)
	path := "/v1/invites/" + invite + "/accept"
	b := map[string]string{"name": "Guest", "password": testutil.Password}
	require.Equal(t, 422, app.PostJSON(path, b).StatusCode)
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email, "invite_token": invite}).StatusCode)
	b["verification_token"] = in.token(t, email)
	require.Equal(t, 200, app.PostJSON(path, b).StatusCode)
	require.Equal(t, "Welcome to Nebla", in.last(t, email).Title)
	id, err := app.Ent.User.Query().Where(user.Email(email)).OnlyID(t.Context())
	require.NoError(t, err)
	member := "/v1/projects/" + itoa(project) + "/members/" + itoa(id)
	require.Equal(t, 200, owner.Send("PUT", member, map[string]string{"role": "read_only"}).StatusCode)
	require.Contains(t, in.last(t, email).Title, "role")
	require.Equal(t, 204, owner.Send("DELETE", member, nil).StatusCode)
	require.Contains(t, in.last(t, email).Title, "access removed")
}

func TestEmailLinkExpiry(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	enableSelfSignup(t, app)
	const email = "guest@example.test"
	body := map[string]string{"email": email}
	for range 2 {
		require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", body).StatusCode)
	}
	require.Equal(t, 429, app.PostJSON("/v1/auth/request-verification", body).StatusCode)
	_, err := app.Ent.EmailVerification.Update().SetExpiresAt(time.Now().Add(-time.Minute)).Save(t.Context())
	require.NoError(t, err)
	require.Equal(t, 422, app.PostJSON("/v1/signup", map[string]string{"email": email, "name": "G", "password": testutil.Password, "verification_token": in.token(t, email)}).StatusCode)
}

func TestEmailAdminAndChange(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	admin := app.LoginAdmin()
	const email = "staff@example.test"
	creds := map[string]string{"email": email, "name": "Staff", "password": testutil.Password}
	res := admin.Send("POST", "/v1/admin/users", creds)
	require.Equal(t, 201, res.StatusCode, app.Body(res))
	blocked := app.PostJSON("/v1/auth/login", creds)
	require.Equal(t, 403, blocked.StatusCode)
	require.Equal(t, "email_verification_required", errCode(t, app, blocked))
	confirm := func(email, token string) int {
		return app.PostJSON("/v1/auth/verify-email", map[string]string{"token": token, "email": email}).StatusCode
	}
	token := in.token(t, email)
	require.Equal(t, 422, confirm("unrelated@example.test", token))
	require.Equal(t, 204, confirm(email, token))
	require.Equal(t, 422, confirm(email, token))
	client := app.Login(email)
	const next = "changed@example.test"
	id, err := app.Ent.User.Query().Where(user.Email(email)).OnlyID(t.Context())
	require.NoError(t, err)
	res = admin.Send("PUT", "/v1/admin/users/"+itoa(id), map[string]any{"email": next, "name": "Staff", "is_admin": false})
	require.Equal(t, 200, res.StatusCode, app.Body(res))
	require.Contains(t, app.Body(client.Get("/v1/me")), email)
	token = in.token(t, next)
	require.Equal(t, 204, confirm(next, token))
	require.Equal(t, 401, client.Get("/v1/me").StatusCode)
	require.Equal(t, "Email address changed", in.last(t, email).Title)
	client = app.Login(next)
	require.Equal(t, 204, client.Send("POST", "/v1/me/password", map[string]string{"current_password": testutil.Password, "new_password": "very-new-password"}).StatusCode)
	require.Equal(t, "Password changed", in.last(t, next).Title)
}

func TestEmailSecurityNotices(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config, testutil.Localhost)
	admin := app.LoginAdmin()
	const email = "member@example.test"
	u := app.CreateUser(email, false)
	cl := app.Login(email)
	require.Equal(t, 401, cl.Send("POST", "/v1/me/password", map[string]string{"current_password": "wrong", "new_password": "this-is-long-enough"}).StatusCode)
	require.Empty(t, in.messages)
	addPasskey(t, app, cl)
	require.Equal(t, mail.PasskeyAdded.Title, in.last(t, email).Title)
	keys := decodeJSON[struct{ Passkeys []struct{ ID int64 } }](t, app, cl.Get("/v1/me/passkeys"), 200)
	require.Equal(t, 204, cl.Send("DELETE", "/v1/me/passkeys/"+itoa(keys.Passkeys[0].ID), nil).StatusCode)
	require.Equal(t, mail.PasskeyRemoved.Title, in.last(t, email).Title)
	enroll := func() string {
		data := decodeJSON[struct{ Secret string }](t, app, cl.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": testutil.Password}), 200)
		code, err := totp.GenerateCode(data.Secret, time.Now())
		require.NoError(t, err)
		require.Equal(t, 204, cl.Send("POST", "/v1/auth/totp/verify", map[string]string{"code": code}).StatusCode)
		require.Equal(t, mail.TOTPEnabled.Title, in.last(t, email).Title)
		return code
	}
	code := enroll()
	require.Equal(t, 204, cl.Send("POST", "/v1/auth/totp/disable", map[string]string{"code": code, "password": testutil.Password}).StatusCode)
	require.Equal(t, mail.TOTPDisabled.Title, in.last(t, email).Title)
	addPasskey(t, app, cl)
	enroll()
	path := "/v1/admin/users/" + itoa(u.ID)
	require.Equal(t, 204, admin.Send("DELETE", path+"/totp", nil).StatusCode)
	require.Equal(t, mail.TOTPReset.Title, in.last(t, email).Title)
	require.Equal(t, 204, admin.Send("DELETE", path+"/passkeys", nil).StatusCode)
	require.Equal(t, mail.PasskeysReset.Title, in.last(t, email).Title)
	const pw = "a-new-secret-password"
	require.Equal(t, 204, admin.Send("POST", path+"/password", map[string]any{"password": pw, "remove_passkeys": false}).StatusCode)
	m := in.last(t, email)
	require.Equal(t, mail.PasswordReset.Title, m.Title)
	require.NotContains(t, m.Body, pw)
}

func TestEmailFirstAdminAndDisabled(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	b := map[string]string{"email": "owner@example.test", "name": "Owner", "password": testutil.Password}
	require.Equal(t, 201, app.PostJSON("/v1/setup", b).StatusCode)
	app.Login(b["email"])
	require.Empty(t, in.messages)
	require.Contains(t, app.Body(app.Get("/v1/ui/manifest")), `"email_verification":true`)
	off := testutil.NewApp(t)
	require.Equal(t, 404, off.PostJSON("/v1/auth/request-verification", b).StatusCode)
	require.Equal(t, 404, off.PostJSON("/v1/auth/verify-email", map[string]string{"token": "example", "email": "other@example.test"}).StatusCode)
}

func TestEmailChangeResendRequiresOriginalLink(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	admin := app.LoginAdmin()
	u := app.CreateUser("existing@example.test", false)
	const email = "pending@example.test"
	res := admin.Send("PUT", "/v1/admin/users/"+itoa(u.ID), map[string]any{"name": "User", "email": email, "is_admin": false})
	require.Equal(t, 200, res.StatusCode)
	original := in.token(t, email)
	b := map[string]any{"email": email, "pending": true}
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", b).StatusCode)
	require.Len(t, in.messages, 1, "an unrelated request cannot invalidate a pending email change")
	b["previous_token"] = original
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", b).StatusCode)
	require.Len(t, in.messages, 2)
	require.Equal(t, 422, app.PostJSON("/v1/auth/verify-email", map[string]string{"token": original, "email": email}).StatusCode)
	require.Equal(t, 204, app.PostJSON("/v1/auth/verify-email", map[string]string{"token": in.token(t, email), "email": email}).StatusCode)
}

type unavailableMail struct{}

func (unavailableMail) Send(context.Context, string, mail.Message) error {
	return errors.New("test SMTP outage")
}

func TestEmailDeliveryFailure(t *testing.T) {
	app := testutil.NewApp(t, func(d *httpapi.Deps) { d.Config.SMTPURL = "smtp://mail.example.test"; d.Mail = unavailableMail{} })
	enableSelfSignup(t, app)
	const email = "offline@example.test"
	res := app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email})
	require.Equal(t, 503, res.StatusCode)
	require.NotContains(t, app.Body(res), "test SMTP outage")
	require.Zero(t, app.Ent.EmailVerification.Query().CountX(t.Context()), "unsent proof must not remain redeemable")
	cl := app.Login("admin@example.com")
	require.Equal(t, 204, cl.Send("POST", "/v1/me/password", map[string]string{"current_password": testutil.Password, "new_password": "replacement-password"}).StatusCode)
}

func TestEmailConcurrentSignup(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	enableSelfSignup(t, app)
	const email = "person+tag@example.test"
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email}).StatusCode)
	require.Contains(t, in.last(t, email).URL, "person%2Btag%40example.test")
	b := map[string]string{"email": email, "name": "Guest", "password": testutil.Password, "verification_token": in.token(t, email)}
	statuses := make(chan int, 2)
	for range 2 {
		go func() {
			res := app.PostJSON("/v1/signup", b)
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	require.ElementsMatch(t, []int{201, 422}, []int{<-statuses, <-statuses})
}

func manifestVerification(t *testing.T, app *testutil.App) bool {
	t.Helper()
	return decodeJSON[struct {
		On bool `json:"email_verification"`
	}](t, app, app.Get("/v1/ui/manifest"), 200).On
}

func TestPanelEmailTurnsOnVerification(t *testing.T) {
	app := testutil.NewApp(t)
	enableSelfSignup(t, app)
	admin := app.Login("admin@example.com")
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	signup := func(email string) int {
		t.Helper()
		res := app.PostJSON("/v1/signup", map[string]string{"email": email, "password": testutil.Password, "name": "Guest"})
		res.Body.Close()
		return res.StatusCode
	}
	request := map[string]string{"email": "guest@example.test"}

	require.Equal(t, 201, signup("before@example.test"))
	require.False(t, manifestVerification(t, app))
	require.Equal(t, 404, app.PostJSON("/v1/auth/request-verification", request).StatusCode)

	res := admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	require.Equal(t, 200, res.StatusCode, app.Body(res))
	require.Equal(t, 422, signup("guest@example.test"))
	require.True(t, manifestVerification(t, app))
	require.Empty(t, srv.Messages())
	require.Equal(t, 204, app.PostJSON("/v1/auth/request-verification", request).StatusCode)
	msgs := srv.Messages()
	require.Len(t, msgs, 1)
	require.Equal(t, "guest@example.test", msgs[0].To)

	require.Equal(t, 204, admin.Send(http.MethodDelete, emailSettingsPath, nil).StatusCode)
	require.Equal(t, 201, signup("guest@example.test"))
	require.False(t, manifestVerification(t, app))
}

func TestUnreadableEmailKeepsVerification(t *testing.T) {
	app := testutil.NewApp(t)
	enableSelfSignup(t, app)
	admin := app.Login("admin@example.com")
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	res := admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
	require.Equal(t, 200, res.StatusCode, app.Body(res))
	staff := map[string]string{"email": "staff@example.test", "name": "Staff", "password": testutil.Password}
	require.Equal(t, 201, admin.Send(http.MethodPost, "/v1/admin/users", staff).StatusCode)

	require.NoError(t, settings.New(app.Ent).SetString(t.Context(), mailsettings.Key, "{not json"))
	require.True(t, manifestVerification(t, app))
	require.Equal(t, 422, app.PostJSON("/v1/signup",
		map[string]string{"email": "guest@example.test", "password": testutil.Password, "name": "Guest"}).StatusCode)
	res = app.PostJSON("/v1/auth/login", staff)
	require.Equal(t, 403, res.StatusCode)
	require.Equal(t, "email_verification_required", errCode(t, app, res))
	require.Equal(t, 503, app.PostJSON("/v1/auth/request-verification", map[string]string{"email": "guest@example.test"}).StatusCode)
	require.Equal(t, 503, app.PostJSON("/v1/auth/request-verification", map[string]any{"email": staff["email"], "pending": true}).StatusCode)
}

func TestEmailGateDatabaseErrorFailsRequests(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	owner := app.CreateUser("owner@example.test", true)
	invite := admin.Invite(admin.CreateProject("p"), "guest@example.test", "member")
	_, err := app.Pool.Exec(t.Context(), "ALTER TABLE settings RENAME TO settings_gone")
	require.NoError(t, err)

	creds := map[string]string{"email": owner.Email, "name": "N", "password": testutil.Password}
	fresh := map[string]string{"email": "new@example.test", "name": "N", "password": testutil.Password}
	for name, res := range map[string]*http.Response{
		"manifest":             app.Get("/v1/ui/manifest"),
		"request-verification": app.PostJSON("/v1/auth/request-verification", map[string]any{"email": owner.Email, "pending": true}),
		"verify-email":         app.PostJSON("/v1/auth/verify-email", map[string]string{"email": owner.Email, "token": "x"}),
		"login":                app.PostJSON("/v1/auth/login", creds),
		"invite accept":        app.PostJSON("/v1/invites/"+invite+"/accept", map[string]string{"name": "N", "password": testutil.Password}),
		"admin create":         admin.Send(http.MethodPost, "/v1/admin/users", fresh),
		"admin email change": admin.Send(http.MethodPut, "/v1/admin/users/"+itoa(owner.ID),
			map[string]any{"name": "N", "email": "changed@example.test", "is_admin": true}),
	} {
		require.Equal(t, 500, res.StatusCode, "%s: %s", name, app.Body(res))
	}
	require.Equal(t, 2, app.Ent.User.Query().CountX(t.Context()))
	require.Equal(t, owner.Email, app.Ent.User.GetX(t.Context(), owner.ID).Email)
}

func TestPanelEmailBlocksPendingPasskeyLogin(t *testing.T) {
	app := testutil.NewApp(t, testutil.Localhost)
	admin := app.LoginAdmin()
	srv := mailtest.Start(t, mailtest.Options{Auth: true})
	configure := func() {
		t.Helper()
		res := admin.Send(http.MethodPut, emailSettingsPath, emailInput(srv))
		require.Equal(t, 200, res.StatusCode, app.Body(res))
	}
	remove := func() {
		t.Helper()
		require.Equal(t, 204, admin.Send(http.MethodDelete, emailSettingsPath, nil).StatusCode)
	}
	const email = "staff@example.test"
	configure()
	require.Equal(t, 201, admin.Send(http.MethodPost, "/v1/admin/users",
		map[string]string{"email": email, "name": "Staff", "password": testutil.Password}).StatusCode)
	remove()
	key := addPasskey(t, app, app.Login(email))
	login := func() *http.Response {
		t.Helper()
		ch := decodeJSON[challenge](t, app, app.PostJSON("/v1/auth/passkey/begin", nil), 200)
		return app.PostJSON("/v1/auth/passkey/finish", map[string]any{"challenge_id": ch.ChallengeID, "credential": key.Assert(ch.Options)})
	}

	configure()
	before := app.Ent.Session.Query().CountX(t.Context())
	res := login()
	require.Equal(t, 403, res.StatusCode)
	require.Empty(t, res.Cookies())
	require.Equal(t, "email_verification_required", errCode(t, app, res))
	require.Equal(t, before, app.Ent.Session.Query().CountX(t.Context()))
	remove()
	require.Equal(t, 200, login().StatusCode)
	require.Equal(t, before+1, app.Ent.Session.Query().CountX(t.Context()))
}
