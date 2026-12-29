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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
)

const cliSnapVMID = 9200

// addCLISnapshot inserts an available snapshot of serverID on shared storage.
func addCLISnapshot(t *testing.T, h *harness, name string, serverID int64, fingerprint string) int64 {
	t.Helper()
	h.Env.App.PVE.AddTemplate("pve1", cliSnapVMID, "ceph")
	return h.Env.App.Ent.Snapshot.Create().SetProjectID(h.Env.Project).SetLocationID(h.Env.Location).SetName(name).
		SetLabels(map[string]string{}).SetSizeGB(10).SetVmid(cliSnapVMID).SetNode("").SetStatus(snapshot.StatusAvailable).
		SetImageID(h.Env.Image).SetOsFlavor("ubuntu").SetOsVersion("24.04").SetServerID(serverID).SetServerName("web1").
		SetNetworkFingerprint(fingerprint).SaveX(context.Background()).ID
}

// bootServer creates a running server and gives its VM a boot disk a snapshot job can copy.
func bootServer(t *testing.T, h *harness, name string) {
	t.Helper()
	ctx := context.Background()
	if _, errOut, code := h.run(createArgs(name)...); code != 0 {
		t.Fatalf("create: %d %q", code, errOut)
	}
	vmid := *h.Env.App.Ent.Server.Query().Where(server.Name(name)).OnlyX(ctx).Vmid
	pc, err := h.Env.App.Catalog.ProxmoxFor(ctx, h.Env.Location)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := pc.AllocVolume(ctx, "pve1", "local-lvm", vmid, fmt.Sprintf("vm-%d-disk-0", vmid), 10)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"scsi0":  boot + ",discard=on,size=10G",
		"net0":   "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1,tag=10",
		"boot":   "order=scsi0;net0",
		"scsihw": "virtio-scsi-single",
		"ostype": "l26",
		"agent":  "1",
	} {
		h.Env.App.PVE.SetVMConfig(vmid, k, v)
	}
}

func TestSnapshotCreateWaits(t *testing.T) {
	h := newHarness(t)
	bootServer(t, h, "web1")
	out, errOut, code := h.run("snapshot", "create", "web1", "--name", "before", "--force-stop")
	if code != 0 || !strings.Contains(out, "Snapshot before created") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "web1 is running. It will be shut down, saved and started again.") {
		t.Fatalf("no running warning: %q", errOut)
	}
	out, _, code = h.run("snapshot", "list")
	if code != 0 || !strings.Contains(out, "before") || !strings.Contains(out, "available") {
		t.Fatalf("list: %d %q", code, out)
	}
}

func TestSnapshotCreatePromptRunning(t *testing.T) {
	h := newHarnessQueueOnly(t)
	h.Env.RunningServer("web1")
	out, errOut, code := h.run("snapshot", "create", "web1", "--no-wait")
	if code != 0 || !strings.Contains(out, "is being created (action ") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if strings.Contains(errOut, "[y/N]") || strings.Contains(out, "[y/N]") {
		t.Fatalf("prompted without a TTY: %q %q", out, errOut)
	}
}

// runTTY runs the CLI with stdin as a terminal holding input.
func (h *harness) runTTY(t *testing.T, input string, args ...string) (string, string, int) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	w.Close()
	var stdout, stderr bytes.Buffer
	e := Env{Stdin: r, Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" }, ConfigDir: h.dir,
		HTTPClient: http.DefaultClient, IsTerminal: func(int) bool { return true }}
	code := Run(context.Background(), append([]string{"--config", h.configFile()}, args...), e)
	return stdout.String(), stderr.String(), code
}

func TestSnapshotCreateRunningWarning(t *testing.T) {
	const warn = "web1 is running. It will be shut down, saved and started again."
	t.Run("a terminal asks", func(t *testing.T) {
		h := newHarnessQueueOnly(t)
		h.Env.RunningServer("web1")
		_, errOut, code := h.runTTY(t, "n\n", "snapshot", "create", "web1", "--no-wait")
		if code != 1 || !strings.Contains(errOut, warn) || !strings.Contains(errOut, "Continue? [y/N]") {
			t.Fatalf("create: %d %q", code, errOut)
		}
	})
	t.Run("--yes warns without asking", func(t *testing.T) {
		h := newHarnessQueueOnly(t)
		h.Env.RunningServer("web1")
		out, errOut, code := h.runTTY(t, "", "snapshot", "create", "web1", "--no-wait", "--yes")
		if code != 0 || !strings.Contains(out, "is being created") || !strings.Contains(errOut, warn) || strings.Contains(errOut, "[y/N]") {
			t.Fatalf("create: %d %q %q", code, out, errOut)
		}
	})
}

