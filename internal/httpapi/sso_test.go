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
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/session"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type ssoEnv struct {
	*testutil.App
	t     *testing.T
	idp   *testutil.OIDC
	admin *testutil.Client
}

func (e *ssoEnv) settings(over map[string]any) map[string]any {
	in := map[string]any{"name": "Authentik", "issuer": e.idp.URL, "client_id": e.idp.ClientID, "client_secret": e.idp.Secret,
		"create_accounts": true, "trust_email": false, "only": false}
	for k, v := range over {
		in[k] = v
	}
	return in
}

func (e *ssoEnv) save(over map[string]any) string {
	e.t.Helper()
	res := e.admin.Send("PUT", "/v1/admin/settings/sso", e.settings(over))
	body := e.Body(res)
	require.Equal(e.t, 200, res.StatusCode, body)
	return body
}

func newSSO(t *testing.T) *ssoEnv {
	t.Helper()
	app := testutil.NewApp(t, testutil.Localhost)
	e := &ssoEnv{App: app, t: t, idp: testutil.NewOIDC(t), admin: app.LoginAdmin()}
	e.save(nil)
	return e
}

var ada = testutil.OIDCUser{Subject: "u-1", Email: "Ada@example.com", Name: "Ada", EmailVerified: true}

// signIn goes through the provider and returns the panel page the browser lands on.
func (e *ssoEnv) signIn(c *testutil.Client, u testutil.OIDCUser, query string) string {
	e.t.Helper()
	e.idp.SignInAs(u)
	res := c.Get("/v1/auth/sso/start" + query)
	res.Body.Close()
	require.True(e.t, strings.HasPrefix(res.Request.URL.String(), e.URL), res.Request.URL)
	return res.Request.URL.RequestURI()
}

func (e *ssoEnv) me(c *testutil.Client) (int, string) {
	res := c.Get("/v1/me")
	return res.StatusCode, e.Body(res)
}

func TestSSOCreatesAnAccountAndSignsIn(t *testing.T) {
	e := newSSO(t)
	c := e.NewClient()
	require.Equal(t, "/p/1/servers?a=b", e.signIn(c, ada, "?next="+url.QueryEscape("/p/1/servers?a=b")))
	code, me := e.me(c)
	require.Equal(t, 200, code)
	for _, want := range []string{`"email":"ada@example.com"`, `"name":"Ada"`, `"is_admin":false`, `"sso_connected":true`, `"password_missing":true`} {
		require.Contains(t, me, want)
	}
	s := e.Ent.Session.Query().Where(session.MethodEQ(session.MethodSSO)).OnlyX(t.Context())
	require.WithinDuration(t, time.Now().Add(24*time.Hour), s.ExpiresAt, time.Minute)

	// The provider's user ID decides, so a new address at the provider is still the same person.
	moved := ada
	moved.Email = "admin@example.com"
	c2 := e.NewClient()
	require.Equal(t, "/", e.signIn(c2, moved, ""))
	_, me = e.me(c2)
	require.Contains(t, me, `"email":"ada@example.com"`)

	// An account without a password can't be used with one.
	for _, pw := range []string{"", testutil.Password} {
		res := e.PostJSON("/v1/auth/login", map[string]string{"email": "ada@example.com", "password": pw})
		require.Equal(t, "invalid_credentials", errCode(t, e.App, res))
	}
	res := c.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": ""})
	require.Equal(t, "invalid_credentials", errCode(t, e.App, res))
}

