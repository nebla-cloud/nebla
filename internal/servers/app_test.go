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

package servers_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

const demoScript = "#!/bin/bash\necho demo $NEBLA_APP_PASSWORD\n"

func demoApp() apps.App {
	return apps.App{Key: "demo", Name: "Demo", Summary: "A demo", Website: "https://example.com", OS: []apps.OS{{Flavor: "ubuntu", Version: "24.04"}},
		MinMemoryMB: 1, MinDiskGB: 1, Port: 443, Username: "admin", Script: demoScript}
}

func appBox(t *testing.T) *crypto.Box {
	t.Helper()
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	return box
}

func appOpts(t *testing.T, e *testutil.ServerEnv) servers.WorkerOptions {
	o := opts(e)
	o.Box = appBox(t)
	return o
}

func appService(t *testing.T, e *testutil.ServerEnv, list ...apps.App) *servers.Service {
	t.Helper()
	return servers.New(servers.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog,
		Projects: projects.New(e.App.Ent, projects.Options{}), Jobs: e.App.Jobs, Box: appBox(t),
		Apps: func(context.Context) ([]apps.App, error) { return list, nil }})
}

// appOn returns the script and password on the server's setup disk; "" when there is no app on it.
func appOn(t *testing.T, e *testutil.ServerEnv, id int64) (script, password string) {
	t.Helper()
	files := isoFiles(t, e, *srvRow(t, e, id).IsoVolid)
	require.NotContains(t, files["user-data"], "nebla-app")
	m := regexp.MustCompile(`echo (\S*) \| base64 -d`).FindAllStringSubmatch(files["vendor-data"], -1)
	if len(m) == 0 {
		return "", ""
	}
	require.Len(t, m, 2)
	var out [2]string
	for i := range out {
		b, err := base64.StdEncoding.DecodeString(m[i][1])
		require.NoError(t, err)
		out[i] = string(b)
	}
	return out[0], strings.TrimSuffix(strings.TrimPrefix(out[1], "NEBLA_APP_PASSWORD="), "\n")
}

// buildApp creates a server with the demo app and runs its create job.
func buildApp(t *testing.T, e *testutil.ServerEnv, start bool) (int64, string) {
	t.Helper()
	ctx := context.Background()
	in := keyless("web")
	in.StartAfter, in.App = start, "demo"
	c, err := appService(t, e, demoApp()).CreateWithPassword(ctx, e.Project, in)
	require.NoError(t, err)
	require.Equal(t, &servers.AppRef{Key: "demo", Name: "Demo", Website: "https://example.com", Port: 443, Username: "admin"}, c.Server.App)
	require.Regexp(t, passwordRE, c.AppPassword.Value)
	require.NotEqual(t, c.Password.Value, c.AppPassword.Value)
	require.NoError(t, servers.NewCreateServerWorker(appOpts(t, e)).Work(ctx, jobOf(queuedArgs[servers.CreateServerArgs](t, e, c.Action.ID), 1)))
	return c.Server.ID, c.AppPassword.Value
}

func TestCreateWithApp(t *testing.T) {
	e, _ := directEnv(t)
	id, pw := buildApp(t, e, true)
	script, got := appOn(t, e, id)
	require.Equal(t, demoScript, script)
	require.Equal(t, pw, got)
	row := srvRow(t, e, id)
	require.True(t, row.PasswordBooted)
	require.Nil(t, row.AppSecret, "the first start erases it")

	// Any setup disk written after the first start leaves the app out.
	require.True(t, syncNow(t, appOpts(t, e), id, true))
	script, got = appOn(t, e, id)
	require.Empty(t, script)
	require.Empty(t, got)
	require.NotNil(t, srvRow(t, e, id).App)
}

func TestAppKeptUntilFirstStart(t *testing.T) {
	e, _ := directEnv(t)
	id, pw := buildApp(t, e, false)
	require.NotNil(t, srvRow(t, e, id).AppSecret)
	require.True(t, syncNow(t, appOpts(t, e), id, true))
	script, got := appOn(t, e, id)
	require.Equal(t, demoScript, script)
	require.Equal(t, pw, got)
	power(t, e, id, "poweron")
	require.Nil(t, srvRow(t, e, id).AppSecret)
}

func TestCreateAppRefused(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	addSnapshot(t, e, "gold", "pve1", 10)
	big, disk, other, old := demoApp(), demoApp(), demoApp(), demoApp()
	big.Key, big.MinMemoryMB = "big", 1<<20
	disk.Key, disk.MinDiskGB = "disk", 1<<20
	other.Key, other.OS = "other", []apps.OS{{Flavor: "debian", Version: "13"}}
	old.Key, old.Retired = "old", true
	svc := appService(t, e, demoApp(), big, disk, other, old)
	offered, err := svc.Apps(ctx)
	require.NoError(t, err)
	require.Len(t, offered, 4)
	for _, key := range []string{"big", "disk", "other", "old", "nope"} {
		in := keyless("web")
		in.App = key
		_, err := svc.CreateWithPassword(ctx, e.Project, in)
		requireAPI(t, err, http.StatusUnprocessableEntity, "invalid_input")
	}
	in := keyless("web")
	in.App, in.Image, in.Location, in.Snapshot = "demo", "", "", "gold"
	_, err = svc.CreateWithPassword(ctx, e.Project, in)
	requireAPI(t, err, http.StatusUnprocessableEntity, "invalid_input")
	require.Zero(t, e.App.Ent.Server.Query().CountX(ctx))
}

