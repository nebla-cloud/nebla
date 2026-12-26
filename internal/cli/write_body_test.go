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
	stubServerJSON = `{"id":5,"name":"web","status":"running","backups":{"enabled":true,"keep":9,"count":0},"protection":{"delete":false,"rebuild":false},"public_net":{"floating_ips":[]},"server_type":{"id":1,"name":"cx"},"location":{"id":1,"name":"fsn1"},"labels":{},"firewalls":[],"private_net":[],"placement_group":{"id":6,"name":"db"},"volumes":[],"created":"2026-01-01T00:00:00Z"}`
	stubActionJSON = `{"id":9,"command":"x","status":"running","progress":0,"resources":[],"started":"2026-01-01T00:00:00Z"}`
	// Firewall 8 carries rules the way the panel prints them: an empty description and an empty destination list.
	stubFirewallJSON = `{"id":8,"name":"fw","rules":[{"direction":"in","protocol":"tcp","port":"22","source_ips":["0.0.0.0/0"],"description":""},{"direction":"out","protocol":"udp","port":"53","destination_ips":[],"description":"dns"}],"applied_to":[]}`
	stubBackupJSON   = `{"id":3,"server":5,"kind":"manual","status":"available","size":1,"created":"2026-01-01T00:00:00Z"}`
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
		case r.Method == http.MethodGet && r.URL.Path == "/v1/volumes/1":
			fmt.Fprint(w, `{"id":1,"name":"vol"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/snapshots/2":
			fmt.Fprint(w, `{"id":2,"name":"snap"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/actions/9":
			fmt.Fprint(w, `{"id":9,"command":"import_snapshot","status":"success","progress":100,"resources":[],"started":"2026-01-01T00:00:00Z"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/networks/3":
			fmt.Fprint(w, `{"id":3,"name":"net"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/floating_ips/4":
			fmt.Fprint(w, `{"id":4,"name":"fip","ip":"192.0.2.4"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/primary_ips/6":
			fmt.Fprint(w, `{"id":6,"name":"pip","ip":"192.0.2.6"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/firewalls/8":
			fmt.Fprint(w, stubFirewallJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/volumes":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"volume":{"id":1,"name":"vol"},"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/volumes/1":
			fmt.Fprint(w, `{"id":1,"name":"vol"}`)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/volumes/1/actions/"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"action":%s}`, stubActionJSON)
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/volumes/1" || r.URL.Path == "/v1/snapshots/2" || r.URL.Path == "/v1/floating_ips/4"):
			fmt.Fprintf(w, `{"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/snapshots":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"snapshot":{"id":2,"name":"snap"},"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/snapshots/2":
			fmt.Fprint(w, `{"id":2,"name":"snap"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/networks":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"network":{"id":3,"name":"net","ip_range":"10.0.0.0/16"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/networks/3":
			fmt.Fprint(w, `{"id":3,"name":"net"}`)
		case r.Method == http.MethodDelete && (r.URL.Path == "/v1/networks/3" || r.URL.Path == "/v1/primary_ips/6"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/placement_groups":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"placement_group":{"id":6,"name":"db","separated":true}}`)
		case (r.Method == http.MethodGet || r.Method == http.MethodPut) && r.URL.Path == "/v1/placement_groups/6":
			fmt.Fprint(w, `{"id":6,"name":"db","separated":true}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/placement_groups/6":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/floating_ips":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"floating_ip":{"id":4,"name":"fip","ip":"192.0.2.4"},"action":null}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/floating_ips/4":
			fmt.Fprint(w, `{"id":4,"name":"fip"}`)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/floating_ips/4/actions/"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"action":%s}`, stubActionJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/primary_ips":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"primary_ip":{"id":6,"name":"pip","ip":"192.0.2.6"}}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/primary_ips/6":
			fmt.Fprint(w, `{"id":6,"name":"pip"}`)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/primary_ips/6/actions/"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"action":%s,"warnings":["w"]}`, stubActionJSON)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/firewalls":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"firewall":{"id":8,"name":"fw"},"actions":[]}`)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/firewalls/8":
			fmt.Fprint(w, `{"id":8,"name":"fw"}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/firewalls/8":
			fmt.Fprintf(w, `{"actions":[%s]}`, stubActionJSON)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/firewalls/8/actions/"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"actions":[%s]}`, stubActionJSON)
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

func TestSnapshotImportWaits(t *testing.T) {
	_, _, out, code := runWriteStub(t, "snapshot", "import", "https://images.example.org/debian-13.qcow2", "--location", "fsn1")
	if code != 0 || out != "Snapshot snap imported\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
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

func TestWriteRequestBodiesResources(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	emptyRules := write("empty.json", `[]`)
	// The file's empty values reach the panel as written.
	rulesFile := write("rules.json", `[{"direction":"in","protocol":"tcp","port":"22","source_ips":["10.0.0.0/8"],"description":""},{"direction":"out","protocol":"icmp","destination_ips":[]}]`)
	type m = map[string]any
	// The SDK leaves out an empty snapshot description and an empty firewall rules list where the
	// old client sent them; the panel reads both as absent (deref in snapshots.go PostSnapshots and
	// firewalls.go PostFirewalls).
	cases := []struct {
		name   string
		args   []string
		method string
		want   m
	}{
		{"volume create", []string{"volume", "create", "--name", "v", "--size", "10", "--location", "fsn1", "--label", "a=b", "--protect-delete", "--no-wait"},
			"POST /v1/volumes", m{"name": "v", "size": float64(10), "location": "fsn1", "labels": m{"a": "b"}, "protection": m{"delete": true}}},
		{"volume create attached", []string{"volume", "create", "--name", "v", "--size", "10", "--server", "5", "--no-wait"},
			"POST /v1/volumes", m{"name": "v", "size": float64(10), "server": "5"}},
		{"volume update name", []string{"volume", "update", "1", "--name", "x"}, "PUT /v1/volumes/1", m{"name": "x"}},
		{"volume update labels", []string{"volume", "update", "1", "--label", "a=b"}, "PUT /v1/volumes/1", m{"labels": m{"a": "b"}}},
		{"volume update protection", []string{"volume", "update", "1", "--protect-delete=false"}, "PUT /v1/volumes/1", m{"protection": m{"delete": false}}},
		{"volume attach", []string{"volume", "attach", "1", "--server", "5", "--no-wait"}, "POST /v1/volumes/1/actions/attach", m{"server": "5"}},
		{"volume detach", []string{"volume", "detach", "1", "--no-wait"}, "POST /v1/volumes/1/actions/detach", nil},
		{"volume resize", []string{"volume", "resize", "1", "--size", "20", "--no-wait"}, "POST /v1/volumes/1/actions/resize", m{"size": float64(20)}},
		{"volume delete", []string{"volume", "delete", "1", "--no-wait"}, "DELETE /v1/volumes/1", nil},

		{"snapshot create", []string{"snapshot", "create", "5", "--name", "s", "--description", "d", "--label", "a=b", "--force-stop", "--protect-delete", "--no-wait"},
			"POST /v1/snapshots", m{"server": "5", "name": "s", "description": "d", "labels": m{"a": "b"}, "force_stop": true, "protection": m{"delete": true}}},
		{"snapshot create empty description", []string{"snapshot", "create", "5", "--description", "", "--no-wait"}, "POST /v1/snapshots", m{"server": "5"}},
		{"snapshot create bare", []string{"snapshot", "create", "5", "--no-wait"}, "POST /v1/snapshots", m{"server": "5"}},
		{"snapshot import", []string{"snapshot", "import", "https://images.example.org/debian-13.qcow2", "--location", "fsn1", "--name", "deb", "--format", "qcow2",
			"--checksum", "sha256:abc", "--os-flavor", "debian", "--os-version", "13", "--description", "d", "--label", "a=b", "--protect-delete", "--no-wait"},
			"POST /v1/snapshots", m{"url": "https://images.example.org/debian-13.qcow2", "location": "fsn1", "name": "deb", "format": "qcow2", "checksum": "sha256:abc",
				"os_flavor": "debian", "os_version": "13", "description": "d", "labels": m{"a": "b"}, "protection": m{"delete": true}}},
		{"snapshot import bare", []string{"snapshot", "import", "https://images.example.org/debian-13.qcow2", "--location", "fsn1", "--no-wait"},
			"POST /v1/snapshots", m{"url": "https://images.example.org/debian-13.qcow2", "location": "fsn1"}},
		{"snapshot update", []string{"snapshot", "update", "2", "--name", "x", "--description", "", "--label", "a=b", "--protect-delete=false"},
			"PUT /v1/snapshots/2", m{"name": "x", "description": "", "labels": m{"a": "b"}, "protection": m{"delete": false}}},
		{"snapshot delete", []string{"snapshot", "delete", "2", "--no-wait"}, "DELETE /v1/snapshots/2", nil},

		{"create in a placement group", []string{"server", "create", "--name", "n", "--type", "cx", "--snapshot", "s", "--placement-group", "db", "--no-wait"},
			"POST /v1/servers", m{"name": "n", "server_type": "cx", "snapshot": "s", "start_after_create": true, "public_net": m{"ipv4": true, "ipv6": false}, "placement_group": "db"}},
		{"join a placement group", []string{"server", "add-to-placement-group", "5", "--placement-group", "db"}, "PUT /v1/servers/5", m{"placement_group": "db"}},
		{"leave a placement group", []string{"server", "remove-from-placement-group", "5"}, "PUT /v1/servers/5", m{"placement_group": ""}},
		{"placement group create", []string{"placement-group", "create", "--name", "n", "--label", "a=b"}, "POST /v1/placement_groups", m{"name": "n", "labels": m{"a": "b"}}},
		{"placement group update name", []string{"placement-group", "update", "6", "--name", "x"}, "PUT /v1/placement_groups/6", m{"name": "x"}},
		{"placement group update labels", []string{"placement-group", "update", "6", "--label", "a=b"}, "PUT /v1/placement_groups/6", m{"labels": m{"a": "b"}}},
		{"placement group delete", []string{"placement-group", "delete", "6"}, "DELETE /v1/placement_groups/6", nil},

		{"network create", []string{"network", "create", "--name", "n", "--location", "fsn1", "--ip-range", "10.1.0.0/16", "--label", "a=b"},
			"POST /v1/networks", m{"name": "n", "location": "fsn1", "ip_range": "10.1.0.0/16", "labels": m{"a": "b"}}},
		{"network create bare", []string{"network", "create", "--name", "n", "--location", "fsn1"}, "POST /v1/networks", m{"name": "n", "location": "fsn1"}},
		{"network update name", []string{"network", "update", "3", "--name", "x"}, "PUT /v1/networks/3", m{"name": "x"}},
		{"network update empty name", []string{"network", "update", "3", "--name", ""}, "PUT /v1/networks/3", m{"name": ""}},
		{"network update labels", []string{"network", "update", "3", "--label", "a=b"}, "PUT /v1/networks/3", m{"labels": m{"a": "b"}}},
		{"network delete", []string{"network", "delete", "3"}, "DELETE /v1/networks/3", nil},
		{"network attach", []string{"server", "attach-to-network", "5", "--network", "net", "--ip", "10.0.0.9", "--no-wait"},
			"POST /v1/servers/5/actions/attach_to_network", m{"network": "net", "ip": "10.0.0.9"}},
		{"network attach no ip", []string{"server", "attach-to-network", "5", "--network", "net", "--no-wait"},
			"POST /v1/servers/5/actions/attach_to_network", m{"network": "net"}},
		{"network detach", []string{"server", "detach-from-network", "5", "--network", "net", "--no-wait"},
			"POST /v1/servers/5/actions/detach_from_network", m{"network": "net"}},

		{"firewall create", []string{"firewall", "create", "--name", "f", "--label", "a=b", "--rules-file", rulesFile, "--no-wait"},
			"POST /v1/firewalls", m{"name": "f", "labels": m{"a": "b"}, "rules": []any{
				m{"direction": "in", "protocol": "tcp", "port": "22", "source_ips": []any{"10.0.0.0/8"}, "description": ""},
				m{"direction": "out", "protocol": "icmp", "destination_ips": []any{}}}}},
		{"firewall create empty rules file", []string{"firewall", "create", "--name", "f", "--rules-file", emptyRules, "--no-wait"}, "POST /v1/firewalls", m{"name": "f"}},
		{"firewall create bare", []string{"firewall", "create", "--name", "f", "--no-wait"}, "POST /v1/firewalls", m{"name": "f"}},
		{"firewall update name", []string{"firewall", "update", "8", "--name", "x"}, "PUT /v1/firewalls/8", m{"name": "x"}},
		{"firewall update labels", []string{"firewall", "update", "8", "--label", "a=b"}, "PUT /v1/firewalls/8", m{"labels": m{"a": "b"}}},
		{"firewall delete", []string{"firewall", "delete", "8", "--no-wait"}, "DELETE /v1/firewalls/8", nil},
		{"firewall replace rules empty", []string{"firewall", "replace-rules", "8", "--rules-file", emptyRules, "--no-wait"},
			"POST /v1/firewalls/8/actions/set_rules", m{"rules": []any{}}},
		{"firewall replace rules keeps empty values", []string{"firewall", "replace-rules", "8", "--rules-file", rulesFile, "--no-wait"},
			"POST /v1/firewalls/8/actions/set_rules", m{"rules": []any{
				m{"direction": "in", "protocol": "tcp", "port": "22", "source_ips": []any{"10.0.0.0/8"}, "description": ""},
				m{"direction": "out", "protocol": "icmp", "destination_ips": []any{}}}}},
		{"firewall add rule resends fetched empty values", []string{"firewall", "add-rule", "8", "--direction", "in", "--protocol", "tcp", "--port", "80", "--source-ips", "1.2.3.4/32", "--no-wait"},
			"POST /v1/firewalls/8/actions/set_rules", m{"rules": []any{
				m{"direction": "in", "protocol": "tcp", "port": "22", "source_ips": []any{"0.0.0.0/0"}, "description": ""},
				m{"direction": "out", "protocol": "udp", "port": "53", "destination_ips": []any{}, "description": "dns"},
				m{"direction": "in", "protocol": "tcp", "port": "80", "source_ips": []any{"1.2.3.4/32"}}}}},
		{"firewall add rule with description", []string{"firewall", "add-rule", "8", "--direction", "out", "--protocol", "icmp", "--destination-ips", "9.9.9.9/32", "--description", "ping", "--no-wait"},
			"POST /v1/firewalls/8/actions/set_rules", m{"rules": []any{
				m{"direction": "in", "protocol": "tcp", "port": "22", "source_ips": []any{"0.0.0.0/0"}, "description": ""},
				m{"direction": "out", "protocol": "udp", "port": "53", "destination_ips": []any{}, "description": "dns"},
				m{"direction": "out", "protocol": "icmp", "destination_ips": []any{"9.9.9.9/32"}, "description": "ping"}}}},
		{"firewall delete rule", []string{"firewall", "delete-rule", "8", "--index", "1", "--no-wait"},
			"POST /v1/firewalls/8/actions/set_rules", m{"rules": []any{
				m{"direction": "out", "protocol": "udp", "port": "53", "destination_ips": []any{}, "description": "dns"}}}},
		{"firewall apply to server", []string{"firewall", "apply-to-resource", "8", "--type", "server", "--server", "5", "--no-wait"},
			"POST /v1/firewalls/8/actions/apply_to_resources", m{"apply_to": []any{m{"type": "server", "server": m{"id": float64(5)}}}}},
		{"firewall remove from selector", []string{"firewall", "remove-from-resource", "8", "--type", "label_selector", "--label-selector", "role=web", "--no-wait"},
			"POST /v1/firewalls/8/actions/remove_from_resources", m{"remove_from": []any{m{"type": "label_selector", "label_selector": m{"selector": "role=web"}}}}},

		{"floating ip create", []string{"floating-ip", "create", "--type", "ipv4", "--name", "f", "--description", "d", "--location", "fsn1", "--label", "a=b", "--protect-delete"},
			"POST /v1/floating_ips", m{"type": "ipv4", "name": "f", "description": "d", "location": "fsn1", "labels": m{"a": "b"}, "protection": m{"delete": true}}},
		{"floating ip create assigned", []string{"floating-ip", "create", "--type", "ipv6", "--server", "5", "--no-wait"},
			"POST /v1/floating_ips", m{"type": "ipv6", "server": "5"}},
		{"floating ip update", []string{"floating-ip", "update", "4", "--name", "x", "--description", "", "--label", "a=b", "--protect-delete=false"},
			"PUT /v1/floating_ips/4", m{"name": "x", "description": "", "labels": m{"a": "b"}, "protection": m{"delete": false}}},
		{"floating ip assign", []string{"floating-ip", "assign", "4", "web", "--no-wait"}, "POST /v1/floating_ips/4/actions/assign", m{"server": "web"}},
		{"floating ip unassign", []string{"floating-ip", "unassign", "4", "--no-wait"}, "POST /v1/floating_ips/4/actions/unassign", nil},
		{"floating ip delete", []string{"floating-ip", "delete", "4", "--no-wait"}, "DELETE /v1/floating_ips/4", nil},

		{"primary ip create", []string{"primary-ip", "create", "--type", "ipv4", "--location", "fsn1", "--name", "p", "--description", "d", "--label", "a=b", "--keep", "--protect-delete"},
			"POST /v1/primary_ips", m{"type": "ipv4", "location": "fsn1", "name": "p", "description": "d", "labels": m{"a": "b"}, "auto_delete": false, "protection": m{"delete": true}}},
		{"primary ip create bare", []string{"primary-ip", "create", "--type", "ipv6", "--location", "fsn1"}, "POST /v1/primary_ips", m{"type": "ipv6", "location": "fsn1"}},
		{"primary ip update labels", []string{"primary-ip", "update", "6", "--label", "a=b"}, "PUT /v1/primary_ips/6", m{"labels": m{"a": "b"}}},
		{"primary ip update clears labels", []string{"primary-ip", "update", "6", "--label", ""}, "PUT /v1/primary_ips/6", m{"labels": m{}}},
		{"primary ip update no label flag", []string{"primary-ip", "update", "6", "--name", "x", "--description", "", "--auto-delete=false", "--protect-delete"},
			"PUT /v1/primary_ips/6", m{"name": "x", "description": "", "auto_delete": false, "protection": m{"delete": true}}},
		{"primary ip assign", []string{"primary-ip", "assign", "6", "web", "--no-wait"}, "POST /v1/primary_ips/6/actions/assign", m{"server": "web"}},
		{"primary ip unassign", []string{"primary-ip", "unassign", "6", "--no-wait"}, "POST /v1/primary_ips/6/actions/unassign", nil},
		{"primary ip delete", []string{"primary-ip", "delete", "6"}, "DELETE /v1/primary_ips/6", nil},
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