func TestSSOLoginPageErrors(t *testing.T) {
	e := newSSO(t)
	e.CreateUser("taken@example.com", false)
	noEmail, unverified, blocked := ada, ada, ada
	noEmail.Email, unverified.EmailVerified, blocked.Email = "", false, "ada@other.example"
	res := e.admin.Send("PUT", "/v1/admin/settings", map[string]any{"self_signup": true, "signup_domains": []string{"example.com"}})
	require.Equal(t, 200, res.StatusCode)
	for name, tc := range map[string]struct {
		user testutil.OIDCUser
		set  func(*testutil.OIDC)
		want string
	}{
		"no email":   {noEmail, nil, "sso_email_missing"},
		"unverified": {unverified, nil, "sso_email_unverified"},
		"domain":     {blocked, nil, "email_domain_not_allowed"},
		"denied":     {ada, func(p *testutil.OIDC) { p.Deny = true }, "sso_cancelled"},
		"wrong key":  {ada, func(p *testutil.OIDC) { p.WrongKey = true }, "sso_failed"},
		"nonce":      {ada, func(p *testutil.OIDC) { p.Claims = func(m map[string]any) { m["nonce"] = "x" } }, "sso_failed"},
		"no nonce":   {ada, func(p *testutil.OIDC) { p.Claims = func(m map[string]any) { delete(m, "nonce") } }, "sso_failed"},
		"audience":   {ada, func(p *testutil.OIDC) { p.Claims = func(m map[string]any) { m["aud"] = "other" } }, "sso_failed"},
		"issuer":     {ada, func(p *testutil.OIDC) { p.Claims = func(m map[string]any) { m["iss"] = "https://x.example" } }, "sso_failed"},
		"expired": {ada, func(p *testutil.OIDC) {
			p.Claims = func(m map[string]any) { m["exp"] = time.Now().Add(-time.Hour).Unix() }
		}, "sso_failed"},
		"other person": {ada, func(p *testutil.OIDC) {
			p.ProfileOnly = true
			p.UserInfoClaims = func(m map[string]any) { m["sub"] = "u-2" }
		}, "sso_failed"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.set != nil {
				e.idp.Set(tc.set)
			}
			defer e.idp.Set(func(p *testutil.OIDC) {
				p.Deny, p.WrongKey, p.ProfileOnly, p.Claims, p.UserInfoClaims = false, false, false, nil, nil
			})
			c := e.NewClient()
			require.Equal(t, "/login?next=%2Fprojects&sso_error="+tc.want, e.signIn(c, tc.user, "?next=/projects"))
			code, _ := e.me(c)
			require.Equal(t, 401, code)
		})
	}
	require.Equal(t, 2, e.Ent.User.Query().CountX(t.Context()), "no failure left an account behind")
}

func TestSSOUserInfoAndTrustEmail(t *testing.T) {
	e := newSSO(t)
	e.idp.Set(func(p *testutil.OIDC) { p.ProfileOnly = true })
	require.Equal(t, "/", e.signIn(e.NewClient(), ada, ""))
	e.save(map[string]any{"trust_email": true})
	u := testutil.OIDCUser{Subject: "u-2", Email: "grace@example.com"}
	require.Equal(t, "/", e.signIn(e.NewClient(), u, ""))
	require.Equal(t, "grace", e.Ent.User.Query().Where(user.Email("grace@example.com")).OnlyX(t.Context()).Name)
}

