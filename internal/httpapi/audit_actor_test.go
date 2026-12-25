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
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func auditEntries(app *testutil.App) []*ent.AuditEntry {
	return app.Ent.AuditEntry.Query().Order(ent.Asc("id")).AllX(context.Background())
}

func TestRequestActor(t *testing.T) {
	app := testutil.NewApp(t, func(d *httpapi.Deps) {
		d.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
		d.ScopedRoutes = func(r chi.Router) {
			r.Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(audit.ActorFrom(r.Context()))
			})
		}
	})
	admin := app.LoginAdmin()
	pid := admin.CreateProject("p")
	hdr := map[string]string{"X-Forwarded-For": "203.0.113.9"}
	who := func(c *testutil.Client) audit.Actor {
		res := c.SendRaw("GET", "/v1/whoami", nil, hdr)
		require.Equal(t, 200, res.StatusCode)
		var a audit.Actor
		require.NoError(t, json.Unmarshal([]byte(app.Body(res)), &a))
		return a
	}
	u := app.Ent.User.Query().OnlyX(context.Background())
	require.Equal(t, audit.Actor{Kind: "user", ID: u.ID, Name: u.Email, IP: "203.0.113.9"}, who(admin.WithProject(pid)))
	tok := app.TokenClient(admin.CreateToken(pid, "read_write"))
	row := app.Ent.APIToken.Query().OnlyX(context.Background())
	require.Equal(t, audit.Actor{Kind: "token", ID: row.ID, Name: row.Name, IP: "203.0.113.9"}, who(tok))
}
