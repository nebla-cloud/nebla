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
	"errors"
	"net/http"
	"testing"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

const gib = int64(1) << 30

func online(name string, maxGiB, usedGiB, reservedGiB int64) servers.NodeLoad {
	return servers.NodeLoad{Name: name, Enabled: true, Status: "online", MaxMem: maxGiB * gib, Mem: usedGiB * gib, Reserved: reservedGiB * gib}
}

func TestPlaceMostFreeMemory(t *testing.T) {
	req := servers.PlaceRequest{MemoryMB: 2048, Templates: []catalog.Template{{VMID: 9000}}}
	cases := []struct {
		name  string
		nodes []servers.NodeLoad
		want  string
	}{
		{"most free wins", []servers.NodeLoad{online("a", 64, 40, 0), online("b", 64, 10, 0), online("c", 64, 20, 0)}, "b"},
		{"reserved counts", []servers.NodeLoad{online("a", 64, 10, 30), online("b", 64, 20, 0)}, "b"},
		// a: 30 GiB used (running VMs are in mem) + 0 reserved; b: 10 used + 25 reserved for not-yet-running servers.
		{"mem and reserved both subtract", []servers.NodeLoad{online("a", 64, 30, 0), online("b", 64, 10, 25)}, "a"},
		{"tie lowest name", []servers.NodeLoad{online("pve2", 64, 10, 0), online("pve1", 64, 10, 0)}, "pve1"},
		{"skips disabled", []servers.NodeLoad{{Name: "a", Enabled: false, Status: "online", MaxMem: 64 * gib}, online("b", 64, 60, 0)}, "b"},
		{"skips offline", []servers.NodeLoad{{Name: "a", Enabled: true, Status: "offline", MaxMem: 64 * gib}, online("b", 64, 60, 0)}, "b"},
		{"skips missing", []servers.NodeLoad{{Name: "a", Enabled: true, Status: catalog.NodeMissing, MaxMem: 64 * gib}, online("b", 64, 60, 0)}, "b"},
		{"skips node too full", []servers.NodeLoad{online("a", 64, 63, 0), online("b", 8, 2, 0)}, "b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := servers.Place(tc.nodes, req)
			require.NoError(t, err)
			require.Equal(t, servers.Placement{Node: tc.want, TemplateVMID: 9000}, got)
		})
	}
}

func TestPlaceSkipsNodeWithoutLocalTemplate(t *testing.T) {
	nodes := []servers.NodeLoad{online("a", 64, 1, 0), online("b", 64, 30, 0), online("c", 64, 20, 0)}
	place := func(nodes []servers.NodeLoad, tmpls ...catalog.Template) servers.Placement {
		got, _, err := servers.Place(nodes, servers.PlaceRequest{MemoryMB: 1024, Templates: tmpls})
		require.NoError(t, err)
		return got
	}
	require.Equal(t, servers.Placement{Node: "c", TemplateVMID: 9200},
		place(nodes, catalog.Template{Node: "b", VMID: 9100}, catalog.Template{Node: "c", VMID: 9200}),
		"a has no template and b has less free memory")

	// A node-local template beats the shared one on that node; other nodes use the shared one.
	both := []catalog.Template{{Node: "", VMID: 9000}, {Node: "a", VMID: 9001}}
	require.Equal(t, servers.Placement{Node: "a", TemplateVMID: 9001}, place(nodes, both...))
	require.Equal(t, servers.Placement{Node: "c", TemplateVMID: 9000}, place(nodes[1:], both...))
}

func TestPlaceNoCapacity(t *testing.T) {
	shared := []catalog.Template{{VMID: 9000}}
	cases := map[string]struct {
		nodes []servers.NodeLoad
		tmpls []catalog.Template
	}{
		"all full":         {[]servers.NodeLoad{online("a", 16, 10, 0), online("b", 16, 4, 6)}, shared},
		"no nodes":         {nil, shared},
		"no templates":     {[]servers.NodeLoad{online("a", 64, 0, 0)}, nil},
		"template offline": {[]servers.NodeLoad{online("a", 64, 0, 0), {Name: "b", Status: "offline", Enabled: true, MaxMem: 64 * gib}}, []catalog.Template{{Node: "b", VMID: 1}}},
		"overcommitted":    {[]servers.NodeLoad{online("a", 16, 10, 20)}, shared},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := servers.Place(tc.nodes, servers.PlaceRequest{MemoryMB: 8192, Templates: tc.tmpls})
			var e apierr.E
			require.True(t, errors.As(err, &e), "want apierr, got %v", err)
			require.Equal(t, http.StatusUnprocessableEntity, e.Status)
			require.Equal(t, "resource_unavailable", e.Code)
		})
	}
	// Exactly enough memory fits.
	got, _, err := servers.Place([]servers.NodeLoad{online("a", 16, 4, 4)}, servers.PlaceRequest{MemoryMB: 8192, Templates: shared})
	require.NoError(t, err)
	require.Equal(t, "a", got.Node)
}