func TestSSOCallbackNeedsItsOwnBrowser(t *testing.T) {
	e := newSSO(t)
	e.idp.SignInAs(ada)
	// Stop before the callback, as an attacker who wants someone else's browser to finish it.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Get(e.URL + "/v1/auth/sso/start")
	require.NoError(t, err)
	cookie := res.Cookies()[0]
	require.True(t, cookie.HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	res, err = hc.Get(res.Header.Get("Location"))
	require.NoError(t, err)
	callback := res.Header.Get("Location")
	expired := "/login?sso_error=sso_expired"

	res, err = hc.Get(callback)
	require.NoError(t, err)
	require.Equal(t, expired, res.Header.Get("Location"))
	victim := e.NewClient()
	victim.Get("/v1/auth/sso/start").Body.Close()
	res = victim.Get(strings.TrimPrefix(callback, e.URL))
	require.Equal(t, expired, res.Request.URL.RequestURI())

	get := func(path string, c *http.Cookie) *http.Response {
		req, err := http.NewRequest("GET", path, nil)
		require.NoError(t, err)
		req.AddCookie(c)
		res, err := hc.Do(req)
		require.NoError(t, err)
		return res
	}
	require.Equal(t, "/", get(callback, cookie).Header.Get("Location"))
	require.Equal(t, "/login?sso_error=sso_failed", get(callback, cookie).Header.Get("Location"), "a code works once")
	// The sign-in cookie can't stand in for a confirmation.
	require.Equal(t, 422, get(e.URL+"/v1/auth/sso/connect", cookie).StatusCode)
}

func TestSSONextStaysInThePanel(t *testing.T) {
	e := newSSO(t)
	for _, next := range []string{"//evil.example", "https://evil.example", "/\\evil.example", "evil", "/" + strings.Repeat("a", 2000), "/%0d%0aX: y\n"} {
		require.Equal(t, "/", e.signIn(e.NewClient(), ada, "?next="+url.QueryEscape(next)), next)
	}
}

func TestSSOConnectsAnExistingAccountOnce(t *testing.T) {
	e := newSSO(t)
	e.CreateUser("ada@example.com", true)
	c := e.NewClient()
	require.Equal(t, "/sso/connect", e.signIn(c, ada, "?next=/admin"))
	code, _ := e.me(c)
	require.Equal(t, 401, code)
	require.JSONEq(t, `{"email":"ada@example.com","has_password":true,"has_passkeys":false,"next":"/admin"}`, e.Body(c.Get("/v1/auth/sso/connect")))

	res := c.Send("POST", "/v1/auth/sso/connect", map[string]string{"password": "wrong-password"})
	require.Equal(t, "invalid_credentials", errCode(t, e.App, res))
	require.False(t, e.Ent.User.Query().Where(user.SSOIssuerNotNil()).ExistX(t.Context()))
	res = c.Send("POST", "/v1/auth/sso/connect", map[string]string{"password": testutil.Password})
	body := e.Body(res)
	require.Equal(t, 200, res.StatusCode, body)
	require.Contains(t, body, `"sso_connected":true`)
	code, me := e.me(c)
	require.Equal(t, 200, code)
	require.Contains(t, me, `"is_admin":true`)
	require.Equal(t, 422, c.Get("/v1/auth/sso/connect").StatusCode, "the confirmation is used up")

	require.Equal(t, "/", e.signIn(e.NewClient(), ada, ""))
	// Someone else at the provider who claims the same address doesn't get the account.
	other := ada
	other.Subject = "u-9"
	require.Equal(t, "/login?sso_error=sso_account_mismatch", e.signIn(e.NewClient(), other, ""))

	// An admin can disconnect it, which signs the person out.
	id := e.Ent.User.Query().Where(user.Email("ada@example.com")).OnlyIDX(t.Context())
	require.Contains(t, e.Body(e.admin.Get("/v1/admin/users")), `"sso_connected":true`)
	require.Equal(t, 204, e.admin.Send("DELETE", "/v1/admin/users/"+itoa(id)+"/sso", nil).StatusCode)
	code, _ = e.me(c)
	require.Equal(t, 401, code)
	require.Equal(t, "/sso/connect", e.signIn(e.NewClient(), ada, ""))
}

func TestSSOConnectFromTheAccountPage(t *testing.T) {
	e := newSSO(t)
	e.CreateUser("bob@example.com", false)
	require.Equal(t, "/login?next=/account", e.signIn(e.NewClient(), ada, "?connect=1"))
	bob := e.Login("bob@example.com")
	// The provider's address doesn't have to match, but the account still has to confirm.
	require.Equal(t, "/sso/connect", e.signIn(bob, ada, "?connect=1"))
	require.Contains(t, e.Body(bob.Get("/v1/auth/sso/connect")), `"next":"/account"`)
	require.Equal(t, 200, bob.Send("POST", "/v1/auth/sso/connect", map[string]string{"password": testutil.Password}).StatusCode)
	require.Equal(t, "/account", e.signIn(bob, ada, "?connect=1"))
	require.Equal(t, "/account?sso_error=sso_already_connected", e.signIn(e.admin, ada, "?connect=1"))
}

func TestSSOExistingAccountsOnly(t *testing.T) {
	e := newSSO(t)
	e.save(map[string]any{"create_accounts": false})
	require.Equal(t, "/login?sso_error=sso_no_account", e.signIn(e.NewClient(), ada, ""))
	require.Equal(t, "/login?next=%2Finvite%2Fnope&sso_error=sso_no_account", e.signIn(e.NewClient(), ada, "?next=/invite/nope"))

	invite := "/invite/" + e.admin.Invite(e.admin.CreateProject("lab"), "ada@example.com", "member")
	eve := testutil.OIDCUser{Subject: "u-3", Email: "eve@example.com", Name: "Eve", EmailVerified: true}
	require.Contains(t, e.signIn(e.NewClient(), eve, "?next="+invite), "sso_no_account", "an invite only lets its own address in")
	c := e.NewClient()
	require.Equal(t, invite, e.signIn(c, ada, "?next="+invite))
	require.Equal(t, 200, c.Send("POST", "/v1/invites/"+strings.TrimPrefix(invite, "/invite/")+"/accept", nil).StatusCode)
}

func TestSSOMeetsTheTwoFactorRule(t *testing.T) {
	e := newSSO(t)
	c := e.NewClient()
	e.signIn(c, ada, "")
	putSettings(t, e.App, e.admin, map[string]any{"require_two_factor": "everyone"})
	_, me := e.me(c)
	require.NotContains(t, me, "two_factor_setup_required")
	require.Equal(t, 200, c.Get("/v1/projects").StatusCode)
}

func TestSSOOnly(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, testutil.Localhost, in.config)
	e := &ssoEnv{App: app, t: t, idp: testutil.NewOIDC(t), admin: app.LoginAdmin()}
	res := e.admin.Send("PUT", "/v1/admin/settings/sso", e.settings(map[string]any{"only": true}))
	require.Equal(t, "sso_not_tested", errCode(t, app, res))
	e.save(nil)
	res = e.admin.Send("PUT", "/v1/admin/settings/sso", e.settings(map[string]any{"only": true}))
	require.Equal(t, "sso_not_tested", errCode(t, app, res))
	putSettings(t, app, e.admin, map[string]any{})
	e.CreateUser("bob@example.com", false)
	e.CreateUser("root@example.com", true)
	invite := e.admin.Invite(e.admin.CreateProject("lab"), "new@example.com", "member")
	bob := e.Login("bob@example.com")
	member := e.NewClient()
	require.Equal(t, "/", e.signIn(member, ada, ""))
	require.Contains(t, e.save(map[string]any{"only": true}), `"only":true`)

	code, _ := e.me(bob)
	require.Equal(t, 401, code, "a member's password session ends")
	code, _ = e.me(member)
	require.Equal(t, 200, code)
	code, _ = e.me(e.admin)
	require.Equal(t, 200, code)
	login := map[string]string{"email": "bob@example.com", "password": testutil.Password}
	require.Equal(t, "sso_required", errCode(t, app, e.PostJSON("/v1/auth/login", login)))
	login["password"] = "wrong-password"
	require.Equal(t, "invalid_credentials", errCode(t, app, e.PostJSON("/v1/auth/login", login)))
	root := e.Login("root@example.com")

	require.Contains(t, e.Body(e.Get("/v1/ui/manifest")), `"sso":{"name":"Authentik","only":true}`)
	require.Contains(t, e.Body(e.Get("/v1/ui/manifest")), `"signup_enabled":false`)
	res = e.PostJSON("/v1/auth/request-verification", map[string]string{"email": "x@example.com"})
	require.Equal(t, "sso_required", errCode(t, app, res))
	res = e.PostJSON("/v1/signup", map[string]string{"email": "x@example.com", "password": testutil.Password, "name": "X"})
	require.Equal(t, "sso_required", errCode(t, app, res))
	res = e.PostJSON("/v1/invites/"+invite+"/accept", map[string]string{"password": testutil.Password, "name": "X"})
	require.Equal(t, "sso_required", errCode(t, app, res))
	for email, want := range map[string]string{"bob@example.com": "", "root@example.com": "root@example.com"} {
		_, to, err := e.Auth.CreateReset(t.Context(), email)
		require.NoError(t, err)
		require.Equal(t, want, to)
	}

	// Connecting an existing account still takes its password.
	b := testutil.OIDCUser{Subject: "u-b", Email: "bob@example.com", EmailVerified: true}
	require.Equal(t, "/sso/connect", e.signIn(bob, b, ""))
	require.Equal(t, 200, bob.Send("POST", "/v1/auth/sso/connect", map[string]string{"password": testutil.Password}).StatusCode)

	// A demoted admin is a member from the next request.
	id := e.Ent.User.Query().Where(user.Email("root@example.com")).OnlyIDX(t.Context())
	res = e.admin.Send("PUT", "/v1/admin/users/"+itoa(id), map[string]any{"name": "R", "email": "root@example.com", "is_admin": false})
	require.Equal(t, 200, res.StatusCode, e.Body(res))
	code, _ = e.me(root)
	require.Equal(t, 401, code)

	// A different client turns it off again, and so does removing SSO.
	e.idp.Set(func(p *testutil.OIDC) { p.ClientID = "other" })
	require.Contains(t, e.save(map[string]any{"only": true}), `"only":false,"secret_set":true,"tested":false`)
	require.Equal(t, 204, e.admin.Send("DELETE", "/v1/admin/settings/sso", nil).StatusCode)
	e.Login("bob@example.com")
	require.Equal(t, "/login?sso_error=sso_unavailable", e.signIn(e.NewClient(), ada, ""))
	require.NotContains(t, e.Body(e.Get("/v1/ui/manifest")), `"sso"`)
}