func TestServerCreateFromSnapshotWithoutLocation(t *testing.T) {
	ctx := context.Background()
	h := newHarnessQueueOnly(t)
	web := h.Env.RunningServer("web1")
	addCLISnapshot(t, h, "before", web.ServerID, "")
	out, errOut, code := h.run("server", "create", "--name", "web2", "--type", "small", "--snapshot", "before", "--no-wait")
	if code != 0 || !strings.Contains(out, "is being created") {
		t.Fatalf("create: %d %q %q", code, out, errOut)
	}
	if got := h.Env.App.Ent.Server.Query().Where(server.Name("web2")).OnlyX(ctx).LocationID; got != h.Env.Location {
		t.Fatalf("location = %d, want the snapshot's %d", got, h.Env.Location)
	}
	_, errOut, code = h.run("server", "create", "--name", "web3", "--type", "small", "--image", "ubuntu", "--no-wait")
	if code != 1 || !strings.Contains(errOut, "--location is required with --image") {
		t.Fatalf("image without location: %d %q", code, errOut)
	}
}

func TestSnapshotRestoreWarnsIdentity(t *testing.T) {
	h := newHarnessQueueOnly(t)
	web := h.Env.RunningServer("web1")
	addCLISnapshot(t, h, "before", web.ServerID, "stale")
	out, errOut, code := h.run("-o", "json", "snapshot", "restore", "before", "--no-wait")
	if code != 0 || !strings.Contains(out, "rebuild_server") {
		t.Fatalf("restore: %d %q %q", code, out, errOut)
	}
	want := "web1's network changed since this snapshot. It will come back with new SSH host keys and run its user data again."
	if !strings.Contains(errOut, want) {
		t.Fatalf("no identity warning: %q", errOut)
	}
}

func TestSnapshotRestoreRootPassword(t *testing.T) {
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			h := newHarnessQueueOnly(t)
			web := h.Env.RunningServer("web1")
			addCLISnapshot(t, h, "before", web.ServerID, "")
			out, errOut, code := h.run("-o", format, "snapshot", "restore", "before", "--no-wait")
			if code != 0 {
				t.Fatalf("restore: %d %q", code, errOut)
			}
			if format == "json" {
				requirePasswordJSON(t, out, errOut)
				return
			}
			requirePasswordShown(t, out, errOut)
		})
	}
}

func TestSnapshotRestoreSourceGone(t *testing.T) {
	h := newHarnessQueueOnly(t)
	web := h.Env.RunningServer("web1")
	addCLISnapshot(t, h, "before", web.ServerID, "")
	h.Env.App.Ent.Snapshot.Update().ClearServerID().ExecX(context.Background())
	out, errOut, code := h.run("snapshot", "restore", "before")
	if code != 1 || out != "" || !strings.Contains(errOut, "This snapshot's server no longer exists. Use `nebla server create --snapshot before` instead.") {
		t.Fatalf("restore: %d %q %q", code, out, errOut)
	}
}

func TestServerCreateSnapshotFlagExclusive(t *testing.T) {
	h := newHarnessQueueOnly(t)
	_, errOut, code := h.run(createArgs("web2", "--snapshot", "before")...)
	if code != 1 || !strings.Contains(errOut, "none of the others can be") {
		t.Fatalf("create: %d %q", code, errOut)
	}
	h.Env.RunningServer("web1")
	_, errOut, code = h.run("server", "rebuild", "web1", "--image", "ubuntu", "--snapshot", "before")
	if code != 1 || !strings.Contains(errOut, "none of the others can be") {
		t.Fatalf("rebuild: %d %q", code, errOut)
	}
}

