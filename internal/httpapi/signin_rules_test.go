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

// Package settings stores admin-editable key/value settings.
package httpapi_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func putSettings(t *testing.T, app *testutil.App, c *testutil.Client, body map[string]any) {
	t.Helper()
	body["self_signup"] = true
	res := c.Send("PUT", "/v1/admin/settings", body)
	require.Equal(t, 200, res.StatusCode, app.Body(res))
}

// Every session operation in the spec must refuse a held session, so new endpoints are covered too.
func TestHeldSessionIsRefusedEverywhere(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	require.NoError(t, err)
	app := testutil.NewApp(t, func(d *httpapi.Deps) { d.APILimiter = ratelimit.New(rate.Inf, 1000) })
	admin := app.LoginAdmin()
	project := admin.CreateProject("lab")
	putSettings(t, app, admin, map[string]any{"require_two_factor": "everyone"})
	held := admin.WithProject(project)

	allowed := map[string]bool{"getMe": true, "postAuthLogout": true, "postAuthTotpEnroll": true, "postAuthTotpVerify": true}
	param := regexp.MustCompile(`\{[^}]+\}`)
	paths := doc.Paths.Map()
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	checked := 0
	for _, path := range keys {
		for method, op := range paths[path].Operations() {
			if allowed[op.OperationID] || (op.Security != nil && len(*op.Security) == 0) {
				continue
			}
			url := "/v1" + param.ReplaceAllString(path, fmt.Sprint(project))
			sep := "?"
			for _, p := range op.Parameters {
				if p.Value.In == "query" && p.Value.Required {
					url += sep + p.Value.Name + "=2026-01-01T00:00:00Z"
					sep = "&"
				}
			}
			hdr := map[string]string{"Content-Type": "application/json", "Upload-Offset": "0"}
			res := held.SendRaw(method, url, strings.NewReader("{}"), hdr)
			require.Equal(t, "two_factor_setup_required", errCode(t, app, res), "%s %s", method, path)
			require.Equal(t, 403, res.StatusCode)
			checked++
		}
	}
	require.Greater(t, checked, 100)
}

func TestHeldSessionSetsUpAndContinues(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	project := admin.CreateProject("lab")
	token := admin.CreateToken(project, "read_write")
	invite := admin.Invite(project, "admin2@example.com", "member")
	app.CreateUser("admin2@example.com", true)
	other := app.Login("admin2@example.com")
	putSettings(t, app, admin, map[string]any{"require_two_factor": "admins"})

	require.Contains(t, app.Body(admin.Get("/v1/me")), `"two_factor_setup_required":true`)
	res := admin.Send("PUT", "/v1/admin/settings", map[string]any{"self_signup": true, "require_two_factor": "off"})
	require.Equal(t, "two_factor_setup_required", errCode(t, app, res), "a held admin can't lift the rule")
	res = other.Send("POST", "/v1/invites/"+invite+"/accept", nil)
	require.Equal(t, "two_factor_setup_required", errCode(t, app, res))
	require.Equal(t, 200, app.TokenClient(token).Get("/v1/servers").StatusCode, "API tokens keep working")

	var en struct{ Secret string }
	res = admin.Send("POST", "/v1/auth/totp/enroll", map[string]string{"password": testutil.Password})
	raw := app.Body(res)
	require.Equal(t, 200, res.StatusCode, raw)
	require.NoError(t, json.Unmarshal([]byte(raw), &en))
	code, err := totp.GenerateCode(en.Secret, time.Now())
	require.NoError(t, err)
	require.Equal(t, 204, admin.Send("POST", "/v1/auth/totp/verify", map[string]string{"code": code}).StatusCode)
	require.NotContains(t, app.Body(admin.Get("/v1/me")), "two_factor_setup_required")
	require.Equal(t, 200, admin.Get("/v1/projects").StatusCode)
	res = admin.Send("POST", "/v1/auth/totp/disable", map[string]string{"code": code, "password": testutil.Password})
	require.Equal(t, "two_factor_required", errCode(t, app, res))

	require.Equal(t, 204, other.Send("POST", "/v1/auth/logout", nil).StatusCode)
}

func TestSignupIsHeldFromTheStart(t *testing.T) {
	app := testutil.NewApp(t)
	putSettings(t, app, app.LoginAdmin(), map[string]any{"require_two_factor": "everyone"})
	res := app.PostJSON("/v1/signup", map[string]string{"email": "g@example.com", "password": testutil.Password, "name": "G"})
	raw := app.Body(res)
	require.Equal(t, 201, res.StatusCode, raw)
	require.Contains(t, raw, `"two_factor_setup_required":true`)
}

func TestSignInSettings(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	putSettings(t, app, admin, map[string]any{"signup_domains": []string{"@Example.com", "example.com"}})
	// Fields left out keep their value.
	putSettings(t, app, admin, map[string]any{"image_imports": "any"})
	want := `{"self_signup":true,"image_imports":"any","require_two_factor":"off","signup_domains":["example.com"],"audit_retention_days":365,"os_catalog_online":true}`
	require.JSONEq(t, want, app.Body(admin.Get("/v1/admin/settings")))
	// A refused request changes nothing, including the fields before the bad one.
	for _, bad := range []map[string]any{
		{"self_signup": false, "image_imports": "off", "signup_domains": []string{"nope"}},
		{"self_signup": false, "image_imports": "off", "require_two_factor": "sometimes"},
	} {
		require.Equal(t, 422, admin.Send("PUT", "/v1/admin/settings", bad).StatusCode)
		require.JSONEq(t, want, app.Body(admin.Get("/v1/admin/settings")))
	}
	putSettings(t, app, admin, map[string]any{"signup_domains": []string{}})
	require.Contains(t, app.Body(admin.Get("/v1/admin/settings")), `"signup_domains":[]`)
}

func TestSignupDomainsCoverInvitesAndEmail(t *testing.T) {
	var in inbox
	app := testutil.NewApp(t, in.config)
	app.CreateUser("old@other.example", false)
	admin := app.LoginAdmin()
	project := admin.CreateProject("lab")
	putSettings(t, app, admin, map[string]any{"signup_domains": []string{"example.com"}})

	const email = "new@other.example"
	res := app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email})
	require.Equal(t, "email_domain_not_allowed", errCode(t, app, res))
	invite := admin.Invite(project, email, "member")
	preview := app.Body(app.Get("/v1/invites/" + invite))
	require.Contains(t, preview, `"email_domain_blocked":true`)
	require.Contains(t, preview, `"can_create_account":false`)
	res = app.PostJSON("/v1/auth/request-verification", map[string]string{"email": email, "invite_token": invite})
	require.Equal(t, "email_domain_not_allowed", errCode(t, app, res))
	require.Contains(t, in.last(t, email).URL, invite, "only the invite was mailed")
	res = admin.Send("POST", "/v1/admin/users", map[string]any{"email": email, "password": testutil.Password, "name": "N"})
	require.Equal(t, "email_domain_not_allowed", errCode(t, app, res))

	// Someone who already has an account can still join.
	invite = admin.Invite(project, "old@other.example", "member")
	require.False(t, strings.Contains(app.Body(app.Get("/v1/invites/"+invite)), "email_domain_blocked"))
	require.Equal(t, 200, app.Login("old@other.example").Send("POST", "/v1/invites/"+invite+"/accept", nil).StatusCode)
}
