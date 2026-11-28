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
	"testing"

	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

func TestAgentOption(t *testing.T) {
	cases := []struct {
		in      string
		enabled bool
		enable  string
	}{
		{"", false, "1"},
		{"1", true, "1"},
		{"0", false, "1"},
		{"yes", true, "1"},
		{"no", false, "1"},
		{"on", true, "1"},
		{"off", false, "1"},
		{"true", true, "1"},
		{"false", false, "1"},
		{"enabled=yes", true, "enabled=1"},
		{"enabled=no", false, "enabled=1"},
		{"enabled=0,fstrim_cloned_disks=1", false, "enabled=1,fstrim_cloned_disks=1"},
		{"enabled=on,type=virtio", true, "enabled=1,type=virtio"},
		{"off,fstrim_cloned_disks=1", false, "1,fstrim_cloned_disks=1"},
		{"fstrim_cloned_disks=1", false, "enabled=1,fstrim_cloned_disks=1"},
	}
	for _, c := range cases {
		require.Equal(t, c.enabled, servers.AgentEnabled(c.in), "enabled %q", c.in)
		require.Equal(t, c.enable, servers.EnableAgent(c.in), "enable %q", c.in)
	}
}
