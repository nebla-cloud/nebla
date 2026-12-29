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

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func entry(key, extra string) string {
	return `{"key":"` + key + `","system":"Debian","summary":"Small & stable <os>.","description":"` + key + ` image",` +
		`"os_flavor":"debian","os_version":"12","dirs":["https://images.invalid/` + key + `/"],"checksum_name":"SUMS",` +
		`"file":"^` + key + `\\.qcow2$","algorithm":"sha256","format":"qcow2"` + extra + `}`
}

func list(serial int64, entries ...string) string {
	return `{"schema":1,"serial":` + strconv.FormatInt(serial, 10) + `,"published_at":"2026-01-01T00:00:00Z","entries":[` +
		strings.Join(entries, ",") + `]}`
}

func file(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	return p
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func tool(key string, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	env := func(name string) string {
		if name == "NEBLA_CATALOG_KEY" {
			return key
		}
		return ""
	}
	code = run(args, env, &o, &e)
	return code, o.String(), e.String()
}

func keys(t *testing.T) (priv, pub string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	code, out, errOut := tool("", "keygen", path)
	require.Zero(t, code, errOut)
	return read(t, path), strings.TrimSpace(out)
}

func TestValidate(t *testing.T) {
	code, out, errOut := tool("", "validate", file(t, list(1, entry("a", ""))))
	require.Zero(t, code, errOut)
	require.Empty(t, out+errOut)

	for name, tc := range map[string]struct{ body, want string }{
		"bad entries": {list(1, entry("a", ""), entry("b", `,"algorithm":"md5"`), entry("c", `,"format":"iso"`)), "md5"},
		"bad VM name": {list(1, entry("a", ""), entry("b_c", "")), "Proxmox VM name"},
		"long text":   {list(1, entry("a", ""), entry("b", `,"summary":"`+strings.Repeat("x", 501)+`"`)), "500 characters"},
		"all retired": {list(1, entry("a", `,"retired":true`)), "no active entry"},
		"not UTF-8":   {list(1, entry("a", `,"cpu":"","x":"`+"\xff"+`"`)), "UTF-8"},
		"not JSON":    {"{", "list"},
	} {
		code, _, errOut = tool("", "validate", file(t, tc.body))
		require.Equal(t, 1, code, name)
		require.Contains(t, errOut, tc.want, name)
	}

	_, _, errOut = tool("", "validate", file(t, list(1, entry("b", `,"algorithm":"md5"`), entry("c", `,"format":"iso"`))))
	lines := strings.Split(strings.TrimSpace(errOut), "\n")
	require.Len(t, lines, 3, errOut) // two skipped entries and no active one
}

func TestValidateAgainst(t *testing.T) {
	old := file(t, list(1, entry("a", ""), entry("b", "")))
	code, _, errOut := tool("", "validate", "-against", old, file(t, list(2, entry("a", ""), entry("b", `,"retired":true`))))
	require.Zero(t, code, errOut)

	code, _, errOut = tool("", "validate", "-against", old, file(t, list(2, entry("a", ""))))
	require.Equal(t, 1, code)
	require.Contains(t, errOut, `"b" was deleted`)

	code, _, errOut = tool("", "validate", "-against", old, file(t, list(2, entry("a", ""), entry("b", `,"format":"raw"`))))
	require.Equal(t, 1, code)
	require.Contains(t, errOut, `"b" changed format from "qcow2" to "raw"`)

	code, _, _ = tool("", "validate", "-against", filepath.Join(t.TempDir(), "missing"), old)
	require.Equal(t, 1, code)
}

func TestStamp(t *testing.T) {
	in := file(t, strings.Replace(list(1, entry("a", `,"newer_field":{"n":12345678901234567890}`)), `"schema":1`, `"schema":1,"note":"a & <b>"`, 1))
	out := filepath.Join(t.TempDir(), "out.json")
	before := time.Now().Unix()
	code, _, errOut := tool("", "stamp", in, out)
	require.Zero(t, code, errOut)

	got := read(t, out)
	require.True(t, strings.HasSuffix(got, "}\n"))
	require.Contains(t, got, "\n  \"")
	require.Contains(t, got, `"a & <b>"`)
	require.Contains(t, got, "Small & stable <os>.")
	require.Contains(t, got, "12345678901234567890")

	var v struct {
		Serial      int64     `json:"serial"`
		PublishedAt time.Time `json:"published_at"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &v))
	require.GreaterOrEqual(t, v.Serial, before)
	require.LessOrEqual(t, v.Serial, time.Now().Unix())
	require.Equal(t, v.Serial, v.PublishedAt.Unix())
	require.Equal(t, time.UTC, v.PublishedAt.Location())

	var a, b map[string]any
	require.NoError(t, json.Unmarshal([]byte(read(t, in)), &a))
	require.NoError(t, json.Unmarshal([]byte(got), &b))
	for _, k := range []string{"serial", "published_at"} {
		delete(a, k)
		delete(b, k)
	}
	require.Equal(t, a, b)

	code, _, _ = tool("", "stamp", file(t, "null"), out)
	require.Equal(t, 1, code)
}

func TestStampSignVerify(t *testing.T) {
	priv, pub := keys(t)
	stamped := filepath.Join(t.TempDir(), "os.json")
	sig := stamped + ".sig"
	code, _, errOut := tool("", "stamp", file(t, list(1, entry("a", ""))), stamped)
	require.Zero(t, code, errOut)
	code, out, errOut := tool("  "+priv+"\n", "sign", stamped, sig)
	require.Zero(t, code, errOut)
	require.NotContains(t, out+errOut+read(t, sig), strings.TrimSpace(priv))
	code, _, errOut = tool("", "verify", "-key", pub, stamped, sig)
	require.Zero(t, code, errOut)

	_, other := keys(t)
	code, _, _ = tool("", "verify", "-key", other, stamped, sig)
	require.Equal(t, 1, code)
	code, _, errOut = tool("", "verify", "-key", "AAAA", stamped, sig)
	require.Equal(t, 1, code)
	require.Contains(t, errOut, "public key")

	require.NoError(t, os.WriteFile(stamped, []byte(strings.Replace(read(t, stamped), "Debian", "Debiax", 1)), 0o644))
	code, _, errOut = tool("", "verify", "-key", pub, stamped, sig)
	require.Equal(t, 1, code)
	require.Contains(t, errOut, "bad list signature")
}

func TestSignRefuses(t *testing.T) {
	priv, _ := keys(t)
	priv = strings.TrimSpace(priv)
	now := time.Now().Unix()
	good := list(now, entry("a", ""))
	short := base64.StdEncoding.EncodeToString(make([]byte, ed25519.SeedSize)) // a seed, not a private key
	for name, tc := range map[string]struct{ key, body, want string }{
		"no key":      {"", good, "NEBLA_CATALOG_KEY"},
		"seed":        {short, good, "NEBLA_CATALOG_KEY"},
		"long key":    {priv + "AAAA", good, "NEBLA_CATALOG_KEY"},
		"not base64":  {priv[:len(priv)-1] + "!", good, "NEBLA_CATALOG_KEY"},
		"bad entry":   {priv, list(now, entry("a", ""), entry("b", `,"format":"iso"`)), "format"},
		"unstamped":   {priv, list(1, entry("a", "")), "serial"},
		"far ahead":   {priv, list(now+25*3600, entry("a", "")), "serial"},
		"all retired": {priv, list(now, entry("a", `,"retired":true`)), "no active entry"},
	} {
		sig := filepath.Join(t.TempDir(), "sig")
		code, out, errOut := tool(tc.key, "sign", file(t, tc.body), sig)
		require.Equal(t, 1, code, name)
		require.Contains(t, errOut, tc.want, name)
		require.NoFileExists(t, sig, name)
		if tc.key != "" {
			require.NotContains(t, out+errOut, tc.key[:16], name)
		}
	}
}

func TestSignRefusesDamagedKey(t *testing.T) {
	priv, _ := keys(t)
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(priv))
	require.NoError(t, err)
	// Flip one bit in each half: the seed, then the public key stored after it.
	for _, i := range []int{0, ed25519.SeedSize} {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		key := base64.StdEncoding.EncodeToString(bad)
		sig := filepath.Join(t.TempDir(), "sig")
		code, out, errOut := tool(key, "sign", file(t, list(time.Now().Unix(), entry("a", ""))), sig)
		require.Equal(t, 1, code, i)
		require.Contains(t, errOut, "does not verify", i)
		require.NoFileExists(t, sig, i)
		for _, half := range []string{key[:16], key[len(key)-20:]} {
			require.NotContains(t, out+errOut, half, i)
		}
	}
}

func TestKeygen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	code, out, errOut := tool("", "keygen", path)
	require.Zero(t, code, errOut)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	priv, err := base64.StdEncoding.DecodeString(strings.TrimSpace(read(t, path)))
	require.NoError(t, err)
	require.Len(t, priv, ed25519.PrivateKeySize)
	require.Equal(t, base64.StdEncoding.EncodeToString(priv[ed25519.SeedSize:])+"\n", out)

	before := read(t, path)
	code, out, errOut = tool("", "keygen", path)
	require.Equal(t, 1, code)
	require.Empty(t, out)
	require.NotEmpty(t, errOut)
	require.Equal(t, before, read(t, path))
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResolve(t *testing.T) {
	sum := strings.Repeat("a", 64)
	saved := httpClient
	t.Cleanup(func() { httpClient = saved })
	httpClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusNotFound, ""
		switch r.URL.Path {
		case "/a/SUMS":
			status, body = http.StatusOK, sum+"  a.qcow2\n"
		case "/d/SUMS":
			status, body = http.StatusOK, sum+"  d.qcow2\n"
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}

	body := list(1, entry("a", ""), entry("b", ""), entry("c", ""), entry("old", `,"retired":true`), entry("d", ""))
	code, out, errOut := tool("", "resolve", file(t, body))
	require.Equal(t, 1, code)
	require.Equal(t, "a a.qcow2 "+sum+"\nd d.qcow2 "+sum+"\n", out)
	require.Len(t, strings.Split(strings.TrimSpace(errOut), "\n"), 2, errOut)
	require.Contains(t, errOut, "b: not found")
	require.Contains(t, errOut, "c: not found")

	code, _, errOut = tool("", "resolve", file(t, list(1, entry("a", ""), entry("bad", `,"format":"iso"`))))
	require.Equal(t, 1, code)
	require.Contains(t, errOut, `"bad"`)

	code, _, errOut = tool("", "resolve", file(t, list(1, entry("a", ""))))
	require.Zero(t, code, errOut)
}

func TestUsage(t *testing.T) {
	secret := "c2VjcmV0LXByaXZhdGUta2V5"
	for _, args := range [][]string{
		nil, {secret}, {"sign", "a"}, {"sign", "a", "b", secret}, {"sign", "-" + secret, "a", "b"},
		{"validate"}, {"validate", "-against", "", "a"}, {"validate", "-against=", "a"}, {"verify", "a", "b"}, {"keygen"}, {"stamp", "a"}, {"resolve", "a", "b"},
	} {
		code, out, errOut := tool("", args...)
		require.Equal(t, 1, code, args)
		require.Empty(t, out, args)
		require.Contains(t, errOut, "usage:", args)
		require.NotContains(t, errOut, secret, args)
	}
}

func TestAppList(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	app := func(extra string) string {
		return `{"name":"Demo","summary":"s","website":"https://example.com","os":[{"flavor":"debian","version":"13"}],"min_memory_mb":1,"min_disk_gb":1` + extra + `}`
	}
	write("demo.json", app(""))
	write("demo.sh", "#!/bin/bash\necho \"<a> & b\"\n")
	packed, out := filepath.Join(t.TempDir(), "p.json"), filepath.Join(t.TempDir(), "apps.json")
	must := func(key string, args ...string) {
		t.Helper()
		code, _, errOut := tool(key, args...)
		require.Zero(t, code, errOut)
	}
	refused := func(want, key string, args ...string) {
		t.Helper()
		code, _, errOut := tool(key, args...)
		require.Equal(t, 1, code)
		require.Contains(t, errOut, want)
	}
	must("", "pack", dir, packed)
	require.Contains(t, read(t, packed), `"kind": "apps"`)
	must("", "validate", packed)
	priv, pub := keys(t)
	refused("stamp the list first", priv, "sign", packed, out+".sig")
	must("", "stamp", packed, out)
	must(priv, "sign", out, out+".sig")
	must("", "verify", "-key", pub, out, out+".sig")

	refused("only an OS list", "", "resolve", out)
	refused("other an app list", "", "validate", "-against", file(t, list(1, entry("a", ""))), out)
	write("demo.json", app(`,"retired":true`))
	must("", "pack", dir, packed)
	refused("no active entry", "", "validate", packed)
	require.NoError(t, os.Remove(filepath.Join(dir, "demo.sh")))
	refused("demo.sh", "", "pack", dir, packed)
}
