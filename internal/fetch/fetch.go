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

// Package fetch is a guarded HTTP client for downloading member-supplied URLs without SSRF.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"syscall"
	"time"
)

// Mode is the admin's image_imports setting.
type Mode string

const (
	ModeOff    Mode = "off"
	ModePublic Mode = "public"
	ModeAny    Mode = "any"
)

// ParseMode parses a setting value.
func ParseMode(s string) (Mode, bool) {
	switch m := Mode(s); m {
	case ModeOff, ModePublic, ModeAny:
		return m, true
	}
	return "", false
}

const (
	maxURLLength   = 2048
	maxRedirects   = 5
	connectTimeout = 30 * time.Second
	readIdle       = 60 * time.Second
)

// ErrForbidden is wrapped by dial and redirect refusals.
var ErrForbidden = errors.New("fetch: address not allowed")

// Reasons that depend on where the host points.
const (
	ReasonForbidden    = "address not allowed"
	ReasonUnresolvable = "host unresolvable"
)

// URLError is a request-time URL rejection.
type URLError struct{ Reason string }

func (e *URLError) Error() string { return "fetch: " + e.Reason }

// Resolver looks up a host's addresses. net.DefaultResolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// CheckURL validates raw for a request: scheme, length and, unless mode is any, that the host is not
// resolvable only to refused addresses. ModeOff is treated like ModePublic. The dial hook still enforces the
// final address; this check exists to give the member an early, readable error.
func CheckURL(ctx context.Context, mode Mode, raw string, r Resolver) error {
	if len(raw) > maxURLLength {
		return &URLError{Reason: "url too long"}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return &URLError{Reason: "invalid url"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return &URLError{Reason: "scheme must be http or https"}
	}
	host := u.Hostname()
	if host == "" {
		return &URLError{Reason: "missing host"}
	}
	if mode == ModeAny {
		return nil
	}
	if r == nil {
		r = net.DefaultResolver
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if Refused(ip) {
			return &URLError{Reason: ReasonForbidden}
		}
		return nil
	}
	ips, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return &URLError{Reason: ReasonUnresolvable}
	}
	for _, ip := range ips {
		if !Refused(ip) {
			return nil
		}
	}
	return &URLError{Reason: ReasonForbidden}
}

// NewClient returns an HTTP client that refuses refused addresses (unless mode is any), follows at most 5
// http(s) redirects, ignores proxy environment variables and identifies itself as nebla/<version>.
func NewClient(mode Mode, version string) *http.Client {
	return newClient(mode, version, readIdle, nil)
}

// newClient builds the client. allow, if non-nil, exempts an address from the refused ranges (tests only).
func newClient(mode Mode, version string, idle time.Duration, allow func(netip.AddrPort) bool) *http.Client {
	d := &net.Dialer{Timeout: connectTimeout}
	if mode != ModeAny {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || (Refused(ap.Addr()) && (allow == nil || !allow(ap))) {
				return fmt.Errorf("%w: %s", ErrForbidden, address)
			}
			return nil
		}
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &idleConn{Conn: c, idle: idle}, nil
		},
		TLSHandshakeTimeout: connectTimeout,
		ForceAttemptHTTP2:   true,
		// No Accept-Encoding: gzip, so bodies stay as sent and keep their Content-Length.
		DisableCompression: true,
	}
	ua := "nebla/" + version + " (image import)"
	return &http.Client{
		Transport: uaTransport{rt: tr, ua: ua},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("fetch: stopped after %d redirects", maxRedirects)
			}
			if s := req.URL.Scheme; s != "http" && s != "https" {
				return fmt.Errorf("fetch: redirect scheme %q not allowed: %w", s, ErrForbidden)
			}
			return nil
		},
	}
}

// NewWebhookClient refuses the same addresses as NewClient but never follows a redirect: it returns that response.
func NewWebhookClient(mode Mode, version string) *http.Client {
	c := newClient(mode, version, readIdle, nil)
	t := c.Transport.(uaTransport)
	t.ua = "nebla/" + version + " (webhook)"
	tr := t.rt.(*http.Transport)
	tr.IdleConnTimeout = 90 * time.Second
	tr.MaxIdleConns = 100
	tr.MaxResponseHeaderBytes = 64 << 10
	c.Transport = t
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

type uaTransport struct {
	rt http.RoundTripper
	ua string
}

func (t uaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", t.ua)
	return t.rt.RoundTrip(req)
}

// idleConn fails a Read when no bytes arrive within idle.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c *idleConn) Read(p []byte) (int, error) {
	if err := c.Conn.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

// Redact reduces a URL to scheme://host/<last path segment>, dropping userinfo, query and fragment, so it is
// safe to log or store. It returns "" if raw does not parse.
func Redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	last := ""
	if u.Path != "" {
		last = path.Base(u.Path)
		if last == "/" || last == "." {
			last = ""
		}
	}
	return u.Scheme + "://" + u.Host + "/" + last
}
