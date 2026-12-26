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

	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type placementJSON struct {
	PlacementStrategy string `json:"placement_strategy"`
	Nodes             []struct {
		ID                 int64  `json:"id"`
		Name               string `json:"name"`
		MemoryLimitPercent *int   `json:"memory_limit_percent"`
		MemoryPromised     *int64 `json:"memory_promised"`
	} `json:"nodes"`
}

func TestAdminPlacement(t *testing.T) {
	app := testutil.NewApp(t, testutil.QueueOnlyJobs(t))
	e := testutil.NewServerEnv(app)
	path := "/v1/admin/locations/" + itoa(e.Location)
	get := func(res *http.Response) (out placementJSON) {
		t.Helper()
		raw := app.Body(res)
		require.Equal(t, http.StatusOK, res.StatusCode, raw)
		require.NoError(t, json.Unmarshal([]byte(raw), &out))
		return out
	}
	noIP := map[string]any{"public_net": map[string]any{"ipv4": false}}
	for _, name := range []string{"a", "b"} {
		s := e.CreateServer(name, noIP)
		app.Ent.Server.UpdateOneID(s.ServerID).SetNode("pve1").ExecX(t.Context())
	}

	loc := get(e.Admin.Get(path))
	require.Equal(t, "spread", loc.PlacementStrategy)
	require.Equal(t, "pve1", loc.Nodes[0].Name)
	require.Equal(t, int64(4<<30), *loc.Nodes[0].MemoryPromised)
	require.Zero(t, *loc.Nodes[1].MemoryPromised)
	require.Zero(t, *loc.Nodes[0].MemoryLimitPercent)

	require.Equal(t, "fill", get(e.Admin.Send(http.MethodPut, path+"/placement", map[string]any{"strategy": "fill"})).PlacementStrategy)
	require.Equal(t, "fill", get(e.Admin.Get(path)).PlacementStrategy)

	node := path + "/nodes/" + itoa(loc.Nodes[0].ID)
	res := e.Admin.Send(http.MethodPut, node, map[string]any{"memory_limit_percent": 90})
	raw := app.Body(res)
	require.Equal(t, http.StatusOK, res.StatusCode, raw)
	var n struct {
		Limit    int   `json:"memory_limit_percent"`
		Promised int64 `json:"memory_promised"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &n))
	require.Equal(t, 90, n.Limit)
	require.Equal(t, int64(4<<30), n.Promised)

	for _, bad := range []struct {
		path string
		body map[string]any
	}{{path + "/placement", map[string]any{"strategy": "x"}}, {path + "/placement", map[string]any{}}, {node, map[string]any{"memory_limit_percent": 5}}} {
		res := e.Admin.Send(http.MethodPut, bad.path, bad.body)
		require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, app.Body(res))
	}
	res = e.Admin.Send(http.MethodPut, "/v1/admin/locations/999/placement", map[string]any{"strategy": "fill"})
	require.Equal(t, http.StatusNotFound, res.StatusCode, app.Body(res))

	app.CreateUser("member@example.com", false)
	member := app.Login("member@example.com")
	res = member.Send(http.MethodPut, path+"/placement", map[string]any{"strategy": "fill"})
	require.Equal(t, http.StatusForbidden, res.StatusCode, app.Body(res))
	seen := app.Body(e.C.Get("/v1/locations"))
	require.Contains(t, seen, "eu-1")
	for _, f := range []string{"placement", "memory_limit", "memory_promised"} {
		require.False(t, strings.Contains(seen, f), seen)
	}
}