func TestPlaceFill(t *testing.T) {
	req := servers.PlaceRequest{Strategy: servers.StrategyFill, MemoryMB: 2048, Templates: []catalog.Template{{VMID: 9000}}}
	got, _, err := servers.Place([]servers.NodeLoad{online("a", 64, 10, 0), online("b", 64, 60, 0), online("c", 64, 63, 0)}, req)
	require.NoError(t, err)
	require.Equal(t, "b", got.Node, "c is fuller but doesn't fit")
	got, _, err = servers.Place([]servers.NodeLoad{online("pve2", 64, 10, 0), online("pve1", 64, 10, 0)}, req)
	require.NoError(t, err)
	require.Equal(t, "pve1", got.Node)
}

func TestPlaceMemoryLimit(t *testing.T) {
	req := servers.PlaceRequest{MemoryMB: 4096, Templates: []catalog.Template{{VMID: 9000}}}
	node := func(maxGiB, usedGiB, promisedGiB int64, limit int) []servers.NodeLoad {
		n := online("a", maxGiB, usedGiB, 0)
		n.Promised, n.MemoryLimit = promisedGiB*gib, limit
		return []servers.NodeLoad{n}
	}
	for _, tc := range []struct {
		name  string
		nodes []servers.NodeLoad
		why   string // "" means it fits
	}{
		{"no limit ignores promised", node(40, 4, 100, 0), ""},
		{"exactly at the limit", node(40, 4, 32, 90), ""},
		{"over the limit", node(40, 4, 33, 90), "memory limit"},
		{"already over a new limit", node(40, 4, 39, 50), "memory limit"},
		{"above 100 percent allows more", node(40, 4, 50, 150), ""},
		{"measured check still applies", node(40, 38, 10, 400), "not enough memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, rejects, err := servers.Place(tc.nodes, req)
			if tc.why == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, []servers.Reject{{Node: "a", Reason: tc.why}}, rejects)
		})
	}
}

func TestPlaceDisk(t *testing.T) {
	req := servers.PlaceRequest{MemoryMB: 1024, DiskGB: 20, Templates: []catalog.Template{{VMID: 9000}}}
	disk := func(n servers.NodeLoad, gb int64) servers.NodeLoad { n.DiskFree = new(gb * gib); return n }
	got, rejects, err := servers.Place([]servers.NodeLoad{disk(online("a", 64, 0, 0), 19), disk(online("b", 64, 50, 0), 20)}, req)
	require.NoError(t, err)
	require.Equal(t, "b", got.Node)
	require.Equal(t, []servers.Reject{{Node: "a", Reason: "not enough disk"}}, rejects)
	got, _, err = servers.Place([]servers.NodeLoad{online("a", 64, 0, 0)}, req)
	require.NoError(t, err)
	require.Equal(t, "a", got.Node, "unknown disk space doesn't block")
}

func TestPlaceRejectOrder(t *testing.T) {
	off := online("a", 64, 0, 0)
	off.Enabled = false
	gone := online("b", 64, 0, 0)
	gone.Status = "offline"
	_, rejects, err := servers.Place([]servers.NodeLoad{off, gone, online("c", 64, 0, 0), online("d", 2, 2, 0)},
		servers.PlaceRequest{MemoryMB: 1024, Templates: []catalog.Template{{Node: "d", VMID: 9000}}})
	require.Error(t, err)
	require.Equal(t, []servers.Reject{{"a", "disabled"}, {"b", "offline"}, {"c", "no template"}, {"d", "not enough memory"}}, rejects)
}
