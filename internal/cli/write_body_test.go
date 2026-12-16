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

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	stubServerJSON = `{"id":5,"name":"web","status":"running","backups":{"enabled":true,"keep":9,"count":0},"protection":{"delete":false,"rebuild":false},"public_net":{"floating_ips":[]},"server_type":{"id":1,"name":"cx"},"location":{"id":1,"name":"fsn1"},"labels":{},"firewalls":[],"private_net":[],"volumes":[],"created":"2026-01-01T00:00:00Z"}`
	stubActionJSON = `{"id":9,"command":"x","status":"running","progress":0,"resources":[],"started":"2026-01-01T00:00:00Z"}`
	stubBackupJSON = `{"id":3,"server":5,"kind":"manual","status":"available","size":1,"created":"2026-01-01T00:00:00Z"}`
)

// runWriteStub runs the CLI against a stub panel that answers the reads and writes the write-path tests use.
// It returns the last non-GET request as "METHOD path" with its decoded JSON body.
func runWriteStub(t *testing.T, args ...string) (method string, body map[string]any, stdout string, code int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodGet {
			method = r.Method + " " + r.URL.Path
			body = nil
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Errorf("body %q: %v", raw, err)
				}
			}
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/servers/5/backups/3":
			fmt.Fprint(w, stubBackupJSON)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/servers/5":
			fmt.Fprint(w, stubServerJSON)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/firewalls/7":
			fmt.Fprint(w, `{"id":7,"name":"fw"}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/servers/5":
			fmt.Fprint(w, stubServerJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/servers":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"server":%s,"action":%s,"next_actions":[]}`, stubServerJSON, stubActionJSON)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/servers/5/actions/"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/servers/5/backups":
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, stubBackupJSON)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/servers/5/backups/3":
			fmt.Fprintf(w, `{"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/ssh_keys":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":2,"name":"k","public_key":"ssh-ed25519 AAAA","fingerprint":"f","created":"2026-01-01T00:00:00Z"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no stub"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"NEBLA_ENDPOINT": srv.URL, "NEBLA_TOKEN": "tok"}
	var out, errOut strings.Builder
	code = Run(context.Background(), args, Env{
		Stdin:      strings.NewReader(""),
		Stdout:     &out,
		Stderr:     &errOut,
		Getenv:     func(k string) string { return env[k] },
		HTTPClient: srv.Client(),
	})
	if code != 0 {
		t.Logf("stderr: %s", errOut.String())
	}
	return method, body, out.String(), code
}

func TestWriteRequestBodies(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	type m = map[string]any
	cases := []struct {
		name   string
		args   []string
		method string
		want   m
	}{
		{"create defaults", []string{"server", "create", "--name", "n", "--type", "cx", "--image", "debian", "--location", "fsn1", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "image": "debian", "location": "fsn1", "start_after_create": true, "public_net": m{"ipv4": true, "ipv6": false}}},
		{"create no public ipv4", []string{"server", "create", "--name", "n", "--type", "cx", "--snapshot", "s", "--without-ipv4", "--with-ipv6", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "snapshot": "s", "start_after_create": true, "public_net": m{"ipv4": false, "ipv6": true}}},
		{"create primary ips", []string{"server", "create", "--name", "n", "--type", "cx", "--snapshot", "s", "--ipv4", "pip4", "--ipv6", "pip6", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "snapshot": "s", "start_after_create": true, "public_net": m{"ipv4": "pip4", "ipv6": "pip6"}}},
		{"create everything", []string{"server", "create", "--name", "n", "--type", "cx", "--image", "debian", "--location", "fsn1", "--start-after-create=false",
			"--ssh-key", "a", "--ssh-key", "b", "--firewall", "7", "--network", "net1", "--network", "net2=10.0.0.5", "--label", "env=prod", "--backups", "--backup-keep", "3",
			"--protect-delete", "--protect-rebuild=false", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "image": "debian", "location": "fsn1", "start_after_create": false, "public_net": m{"ipv4": true, "ipv6": false},
				"ssh_keys": []any{"a", "b"}, "firewalls": []any{m{"firewall": float64(7)}}, "networks": []any{m{"network": "net1"}, m{"network": "net2", "ip": "10.0.0.5"}},
				"labels": m{"env": "prod"}, "backups": m{"enabled": true, "keep": float64(3)}, "protection": m{"delete": true, "rebuild": false}}},
		// The SDK leaves out an empty ip and empty user data where the old client sent "";
		// the panel reads both the same as absent (deref of the optional field).
		{"create empty network ip", []string{"server", "create", "--name", "n", "--type", "cx", "--snapshot", "s", "--network", "net1=", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "snapshot": "s", "start_after_create": true, "public_net": m{"ipv4": true, "ipv6": false}, "networks": []any{m{"network": "net1"}}}},
		{"create empty user data", []string{"server", "create", "--name", "n", "--type", "cx", "--snapshot", "s", "--user-data-from-file", empty, "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "snapshot": "s", "start_after_create": true, "public_net": m{"ipv4": true, "ipv6": false}}},
		{"rename", []string{"server", "rename", "5", "db"}, "PUT /v1/servers/5", m{"name": "db"}},
		{"update labels and protection", []string{"server", "update", "5", "--label", "a=b", "--protect-rebuild=false"},
			"PUT /v1/servers/5", m{"labels": m{"a": "b"}, "protection": m{"rebuild": false}}},
		{"update name", []string{"server", "update", "5", "--name", "db", "--protect-delete"}, "PUT /v1/servers/5", m{"name": "db", "protection": m{"delete": true}}},
		{"backup enable keeps current", []string{"server", "backup", "enable", "5"}, "PUT /v1/servers/5", m{"backups": m{"enabled": true, "keep": float64(9)}}},
		{"backup enable keep", []string{"server", "backup", "enable", "5", "--keep", "4"}, "PUT /v1/servers/5", m{"backups": m{"enabled": true, "keep": float64(4)}}},
		{"backup disable", []string{"server", "backup", "disable", "5"}, "PUT /v1/servers/5", m{"backups": m{"enabled": false, "keep": float64(9)}}},
		{"backup now", []string{"server", "backup", "now", "5", "--no-wait"}, "POST /v1/servers/5/backups", nil},
		{"backup restore", []string{"server", "backup", "restore", "5", "3", "--yes", "--no-wait"}, "POST /v1/servers/5/actions/restore_backup", m{"backup": float64(3)}},
		{"backup delete", []string{"server", "backup", "delete", "5", "3", "--yes", "--no-wait"}, "DELETE /v1/servers/5/backups/3", nil},
		{"rebuild image", []string{"server", "rebuild", "5", "--image", "debian", "--no-wait"}, "POST /v1/servers/5/actions/rebuild", m{"image": "debian"}},
		{"rebuild snapshot", []string{"server", "rebuild", "5", "--snapshot", "snap", "--no-wait"}, "POST /v1/servers/5/actions/rebuild", m{"snapshot": "snap"}},
		{"change type", []string{"server", "change-type", "5", "--type", "cx2", "--no-wait"}, "POST /v1/servers/5/actions/change_type", m{"server_type": "cx2", "upgrade_disk": false}},
		{"change type upgrade", []string{"server", "change-type", "5", "--type", "cx2", "--upgrade-disk", "--no-wait"}, "POST /v1/servers/5/actions/change_type", m{"server_type": "cx2", "upgrade_disk": true}},
		{"poweron", []string{"server", "poweron", "5", "--no-wait"}, "POST /v1/servers/5/actions/poweron", nil},
		{"ssh key create", []string{"ssh-key", "create", "--name", "k", "--public-key", "ssh-ed25519 AAAA"}, "POST /v1/ssh_keys", m{"name": "k", "public_key": "ssh-ed25519 AAAA"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			method, body, _, code := runWriteStub(t, c.args...)
			if code != 0 {
				t.Fatalf("code=%d", code)
			}
			if method != c.method || !reflect.DeepEqual(body, c.want) {
				t.Fatalf("got %s %v\nwant %s %v", method, body, c.method, c.want)
			}
		})
	}
}