func TestSSOSettings(t *testing.T) {
	app := testutil.NewApp(t, testutil.Localhost)
	e := &ssoEnv{App: app, t: t, idp: testutil.NewOIDC(t), admin: app.LoginAdmin()}
	require.JSONEq(t, `{"configured":false,"name":"","issuer":"","client_id":"","secret_set":false,"needs_secret":false,"create_accounts":true,
		"trust_email":false,"only":false,"tested":false,"callback_url":"`+e.URL+`/v1/auth/sso/callback"}`, e.Body(e.admin.Get("/v1/admin/settings/sso")))
	put := func(over map[string]any) *http.Response {
		return e.admin.Send("PUT", "/v1/admin/settings/sso", e.settings(over))
	}
	for want, over := range map[string]map[string]any{
		"secret_required":     {"client_secret": nil},
		"sso_provider_failed": {"issuer": e.URL},
	} {
		require.Equal(t, want, errCode(t, app, put(over)))
	}
	for _, over := range []map[string]any{{"name": " "}, {"client_id": ""}, {"issuer": "auth.example.com"}, {"issuer": "http://auth.example.com"},
		{"issuer": "https://a:b@auth.example.com"}, {"issuer": "ftp://localhost"}} {
		require.Equal(t, "invalid_input", errCode(t, app, put(over)), over)
	}
	// The slash and the well-known path people paste are put right.
	for _, issuer := range []string{e.idp.URL + "/", e.idp.URL + "/.well-known/openid-configuration", " " + e.idp.URL} {
		var got struct{ Issuer string }
		require.NoError(t, json.Unmarshal([]byte(e.save(map[string]any{"issuer": issuer})), &got))
		require.Equal(t, e.idp.URL, got.Issuer)
		require.Equal(t, 204, e.admin.Send("DELETE", "/v1/admin/settings/sso", nil).StatusCode)
	}
	e.save(nil)
	body := e.save(map[string]any{"client_secret": nil, "name": "Home"})
	require.Contains(t, body, `"secret_set":true`)
	require.NotContains(t, body, e.idp.Secret)
	row := e.Ent.Setting.GetX(t.Context(), "sso").Value
	require.NotContains(t, row, e.idp.Secret)
	require.Equal(t, "/", e.signIn(e.NewClient(), ada, ""), "the kept secret still works")

	// Another provider never gets the saved secret, and a broken row can be repaired.
	other := testutil.NewOIDC(t)
	require.Equal(t, "secret_required", errCode(t, app, put(map[string]any{"issuer": other.URL, "client_secret": nil})))
	e.Ent.Setting.UpdateOneID("sso").SetValue(strings.Replace(row, `"secret":"`, `"secret":"AAAA`, 1)).ExecX(t.Context())
	require.Contains(t, e.Body(e.admin.Get("/v1/admin/settings/sso")), `"needs_secret":true`)
	require.Equal(t, "/login?sso_error=sso_unavailable", e.signIn(e.NewClient(), ada, ""))
	e.save(nil)
	bob := e.NewClient()
	e.signIn(bob, ada, "")
	require.Equal(t, 403, bob.Get("/v1/admin/settings/sso").StatusCode)
}

