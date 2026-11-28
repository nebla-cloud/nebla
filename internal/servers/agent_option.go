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

package servers

import "strings"

// agentBool parses a Proxmox boolean.
func agentBool(v string) (val, ok bool) {
	switch strings.ToLower(v) {
	case "1", "yes", "on", "true":
		return true, true
	case "0", "no", "off", "false":
		return false, true
	}
	return false, false
}

// agentEnabled reports whether a VM's agent option turns the guest agent on, with or without sub-options.
func agentEnabled(v string) bool {
	for i, part := range strings.Split(v, ",") {
		if rest, ok := strings.CutPrefix(part, "enabled="); ok {
			part = rest
		} else if i != 0 {
			continue
		}
		if on, ok := agentBool(part); ok {
			return on
		}
	}
	return false
}

// enableAgent turns the agent option on, keeping its other sub-options.
func enableAgent(v string) string {
	if v == "" {
		return "1"
	}
	parts := strings.Split(v, ",")
	for i, p := range parts {
		if _, ok := strings.CutPrefix(p, "enabled="); ok {
			parts[i] = "enabled=1"
			return strings.Join(parts, ",")
		}
		if _, ok := agentBool(p); ok && i == 0 {
			parts[i] = "1"
			return strings.Join(parts, ",")
		}
	}
	return strings.Join(append([]string{"enabled=1"}, parts...), ",")
}
