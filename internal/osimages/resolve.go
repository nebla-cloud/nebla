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

package osimages

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

var ErrUpstream = errors.New("osimages: upstream unavailable")

const maxBody = 1 << 20

// timeout limits resolving one whole entry, and each list request; tests shorten it.
var timeout = 30 * time.Second

type Resolved struct{ URL, File, Checksum, Algorithm string }

var (
	gnuLine = regexp.MustCompile(`^([0-9a-fA-F]{32,})\s+\*?(\S+)$`)
	bsdLine = regexp.MustCompile(`^[A-Za-z0-9-]+ \((.+)\) = ([0-9a-fA-F]{32,})$`)
	hrefRe  = regexp.MustCompile(`href="([^"]+)"`)
)

var hashLen = map[string]int{"sha256": 64, "sha512": 128}

var (
	errNotFound = errors.New("not found")
	errTooLarge = errors.New("body too large")
)

// parseChecksums maps file name to lowercase hex for GNU and BSD style lines.
func parseChecksums(body []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if m := gnuLine.FindStringSubmatch(line); m != nil {
			out[m[2]] = strings.ToLower(m[1])
		} else if m := bsdLine.FindStringSubmatch(line); m != nil {
			out[m[1]] = strings.ToLower(m[2])
		}
	}
	return out
}

// plainName reports whether n, appended to a directory URL, names a file in it and nothing else.
func plainName(n string) bool {
	return n != "." && n != ".." && !strings.ContainsAny(n, "/?#%")
}

// bareHash reads a checksum file named <image>.sha256 or .sha512 that holds only the hash.
func bareHash(name string, body []byte, algorithm string) map[string]string {
	ext := path.Ext(name)
	sum := strings.ToLower(strings.TrimSpace(string(body)))
	if _, ok := hashLen[strings.ToLower(strings.TrimPrefix(ext, "."))]; !ok || len(sum) != hashLen[algorithm] {
		return nil
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return nil
	}
	return map[string]string{strings.TrimSuffix(name, ext): sum}
}

// compareNatural orders names with runs of digits compared as numbers.
func compareNatural(a, b string) int {
	x, y := a, b
	for x != "" && y != "" {
		n, m := digits(x), digits(y)
		if n > 0 && m > 0 {
			p, q := strings.TrimLeft(x[:n], "0"), strings.TrimLeft(y[:m], "0")
			if c := cmp.Or(cmp.Compare(len(p), len(q)), strings.Compare(p, q)); c != 0 {
				return c
			}
			x, y = x[n:], y[m:]
			continue
		}
		if x[0] != y[0] {
			return cmp.Compare(x[0], y[0])
		}
		x, y = x[1:], y[1:]
	}
	return cmp.Or(cmp.Compare(len(x), len(y)), strings.Compare(a, b))
}

// digits counts the digits at the start of s.
func digits(s string) int {
	return len(s) - len(strings.TrimLeft(s, "0123456789"))
}

// fetchError hides the transport cause from the message, which build errors carry; logs can still read it.
type fetchError struct {
	msg   string
	cause error
}

func (e *fetchError) Error() string { return e.msg }

// transportCause is the hidden cause of a failed fetch, for logs only.
func transportCause(err error) error {
	var fe *fetchError
	if errors.As(err, &fe) {
		return fe.cause
	}
	return nil
}

// httpsOnly is hc refusing to be redirected from https to anything else.
func httpsOnly(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.Scheme != "https" && via[len(via)-1].URL.Scheme == "https" {
			return errors.New("refused redirect")
		}
		return nil
	}
	return &c
}

func fetch(ctx context.Context, hc *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &fetchError{"request failed", err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, &fetchError{"read failed", err}
	}
	if len(b) > maxBody {
		return nil, errTooLarge
	}
	return b, nil
}

func checksumName(ctx context.Context, hc *http.Client, e Entry, dir string) (string, error) {
	if e.ChecksumName != "" {
		return e.ChecksumName, nil
	}
	idx, err := fetch(ctx, hc, dir)
	if err != nil {
		return "", err
	}
	var names []string
	for _, m := range hrefRe.FindAllStringSubmatch(string(idx), -1) {
		if n := path.Base(m[1]); plainName(n) && e.ChecksumFile.MatchString(n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no checksum file in index")
	}
	return slices.MaxFunc(names, compareNatural), nil
}

func pick(e Entry, sums map[string]string) (name, sum string, ok bool) {
	want := hashLen[e.Algorithm]
	var names []string
	for n, h := range sums {
		if plainName(n) && e.File.MatchString(n) && len(h) == want {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "", "", false
	}
	slices.SortFunc(names, compareNatural)
	latest := ""
	for _, n := range names {
		if strings.Contains(n, "latest") {
			latest = n
		}
	}
	if latest == "" {
		n := names[len(names)-1]
		return n, sums[n], true
	}
	// Pin the newest dated name that shares the latest alias's hash.
	pinned := latest
	for _, n := range names {
		if !strings.Contains(n, "latest") && sums[n] == sums[latest] {
			pinned = n
		}
	}
	return pinned, sums[pinned], true
}

// Resolve picks the concrete image file and hash from the first dir that serves it.
func Resolve(ctx context.Context, hc *http.Client, e Entry) (Resolved, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	hc = httpsOnly(hc)
	for _, dir := range e.Dirs {
		name, err := checksumName(ctx, hc, e, dir)
		var body []byte
		if err == nil {
			body, err = fetch(ctx, hc, dir+name)
		}
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return Resolved{}, fmt.Errorf("%w: %s: %w", ErrUpstream, e.Key, err)
		}
		sums := parseChecksums(body)
		if len(sums) == 0 {
			sums = bareHash(name, body, e.Algorithm)
		}
		file, sum, ok := pick(e, sums)
		if !ok {
			return Resolved{}, fmt.Errorf("%w: %s: no matching image in checksum file", ErrUpstream, e.Key)
		}
		return Resolved{URL: dir + file, File: file, Checksum: sum, Algorithm: e.Algorithm}, nil
	}
	return Resolved{}, fmt.Errorf("%w: %s: not found", ErrUpstream, e.Key)
}