func TestSSOConnectWithPasskey(t *testing.T) {
	e := newSSO(t)
	e.CreateUser("ada@example.com", false)
	e.CreateUser("eve@example.com", false)
	au, eve := addPasskey(t, e.App, e.Login("ada@example.com")), addPasskey(t, e.App, e.Login("eve@example.com"))
	c := e.NewClient()
	require.Equal(t, "/sso/connect", e.signIn(c, ada, ""))
	require.Contains(t, e.Body(c.Get("/v1/auth/sso/connect")), `"has_passkeys":true`)
	confirm := func(a *testutil.Authenticator, path string) *http.Response {
		ch := decodeJSON[challenge](t, e.App, c.Send("POST", "/v1/auth/passkey/begin", nil), 200)
		return c.Send("POST", path, map[string]any{"challenge_id": ch.ChallengeID, "credential": a.Assert(ch.Options)})
	}
	require.Equal(t, "passkey_failed", errCode(t, e.App, confirm(eve, "/v1/auth/sso/connect")), "someone else's passkey")
	res := confirm(au, "/v1/auth/sso/connect")
	require.Equal(t, 200, res.StatusCode, e.Body(res))
	_, me := e.me(c)
	require.Contains(t, me, `"sso_connected":true`)

	e.save(map[string]any{"only": true})
	require.Equal(t, "sso_required", errCode(t, e.App, confirm(eve, "/v1/auth/passkey/finish")))
}
