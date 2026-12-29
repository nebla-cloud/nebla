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
	"database/sql"
	"log/slog"
	"net/http"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/serverpasswordmail"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type rootPasswordResp struct {
	Action struct {
		ID int64 `json:"id"`
	} `json:"action"`
	Server struct {
		ID                      int64 `json:"id"`
		RebuildSetsRootPassword bool  `json:"rebuild_sets_root_password"`
	} `json:"server"`
	RootPassword        *string `json:"root_password"`
	RootPasswordEmailed *bool   `json:"root_password_emailed"`
}

func withEmail(d *httpapi.Deps) { d.Config.SMTPURL = "smtp://mail.example.test" }

var rootPasswordCases = []struct {
	name                  string
	email, token, sshKey  bool
	wantValue, wantMailed bool
}{
	{name: "session with email", email: true, wantMailed: true},
	{name: "session without email", wantValue: true},
	{name: "token with email", email: true, token: true, wantValue: true},
	{name: "ssh key", email: true, sshKey: true},
}

// rootPasswordEnv returns a server env, the client that makes the request and the create body's extra fields.
func rootPasswordEnv(t *testing.T, email, token, sshKey bool) (*testutil.ServerEnv, *testutil.Client, map[string]any) {
	t.Helper()
	opts := []func(*httpapi.Deps){testutil.QueueOnlyJobs(t)}
	if email {
		opts = append(opts, withEmail)
	}
	e := testutil.NewServerEnv(testutil.NewApp(t, opts...))
	c, extra := e.C, map[string]any{}
	if token {
		c = e.App.TokenClient(e.Admin.CreateToken(e.Project, "read_write"))
	}
	if sshKey {
		res := e.C.Send(http.MethodPost, "/v1/ssh_keys", map[string]any{"name": "laptop", "public_key": testKey})
		require.Equal(t, http.StatusCreated, res.StatusCode, e.App.Body(res))
		extra["ssh_keys"] = []string{"laptop"}
	}
	return e, c, extra
}

func createForPassword(t *testing.T, e *testutil.ServerEnv, c *testutil.Client, extra map[string]any) rootPasswordResp {
	t.Helper()
	body := map[string]any{"name": "web", "server_type": "small", "image": "ubuntu", "location": "eu-1"}
	for k, v := range extra {
		body[k] = v
	}
	return decodeJSON[rootPasswordResp](t, e.App, c.Send(http.MethodPost, "/v1/servers", body), http.StatusCreated)
}

func requireRootPassword(t *testing.T, e *testutil.ServerEnv, out rootPasswordResp, wantValue, wantMailed bool) {
	t.Helper()
	require.NotNil(t, out.RootPasswordEmailed)
	require.Equal(t, wantMailed, *out.RootPasswordEmailed)
	if wantValue {
		require.NotNil(t, out.RootPassword)
		require.NotEmpty(t, *out.RootPassword)
	} else {
		require.Nil(t, out.RootPassword)
	}
	mails := e.App.Ent.ServerPasswordMail.Query().Where(serverpasswordmail.ActionID(out.Action.ID)).CountX(t.Context())
	require.Equal(t, wantMailed, mails == 1, "mail rows: %d", mails)
}

func TestCreateServerRootPassword(t *testing.T) {
	for _, tc := range rootPasswordCases {
		t.Run(tc.name, func(t *testing.T) {
			e, c, extra := rootPasswordEnv(t, tc.email, tc.token, tc.sshKey)
			out := createForPassword(t, e, c, extra)
			requireRootPassword(t, e, out, tc.wantValue, tc.wantMailed)
			require.Equal(t, !tc.sshKey, out.Server.RebuildSetsRootPassword)
			got := decodeJSON[struct {
				RebuildSets bool `json:"rebuild_sets_root_password"`
			}](t, e.App, c.Send(http.MethodGet, "/v1/servers/"+itoa(out.Server.ID), nil), http.StatusOK)
			require.Equal(t, !tc.sshKey, got.RebuildSets)
		})
	}
}

// rebuildForPassword creates a server with c, settles it as running and rebuilds it with c.
func rebuildForPassword(t *testing.T, e *testutil.ServerEnv, c *testutil.Client, extra map[string]any) rootPasswordResp {
	t.Helper()
	created := createForPassword(t, e, c, extra)
	require.NoError(t, actions.Succeed(t.Context(), e.App.Ent, created.Action.ID))
	e.App.Ent.Server.UpdateOneID(created.Server.ID).SetVmid(100).SetNode("pve1").SetStatus(server.StatusRunning).ExecX(t.Context())
	res := c.Send(http.MethodPost, "/v1/servers/"+itoa(created.Server.ID)+"/actions/rebuild", map[string]string{"image": "ubuntu"})
	return decodeJSON[rootPasswordResp](t, e.App, res, http.StatusCreated)
}

func TestRebuildServerRootPassword(t *testing.T) {
	for _, tc := range rootPasswordCases {
		t.Run(tc.name, func(t *testing.T) {
			e, c, extra := rootPasswordEnv(t, tc.email, tc.token, tc.sshKey)
			requireRootPassword(t, e, rebuildForPassword(t, e, c, extra), tc.wantValue, tc.wantMailed)
		})
	}
}

// withBrokenEmailCheck configures env email whose Enabled check can't reach its settings.
func withBrokenEmailCheck(t *testing.T) func(*httpapi.Deps) {
	db, err := sql.Open("pgx", "")
	require.NoError(t, err)
	require.NoError(t, db.Close())
	st := settings.New(ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db))))
	return func(d *httpapi.Deps) {
		d.MailSettings = mailsettings.New(mailsettings.Options{Settings: st, Env: &mail.Config{Host: "mail.example.test"}})
	}
}

// A failed email check must not lose the password.
func TestRootPasswordWhenEmailCheckFails(t *testing.T) {
	setup := func(t *testing.T) (*testutil.ServerEnv, *testutil.Client) {
		e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t), withBrokenEmailCheck(t)))
		return e, e.C
	}
	t.Run("create", func(t *testing.T) {
		e, c := setup(t)
		requireRootPassword(t, e, createForPassword(t, e, c, nil), true, false)
	})
	t.Run("rebuild", func(t *testing.T) {
		e, c := setup(t)
		requireRootPassword(t, e, rebuildForPassword(t, e, c, nil), true, false)
	})
}

// Once the create is committed, a failed read must not lose the password.
func TestCreateReturnsPasswordWhenReadFails(t *testing.T) {
	for _, typ := range []string{ent.TypeServer, ent.TypeServerNetwork} {
		t.Run(typ, func(t *testing.T) {
			var logs syncBuffer
			e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t), func(d *httpapi.Deps) { d.Logger = slog.New(slog.NewTextHandler(&logs, nil)) }))
			testutil.FailReadsAfterCreate(t, e.App, "web", typ)
			out := createForPassword(t, e, e.C, nil)
			requireRootPassword(t, e, out, true, false)
			require.NotZero(t, out.Server.ID)
			require.NotContains(t, logs.String(), *out.RootPassword)
		})
	}
}
