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
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

const (
	// uploadChunk is small enough that the cloud image takes several chunks.
	uploadChunk = 16 << 20
	// uploadPause is how long the upload stalls between two chunks.
	uploadPause = 60 * time.Second
)

// TestImageUpload uploads the cached cloud image through the SDK, boots a server from it and logs in over SSH.
func TestImageUpload(t *testing.T) {
	tg := loadTarget(t)
	if strings.Contains(tg.cidr, ":") {
		t.Skip("the image upload e2e needs an IPv4 pool")
	}
	sh := newPVEShell(t, tg)
	image := cachedImportImage(t)
	imageSize := func() int64 {
		st, err := os.Stat(image)
		require.NoError(t, err)
		return st.Size()
	}()

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	workers := func(w *river.Workers, d *httpapi.Deps, _ *fake.Server) {
		servers.RegisterWorkers(w, servers.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log,
			PollInterval: time.Second, Jobs: func() *jobs.Jobs { return d.Jobs }})
		snapOpts := snapshots.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log,
			PollInterval: time.Second, Box: box, Settings: settings.New(d.Ent)}
		uploads := snapshots.NewUploads(snapOpts, snapshots.UploadIdle)
		t.Cleanup(uploads.Close)
		snapOpts.Uploads = uploads
		d.Uploads = uploads
		snapshots.RegisterWorkers(w, snapOpts)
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

	const email = "e2e-upload@example.com"
	res := app.PostJSON("/v1/setup", map[string]string{"email": email, "password": testutil.Password, "name": "e2e"})
	require.Equal(t, http.StatusCreated, res.StatusCode, app.Body(res))
	res.Body.Close()
	admin := app.Login(email)

	var id struct {
		ID int64 `json:"id"`
	}
	call(t, app, admin, http.MethodPost, "/v1/admin/locations", map[string]any{
		"name": "e2e-upload", "disk_storage": tg.diskStorage, "iso_storage": tg.isoStorage, "import_storage": tg.importStorage,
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

	stamp := time.Now().Unix()
	snapName := fmt.Sprintf("e2e-upload-%d", stamp)
	e := fipEnv{tg: tg, app: app, admin: admin, c: c, pc: pc, loc: "e2e-upload", locID: loc}
	var snapID, uploadAction int64
	var api *nebla.Client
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
			abandonUpload(t, e, api, snapID, uploadAction)
			cleanupSnapshot(t, e, snapID)
		}
	})

	// Upload through the SDK, aimed at the in-process server with a project token.
	token := admin.CreateToken(proj, "read_write")
	api = nebla.NewClient(nebla.WithEndpoint(app.URL), nebla.WithToken(token))
	f, err := os.Open(image)
	require.NoError(t, err)
	defer f.Close()
	require.Greater(t, imageSize, int64(3*uploadChunk), "the image must span at least 3 chunks")

	// Pause once, near the middle, to check pveproxy keeps a slow chunked upload open across a gap.
	var pause sync.Once
	var chunks int
	start := time.Now()
	up, err := api.Snapshots.Upload(context.Background(), nebla.SnapshotUploadOpts{
		FileName: importImageFile, Size: imageSize, Location: "e2e-upload", Name: snapName,
		OSFlavor: "debian", OSVersion: "13", ChunkSize: uploadChunk,
		Progress: func(sent, total int64) {
			chunks++
			if sent >= total/2 {
				pause.Do(func() {
					t.Logf("pausing %s after %d of %d bytes", uploadPause, sent, total)
					time.Sleep(uploadPause)
				})
			}
		},
	}, f)
	// Upload returns the created snapshot with an error too, so the cleanup can still find it.
	snapID, uploadAction = up.Snapshot.ID, up.Action.ID
	require.NoError(t, err)
	require.GreaterOrEqual(t, chunks, 3)
	waitAction(t, app, c, up.Action.ID)
	t.Logf("uploaded %d bytes in %d chunks in %s", imageSize, chunks, time.Since(start).Round(time.Second))
	snap := getSnapshot(t, e, snapID)
	require.Equal(t, "available", snap.Status)
	require.Positive(t, snap.Size)
	require.Nil(t, snap.Server)

	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, app, c, http.MethodPost, "/v1/servers", map[string]any{"name": fmt.Sprintf("nebla-upload-%d", stamp),
		"server_type": "e2e-small", "snapshot": fmt.Sprint(snapID), "location": "e2e-upload", "ssh_keys": []string{"e2e"},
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

// abandonUpload cancels a snapshot's upload and waits for its import action to end, since a snapshot that is still
// creating can't be deleted. A 410 means the upload already closed; the action then ends by itself.
func abandonUpload(t *testing.T, e fipEnv, api *nebla.Client, snapID, actionID int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := api.Snapshots.CancelUpload(ctx, snapID)
	cancel()
	var ae *nebla.Error
	if err != nil && !(errors.As(err, &ae) && ae.StatusCode == http.StatusGone) {
		t.Logf("cleanup cancel upload %d: %v", snapID, err)
	}
	if actionID == 0 {
		return
	}
	for deadline := time.Now().Add(actionTimeout); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
		res := e.c.Send(http.MethodGet, fmt.Sprintf("/v1/actions/%d", actionID), nil)
		b := e.app.Body(res)
		var a action
		if res.StatusCode == http.StatusOK && json.Unmarshal([]byte(b), &a) == nil && a.Status != "running" {
			return
		}
	}
	t.Logf("cleanup: action %d was still running after %s", actionID, actionTimeout)
}
