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

package fetch_test

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nebla-cloud/nebla/internal/fetch"
)

func TestRefused(t *testing.T) {
	refused := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.0.1", "169.254.169.254", "0.0.0.0",
		"224.0.0.1", "192.0.2.1", "198.51.100.7", "203.0.113.9", "198.18.0.1", "::1", "fc00::1", "fe80::1",
		"::ffff:10.0.0.1", "::ffff:127.0.0.1", "2001:db8::1", "ff02::1", "::", "64:ff9b::a00:1", "64:ff9b:1::1", "2002:a00:1::1", "3fff::1",
	}
	for _, s := range refused {
		assert.True(t, fetch.Refused(netip.MustParseAddr(s)), s)
	}
	for _, s := range []string{"1.1.1.1", "2606:4700::1111", "::ffff:8.8.8.8"} {
		assert.False(t, fetch.Refused(netip.MustParseAddr(s)), s)
	}
}
