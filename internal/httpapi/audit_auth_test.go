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
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

const loginPath = "/v1/auth/login"

func creds(email, pw string) map[string]string {
	return map[string]string{"email": email, "password": pw}
}

func (p *auditProbe) userID(email string) int64 {
	return p.app.Ent.User.Query().Where(user.Email(email)).OnlyIDX(p.t.Context())
}

// one drains the new entries and returns the only one, which must be event.
func (p *auditProbe) one(event string) *ent.AuditEntry {
	p.t.Helper()
	es := p.drain()
	require.Len(p.t, es, 1)
	require.Equal(p.t, event, es[0].Event)
	return es[0]
}

// signedIn checks a sign-in entry for the account and the way in.
func (p *auditProbe) signedIn(en *ent.AuditEntry, email, method string) {
	p.t.Helper()
	require.Equal(p.t, "session.login", en.Event)
	require.Equal(p.t, "succeeded", string(en.Outcome))
	require.Equal(p.t, "user", string(en.ActorKind))
	require.Equal(p.t, email, en.ActorName)
	require.Equal(p.t, p.userID(email), *en.ActorID)
	require.NotNil(p.t, en.IP)
	require.Equal(p.t, method, change(en, "method").New)
}

func enableTOTP(t *testing.T, app *testutil.App, c *testutil.Client) string {
	t.Helper()
	en := decodeJSON[struct{ Secret string }](t, app, c.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": testutil.Password}), 200)
	require.Equal(t, 204, c.Send("POST", "/v1/auth/totp/verify", map[string]string{"code": code(t, en.Secret)}).StatusCode)
	return en.Secret
}

func code(t *testing.T, secret string) string {
	t.Helper()
	c, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	return c
}

func passkeyLogin(t *testing.T, app *testutil.App, au *testutil.Authenticator, spoil bool) *http.Response {
	t.Helper()
	lc := decodeJSON[challenge](t, app, app.PostJSON("/v1/auth/passkey/begin", nil), 200)
	cred := au.Assert(lc.Options)
	if spoil {
		var m map[string]any
		require.NoError(t, json.Unmarshal(cred, &m))
		r := m["response"].(map[string]any)
		r["signature"] = "AAAA"
		cred, _ = json.Marshal(m)
	}
	return app.PostJSON("/v1/auth/passkey/finish", map[string]any{"challenge_id": lc.ChallengeID, "credential": cred})
}

func TestSignInEntries(t *testing.T) {
	e := newSSO(t)
	e.CreateUser("bob@example.com", false)
	p := newAuditProbe(t, e.App)

	bob := e.Login("bob@example.com")
	p.signedIn(p.one("session.login"), "bob@example.com", "password")
	covered.add(t, "POST", "/auth/login", "session.login")

	au := addPasskey(t, e.App, bob)
	p.drain()
	require.Equal(t, 200, passkeyLogin(t, e.App, au, false).StatusCode)
	p.signedIn(p.one("session.login"), "bob@example.com", "passkey")
	covered.add(t, "POST", "/auth/passkey/finish", "session.login")

	// The provider's callback creates the account, then signs it in.
	c := e.NewClient()
	e.signIn(c, ada, "")
	es := p.drain()
	require.Len(t, es, 2)
	require.Equal(t, "user.create", es[0].Event)
	require.Equal(t, "ada@example.com", es[0].ActorName)
	p.signedIn(es[1], "ada@example.com", "sso")
	e.signIn(e.NewClient(), ada, "")
	p.signedIn(p.one("session.login"), "ada@example.com", "sso")

	// Connecting an existing account is its own entry, before the sign-in.
	robert := testutil.OIDCUser{Subject: "u-2", Email: "bob@example.com", EmailVerified: true}
	b2 := e.NewClient()
	e.signIn(b2, robert, "")
	require.Empty(t, p.drain())
	require.Equal(t, 200, b2.Send("POST", "/v1/auth/sso/connect", map[string]string{"password": testutil.Password}).StatusCode)
	es = p.drain()
	require.Len(t, es, 2)
	require.Equal(t, "user.sso_connect", es[0].Event)
	require.Equal(t, "bob@example.com", es[0].ActorName)
	p.signedIn(es[1], "bob@example.com", "sso")
	covered.add(t, "POST", "/auth/sso/connect", "user.sso_connect")

	require.Equal(t, 204, b2.Send("POST", "/v1/auth/logout", nil).StatusCode)
	en := p.one("session.logout")
	covered.add(t, "POST", "/auth/logout", "session.logout")
	require.Equal(t, "bob@example.com", en.ActorName)
	require.Equal(t, 401, b2.Send("POST", "/v1/auth/logout", nil).StatusCode)
	require.Empty(t, p.drain(), "nobody was signed in")
}

func TestFailedSignIn(t *testing.T) {
	app := testutil.NewApp(t, testutil.Localhost)
	app.CreateUser("bob@example.com", false)
	bob := app.Login("bob@example.com")
	au := addPasskey(t, app, bob)
	secret := enableTOTP(t, app, bob)
	p := newAuditProbe(t, app)
	failed := func(method, code string) {
		t.Helper()
		en := p.one("session.login")
		require.Equal(t, "failed", string(en.Outcome))
		require.Equal(t, code, *en.ErrorCode)
		require.Equal(t, "bob@example.com", en.ActorName)
		require.Equal(t, p.userID("bob@example.com"), *en.ActorID)
		require.NotNil(t, en.IP)
		require.Equal(t, method, change(en, "method").New)
	}
	res := app.PostJSON(loginPath, creds("bob@example.com", "wrong-password"))
	require.Equal(t, "invalid_credentials", errCode(t, app, res))
	failed("password", "invalid_credentials")

	res = app.PostJSON(loginPath, creds("bob@example.com", testutil.Password))
	require.Equal(t, "totp_required", errCode(t, app, res))
	require.Empty(t, p.drain(), "asking for the code isn't a failure")

	// The response doesn't say that only the code was wrong, but the log does: someone has the password.
	wrong := creds("bob@example.com", testutil.Password)
	wrong["totp_code"] = "000000"
	if wrong["totp_code"] == code(t, secret) {
		wrong["totp_code"] = "000001"
	}
	res = app.PostJSON(loginPath, wrong)
	require.Equal(t, "invalid_credentials", errCode(t, app, res))
	failed("password", "invalid_code")

	res = passkeyLogin(t, app, au, true)
	want := errCode(t, app, res)
	failed("passkey", want)

	// A passkey this panel has never seen belongs to nobody.
	stranger := testutil.NewAuthenticator(app.URL, [16]byte{})
	ch := decodeJSON[challenge](t, app, bob.Send("POST", "/v1/me/passkeys/begin", map[string]string{"password": testutil.Password, "totp_code": code(t, secret)}), 200)
	stranger.Register(ch.Options)
	app.Ent.User.Update().ClearWebauthnHandle().ExecX(t.Context())
	require.Equal(t, 401, passkeyLogin(t, app, stranger, false).StatusCode)
	en := p.one("session.login")
	require.Equal(t, "Unknown account", en.ActorName)
	require.Nil(t, en.ActorID)
}

func TestFailedSignInUnknownAccount(t *testing.T) {
	app := testutil.NewApp(t)
	const typed = "hunter2-my-password"
	p := newAuditProbe(t, app)
	require.Equal(t, 401, app.PostJSON(loginPath, creds(typed, "x-also-typed")).StatusCode)
	en := p.one("session.login")
	require.Equal(t, "failed", string(en.Outcome))
	require.Equal(t, "Unknown account", en.ActorName)
	require.Nil(t, en.ActorID)
	require.Empty(t, en.Resources)
	require.NotNil(t, en.IP)
	requireNotLogged(t, app, typed, "x-also-typed")
}

// requireNotLogged looks for each value in every column of every entry.
func requireNotLogged(t *testing.T, app *testutil.App, values ...string) {
	t.Helper()
	rows, err := app.SQL.QueryContext(t.Context(), `select e::text from audit_entries e`)
	require.NoError(t, err)
	defer rows.Close()
	n := 0
	for ; rows.Next(); n++ {
		var row string
		require.NoError(t, rows.Scan(&row))
		for _, v := range values {
			require.NotEmpty(t, v)
			require.NotContains(t, row, v)
		}
	}
	require.NoError(t, rows.Err())
	require.Positive(t, n)
}

func TestAccountRoutesRecord(t *testing.T) {
	app := testutil.NewApp(t, testutil.Localhost)
	admin := app.LoginAdmin()
	bobID := app.CreateUser("bob@example.com", false).ID
	bob := app.Login("bob@example.com")
	p := newAuditProbe(t, app)
	bobRes := audit.Resource{Type: "user", ID: bobID, Name: "bob@example.com"}
	check := func(en *ent.AuditEntry, actor string, first audit.Resource, changed ...string) {
		t.Helper()
		require.Equal(t, actor, en.ActorName)
		require.Equal(t, "user", string(en.ActorKind))
		require.Equal(t, actor == "admin@example.com", en.PanelAdmin)
		require.Nil(t, en.ProjectID)
		require.Equal(t, first, en.Resources[0])
		got := []string{}
		for _, c := range en.Changes {
			got = append(got, c.Field)
		}
		require.ElementsMatch(t, append([]string{}, changed...), got)
	}

	// Their own account
	_, en := p.do(bob, "user.update", "PUT", "/me", map[string]any{"name": "Bob"})
	check(en, "bob@example.com", bobRes, "name")
	const second = "another-long-password"
	_, en = p.do(bob, "user.password_change", "POST", "/me/password", map[string]string{"current_password": testutil.Password, "new_password": second})
	check(en, "bob@example.com", bobRes, "password")
	require.True(t, change(en, "password").Secret)
	enr := decodeJSON[struct{ Secret string }](t, app, bob.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": second}), 200)
	_, en = p.do(bob, "user.totp_enable", "POST", "/auth/totp/verify", map[string]string{"code": code(t, enr.Secret)})
	check(en, "bob@example.com", bobRes)
	_, en = p.do(bob, "user.totp_disable", "POST", "/auth/totp/disable", map[string]string{"code": code(t, enr.Secret), "password": second})
	check(en, "bob@example.com", bobRes)
	addKey := func(pw string) int64 {
		ch := decodeJSON[challenge](t, app, bob.Send("POST", "/v1/me/passkeys/begin", map[string]string{"password": pw}), 200)
		au := testutil.NewAuthenticator(app.URL, [16]byte{})
		out, en := p.do(bob, "passkey.create", "POST", "/me/passkeys/finish", map[string]any{"challenge_id": ch.ChallengeID, "credential": au.Register(ch.Options)})
		id := num(t, out, "id")
		check(en, "bob@example.com", audit.Resource{Type: "passkey", ID: id, Name: out["name"].(string)})
		return id
	}
	pk := addKey(second)
	_, en = p.do(bob, "passkey.update", "PUT", "/me/passkeys/"+itoa(pk), map[string]string{"name": "Phone"})
	check(en, "bob@example.com", audit.Resource{Type: "passkey", ID: pk, Name: "Phone"}, "name")
	_, en = p.do(bob, "passkey.delete", "DELETE", "/me/passkeys/"+itoa(pk), nil)
	check(en, "bob@example.com", audit.Resource{Type: "passkey", ID: pk, Name: "Phone"})
	pk = addKey(second)

	// An admin's changes to someone else
	users := "/admin/users"
	path := users + "/" + itoa(bobID)
	out, en := p.do(admin, "user.create", "POST", users, map[string]any{"email": "eve@example.com", "name": "Eve", "password": testutil.Password, "is_admin": true})
	eve := num(t, out, "id")
	check(en, "admin@example.com", audit.Resource{Type: "user", ID: eve, Name: "eve@example.com"}, "is_admin")
	_, en = p.do(admin, "user.update", "PUT", users+"/"+itoa(eve), map[string]any{"email": "eva@example.com", "name": "Eva", "is_admin": false})
	check(en, "admin@example.com", audit.Resource{Type: "user", ID: eve, Name: "eva@example.com"}, "is_admin", "name", "email")
	_, en = p.do(admin, "user.totp_disable", "DELETE", path+"/totp", nil)
	check(en, "admin@example.com", bobRes)
	_, en = p.do(admin, "passkey.delete", "DELETE", path+"/passkeys", nil)
	check(en, "admin@example.com", bobRes)
	require.Len(t, en.Resources, 2)
	require.Equal(t, pk, en.Resources[1].ID)
	_, en = p.do(admin, "user.password_reset", "POST", path+"/password", map[string]any{"password": testutil.Password, "remove_passkeys": false})
	check(en, "admin@example.com", bobRes, "password")
	bob = app.Login("bob@example.com")
	addKey(testutil.Password)
	_, en = p.do(admin, "user.password_reset", "POST", path+"/password", map[string]any{"password": testutil.Password, "remove_passkeys": true})
	check(en, "admin@example.com", bobRes, "password", "passkeys_removed")
	require.EqualValues(t, 1, change(en, "passkeys_removed").New)
	app.Ent.User.UpdateOneID(bobID).SetSSOIssuer("https://idp").SetSSOSubject("s").ExecX(t.Context())
	_, en = p.do(admin, "user.sso_disconnect", "DELETE", path+"/sso", nil)
	check(en, "admin@example.com", bobRes)

	// Deleting an account also shows in every project it leaves.
	bob = app.Login("bob@example.com")
	solo := bob.CreateProject("solo")
	shared := admin.CreateProject("shared")
	raw := admin.Invite(shared, "bob@example.com", "member")
	require.Equal(t, 200, bob.Send("POST", "/v1/invites/"+raw+"/accept", map[string]any{}).StatusCode)
	p.drain()
	require.Equal(t, 204, admin.Send("DELETE", "/v1"+path+"?take_over=true", nil).StatusCode)
	got := map[string]*ent.AuditEntry{}
	for _, en := range p.drain() {
		k := en.Event
		if en.ProjectID != nil {
			k += " " + en.ProjectName
		}
		require.Nil(t, got[k])
		got[k] = en
	}
	require.Len(t, got, 4)
	check(got["user.delete"], "admin@example.com", bobRes)
	require.Equal(t, solo, *got["member.add solo"].ProjectID)
	require.Equal(t, "admin@example.com", got["member.add solo"].Resources[0].Name)
	require.Equal(t, "owner", change(got["member.add solo"], "role").New)
	require.Equal(t, bobRes, got["member.remove solo"].Resources[0])
	require.Equal(t, bobRes, got["member.remove shared"].Resources[0])
}

func TestAccountEmailRecorded(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	admin := app.LoginAdmin()
	const email = "staff@example.test"
	p := newAuditProbe(t, app)
	out, _ := p.do(admin, "user.create", "POST", "/admin/users", map[string]any{"email": email, "name": "Staff", "password": testutil.Password})
	id := num(t, out, "id")
	require.Equal(t, 403, app.PostJSON(loginPath, creds(email, testutil.Password)).StatusCode)
	en := p.one("session.login")
	require.Equal(t, "email_verification_required", *en.ErrorCode)
	require.Equal(t, email, en.ActorName)
	confirm := func(email, token string) *ent.AuditEntry {
		require.Equal(t, 204, app.PostJSON("/v1/auth/verify-email", map[string]string{"token": token, "email": email}).StatusCode)
		return p.one("user.email_verify")
	}
	en = confirm(email, in.token(t, email))
	require.Equal(t, email, en.ActorName)
	require.Empty(t, en.Changes)
	const next = "changed@example.test"
	_, en = p.do(admin, "user.update", "PUT", "/admin/users/"+itoa(id), map[string]any{"email": next, "name": "Staff", "is_admin": false})
	require.Len(t, en.Changes, 1)
	require.Equal(t, next, change(en, "pending_email").New)
	token := in.token(t, next)
	en = confirm(next, token)
	require.Equal(t, email, change(en, "email").Old)
	covered.add(t, "POST", "/auth/verify-email", "user.email_verify")
	require.Equal(t, next, change(en, "email").New)
	require.Equal(t, id, *en.ActorID)
	requireNotLogged(t, app, token)
}

func TestAccountSecretsNotRecorded(t *testing.T) {
	app := testutil.NewApp(t, testutil.Localhost)
	app.CreateUser("bob@example.com", false)
	res := app.PostJSON(loginPath, creds("bob@example.com", testutil.Password))
	session := res.Cookies()[0].Value
	res.Body.Close()
	bob := app.Login("bob@example.com")
	const marker = "marker-password-one"
	require.Equal(t, 204, bob.Send("POST", "/v1/me/password", map[string]string{"current_password": testutil.Password, "new_password": marker}).StatusCode)
	en := decodeJSON[struct{ Secret string }](t, app, bob.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": marker}), 200)
	c := code(t, en.Secret)
	require.Equal(t, 204, bob.Send("POST", "/v1/auth/totp/verify", map[string]string{"code": c}).StatusCode)
	reset, _, err := app.Auth.CreateReset(t.Context(), "bob@example.com")
	require.NoError(t, err)
	p := newAuditProbe(t, app)
	require.Equal(t, 204, app.PostJSON(resetPath, map[string]string{"token": reset, "password": "marker-password-two"}).StatusCode)
	got := p.one("user.password_reset")
	covered.add(t, "POST", "/auth/password/reset", "user.password_reset")
	require.Equal(t, "bob@example.com", got.ActorName)
	require.True(t, change(got, "password").Secret)
	hash := app.Ent.User.Query().OnlyX(t.Context()).PasswordHash
	// A code is six digits, which timestamps contain, so it is looked for as a value.
	requireNotLogged(t, app, testutil.Password, marker, "marker-password-two", en.Secret, `"`+c+`"`, reset, session, hash)
}

func TestSignUpAndSetupRecord(t *testing.T) {
	app := testutil.NewApp(t)
	p := newAuditProbe(t, app)
	require.Equal(t, 201, app.PostJSON("/v1/setup", map[string]string{"email": "admin@example.com", "name": "A", "password": testutil.Password}).StatusCode)
	en := p.one("user.create")
	require.Equal(t, "admin@example.com", en.ActorName)
	require.Equal(t, "admin@example.com", en.Resources[0].Name)
	covered.add(t, "POST", "/setup", "user.create")
	require.Equal(t, true, change(en, "is_admin").New)

	admin := app.Login("admin@example.com")
	require.Equal(t, 200, admin.Send("PUT", "/v1/admin/settings", map[string]bool{"self_signup": true}).StatusCode)
	p.drain()
	require.Equal(t, 201, app.PostJSON("/v1/signup", map[string]string{"email": "new@example.com", "name": "N", "password": testutil.Password}).StatusCode)
	es := p.drain()
	require.Len(t, es, 2)
	require.Equal(t, "user.create", es[0].Event)
	require.Equal(t, "new@example.com", es[0].ActorName)
	p.signedIn(es[1], "new@example.com", "password")
	covered.add(t, "POST", "/signup", "user.create")
	covered.add(t, "POST", "/signup", "session.login")

	raw := admin.Invite(admin.CreateProject("lab"), "guest@example.com", "member")
	p.drain()
	require.Equal(t, 200, app.PostJSON("/v1/invites/"+raw+"/accept", map[string]string{"name": "G", "password": testutil.Password}).StatusCode)
	var events []string
	for _, en := range p.drain() {
		events = append(events, en.Event)
		require.Equal(t, "guest@example.com", en.ActorName)
	}
	require.Equal(t, "user.create invite.accept session.login", strings.Join(events, " "))
}
