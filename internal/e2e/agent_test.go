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

//go:build e2e

package e2e_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// offlineBoot makes cloud-init's own package step fail: downloads go to a dead proxy until runcmd, which comes after it.
const offlineBoot = `#cloud-config
bootcmd:
  - |
    if [ -d /etc/apt ]; then
      printf 'Acquire::http::Proxy "http://127.0.0.1:9";\nAcquire::https::Proxy "http://127.0.0.1:9";\n' > /etc/apt/apt.conf.d/99offline
    else
      cp /etc/dnf/dnf.conf /root/dnf.conf && echo proxy=http://127.0.0.1:9 >> /etc/dnf/dnf.conf
      rpm -e qemu-guest-agent || true # some images come with it
    fi
runcmd:
  - if [ -d /etc/apt ]; then rm /etc/apt/apt.conf.d/99offline; else mv /root/dnf.conf /etc/dnf/dnf.conf; fi
`

// TestAgentRetry checks that the guest agent still gets installed when the first download fails.
//
//	E2E_AGENT_KEYS  comma separated catalog keys to run instead of debian-13 and rocky-9
func TestAgentRetry(t *testing.T) {
	keys := keysFrom("E2E_AGENT_KEYS")
	if len(keys) == 0 {
		keys = []string{"debian-13", "rocky-9"}
	}
	s := newOSStore(t)
	call(t, s.app, s.admin, http.MethodPost, "/v1/admin/server_types", map[string]any{"name": keylessType, "cores": osCores,
		"memory_mb": osMemoryMB, "disk_gb": osDiskGB}, http.StatusCreated, nil)
	token := s.app.TokenClient(s.admin.CreateToken(s.proj, "read_write"))
	s.checkLeftovers(t)
	t.Run("images", func(t *testing.T) {
		for _, key := range keys {
			t.Run(key, func(t *testing.T) {
				t.Parallel()
				s.build(t, key)
				srv := s.newServer(t, token, key, "agent", map[string]any{"ssh_keys": []string{"e2e"}, "user_data": offlineBoot})
				family, _, _ := strings.Cut(key, "-")
				c, _ := s.waitSSH(t, srv.ip, guestUsers[family])
				defer c.Close()
				start := time.Now()
				out, _ := guestRun(c, cloudWait, "cloud-init status --wait --long 2>&1 | tr -s '.'")
				// Older versions write the name with underscores.
				require.Contains(t, strings.ReplaceAll(out, "_", "-"), "package-update-upgrade-install", "the first install was meant to fail: %s", out)
				out, err := guestRun(c, time.Minute, "systemctl is-active qemu-guest-agent")
				require.NoError(t, err, "%s\n%s", out, guestMust(t, c, "sudo tail -n 80 /var/log/cloud-init-output.log"))
				require.Contains(t, guestMust(t, c, "sudo cat /var/log/cloud-init-output.log"), "running 'single'", "the agent was there without a retry")
				t.Logf("%s: the agent runs, %s after SSH answered", key, time.Since(start).Round(time.Second))
			})
		}
	})
}
