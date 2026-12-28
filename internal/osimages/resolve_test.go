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

package osimages_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/stretchr/testify/require"
)

var keyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func TestParseChecksums(t *testing.T) {
	body := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n# comment\n" +
		strings.Repeat("a", 64) + "  gnu.img\n" +
		strings.Repeat("B", 64) + " *star.img\n" +
		"SHA256 (bsd.qcow2) = " + strings.Repeat("c", 64) + "\n" +
		"-----BEGIN PGP SIGNATURE-----\n\nabcDEF==\n-----END PGP SIGNATURE-----\n"
	got := osimages.ParseChecksums([]byte(body))
	require.Equal(t, map[string]string{
		"gnu.img":   strings.Repeat("a", 64),
		"star.img":  strings.Repeat("b", 64),
		"bsd.qcow2": strings.Repeat("c", 64),
	}, got)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return b
}

func fixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	files := map[string]string{
		"debian": "debian-SHA512SUMS",
		"ubuntu": "ubuntu-SHA256SUMS",
		"rocky":  "rocky-CHECKSUM",
		"alma":   "alma-CHECKSUM",
		"centos": "centos-CHECKSUM",
		"amazon": "amazon-SHA256SUMS",
	}
	// Families that find the checksum file in the directory index.
	indexed := map[string]struct{ suffix, sums string }{
		"fedora": {"CHECKSUM", "fedora-CHECKSUM"},
		"arch":   {".SHA256", "arch-SHA256"},
		"alpine": {".sha512", "alpine-sha512"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		family := strings.SplitN(parts[0], "-", 2)[0]
		last := parts[len(parts)-1]
		idx, ok := indexed[family]
		switch {
		case ok && len(parts) == 1:
			_, _ = w.Write(fixture(t, family+"-index.html"))
		case ok && strings.HasSuffix(last, idx.suffix):
			_, _ = w.Write(fixture(t, idx.sums))
		case family == "opensuse" && strings.HasSuffix(last, ".sha256"):
			_, _ = w.Write(fixture(t, "opensuse-sha256"))
		case files[family] != "" && len(parts) == 2:
			_, _ = w.Write(fixture(t, files[family]))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResolveEachEntry(t *testing.T) {
	srv := fixtureServer(t)
	lens := map[string]int{"sha256": 64, "sha512": 128}
	// Entries with checksum formats the built-in list doesn't have yet.
	list, err := osimages.ParseList(fixture(t, "new-formats.json"))
	require.NoError(t, err)
	require.Empty(t, list.Skipped)
	entries := osimages.Entries()
	for _, e := range list.Entries {
		if _, ok := osimages.Lookup(entries, e.Key); !ok {
			entries = append(entries, e)
		}
	}
	for _, e := range entries {
		t.Run(e.Key, func(t *testing.T) {
			dir := srv.URL + "/" + e.Key + "/"
			e.Dirs = []string{dir}
			got, err := osimages.Resolve(context.Background(), srv.Client(), e)
			require.NoError(t, err)
			require.True(t, e.File.MatchString(got.File), got.File)
			require.Regexp(t, `\.(qcow2|img)$`, got.File)
			require.Equal(t, dir+got.File, got.URL)
			require.Equal(t, e.Algorithm, got.Algorithm)
			require.Regexp(t, `^[0-9a-f]+$`, got.Checksum)
			require.Len(t, got.Checksum, lens[e.Algorithm])
			require.NotContains(t, got.File, "latest")
		})
	}
}

func TestResolvePrefersDatedOverLatest(t *testing.T) {
	h := strings.Repeat("d", 64)
	body := h + "  X-latest.qcow2\n" + h + "  X-20261101.qcow2\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	e := osimages.Entry{Dirs: []string{srv.URL + "/"}, ChecksumName: "SUMS", File: regexp.MustCompile(`^X-.*\.qcow2$`), Algorithm: "sha256", Format: "qcow2"}
	got, err := osimages.Resolve(context.Background(), srv.Client(), e)
	require.NoError(t, err)
	require.Equal(t, "X-20261101.qcow2", got.File)
}

func TestResolveFallsBackToArchive(t *testing.T) {
	h := strings.Repeat("e", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/archive/") {
			_, _ = w.Write([]byte(h + "  X-1.qcow2\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	e := osimages.Entry{Dirs: []string{srv.URL + "/current/", srv.URL + "/archive/"}, ChecksumName: "SUMS", File: regexp.MustCompile(`^X-`), Algorithm: "sha256", Format: "qcow2"}
	got, err := osimages.Resolve(context.Background(), srv.Client(), e)
	require.NoError(t, err)
	require.Equal(t, srv.URL+"/archive/X-1.qcow2", got.URL)
}

func TestResolveBodyCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2<<20)))
	}))
	defer srv.Close()
	e := osimages.Entry{Dirs: []string{srv.URL + "/"}, ChecksumName: "SUMS", File: regexp.MustCompile(`.`), Algorithm: "sha256", Format: "qcow2"}
	_, err := osimages.Resolve(context.Background(), srv.Client(), e)
	require.True(t, errors.Is(err, osimages.ErrUpstream))
}