func TestSnapshotListJSON(t *testing.T) {
	h := newHarnessQueueOnly(t)
	web := h.Env.RunningServer("web1")
	addCLISnapshot(t, h, "before", web.ServerID, "")
	out, errOut, code := h.run("-o", "json", "snapshot", "list", "--server", "web1", "--location", "eu-1")
	if code != 0 {
		t.Fatalf("list: %d %q", code, errOut)
	}
	var got []struct {
		Name   string `json:"name"`
		Server *int64 `json:"server"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 || got[0].Name != "before" || *got[0].Server != web.ServerID {
		t.Fatalf("list json: %v %q", err, out)
	}
	if out, _, code = h.run("snapshot", "describe", "before"); code != 0 || !strings.Contains(out, "Server:") {
		t.Fatalf("describe: %d %q", code, out)
	}
	if out, _, code = h.run("snapshot", "update", "before", "--name", "after"); code != 0 || !strings.Contains(out, "Snapshot after updated") {
		t.Fatalf("update: %d %q", code, out)
	}
}

func TestSnapshotImportRequiresLocation(t *testing.T) {
	h := newHarnessQueueOnly(t)
	_, errOut, code := h.run("snapshot", "import", "https://images.example.org/debian-13.qcow2")
	if code != 1 || !strings.Contains(errOut, `required flag(s) "location" not set`) {
		t.Fatalf("import: %d %q", code, errOut)
	}
}

func TestSnapshotListSourceAndDescribeImport(t *testing.T) {
	h := newHarnessQueueOnly(t)
	web := h.Env.RunningServer("web1")
	addCLISnapshot(t, h, "before", web.ServerID, "")
	h.Env.App.Ent.Snapshot.Create().SetProjectID(h.Env.Project).SetLocationID(h.Env.Location).SetName("deb").
		SetLabels(map[string]string{}).SetSizeGB(3).SetVmid(cliSnapVMID + 1).SetNode("").SetStatus(snapshot.StatusAvailable).
		SetSource(snapshot.SourceImport).SetImportURL([]byte("https://images.example.org/debian-13.qcow2")).SetImportFile("debian-13.qcow2").
		SetImportFormat("qcow2").SetImportChecksum("sha256:abc").SaveX(context.Background())
	out, errOut, code := h.run("snapshot", "list")
	if code != 0 || !strings.Contains(out, "SOURCE") || !strings.Contains(out, "import") || !strings.Contains(out, "server") {
		t.Fatalf("list: %d %q %q", code, out, errOut)
	}
	out, _, code = h.run("snapshot", "list", "--source", "import")
	if code != 0 || !strings.Contains(out, "deb") || strings.Contains(out, "before") {
		t.Fatalf("list --source: %d %q", code, out)
	}
	out, _, code = h.run("snapshot", "describe", "deb")
	if code != 0 || !strings.Contains(out, "Source:") || !strings.Contains(out, "debian-13.qcow2") ||
		!strings.Contains(out, "qcow2") || !strings.Contains(out, "sha256:abc") || strings.Contains(out, "Server:") {
		t.Fatalf("describe: %d %q", code, out)
	}
}

// uploadFake is a panel that accepts a snapshot upload: it records the POST body and each chunk.
type uploadFake struct {
	mu     sync.Mutex
	posts  []map[string]any
	chunks [][]byte
	reqs   []string
}

func newUploadFake(t *testing.T) (*uploadFake, map[string]string) {
	t.Helper()
	f := &uploadFake{}
	var offset, size int64
	const actionDone = `{"id":9,"command":"import_snapshot","status":"success","progress":100,"resources":[],"started":"2026-01-01T00:00:00Z"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/snapshots":
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("post body %q: %v", raw, err)
			}
			f.posts = append(f.posts, body)
			if up, ok := body["upload"].(map[string]any); ok {
				size = int64(up["size"].(float64))
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"snapshot":{"id":2,"name":"snap"},"action":{"id":9,"command":"import_snapshot","status":"running","progress":0,"resources":[],"started":"2026-01-01T00:00:00Z"},"upload":{"offset":0,"size":%d,"chunk_max":1048576}}`, size)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/snapshots/2/upload":
			f.chunks = append(f.chunks, raw)
			offset += int64(len(raw))
			fmt.Fprintf(w, `{"offset":%d,"size":%d,"state":"receiving"}`, offset, size)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/snapshots/2":
			fmt.Fprint(w, `{"id":2,"name":"snap"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/actions/9":
			fmt.Fprint(w, actionDone)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no stub"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return f, map[string]string{"NEBLA_ENDPOINT": srv.URL, "NEBLA_TOKEN": "tok"}
}

func runUpload(t *testing.T, env map[string]string, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut strings.Builder
	code := Run(context.Background(), args, Env{
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
		Getenv: func(k string) string { return env[k] }, HTTPClient: http.DefaultClient,
		IsTerminal: func(int) bool { return false },
	})
	return out.String(), errOut.String(), code
}

func TestSnapshotImportLocalFile(t *testing.T) {
	f, env := newUploadFake(t)
	path := filepath.Join(t.TempDir(), "disk.qcow2")
	data := []byte("0123456789abcdefghij")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runUpload(t, env, "snapshot", "import", path, "--location", "fsn1", "--chunk-size", "8")
	if code != 0 || out != "Snapshot snap imported\n" {
		t.Fatalf("import: %d %q %q", code, out, errOut)
	}
	if len(f.posts) != 1 {
		t.Fatalf("posts: %v", f.posts)
	}
	up, _ := f.posts[0]["upload"].(map[string]any)
	if up["file_name"] != "disk.qcow2" || up["size"] != float64(len(data)) {
		t.Fatalf("upload body: %v", f.posts[0])
	}
	if _, ok := f.posts[0]["url"]; ok {
		t.Fatalf("url sent: %v", f.posts[0])
	}
	var got []byte
	for _, c := range f.chunks {
		if len(c) > 8 {
			t.Fatalf("chunk of %d bytes", len(c))
		}
		got = append(got, c...)
	}
	if len(f.chunks) != 3 || !bytes.Equal(got, data) {
		t.Fatalf("chunks %d: %q", len(f.chunks), got)
	}
}

func TestSnapshotImportMissingFile(t *testing.T) {
	f, env := newUploadFake(t)
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.raw")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"missing": filepath.Join(dir, "nope.qcow2"), "directory": dir, "empty": empty} {
		_, errOut, code := runUpload(t, env, "snapshot", "import", path, "--location", "fsn1")
		if code != 1 || !strings.Contains(errOut, path) {
			t.Fatalf("%s: %d %q", name, code, errOut)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("requests made: %v", f.reqs)
	}
}

func TestSnapshotImportURLUnchanged(t *testing.T) {
	f, env := newUploadFake(t)
	_, errOut, code := runUpload(t, env, "snapshot", "import", "https://images.example.org/debian-13.qcow2", "--location", "fsn1", "--no-wait")
	if code != 0 {
		t.Fatalf("import: %d %q", code, errOut)
	}
	if len(f.posts) != 1 || f.posts[0]["url"] != "https://images.example.org/debian-13.qcow2" || f.posts[0]["upload"] != nil {
		t.Fatalf("posts: %v", f.posts)
	}
	if len(f.chunks) != 0 {
		t.Fatalf("chunks sent: %d", len(f.chunks))
	}
}

func TestProgressLine(t *testing.T) {
	got := progressLine("disk.qcow2", 1<<30, 3<<30, 20*time.Second)
	want := "disk.qcow2  33%  1.0 GiB / 3.0 GiB  51.2 MiB/s  0:40 left"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSnapshotImportInterruptDeletesSnapshot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.Copy(io.Discard, r.Body)
		mu.Lock()
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		mu.Unlock()
		const act = `{"id":9,"command":"import_snapshot","status":"error","progress":0,"resources":[],"started":"2026-01-01T00:00:00Z","error":{"code":"upload_cancelled","message":"cancelled"}}`
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/snapshots":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"snapshot":{"id":2,"name":"snap"},"action":{"id":9,"command":"import_snapshot","status":"running","progress":0,"resources":[],"started":"2026-01-01T00:00:00Z"},"upload":{"offset":0,"size":10,"chunk_max":1048576}}`)
		case r.Method == http.MethodPut:
			cancel() // the user hits Ctrl-C while a chunk is in flight
			<-r.Context().Done()
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/snapshots/2/upload":
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/actions/9":
			fmt.Fprint(w, act)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/snapshots/2":
			fmt.Fprint(w, `{"action":{"id":10,"command":"delete_snapshot","status":"success","progress":100,"resources":[],"started":"2026-01-01T00:00:00Z"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/actions/10":
			fmt.Fprint(w, `{"id":10,"command":"delete_snapshot","status":"success","progress":100,"resources":[],"started":"2026-01-01T00:00:00Z"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no stub"}}`)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"NEBLA_ENDPOINT": srv.URL, "NEBLA_TOKEN": "tok"}
	var out, errOut strings.Builder
	code := Run(ctx, []string{"snapshot", "import", path, "--location", "fsn1"}, Env{
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
		Getenv: func(k string) string { return env[k] }, HTTPClient: http.DefaultClient,
	})
	if code == 0 || !strings.Contains(errOut.String(), "upload cancelled; snapshot deleted") {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(reqs, "\n")
	for _, want := range []string{"DELETE /v1/snapshots/2/upload", "GET /v1/actions/9", "DELETE /v1/snapshots/2"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %v", want, reqs)
		}
	}
}
