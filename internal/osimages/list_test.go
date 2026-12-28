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
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/stretchr/testify/require"
)

func goodEntry() map[string]any {
	return map[string]any{
		"key": "alpine-3.25", "system": "Alpine Linux", "summary": "Small image.", "description": "Alpine 3.25",
		"os_flavor": "alpine", "os_version": "3.25", "eol": "2028-11-01", "retired": true,
		"dirs": []string{"https://example.org/a/", "https://example.org/b/"}, "checksum_file": `^x\.sha512$`,
		"file": `^x\.qcow2$`, "algorithm": "sha512", "format": "raw", "cpu": "x86-64-v3",
	}
}

func with(kv ...any) map[string]any {
	m := goodEntry()
	m["key"] = "other"
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func listJSON(t *testing.T, schema int, entries ...map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"schema": schema, "serial": 7, "published_at": "2026-12-28T10:00:00Z", "entries": entries})
	require.NoError(t, err)
	return b
}

func parse(t *testing.T, entries ...map[string]any) osimages.List {
	t.Helper()
	l, err := osimages.ParseList(listJSON(t, 1, entries...))
	require.NoError(t, err)
	return l
}

func TestParseList(t *testing.T) {
	l := parse(t, goodEntry())
	require.Empty(t, l.Skipped)
	require.EqualValues(t, 7, l.Serial)
	require.True(t, l.PublishedAt.Equal(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)))
	require.Len(t, l.Entries, 1)
	e := l.Entries[0]
	require.Equal(t, []string{"alpine-3.25", "Alpine Linux", "Small image.", "Alpine 3.25", "alpine", "3.25"},
		[]string{e.Key, e.System, e.Summary, e.Description, e.OSFlavor, e.OSVersion})
	require.Equal(t, time.Date(2028, 11, 1, 0, 0, 0, 0, time.UTC), *e.EOL)
	require.True(t, e.Retired)
	require.Equal(t, []string{"https://example.org/a/", "https://example.org/b/"}, e.Dirs)
	require.Empty(t, e.ChecksumName)
	require.Equal(t, `^x\.sha512$`, e.ChecksumFile.String())
	require.Equal(t, `^x\.qcow2$`, e.File.String())
	require.Equal(t, []string{"sha512", "raw", "x86-64-v3"}, []string{e.Algorithm, e.Format, e.CPU})

	named := with("checksum_file", "", "checksum_name", "SUMS", "eol", "")
	e = parse(t, named).Entries[0]
	require.Equal(t, "SUMS", e.ChecksumName)
	require.Nil(t, e.ChecksumFile)
	require.Nil(t, e.EOL)
}

func TestParseListSkipsBadEntry(t *testing.T) {
	cases := map[string]map[string]any{
		"http url":            with("dirs", []string{"http://example.org/a/"}),
		"no dirs":             with("dirs", []string{}),
		"dir without slash":   with("dirs", []string{"https://example.org/a"}),
		"dir without host":    with("dirs", []string{"https:///a/"}),
		"md5":                 with("algorithm", "md5"),
		"vmdk":                with("format", "vmdk"),
		"unanchored start":    with("file", `x\.qcow2$`),
		"unanchored end":      with("checksum_file", `^x`),
		"bad pattern":         with("file", `^($`),
		"no file pattern":     with("file", ""),
		"duplicate key":       with("key", "alpine-3.25"),
		"bad key":             with("key", "Bad Key"),
		"both checksums":      with("checksum_name", "SUMS"),
		"no checksum":         with("checksum_file", ""),
		"checksum with slash": with("checksum_file", "", "checksum_name", "../SUMS"),
		"checksum dot dot":    with("checksum_file", "", "checksum_name", ".."),
		"bad eol":             with("eol", "soon"),
		"wrong type":          with("retired", "yes"),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			l, err := osimages.ParseList(listJSON(t, 1, goodEntry(), bad))
			require.NoError(t, err)
			require.Len(t, l.Entries, 1)
			require.Equal(t, "alpine-3.25", l.Entries[0].Key)
			require.Len(t, l.Skipped, 1)
		})
	}
}

func TestParseListRejects(t *testing.T) {
	ok := listJSON(t, 1, goodEntry())
	pad := func(n int) []byte { return append(append([]byte{}, ok...), strings.Repeat(" ", n-len(ok))...) }
	for name, b := range map[string][]byte{"schema 2": listJSON(t, 2, goodEntry()), "broken": []byte(`{"schema":1,`), "too big": pad(1<<20 + 1)} {
		_, err := osimages.ParseList(b)
		require.Error(t, err, name)
	}
	_, err := osimages.ParseList(pad(1 << 20))
	require.NoError(t, err)

	extra := goodEntry()
	extra["later_field"] = 1
	require.Len(t, parse(t, extra).Entries, 1)
}

func TestCheckSuccessor(t *testing.T) {
	old := parse(t, goodEntry())
	require.NoError(t, osimages.CheckSuccessor(old, old))
	require.NoError(t, osimages.CheckSuccessor(old, parse(t, with("key", "alpine-3.25", "retired", true), with())))
	require.Error(t, osimages.CheckSuccessor(old, parse(t, with())))
	require.Error(t, osimages.CheckSuccessor(old, parse(t, with("key", "alpine-3.25", "format", "qcow2"))))
	// An entry this build can't use is still in the list.
	require.NoError(t, osimages.CheckSuccessor(old, parse(t, with("key", "alpine-3.25", "format", "raw", "algorithm", "sha3"))))
	require.Error(t, osimages.CheckSuccessor(old, parse(t, with("key", "alpine-3.25", "format", "vmdk"))))
	unusable := parse(t, with("key", "alpine-3.25", "algorithm", "sha3", "format", "raw"))
	require.Error(t, osimages.CheckSuccessor(unusable, parse(t, with())))
}

func TestBuiltin(t *testing.T) {
	l := osimages.Builtin()
	require.Empty(t, l.Skipped)
	require.Positive(t, l.Serial)
	require.False(t, l.PublishedAt.IsZero())
	require.Len(t, l.Entries, 9)
	for _, e := range l.Entries {
		require.NotEmpty(t, e.System, e.Key)
		require.NotEmpty(t, e.Summary, e.Key)
	}
	// Callers can't change what the next call returns.
	l.Entries[0].Dirs[0] = "changed"
	require.NotEqual(t, "changed", osimages.Entries()[0].Dirs[0])
}