func TestEntriesValid(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range osimages.Entries() {
		require.Regexp(t, keyRe, e.Key)
		require.False(t, seen[e.Key], e.Key)
		seen[e.Key] = true
		require.Contains(t, []string{"qcow2", "raw"}, e.Format)
		require.Contains(t, []string{"sha256", "sha512"}, e.Algorithm)
		require.NotEmpty(t, e.Dirs)
		got, ok := osimages.Lookup(osimages.Entries(), e.Key)
		require.True(t, ok)
		require.Equal(t, e.Key, got.Key)
	}
	_, ok := osimages.Lookup(osimages.Entries(), "nope")
	require.False(t, ok)
}

func resolveBody(t *testing.T, body string) (osimages.Resolved, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	e := osimages.Entry{Dirs: []string{srv.URL + "/"}, ChecksumName: "SUMS", File: regexp.MustCompile(`^X-.*\.qcow2$`), Algorithm: "sha256", Format: "qcow2"}
	return osimages.Resolve(context.Background(), srv.Client(), e)
}

func TestResolveIgnoresOlderDatedBuild(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	got, err := resolveBody(t, b+"  X-latest.qcow2\n"+b+"  X-20261101.qcow2\n"+a+"  X-20260901.qcow2\n")
	require.NoError(t, err)
	require.Equal(t, "X-20261101.qcow2", got.File)
	require.Equal(t, b, got.Checksum)

	got, err = resolveBody(t, b+"  X-latest.qcow2\n"+a+"  X-20261101.qcow2\n")
	require.NoError(t, err)
	require.Equal(t, "X-latest.qcow2", got.File)
	require.Equal(t, b, got.Checksum)
}

func TestResolveSkipsWrongHashLength(t *testing.T) {
	got, err := resolveBody(t, strings.Repeat("a", 40)+"  X-20261201.qcow2\n"+strings.Repeat("c", 64)+"  X-20261101.qcow2\n")
	require.NoError(t, err)
	require.Equal(t, "X-20261101.qcow2", got.File)
}

