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

package fetch

import (
	"crypto/tls"
	"net/http"
	"net/netip"
	"time"
)

// NewClientIdle builds a client with a custom read idle timeout.
func NewClientIdle(mode Mode, version string, idle time.Duration) *http.Client {
	return newClient(mode, version, idle, nil)
}

// NewClientAllowing builds a client that also dials the allowed address despite the refused ranges, with tlsCfg
// (may be nil) as its TLS config.
func NewClientAllowing(mode Mode, version string, allowed netip.AddrPort, tlsCfg *tls.Config) *http.Client {
	c := newClient(mode, version, readIdle, func(ap netip.AddrPort) bool { return ap == allowed })
	c.Transport.(uaTransport).rt.(*http.Transport).TLSClientConfig = tlsCfg
	return c
}
