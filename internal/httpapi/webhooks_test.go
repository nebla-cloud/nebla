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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/stretchr/testify/require"
)

// An address, so that no test looks up a name.
const hookURL = "https://93.184.215.14/in"

func hookBody(url string, topics ...string) map[string]any {
	return map[string]any{"name": "bot", "url": url, "topics": append([]string{}, topics...)}
}

type apiHook struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	URL          string   `json:"url"`
	Topics       []string `json:"topics"`
	Status       string   `json:"status"`
	PausedReason *string  `json:"paused_reason"`
	NeedsSecret  bool     `json:"needs_secret"`
	LastDelivery *apiSent `json:"last_delivery"`
}

type apiSent struct {
	ID       int64  `json:"id"`
	Event    string `json:"event"`
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
}

func addHook(t *testing.T, app *testutil.App, c *testutil.Client, base, url string, topics ...string) (apiHook, string) {
	t.Helper()
	out := decodeJSON[struct {
		Webhook apiHook `json:"webhook"`
		Secret  string  `json:"secret"`
	}](t, app, c.Send("POST", base, hookBody(url, topics...)), 201)
	return out.Webhook, out.Secret
}

func TestTopicsMatchSpec(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	require.NoError(t, err)
	var got []string
	for _, v := range doc.Components.Schemas["AuditTopic"].Value.Enum {
		got = append(got, v.(string))
	}
	require.ElementsMatch(t, audit.Topics(), got)
}

func TestWebhookAccess(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	app.CreateUser("owner@example.com", false)
	owner := app.Login("owner@example.com")
	pid := owner.CreateProject("shop")
	clients := map[string]*testutil.Client{"owner": owner, "panel admin": admin}
	for _, role := range []string{"admin", "member", "read_only"} {
		email := role + "@example.org"
		app.CreateUser(email, false)
		c := app.Login(email)
		require.Equal(t, 200, c.Send("POST", "/v1/invites/"+owner.Invite(pid, email, role)+"/accept", map[string]any{}).StatusCode)
		clients[role] = c
	}
	app.CreateUser("stranger@example.com", false)
	clients["stranger"] = app.Login("stranger@example.com")
	clients["token"] = app.TokenClient(owner.CreateToken(pid, "read_write"))
	clients["nobody"] = app.NewClient()

	project, panel := "/v1/projects/"+itoa(pid)+"/webhooks", "/v1/admin/webhooks"
	mine, _ := addHook(t, app, owner, project, hookURL)
	theirs, _ := addHook(t, app, admin, panel, hookURL)
	send := func(c *testutil.Client, base string, id int64, method, path string) int {
		var body any
		if method == "PUT" || path == "" && method == "POST" {
			body = hookBody(hookURL)
		}
		if path != "" {
			path = "/" + strings.Replace(path, "ID", itoa(id), 1)
		}
		return c.Send(method, base+path, body).StatusCode
	}
	routes := [][2]string{{"GET", ""}, {"POST", ""}, {"PUT", "ID"}, {"POST", "ID/pause"}, {"POST", "ID/resume"}, {"POST", "ID/secret"},
		{"POST", "ID/test"}, {"GET", "ID/deliveries"}, {"POST", "ID/deliveries/1/resend"}, {"DELETE", "ID"}}
	for name, want := range map[string][2]int{"admin": {403, 403}, "member": {403, 403}, "read_only": {403, 403}, "stranger": {404, 403},
		"token": {401, 401}, "nobody": {401, 401}, "panel admin": {404, 0}, "owner": {0, 403}} {
		for _, r := range routes {
			if want[0] != 0 {
				require.Equal(t, want[0], send(clients[name], project, mine.ID, r[0], r[1]), "%s %v in the project", name, r)
			}
			if want[1] != 0 {
				require.Equal(t, want[1], send(clients[name], panel, theirs.ID, r[0], r[1]), "%s %v on the panel", name, r)
			}
		}
	}
	// Neither side reaches the other's webhooks.
	for _, r := range routes[2:] {
		require.Equal(t, 404, send(owner, project, theirs.ID, r[0], r[1]), "%v", r)
		require.Equal(t, 404, send(admin, panel, mine.ID, r[0], r[1]), "%v", r)
	}
}

func TestWebhookRoutesAreAudited(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	pid := admin.CreateProject("shop")
	p := newAuditProbe(t, app)
	for _, base := range []string{"/projects/" + itoa(pid) + "/webhooks", "/admin/webhooks"} {
		out, e := p.do(admin, "webhook.create", "POST", base, hookBody(hookURL, "server"))
		require.Equal(t, base == "/admin/webhooks", e.ProjectID == nil)
		require.Equal(t, base == "/admin/webhooks", e.PanelAdmin)
		require.Equal(t, "https://93.184.215.14", change(e, "url").New)
		one := base + "/" + itoa(num(t, out, "webhook", "id"))
		p.do(admin, "webhook.update", "PUT", one, hookBody(hookURL))
		p.do(admin, "webhook.test", "POST", one+"/test", nil)
		p.do(admin, "webhook.update", "POST", one+"/pause", nil)
		p.do(admin, "webhook.update", "POST", one+"/resume", nil)
		p.do(admin, "webhook.rotate_secret", "POST", one+"/secret", nil)
		p.do(admin, "webhook.delete", "DELETE", one, nil)
	}
}

