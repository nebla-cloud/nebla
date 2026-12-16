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
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/fetch"
)

type stubResolver struct {
	addrs []netip.Addr
	err   error
}

func (s stubResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return s.addrs, s.err
}

func addrs(ss ...string) []netip.Addr {
	out := make([]netip.Addr, 0, len(ss))
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestParseMode(t *testing.T) {
	for _, s := range []string{"off", "public", "any"} {
		m, ok := fetch.ParseMode(s)
		assert.True(t, ok)
		assert.Equal(t, fetch.Mode(s), m)
	}
	_, ok := fetch.ParseMode("lan")
	assert.False(t, ok)
}

func TestCheckURL(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", 2049-len("https://example.com/"))
	require.Len(t, long, 2049)
	public := stubResolver{addrs: addrs("1.1.1.1")}

	tests := []struct {
		name   string
		mode   fetch.Mode
		url    string
		r      fetch.Resolver
		reason string // empty means ok
	}{
		{"scheme", fetch.ModePublic, "ftp://x", public, "scheme"},
		{"too long", fetch.ModePublic, long, public, "too long"},
		{"literal private", fetch.ModePublic, "http://10.0.0.1/a.qcow2", public, "address"},
		{"literal mapped", fetch.ModePublic, "http://[::ffff:10.0.0.1]/a", public, "address"},
		{"only private", fetch.ModePublic, "https://h.example/a", stubResolver{addrs: addrs("10.0.0.5")}, "address"},
		{"mixed", fetch.ModePublic, "https://h.example/a", stubResolver{addrs: addrs("10.0.0.5", "1.1.1.1")}, ""},
		{"any literal private", fetch.ModeAny, "http://10.0.0.1/a", public, ""},
		{"any scheme", fetch.ModeAny, "ftp://x", public, "scheme"},
		{"resolver error", fetch.ModePublic, "https://h.example/a", stubResolver{err: errors.New("nxdomain")}, "unresolvable"},
		{"no addresses", fetch.ModePublic, "https://h.example/a", stubResolver{}, "unresolvable"},
		{"off acts public", fetch.ModeOff, "http://10.0.0.1/a", public, "address"},
		{"no host", fetch.ModePublic, "https:///a", public, "host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := fetch.CheckURL(context.Background(), tt.mode, tt.url, tt.r)
			if tt.reason == "" {
				require.NoError(t, err)
				return
			}
			var ue *fetch.URLError
			require.ErrorAs(t, err, &ue)
			assert.Contains(t, ue.Reason, tt.reason)
		})
	}
}

func TestClientRefusesPrivateDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(srv.Close)

	_, err := fetch.NewClient(fetch.ModePublic, "t").Get(srv.URL)
	require.Error(t, err)
	assert.ErrorIs(t, err, fetch.ErrForbidden)

	_, err = fetch.NewClient(fetch.ModeOff, "t").Get(srv.URL)
	assert.ErrorIs(t, err, fetch.ErrForbidden)

	resp, err := fetch.NewClient(fetch.ModeAny, "t").Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestClientDoesNotCompress(t *testing.T) {
	body := []byte("\x1f\x8b raw gzip bytes")
	var accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	resp, err := fetch.NewClient(fetch.ModeAny, "t").Get(srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.NotContains(t, accept, "gzip")
	assert.EqualValues(t, len(body), resp.ContentLength)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, body, got, "not decoded")
}

func TestClientRedirects(t *testing.T) {
	var ua string
	mux := http.NewServeMux()
	mux.HandleFunc("/hop/", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hop/"))
		if n == 0 {
			ua = r.Header.Get("User-Agent")
			return
		}
		http.Redirect(w, r, "/hop/"+strconv.Itoa(n-1), http.StatusFound)
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := fetch.NewClient(fetch.ModeAny, "t")

	resp, err := c.Get(srv.URL + "/hop/5")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, "nebla/t (image import)", ua)

	_, err = c.Get(srv.URL + "/hop/6")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirects")

	_, err = c.Get(srv.URL + "/file")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scheme")
}

func TestClientPublicRefusesRedirectToPrivate(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(target.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(first.Close)
	fu, err := url.Parse(first.URL)
	require.NoError(t, err)

	// The first server is exempted so the request gets as far as the redirect; the target is not.
	c := fetch.NewClientAllowing(fetch.ModePublic, "t", netip.MustParseAddrPort(fu.Host), nil)
	_, err = c.Get(first.URL)
	require.Error(t, err)
	assert.ErrorIs(t, err, fetch.ErrForbidden)
}

func TestClientFollowsHTTPSDowngrade(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(plain.Close)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	pool := x509.NewCertPool()
	pool.AddCert(secure.Certificate())

	c := fetch.NewClientAllowing(fetch.ModeAny, "t", netip.AddrPort{}, &tls.Config{RootCAs: pool})
	resp, err := c.Get(secure.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "http", resp.Request.URL.Scheme)
}

func TestCheckURLNilResolver(t *testing.T) {
	// A literal IP never reaches the resolver; a nil resolver must not panic on a name either.
	require.NoError(t, fetch.CheckURL(context.Background(), fetch.ModePublic, "http://1.1.1.1/a", nil))
	assert.NotPanics(t, func() {
		_ = fetch.CheckURL(context.Background(), fetch.ModePublic, "http://localhost/a", nil)
	})
	var ue *fetch.URLError
	require.ErrorAs(t, fetch.CheckURL(context.Background(), fetch.ModePublic, "http://localhost/a", nil), &ue)
}

func TestClientReadIdleTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	c := fetch.NewClientIdle(fetch.ModeAny, "t", 100*time.Millisecond)
	resp, err := c.Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	buf := make([]byte, 10)
	start := time.Now()
	_, err = resp.Body.Read(buf)
	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestRedact(t *testing.T) {
	assert.Equal(t, "https://h.example/y.qcow2", fetch.Redact("https://u:p@h.example/x/y.qcow2?sig=abc"))
	assert.Equal(t, "http://h.example:8080/", fetch.Redact("http://h.example:8080"))
	assert.Equal(t, "", fetch.Redact("::bad"))
}
