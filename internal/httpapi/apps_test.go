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
	"testing"

	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func decodeApps[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	defer res.Body.Close()
	var v T
	require.NoError(t, json.NewDecoder(res.Body).Decode(&v))
	return v
}

func TestAppsAPI(t *testing.T) {
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	res := e.C.Get("/v1/apps")
	list := decodeApps[struct{ Apps []map[string]any }](t, res)
	require.Equal(t, http.StatusOK, res.StatusCode)
	byKey := map[string]map[string]any{}
	for _, a := range list.Apps {
		require.NotContains(t, a, "script")
		byKey[a["key"].(string)] = a
	}
	require.Nil(t, byKey["docker"]["username"])
	require.Nil(t, byKey["docker"]["port"])
	require.Equal(t, "admin", byKey["wordpress"]["username"])

	body := map[string]any{"name": "blog", "server_type": "small", "image": "ubuntu", "location": "eu-1", "app": "wordpress"}
	require.Equal(t, http.StatusUnprocessableEntity, e.C.Send(http.MethodPost, "/v1/servers", body).StatusCode, "WordPress needs Debian 13")

	e.App.Ent.Image.Update().SetOsFlavor("debian").SetOsVersion("13").ExecX(context.Background())
	res = e.C.Send(http.MethodPost, "/v1/servers", body)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	made := decodeApps[struct {
		Server struct {
			ID  int64
			App map[string]any
		}
		AppPassword *string `json:"app_password"`
	}](t, res)
	require.NotNil(t, made.AppPassword)
	require.Equal(t, map[string]any{"key": "wordpress", "name": "WordPress", "website": "https://wordpress.org", "port": 443.0, "username": "admin"}, made.Server.App)

	raw := decodeApps[map[string]any](t, e.C.Get("/v1/servers/"+itoa(made.Server.ID)))
	require.NotContains(t, raw, "app_password")
}