func TestRebuildInstallsAppAgain(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	id, old := buildApp(t, e, true)
	// The list no longer has the app; the server's own copy is used.
	r, err := appService(t, e, []apps.App{}...).RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu"})
	require.NoError(t, err)
	require.Regexp(t, passwordRE, r.AppPassword.Value)
	require.NotEqual(t, old, r.AppPassword.Value)
	row := finishRebuild(t, e, servers.NewRebuildServerWorker(appOpts(t, e)), queuedArgs[servers.RebuildServerArgs](t, e, r.Action.ID))
	script, got := appOn(t, e, id)
	require.Equal(t, demoScript, script)
	require.Equal(t, r.AppPassword.Value, got)
	require.Nil(t, row.AppSecret)
	require.Nil(t, row.RebuildAppSecret)
	require.NotNil(t, row.App)
}

// A rebuild installs the listed version of the app, or the server's own copy once it is no longer offered.
func TestRebuildUsesListedApp(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	id, _ := buildApp(t, e, true)
	rebuild := func(list ...apps.App) string {
		r, err := appService(t, e, list...).RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu"})
		require.NoError(t, err)
		require.NoError(t, servers.NewRebuildServerWorker(appOpts(t, e)).Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, r.Action.ID), 1)))
		script, pw := appOn(t, e, id)
		require.Equal(t, r.AppPassword.Value, pw)
		return script
	}
	fixed := demoApp()
	fixed.Script, fixed.Port = demoScript+"echo fixed\n", 8443
	require.Equal(t, fixed.Script, rebuild(fixed))
	require.Equal(t, &fixed, srvRow(t, e, id).App)
	fixed.Retired = true
	require.Equal(t, demoScript+"echo fixed\n", rebuild(fixed))
	require.Equal(t, demoScript+"echo fixed\n", rebuild())
}

func TestRebuildAppImage(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	id, _ := buildApp(t, e, true)
	e.App.Ent.Image.Update().SetOsVersion("22.04").ExecX(ctx)
	svc := appService(t, e, demoApp())
	_, err := svc.RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu"})
	requireAPI(t, err, http.StatusUnprocessableEntity, "app_not_supported")
	require.Equal(t, servers.StatusRunning, status(t, e, id))

	r, err := svc.RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu", DropApp: true})
	require.NoError(t, err)
	require.Empty(t, r.AppPassword.Value)
	row := finishRebuild(t, e, servers.NewRebuildServerWorker(appOpts(t, e)), queuedArgs[servers.RebuildServerArgs](t, e, r.Action.ID))
	require.Nil(t, row.App)
	script, _ := appOn(t, e, id)
	require.Empty(t, script)
}

func TestRebuildAppFromSnapshot(t *testing.T) {
	for name, own := range map[string]bool{"own": true, "other": false} {
		t.Run(name, func(t *testing.T) {
			e, _ := directEnv(t)
			id, _ := buildApp(t, e, true)
			if own {
				ownSnapshot(t, e, id, true)
			} else {
				addSnapshot(t, e, "gold", "pve1", 10)
			}
			r, err := appService(t, e, demoApp()).RebuildWithApp(context.Background(), e.Project, id, servers.RebuildSource{Snapshot: "gold"})
			require.NoError(t, err)
			require.Empty(t, r.AppPassword.Value)
			row := finishRebuild(t, e, servers.NewRebuildServerWorker(appOpts(t, e)), queuedArgs[servers.RebuildServerArgs](t, e, r.Action.ID))
			require.Equal(t, own, row.App != nil)
			script, _ := appOn(t, e, id)
			require.Empty(t, script, "the snapshot's disk is left as it is")
		})
	}
}

func TestRebuildFailureKeepsApp(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	id, _ := buildApp(t, e, true)
	r, err := appService(t, e, demoApp()).RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu"})
	require.NoError(t, err)
	require.NotNil(t, srvRow(t, e, id).RebuildAppSecret)
	e.App.PVE.FailNext("/resize", http.StatusInternalServerError)
	require.Error(t, servers.NewRebuildServerWorker(appOpts(t, e)).Work(ctx, jobOf(queuedArgs[servers.RebuildServerArgs](t, e, r.Action.ID), 1)))
	row := srvRow(t, e, id)
	require.Nil(t, row.RebuildAppSecret)
	require.NotNil(t, row.App)
}

func TestAppPasswordNeverPersisted(t *testing.T) {
	ctx := context.Background()
	e, _ := directEnv(t)
	id, first := buildApp(t, e, false)
	r, err := appService(t, e, demoApp()).RebuildWithApp(ctx, e.Project, id, servers.RebuildSource{Image: "ubuntu"})
	require.NoError(t, err)
	require.NotContains(t, r.AppPassword.String()+r.AppPassword.GoString(), r.AppPassword.Value)
	for _, q := range []string{`select string_agg(s::text || encode(app_secret, 'escape') || encode(rebuild_app_secret, 'escape'), ' ') from servers s`,
		`select string_agg(j::text || j.args::text, ' ') from river_job j`, `select string_agg(a::text, ' ') from actions a`} {
		var all string
		require.NoError(t, e.App.SQL.QueryRow(q).Scan(&all))
		require.NotEmpty(t, all)
		require.NotContains(t, all, first, q)
		require.NotContains(t, all, r.AppPassword.Value, q)
	}
}
