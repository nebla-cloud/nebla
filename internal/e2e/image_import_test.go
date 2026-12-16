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

//go:build e2e

package e2e_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const (
	importImageURL  = "https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2"
	importImageFile = "debian-13-genericcloud-amd64.qcow2"
	importGuestUser = "debian"
	importSSHWait   = 5 * time.Minute
)

// cachedImportImage downloads the Debian cloud image once into the user cache dir and returns its path.
func cachedImportImage(t *testing.T) string {
	t.Helper()
	dir, err := os.UserCacheDir()
	require.NoError(t, err)
	dir = filepath.Join(dir, "nebla-e2e")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, importImageFile)
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		return path
	}
	start := time.Now()
	res, err := (&http.Client{Timeout: 15 * time.Minute}).Get(importImageURL)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode, importImageURL)
	f, err := os.CreateTemp(dir, importImageFile+".*")
	require.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = io.Copy(f, res.Body)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, os.Rename(f.Name(), path))
	t.Logf("downloaded %s in %s", importImageURL, time.Since(start).Round(time.Second))
	return path
}

// guestSSH runs cmd in the guest at ip as the image's default user, jumping through the Proxmox host.
func guestSSH(sh pveShell, keyFile, ip, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-i", keyFile, "-J", sh.dest, importGuestUser+"@"+ip, cmd).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestImageImport(t *testing.T) {
	tg := loadTarget(t)
	if strings.Contains(tg.cidr, ":") {
		t.Skip("the image import e2e needs an IPv4 pool")
	}
	sh := newPVEShell(t, tg)
	image := cachedImportImage(t)
	imageSize := func() int64 {
		st, err := os.Stat(image)
		require.NoError(t, err)
		return st.Size()
	}()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		f, err := os.Open(image)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, importImageFile, time.Time{}, f)
	}))
	defer srv.Close()
	imageURL := srv.URL + "/" + importImageFile

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	workers := func(w *river.Workers, d *httpapi.Deps, _ *fake.Server) {
		servers.RegisterWorkers(w, servers.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log,
			PollInterval: time.Second, Jobs: func() *jobs.Jobs { return d.Jobs }})
		snapshots.RegisterWorkers(w, snapshots.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log,
			PollInterval: time.Second, Box: box, Settings: settings.New(d.Ent)})
	}
	app := testutil.NewAppWithWorkers(t, workers, func(d *httpapi.Deps) {
		d.Logger = log
		d.ProjectHooks, d.CatalogHooks = httpapi.ServerHooks(d.ProjectHooks, d.CatalogHooks)
		d.Catalog = catalog.New(d.SQL, d.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), PollInterval: time.Second,
			Hooks: d.CatalogHooks})
	})
	pc := pve.New(tg.conn())
	// A shared dev box can hold VMs carrying the same nb-srv-<id> tag, so only VMs created during the test count.
	preexisting := map[int]bool{}
	{
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		vms, err := pc.VMs(ctx)
		cancel()
		require.NoError(t, err)
		for _, v := range vms {
			preexisting[v.VMID] = true
		}
	}
	ownVMs := func(sid int64) []pve.VM {
		return slices.DeleteFunc(taggedVMs(t, pc, sid), func(v pve.VM) bool { return preexisting[v.VMID] })
	}

	const email = "e2e-import@example.com"
	res := app.PostJSON("/v1/setup", map[string]string{"email": email, "password": testutil.Password, "name": "e2e"})
	require.Equal(t, http.StatusCreated, res.StatusCode, app.Body(res))
	res.Body.Close()
	admin := app.Login(email)

	var id struct {
		ID int64 `json:"id"`
	}
	call(t, app, admin, http.MethodPost, "/v1/admin/locations", map[string]any{
		"name": "e2e-import", "disk_storage": tg.diskStorage, "iso_storage": tg.isoStorage, "import_storage": tg.importStorage,
		"pve": map[string]any{"url": tg.url, "token_id": tg.tokenID, "token_secret": tg.secret,
			"ca_fingerprint": tg.fingerprint, "insecure_tls": tg.insecure && tg.fingerprint == ""},
	}, http.StatusCreated, &id)
	loc := id.ID
	var poolID int64
	t.Cleanup(func() {
		if poolID != 0 {
			admin.Send(http.MethodDelete, fmt.Sprintf("/v1/admin/ip_pools/%d", poolID), nil)
		}
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
			res := admin.Send(http.MethodDelete, fmt.Sprintf("/v1/admin/locations/%d", loc), nil)
			b := app.Body(res)
			if res.StatusCode == http.StatusNoContent || res.StatusCode == http.StatusNotFound {
				return
			}
			t.Logf("cleanup delete location: %d %s; retrying", res.StatusCode, b)
		}
		t.Errorf("cleanup: location %d was not deleted", loc)
	})
	call(t, app, admin, http.MethodPost, "/v1/admin/server_types",
		map[string]any{"name": "e2e-small", "cores": 1, "memory_mb": 1024, "disk_gb": 10}, http.StatusCreated, nil)
	var pool struct {
		ID int64 `json:"id"`
	}
	call(t, app, admin, http.MethodPost, "/v1/admin/ip_pools", map[string]any{"location_id": loc, "family": "ipv4",
		"bridge": tg.bridge, "cidr": tg.cidr, "gateway": tg.gateway, "dns": []string{tg.gateway},
		"range_start": tg.rangeStart, "range_end": tg.rangeEnd}, http.StatusCreated, &pool)
	poolID = pool.ID

	// A key pair whose private half the test keeps, to log in to the imported guest.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	spub, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	block, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(block), 0o600))

	proj := admin.CreateProject("e2e")
	c := admin.WithProject(proj)
	call(t, app, c, http.MethodPost, "/v1/ssh_keys", map[string]string{"name": "e2e",
		"public_key": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(spub))) + " nebla-e2e"}, http.StatusCreated, nil)

	setImports := func(mode string) {
		call(t, app, admin, http.MethodPut, "/v1/admin/settings", map[string]any{"self_signup": false, "image_imports": mode},
			http.StatusOK, nil)
	}
	stamp := time.Now().Unix()
	snapName := fmt.Sprintf("e2e-import-%d", stamp)

	// Case 2 first, it is cheap: in public mode the runner's loopback address is refused and nothing is downloaded.
	setImports("public")
	var apiErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	call(t, app, c, http.MethodPost, "/v1/snapshots", map[string]any{"url": imageURL, "location": "e2e-import",
		"name": snapName + "-refused"}, http.StatusUnprocessableEntity, &apiErr)
	require.Equal(t, "import_url_forbidden", apiErr.Error.Code)
	require.Zero(t, int(hits.Load()), "the refused import still reached the image server")

	// Case 1: any mode downloads from the runner.
	setImports("any")
	e := fipEnv{tg: tg, app: app, admin: admin, c: c, pc: pc, loc: "e2e-import", locID: loc}
	var snapID int64
	snapGone := false
	// Registered first so it runs last, after the server and snapshot are gone.
	t.Cleanup(func() {
		out, err := sh.run("pvesm list " + tg.importStorage + " --content import")
		if err != nil {
			t.Errorf("pvesm list: %v: %s", err, out)
			return
		}
		require.NotContains(t, out, "nebla-snap-", "import volumes left on %s", tg.importStorage)
	})
	t.Cleanup(func() {
		if snapID != 0 && !snapGone {
			cleanupSnapshot(t, e, snapID)
		}
	})

	start := time.Now()
	var sc struct {
		Snapshot snapshotOut `json:"snapshot"`
		Action   action      `json:"action"`
	}
	call(t, app, c, http.MethodPost, "/v1/snapshots", map[string]any{"url": imageURL, "location": "e2e-import", "name": snapName,
		"os_flavor": "debian", "os_version": "13"}, http.StatusCreated, &sc)
	snapID = sc.Snapshot.ID
	waitAction(t, app, c, sc.Action.ID)
	t.Logf("imported %d bytes in %s", imageSize, time.Since(start).Round(time.Second))
	snap := getSnapshot(t, e, snapID)
	require.Equal(t, "available", snap.Status)
	require.Positive(t, snap.Size)
	require.Nil(t, snap.Server)
	require.Equal(t, 1, int(hits.Load()))

	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, app, c, http.MethodPost, "/v1/servers", map[string]any{"name": fmt.Sprintf("nebla-import-%d", stamp),
		"server_type": "e2e-small", "snapshot": fmt.Sprint(snapID), "location": "e2e-import", "ssh_keys": []string{"e2e"},
		"public_net": map[string]bool{"ipv4": true, "ipv6": false}}, http.StatusCreated, &created)
	sid := created.Server.ID
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			cleanupServer(t, app, c, sid)
		}
		if left := ownVMs(sid); len(left) > 0 {
			t.Errorf("VMs tagged %s left on the target: %+v", servers.ServerTag(sid), left)
		}
	})
	waitAction(t, app, c, created.Action.ID)
	waitStatus(t, app, c, sid, "running")
	var s struct {
		PublicNet struct {
			IPv4 *struct {
				IP string `json:"ip"`
			} `json:"ipv4"`
		} `json:"public_net"`
	}
	call(t, app, c, http.MethodGet, fmt.Sprintf("/v1/servers/%d", sid), nil, http.StatusOK, &s)
	require.NotNil(t, s.PublicNet.IPv4, "server %d has no IPv4", sid)
	ip := s.PublicNet.IPv4.IP

	deadline := time.Now().Add(importSSHWait)
	for {
		out, err := guestSSH(sh, keyFile, ip, "cat /etc/os-release")
		if err == nil {
			require.Contains(t, out, "Debian GNU/Linux 13")
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no SSH to %s as %s within %s: %v: %s", ip, importGuestUser, importSSHWait, err, out)
		}
		time.Sleep(5 * time.Second)
	}

	var a actionBody
	call(t, app, c, http.MethodDelete, fmt.Sprintf("/v1/servers/%d", sid), nil, http.StatusOK, &a)
	waitAction(t, app, c, a.Action.ID)
	deleted = true
	require.Empty(t, ownVMs(sid))
	call(t, app, c, http.MethodDelete, fmt.Sprintf("/v1/snapshots/%d", snapID), nil, http.StatusOK, &a)
	waitAction(t, app, c, a.Action.ID)
	snapGone = true
	call(t, app, c, http.MethodGet, fmt.Sprintf("/v1/snapshots/%d", snapID), nil, http.StatusNotFound, nil)
	out := sh.must("pvesm list " + tg.importStorage + " --content import")
	require.NotContains(t, out, "nebla-snap-")
}