func dirServer(t *testing.T, files map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

func TestResolveBareHash(t *testing.T) {
	const img = "alpine-3.25.0-x86_64-cloudinit-r0.qcow2"
	h := strings.Repeat("a", 128)
	resolve := func(sumFile, body string) (osimages.Resolved, error) {
		dir := dirServer(t, map[string]string{sumFile: body})
		e := osimages.Entry{Dirs: []string{dir}, ChecksumName: sumFile, File: regexp.MustCompile(`^alpine-.*\.qcow2$`), Algorithm: "sha512", Format: "qcow2"}
		return osimages.Resolve(context.Background(), http.DefaultClient, e)
	}
	for _, ext := range []string{".sha512", ".SHA512"} {
		got, err := resolve(img+ext, strings.ToUpper(h)+"\n")
		require.NoError(t, err)
		require.Equal(t, img, got.File)
		require.Equal(t, h, got.Checksum)
	}
	for name, c := range map[string][2]string{
		"other name":   {"SHA512SUMS", h},
		"not an image": {"notes.txt.sha512", h},
		"short":        {img + ".sha512", h[:64]},
		"extra text":   {img + ".sha512", h + "\nmore"},
	} {
		_, err := resolve(c[0], c[1])
		require.ErrorIs(t, err, osimages.ErrUpstream, name)
	}
}

func TestResolveSortsVersions(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	got, err := resolveBody(t, b+"  X-3.24.10.qcow2\n"+a+"  X-3.24.9.qcow2\n")
	require.NoError(t, err)
	require.Equal(t, "X-3.24.10.qcow2", got.File)

	dir := dirServer(t, map[string]string{
		"":             `<a href="SUMS-3.24.9">x</a><a href="SUMS-3.24.10">y</a>`,
		"SUMS-3.24.9":  a + "  X-1.qcow2\n",
		"SUMS-3.24.10": b + "  X-2.qcow2\n",
	})
	e := osimages.Entry{Dirs: []string{dir}, ChecksumFile: regexp.MustCompile(`^SUMS-[0-9.]+$`), File: regexp.MustCompile(`^X-`), Algorithm: "sha256", Format: "qcow2"}
	got, err = osimages.Resolve(context.Background(), http.DefaultClient, e)
	require.NoError(t, err)
	require.Equal(t, "X-2.qcow2", got.File)
}

func TestResolveRejectsPathNames(t *testing.T) {
	h := strings.Repeat("a", 64)
	all := regexp.MustCompile(`^.*$`)
	for _, name := range []string{".", "..", "../x.qcow2", "a/b.qcow2"} {
		_, err := resolveEntry(t, map[string]string{"SUMS": h + "  " + name + "\n"},
			osimages.Entry{ChecksumName: "SUMS", File: all, Algorithm: "sha256"})
		require.ErrorContains(t, err, "no matching image", name)
	}
	_, err := resolveEntry(t, map[string]string{"...sha256": h}, osimages.Entry{ChecksumName: "...sha256", File: all, Algorithm: "sha256"})
	require.ErrorContains(t, err, "no matching image")
	for _, href := range []string{".", "..", "/"} {
		_, err := resolveEntry(t, map[string]string{"": `<a href="` + href + `">x</a>`},
			osimages.Entry{ChecksumFile: all, File: all, Algorithm: "sha256"})
		require.ErrorContains(t, err, "no checksum file", href)
	}
}

func TestResolveRejectsURLSyntaxInNames(t *testing.T) {
	h := strings.Repeat("a", 64)
	all := regexp.MustCompile(`^.*$`)
	for _, name := range []string{"x.qcow2?v=2", "x.qcow2#frag", "%2e%2e", "x%2F..%2Fy.qcow2"} {
		_, err := resolveEntry(t, map[string]string{"SUMS": h + "  " + name + "\n"},
			osimages.Entry{ChecksumName: "SUMS", File: all, Algorithm: "sha256"})
		require.ErrorContains(t, err, "no matching image", name)
		_, err = resolveEntry(t, map[string]string{"": `<a href="` + name + `">x</a>`},
			osimages.Entry{ChecksumFile: all, File: all, Algorithm: "sha256"})
		require.ErrorContains(t, err, "no checksum file", name)
	}
	got, err := resolveEntry(t, map[string]string{"SUMS": h + "  x+1~rc.qcow2\n"},
		osimages.Entry{ChecksumName: "SUMS", File: all, Algorithm: "sha256"})
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(got.URL, "/x+1~rc.qcow2"), got.URL)
}

func resolveEntry(t *testing.T, files map[string]string, e osimages.Entry) (osimages.Resolved, error) {
	t.Helper()
	e.Dirs = []string{dirServer(t, files)}
	return osimages.Resolve(context.Background(), http.DefaultClient, e)
}

func TestResolveRefusesPlainHTTPRedirect(t *testing.T) {
	sum := strings.Repeat("ab", 64)
	var reached atomic.Bool
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
		fmt.Fprintf(w, "%s  x.qcow2\n", sum)
	}))
	t.Cleanup(plain.Close)
	secure := httptest.NewTLSServer(http.RedirectHandler(plain.URL+"/SUMS", http.StatusFound))
	t.Cleanup(secure.Close)
	hc := secure.Client()

	_, err := osimages.Resolve(context.Background(), hc, osimages.Entry{Key: "k", Dirs: []string{secure.URL + "/"},
		ChecksumName: "SUMS", File: regexp.MustCompile(`^x\.qcow2$`), Algorithm: "sha512", Format: "qcow2"})
	require.ErrorIs(t, err, osimages.ErrUpstream)
	require.False(t, reached.Load())
	require.Nil(t, hc.CheckRedirect, "the caller's client is left alone")
}