func TestWebhookResponses(t *testing.T) {
	app := testutil.NewApp(t)
	c := app.LoginAdmin()
	base := "/v1/projects/" + itoa(c.CreateProject("shop")) + "/webhooks"
	require.JSONEq(t, `{"webhooks":[]}`, app.Body(c.Get(base)))
	w, secret := addHook(t, app, c, base, hookURL, "ssh_key")
	require.True(t, strings.HasPrefix(secret, "whsec_"))
	require.Equal(t, apiHook{ID: w.ID, Name: "bot", URL: hookURL, Topics: []string{"ssh_key"}, Status: "active"}, w)
	one := base + "/" + itoa(w.ID)

	tested := decodeJSON[apiSent](t, app, c.Send("POST", one+"/test", nil), 202)
	require.Equal(t, "webhook.test", tested.Event)
	require.Equal(t, "pending", tested.Status)
	paused := decodeJSON[apiHook](t, app, c.Send("POST", one+"/pause", nil), 200)
	require.Equal(t, "paused", paused.Status)
	require.Equal(t, "manual", *paused.PausedReason)
	require.Equal(t, "cancelled", paused.LastDelivery.Status)
	res := c.Send("POST", one+"/test", nil)
	require.Equal(t, 409, res.StatusCode)
	require.Equal(t, "webhook_paused", errCode(t, app, res))
	require.Equal(t, "active", decodeJSON[apiHook](t, app, c.Send("POST", one+"/resume", nil), 200).Status)
	require.Equal(t, "pending", decodeJSON[apiSent](t, app, c.Send("POST", one+"/deliveries/"+itoa(tested.ID)+"/resend", nil), 202).Status)

	type page struct {
		Deliveries []apiSent `json:"deliveries"`
		NextBefore *int64    `json:"next_before"`
	}
	decodeJSON[apiSent](t, app, c.Send("POST", one+"/test", nil), 202)
	first := decodeJSON[page](t, app, c.Get(one+"/deliveries?limit=1"), 200)
	require.Len(t, first.Deliveries, 1)
	last := decodeJSON[page](t, app, c.Get(one+"/deliveries?limit=1&before="+itoa(*first.NextBefore)), 200)
	require.Equal(t, tested.ID, last.Deliveries[0].ID)
	require.Nil(t, last.NextBefore)
	for _, q := range []string{"0", "101"} {
		require.Equal(t, 422, c.Get(one+"/deliveries?limit="+q).StatusCode)
	}

	next := decodeJSON[map[string]string](t, app, c.Send("POST", one+"/secret", nil), 200)
	require.Len(t, next, 1)
	require.NotEqual(t, secret, next["secret"])
	for _, path := range []string{base, one + "/deliveries"} {
		b := app.Body(c.Get(path))
		require.NotContains(t, b, "whsec_")
		require.NotContains(t, b, `"secret"`)
	}

	for _, x := range []struct {
		body map[string]any
		code string
	}{{hookBody("http://93.184.215.14"), "webhook_url_invalid"}, {hookBody("https://10.0.0.1"), "webhook_url_invalid"},
		{hookBody(hookURL, "session"), "invalid_input"}} {
		res := c.Send("POST", base, x.body)
		require.Equal(t, 422, res.StatusCode)
		require.Equal(t, x.code, errCode(t, app, res))
	}
	require.Equal(t, 204, c.Send("DELETE", one, nil).StatusCode)
	res = c.Send("DELETE", one, nil)
	require.Equal(t, "webhook_not_found", errCode(t, app, res))
}

func TestChangeReachesWebhook(t *testing.T) {
	app := testutil.NewApp(t)
	c := app.LoginAdmin()
	pid := c.CreateProject("shop")
	type got struct {
		h    http.Header
		body string
	}
	in := make(chan got, 1)
	r := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		in <- got{q.Header, string(b)}
	}))
	t.Cleanup(r.Close)
	_, secret := addHook(t, app, c, "/v1/admin/webhooks", r.URL, "ssh_key")
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		webhooks.NewSender(webhooks.SenderOptions{Ent: app.Ent, Box: box, Mail: mail.Noop{}}).Run(ctx)
		close(done)
	}()
	t.Cleanup(func() { stop(); <-done })

	require.Equal(t, 201, c.WithProject(pid).Send("POST", "/v1/ssh_keys", map[string]any{"name": "laptop", "public_key": testKey}).StatusCode)
	var g got
	select {
	case g = <-in:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing arrived")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	require.NoError(t, err)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(g.h.Get("webhook-id") + "." + g.h.Get("webhook-timestamp") + "." + g.body))
	require.Equal(t, "v1,"+base64.StdEncoding.EncodeToString(m.Sum(nil)), g.h.Get("webhook-signature"))
	var body struct {
		Type    string `json:"type"`
		Project struct {
			ID int64 `json:"id"`
		} `json:"project"`
		Resources []audit.Resource `json:"resources"`
	}
	require.NoError(t, json.Unmarshal([]byte(g.body), &body))
	require.Equal(t, "ssh_key.create", body.Type)
	require.Equal(t, pid, body.Project.ID)
	require.Equal(t, "laptop", body.Resources[0].Name)
}
