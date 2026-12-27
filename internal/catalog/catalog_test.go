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

package catalog_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func setup(t *testing.T, hooks ...catalog.Hooks) (*catalog.Service, *fake.Server, *ent.Client) {
	t.Helper()
	pv := fake.New(t)
	testutil.SeedPVE(pv)
	var h catalog.Hooks
	if len(hooks) > 0 {
		h = hooks[0]
	}
	svc, client := testutil.NewCatalog(t, h)
	return svc, pv, client
}

func requireCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var e apierr.E
	require.True(t, errors.As(err, &e), "want apierr, got %v", err)
	require.Equal(t, status, e.Status, e.Msg)
	require.Equal(t, code, e.Code, e.Msg)
}

func TestCreateLocationDiscoversNodes(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.Len(t, loc.Nodes, 2)
	require.Equal(t, "pve1", loc.Nodes[0].Name)
	require.Equal(t, 16, loc.Nodes[0].MaxCPU)
	require.Equal(t, int64(65536)<<20, loc.Nodes[0].MaxMem)
	require.Equal(t, "online", loc.Nodes[0].Status)
	require.True(t, loc.Nodes[0].Enabled)
	require.True(t, loc.HasSecret)

	nodes, err := svc.Nodes(ctx, loc.ID)
	require.NoError(t, err)
	require.Len(t, nodes, 2)

	_, err = svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	requireCode(t, err, 409, "uniqueness_error")
}

func TestCreateLocationBadToken(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	pv.FailNext("GET /version", 401)
	_, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	requireCode(t, err, 422, "pve_unreachable")

	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = new("wrong")
	_, err = svc.CreateLocation(ctx, in)
	requireCode(t, err, 422, "pve_unreachable")
}

func TestCreateLocationValidatesStorages(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	in := testutil.LocationInput(pv, "eu-1")
	in.DiskStorage = "missing"
	_, err := svc.CreateLocation(ctx, in)
	requireCode(t, err, 422, "invalid_input")

	in = testutil.LocationInput(pv, "eu-1")
	in.ISOStorage = "local-lvm"
	_, err = svc.CreateLocation(ctx, in)
	requireCode(t, err, 422, "invalid_input")

	in = testutil.LocationInput(pv, "eu-1")
	in.DiskStorage = "local"
	_, err = svc.CreateLocation(ctx, in)
	requireCode(t, err, 422, "invalid_input")
}

func TestTokenSecretEncryptedAtRest(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)

	rows, err := client.QueryContext(ctx, "SELECT token_secret FROM locations WHERE id = $1", loc.ID)
	require.NoError(t, err)
	defer rows.Close()
	require.True(t, rows.Next())
	var stored []byte
	require.NoError(t, rows.Scan(&stored))
	require.NotEmpty(t, stored)
	require.NotContains(t, string(stored), pv.Conn().Secret)

	c, err := svc.ProxmoxFor(ctx, loc.ID)
	require.NoError(t, err)
	_, err = c.Version(ctx)
	require.NoError(t, err)

	_, err = svc.ProxmoxFor(ctx, loc.ID+100)
	requireCode(t, err, 404, "not_found")
}

func TestUpdateLocationKeepsSecret(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)

	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil
	in.Description = "Primary site"
	loc, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, "Primary site", loc.Description)
	c, err := svc.ProxmoxFor(ctx, loc.ID)
	require.NoError(t, err)
	_, err = c.Version(ctx)
	require.NoError(t, err)

	in.PVE.TokenSecret = new("wrong")
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "pve_unreachable")
}

func TestSyncNodesTracksPresence(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	byName := func(l catalog.Location) map[string]catalog.Node {
		m := map[string]catalog.Node{}
		for _, n := range l.Nodes {
			m[n.Name] = n
		}
		return m
	}
	nodes := byName(loc)
	_, err = svc.UpdateNode(ctx, loc.ID, nodes["pve1"].ID, catalog.NodeUpdate{Enabled: new(false)})
	require.NoError(t, err)

	pv.AddNode("pve3", 4, 8192)
	pv.RemoveNode("pve2")
	pv.SetNodeLoad("pve1", 0.25, 1024)
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.Len(t, loc.Nodes, 3)
	nodes = byName(loc)
	require.InDelta(t, 0.25, nodes["pve1"].CPU, 0.001)
	require.Equal(t, int64(1024)<<20, nodes["pve1"].Mem)
	require.False(t, nodes["pve1"].Enabled, "sync keeps admin intent")
	require.Equal(t, catalog.NodeMissing, nodes["pve2"].Status)
	require.True(t, nodes["pve2"].Enabled, "presence lives in status only")
	require.True(t, nodes["pve3"].Enabled)
	require.Equal(t, "online", nodes["pve3"].Status)

	pv.AddNode("pve2", 16, 65536)
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	nodes = byName(loc)
	require.Equal(t, "online", nodes["pve2"].Status, "reappearing node gets its real status")
	require.True(t, nodes["pve2"].Enabled)
	require.False(t, nodes["pve1"].Enabled)

	n, err := svc.UpdateNode(ctx, loc.ID, nodes["pve1"].ID, catalog.NodeUpdate{DiskStorageOverride: new("local-lvm")})
	require.NoError(t, err)
	require.Equal(t, "local-lvm", n.DiskStorageOverride)
	_, err = svc.UpdateNode(ctx, loc.ID, nodes["pve1"].ID, catalog.NodeUpdate{DiskStorageOverride: new("local")})
	requireCode(t, err, 422, "invalid_input")
}

func TestDeleteLocationInUse(t *testing.T) {
	ctx := context.Background()
	inUse := false
	svc, pv, _ := setup(t, catalog.Hooks{LocationInUse: func(context.Context, *ent.Client, int64) (bool, error) { return inUse, nil }})
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	img, err := svc.CreateImage(ctx, catalog.ImageInput{Name: "ubuntu-24.04", OSFlavor: "ubuntu", OSVersion: "24.04",
		Templates: []catalog.TemplateInput{{LocationID: loc.ID, VMID: 9000}}})
	require.NoError(t, err)

	requireCode(t, svc.DeleteLocation(ctx, loc.ID), 409, "location_in_use")
	require.NoError(t, svc.DeleteImage(ctx, img.ID))
	st, err := svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "small", Cores: 1, MemoryMB: 1024, DiskGB: 10, Locations: []int64{loc.ID}})
	require.NoError(t, err)
	requireCode(t, svc.DeleteLocation(ctx, loc.ID), 409, "location_in_use")
	require.NoError(t, svc.DeleteServerType(ctx, st.ID))
	inUse = true
	requireCode(t, svc.DeleteLocation(ctx, loc.ID), 409, "location_in_use")
	inUse = false
	require.NoError(t, svc.DeleteLocation(ctx, loc.ID))
	_, err = svc.GetLocation(ctx, loc.ID)
	requireCode(t, err, 404, "not_found")
}

func TestDeleteLocationRefusedWhileCatalogBuildExists(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	b, err := client.CatalogBuild.Create().SetCatalogKey("debian-13").SetLocationID(loc.ID).Save(ctx)
	require.NoError(t, err)

	requireCode(t, svc.DeleteLocation(ctx, loc.ID), 409, "location_in_use")
	require.NoError(t, client.CatalogBuild.DeleteOneID(b.ID).Exec(ctx))
	require.NoError(t, svc.DeleteLocation(ctx, loc.ID))
}

func TestImageLocalTemplateNeedsNode(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	pv.AddTemplate("pve2", 9001, "local-lvm")

	in := catalog.ImageInput{Name: "debian-12", OSFlavor: "debian", OSVersion: "12",
		Templates: []catalog.TemplateInput{{LocationID: loc.ID, VMID: 9001}}}
	_, err = svc.CreateImage(ctx, in)
	requireCode(t, err, 422, "template_not_shared")

	in.Templates[0].Node = "pve2"
	img, err := svc.CreateImage(ctx, in)
	require.NoError(t, err)
	tmpls, err := svc.TemplatesFor(ctx, img.ID, loc.ID)
	require.NoError(t, err)
	require.Equal(t, []catalog.Template{{Node: "pve2", VMID: 9001}}, tmpls)
}

func TestImageTemplateNotFound(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	pv.AddVM("pve1", 120, "plain")

	for _, tc := range []catalog.TemplateInput{
		{LocationID: loc.ID, VMID: 4242},
		{LocationID: loc.ID, VMID: 120},
		{LocationID: loc.ID, VMID: 120, Node: "pve1"},
		{LocationID: loc.ID, VMID: 9000, Node: "pve2"},
	} {
		_, err = svc.CreateImage(ctx, catalog.ImageInput{Name: "x", OSFlavor: "x", OSVersion: "1", Templates: []catalog.TemplateInput{tc}})
		requireCode(t, err, 422, "template_not_found")
	}
	_, err = svc.CreateImage(ctx, catalog.ImageInput{Name: "x", OSFlavor: "x", OSVersion: "1",
		Templates: []catalog.TemplateInput{{LocationID: loc.ID + 99, VMID: 9000}}})
	requireCode(t, err, 422, "invalid_input")
}

func TestImagesAndTypes(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	a, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	b, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-2"))
	require.NoError(t, err)

	img, err := svc.CreateImage(ctx, catalog.ImageInput{Name: "ubuntu-24.04", OSFlavor: "ubuntu", OSVersion: "24.04",
		Templates: []catalog.TemplateInput{{LocationID: a.ID, VMID: 9000}}})
	require.NoError(t, err)
	_, err = svc.CreateImage(ctx, catalog.ImageInput{Name: "debian-12", OSFlavor: "debian", OSVersion: "12",
		Templates: []catalog.TemplateInput{{LocationID: b.ID, VMID: 9000}}})
	require.NoError(t, err)

	all, total, err := svc.ListImages(ctx, 0, 1, 25)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, all, 2)
	inA, total, err := svc.ListImages(ctx, a.ID, 1, 25)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, img.ID, inA[0].ID)
	require.Equal(t, []int64{a.ID}, inA[0].Locations())

	none, err := svc.TemplatesFor(ctx, img.ID, b.ID)
	require.NoError(t, err)
	require.Empty(t, none)

	img, err = svc.UpdateImage(ctx, img.ID, catalog.ImageInput{Name: "ubuntu-24.04", OSFlavor: "ubuntu", OSVersion: "24.04",
		Templates: []catalog.TemplateInput{{LocationID: a.ID, VMID: 9000}, {LocationID: b.ID, VMID: 9000}}})
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{a.ID, b.ID}, img.Locations())

	_, err = svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "Bad Name", Cores: 1, MemoryMB: 1024, DiskGB: 10})
	requireCode(t, err, 422, "invalid_input")
	_, err = svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "small", Cores: 0, MemoryMB: 1024, DiskGB: 10})
	requireCode(t, err, 422, "invalid_input")
	_, err = svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "small", Cores: 1, MemoryMB: 1024, DiskGB: 10, Locations: []int64{b.ID + 50}})
	requireCode(t, err, 422, "invalid_input")

	st, err := svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "small", Cores: 1, MemoryMB: 1024, DiskGB: 10, Locations: []int64{a.ID}})
	require.NoError(t, err)
	require.True(t, st.AvailableIn(a.ID))
	require.False(t, st.AvailableIn(b.ID))
	_, err = svc.CreateServerType(ctx, catalog.ServerTypeInput{Name: "small", Cores: 2, MemoryMB: 2048, DiskGB: 20})
	requireCode(t, err, 409, "uniqueness_error")

	st, err = svc.UpdateServerType(ctx, st.ID, catalog.ServerTypeInput{Name: "small", Cores: 1, MemoryMB: 1024, DiskGB: 10, Deprecated: true})
	require.NoError(t, err)
	require.True(t, st.Deprecated)
	require.True(t, st.AvailableIn(b.ID), "no locations means everywhere")
	types, total, err := svc.ListServerTypes(ctx, 1, 25)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.True(t, types[0].Deprecated)

	require.NoError(t, svc.DeleteServerType(ctx, st.ID))
	_, err = svc.GetServerType(ctx, st.ID)
	requireCode(t, err, 404, "not_found")
}

func TestImageTemplateAllVolumesShared(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	c := pve.New(pv.Conn())
	img := func(name string, vmid int, node string) error {
		_, err := svc.CreateImage(ctx, catalog.ImageInput{Name: name, OSFlavor: "ubuntu", OSVersion: "24.04",
			Templates: []catalog.TemplateInput{{LocationID: loc.ID, VMID: vmid, Node: node}}})
		return err
	}

	pv.AddTemplate("pve1", 9100, "ceph")
	require.NoError(t, c.SetConfig(ctx, "pve1", 9100, map[string]string{
		"efidisk0": "ceph:base-9100-disk-1,efitype=4m,size=4M",
		"ide2":     "ceph:vm-9100-cloudinit,media=cdrom",
		"ide0":     "local:iso/ubuntu.iso,media=cdrom",
		"sata1":    "none,media=cdrom",
		"unused0":  "ceph:base-9100-disk-2",
	}))
	require.NoError(t, img("all-shared", 9100, ""), "ISOs and empty drives are ignored")

	pv.AddTemplate("pve1", 9101, "ceph")
	require.NoError(t, c.SetConfig(ctx, "pve1", 9101, map[string]string{"efidisk0": "local-lvm:base-9101-disk-1,efitype=4m,size=4M"}))
	err = img("uefi-local", 9101, "")
	requireCode(t, err, 422, "template_not_shared")
	require.Contains(t, err.Error(), "efidisk0")
	require.NoError(t, img("uefi-local", 9101, "pve1"), "node-pinned templates may use local storage")

	pv.AddTemplate("pve1", 9102, "ceph")
	require.NoError(t, c.SetConfig(ctx, "pve1", 9102, map[string]string{"ide2": "local-lvm:vm-9102-cloudinit,media=cdrom"}))
	err = img("ci-local", 9102, "")
	requireCode(t, err, 422, "template_not_shared")
	require.Contains(t, err.Error(), "ide2")

	pv.AddTemplate("pve1", 9103, "ceph")
	require.NoError(t, c.SetConfig(ctx, "pve1", 9103, map[string]string{"delete": "scsi0", "ide2": "local:iso/x.iso,media=cdrom"}))
	requireCode(t, img("diskless", 9103, ""), 422, "template_not_found")
	requireCode(t, img("diskless", 9103, "pve1"), 422, "template_not_found")
}

func TestBootDisk(t *testing.T) {
	for _, tc := range []struct {
		cfg  map[string]string
		want string
	}{
		{map[string]string{"scsi0": "ceph:d0", "virtio0": "ceph:d1", "boot": "order=virtio0;scsi0;net0"}, "virtio0"},
		{map[string]string{"scsi0": "ceph:d0", "ide2": "local:iso/x.iso,media=cdrom", "boot": "order=ide2;scsi0"}, "scsi0"},
		{map[string]string{"virtio0": "ceph:d1", "scsi0": "ceph:d0"}, "scsi0"},
		{map[string]string{"sata0": "ceph:d0", "boot": "order=net0"}, "sata0"},
		{map[string]string{"ide2": "ceph:cloudinit,media=cdrom"}, ""},
	} {
		require.Equal(t, tc.want, catalog.BootDisk(tc.cfg), "%v", tc.cfg)
	}
}

// Create locks a location's nodes in name order; a sync must take them in the same order.
func TestSyncNodesLocksInNameOrder(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	// pve1 vanishes, so an unordered sync would lock pve2 (upsert) before pve1 (mark missing).
	pv.RemoveNode("pve1")

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Node.Query().Where(node.LocationID(loc.ID), node.Name("pve1")).ForUpdate().Only(ctx)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := svc.SyncNodes(ctx, loc.ID)
		done <- err
	}()
	waitForLockWait(t, client)
	_, err = tx.Node.Query().Where(node.LocationID(loc.ID), node.Name("pve2")).ForUpdate().Only(ctx)
	require.NoError(t, err, "the create-side lock order must not deadlock with sync")
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)

	nodes, err := svc.Nodes(ctx, loc.ID)
	require.NoError(t, err)
	require.Equal(t, catalog.NodeMissing, nodes[0].Status)
	require.Equal(t, "online", nodes[1].Status)
}

func waitForLockWait(t *testing.T, client *ent.Client) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := client.QueryContext(context.Background(),
			"select count(*) from pg_stat_activity where wait_event_type = 'Lock' and datname = current_database()")
		require.NoError(t, err)
		var n int
		rows.Next()
		require.NoError(t, rows.Scan(&n))
		rows.Close()
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("sync never waited on the node lock")
}

func TestLocationImportStorageProbe(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	in := testutil.LocationInput(pv, "eu-1")
	in.ImportStorage = "local"
	_, err := svc.CreateLocation(ctx, in)
	requireCode(t, err, 422, "invalid_input")
	require.Contains(t, err.Error(), `import_storage "local" does not allow the import content type`)

	for _, n := range []string{"pve1", "pve2"} {
		pv.AddStorage(n, "local", []string{"iso", "import"}, false)
	}
	loc, err := svc.CreateLocation(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "local", loc.ImportStorage)

	in = testutil.LocationInput(pv, "eu-2")
	loc, err = svc.CreateLocation(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "", loc.ImportStorage)
}

func TestCatalogImageIsReadOnly(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	img, err := client.Image.Create().SetName("debian-13").SetOsFlavor("debian").SetOsVersion("13").
		SetCatalogKey("debian-13").Save(ctx)
	require.NoError(t, err)
	require.NoError(t, client.ImageTemplate.Create().SetImageID(img.ID).SetLocationID(loc.ID).SetNode("").SetVmid(testutil.TemplateVMID).Exec(ctx))

	_, err = svc.UpdateImage(ctx, img.ID, catalog.ImageInput{Name: "x", OSFlavor: "x", OSVersion: "1",
		Templates: []catalog.TemplateInput{{LocationID: loc.ID, VMID: testutil.TemplateVMID}}})
	requireCode(t, err, 409, "catalog_managed")
	requireCode(t, svc.DeleteImage(ctx, img.ID), 409, "catalog_managed")

	got, err := svc.GetImage(ctx, img.ID)
	require.NoError(t, err)
	require.Equal(t, "debian-13", got.Name)
	require.Equal(t, "debian-13", got.CatalogKey)
	require.Len(t, got.Templates, 1)
}

func TestCreateCatalogImageConflict(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	_, err = svc.CreateImage(ctx, catalog.ImageInput{Name: "debian-13", OSFlavor: "debian", OSVersion: "13",
		Templates: []catalog.TemplateInput{{LocationID: loc.ID, VMID: testutil.TemplateVMID}}})
	require.NoError(t, err)
	_, err = svc.CreateCatalogImage(ctx, client, "debian-13", "debian-13", "", "debian", "13")
	requireCode(t, err, 409, "conflict")

	id1, err := svc.CreateCatalogImage(ctx, client, "ubuntu-24.04", "ubuntu-24.04", "d", "ubuntu", "24.04")
	require.NoError(t, err)
	id2, err := svc.CreateCatalogImage(ctx, client, "ubuntu-24.04", "ubuntu-24.04", "d", "ubuntu", "24.04")
	require.NoError(t, err)
	require.Equal(t, id1, id2)
}

func TestDeleteLocationRefusedWhileTemplatesPending(t *testing.T) {
	ctx := context.Background()
	pending := true
	svc, pv, _ := setup(t, catalog.Hooks{TemplatesPending: func(context.Context, *ent.Client, int64) (bool, error) { return pending, nil }})
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	requireCode(t, svc.DeleteLocation(ctx, loc.ID), 409, "location_in_use")
	pending = false
	require.NoError(t, svc.DeleteLocation(ctx, loc.ID))
}

func TestLocationFirewallEnabled(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.Nil(t, loc.FirewallEnabled, "unknown until the reconciler reads it")

	require.NoError(t, client.Location.UpdateOneID(loc.ID).SetFirewallEnabled(false).Exec(ctx))
	got, err := svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.NotNil(t, got.FirewallEnabled)
	require.False(t, *got.FirewallEnabled)
}

func TestVolumeStorageOKFromPermissions(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.VolumeStorageOK, "the fake grants everything by default")
	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil
	update := func(vol string) catalog.Location {
		t.Helper()
		in.VolumeStorage = new(vol)
		l, err := svc.UpdateLocation(ctx, loc.ID, in)
		require.NoError(t, err)
		return l
	}

	// Inherited from "/" counts.
	pv.SetPermissions("/storage/local-lvm", map[string]int{})
	pv.SetPermissions("/", map[string]int{"Datastore.Allocate": 1})
	require.True(t, update("local-lvm").VolumeStorageOK)

	// A storage-level deny wins.
	pv.DenyAllocateOn("local-lvm")
	require.False(t, update("local-lvm").VolumeStorageOK)
	pv.SetPermissions("/storage/local-lvm", nil)
	require.True(t, update("local-lvm").VolumeStorageOK)

	// Empty volume_storage checks every enabled node's disk storage, overrides included.
	nodes, err := svc.Nodes(ctx, loc.ID)
	require.NoError(t, err)
	_, err = svc.UpdateNode(ctx, loc.ID, nodes[1].ID, catalog.NodeUpdate{DiskStorageOverride: new("local-lvm")})
	require.NoError(t, err)
	pv.DenyAllocateOn("local-lvm")
	require.False(t, update("").VolumeStorageOK)
	_, err = svc.UpdateNode(ctx, loc.ID, nodes[1].ID, catalog.NodeUpdate{Enabled: new(false)})
	require.NoError(t, err)
	require.True(t, update("").VolumeStorageOK, "a disabled node is not checked")
	_, err = svc.UpdateNode(ctx, loc.ID, nodes[1].ID, catalog.NodeUpdate{Enabled: new(true)})
	require.NoError(t, err)
	pv.SetPermissions("/storage/local-lvm", nil)

	// Missing images content on one node fails; absent on a node is fine.
	pv.AddStorage("pve1", "vol", []string{"images"}, false)
	pv.AddStorage("pve2", "vol", []string{"iso"}, false)
	require.False(t, update("vol").VolumeStorageOK)
	pv.RemoveStorage("pve2", "vol")
	require.True(t, update("vol").VolumeStorageOK)
}

func TestVolumeStorageOKRecomputedOnSync(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.VolumeStorageOK)

	pv.DenyAllocateOn("ceph")
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.False(t, loc.VolumeStorageOK)

	pv.SetPermissions("/storage/ceph", nil)
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, loc.VolumeStorageOK)

	// A failing check keeps the stored value and the sync still succeeds.
	pv.FailNext("GET /access/permissions", 500)
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, loc.VolumeStorageOK)

	// No enabled node with the storage means no volumes.
	for _, n := range loc.Nodes {
		_, err = svc.UpdateNode(ctx, loc.ID, n.ID, catalog.NodeUpdate{Enabled: new(false)})
		require.NoError(t, err)
	}
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.False(t, loc.VolumeStorageOK)
}

func TestVolumeStorageOKFailsClosedOnResolvedChange(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.VolumeStorageOK)
	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil
	// Each save below sees a failing check, so only the reset decides the stored value.
	save := func(mut func(*catalog.LocationInput)) bool {
		t.Helper()
		pv.FailNext("GET /access/permissions", 403)
		next := in
		mut(&next)
		l, err := svc.UpdateLocation(ctx, loc.ID, next)
		require.NoError(t, err)
		return l.VolumeStorageOK
	}
	reset := func() {
		t.Helper()
		_, err := svc.SyncNodes(ctx, loc.ID)
		require.NoError(t, err)
	}

	require.True(t, save(func(*catalog.LocationInput) {}), "an unchanged config keeps the value on error")
	require.False(t, save(func(l *catalog.LocationInput) { l.DiskStorage = "local-lvm" }), "disk storage is the volume storage")
	in.DiskStorage = "local-lvm"
	reset()
	require.False(t, save(func(l *catalog.LocationInput) { l.PVE.TokenSecret = new(pv.Conn().Secret) }), "new secret")
	reset()

	in.VolumeStorage = new("ceph")
	reset()
	l, err := svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.True(t, l.VolumeStorageOK)
	require.True(t, save(func(l *catalog.LocationInput) { l.DiskStorage = "ceph" }), "an explicit volume storage ignores the disk storage")

	// UpdateNode: an override change on a location without volume_storage re-checks.
	in.VolumeStorage = new("")
	l, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.True(t, l.VolumeStorageOK)
	pv.DenyAllocateOn("ceph")
	_, err = svc.UpdateNode(ctx, loc.ID, l.Nodes[0].ID, catalog.NodeUpdate{DiskStorageOverride: new("ceph")})
	require.NoError(t, err)
	got, err := svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.False(t, got.VolumeStorageOK)
	pv.SetPermissions("/storage/ceph", nil)
	_, err = svc.UpdateNode(ctx, loc.ID, l.Nodes[0].ID, catalog.NodeUpdate{DiskStorageOverride: new("")})
	require.NoError(t, err)
	got, err = svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.VolumeStorageOK)
	pv.FailNext("GET /access/permissions", 403)
	_, err = svc.UpdateNode(ctx, loc.ID, l.Nodes[0].ID, catalog.NodeUpdate{DiskStorageOverride: new("ceph")})
	require.NoError(t, err)
	got, err = svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.False(t, got.VolumeStorageOK, "fails closed when the re-check errors")
}

func TestVolumeStorageOKPermissionShapes(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	sync := func() bool {
		t.Helper()
		l, err := svc.SyncNodes(ctx, loc.ID)
		require.NoError(t, err)
		return l.VolumeStorageOK
	}
	// A non-propagated grant on "/" doesn't reach the storage.
	pv.SetPermissions("/storage/ceph", map[string]int{})
	pv.SetPermissions("/", map[string]int{"Datastore.Allocate": 0})
	require.False(t, sync())
	// Real Proxmox reports the inherited privilege under the storage path itself, flag 0 or 1.
	pv.SetPermissions("/", nil)
	pv.SetPermissions("/storage/ceph", map[string]int{"Datastore.Allocate": 0, "Datastore.Audit": 1})
	require.True(t, sync())
}

func addPBS(pv *fake.Server, id string) {
	for _, n := range []string{"pve1", "pve2"} {
		pv.AddStorage(n, id, []string{"backup"}, true)
		pv.SetStorageType(n, id, "pbs")
	}
}

func TestUpdateLocationBackupStorageValidates(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.Empty(t, loc.BackupStorage)
	require.Equal(t, 120, loc.BackupWindowStart)
	require.Equal(t, 360, loc.BackupWindowEnd)
	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil

	in.BackupStorage = new("local-lvm")
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")
	in.BackupStorage = new("nope")
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")

	addPBS(pv, "pbs")
	pv.AddStorage("pve1", "pbs-noback", []string{"images"}, true)
	pv.SetStorageType("pve1", "pbs-noback", "pbs")
	in.BackupStorage = new("pbs-noback")
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")

	// Withhold the privilege so the flag stays false after the save.
	pv.SetPermissions("/storage/pbs", map[string]int{"Datastore.Audit": 1})
	in.BackupStorage = new("pbs")
	got, err := svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, "pbs", got.BackupStorage)
	require.False(t, got.BackupStorageOK)
	require.False(t, svc.BackupsAvailable(got))

	pv.SetPermissions("/storage/pbs", nil)
	got, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.BackupStorageOK)
	require.True(t, svc.BackupsAvailable(got))

	// Changing the storage resets the flag; a failing re-check leaves it false.
	addPBS(pv, "pbs2")
	pv.FailNext("GET /access/permissions", 403) // volume check
	pv.FailNext("GET /access/permissions", 403) // backup check
	in.BackupStorage = new("pbs2")
	got, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.False(t, got.BackupStorageOK)

	in.BackupStorage = new("")
	got, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Empty(t, got.BackupStorage)
	require.False(t, svc.BackupsAvailable(got))
}

func TestBackupStorageCheck(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	addPBS(pv, "pbs")
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil
	in.BackupStorage = new("pbs")
	loc, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.True(t, loc.BackupStorageOK, "the fake grants everything by default")
	sync := func() bool {
		t.Helper()
		l, err := svc.SyncNodes(ctx, loc.ID)
		require.NoError(t, err)
		return l.BackupStorageOK
	}

	// VM.Backup is missing on "/".
	pv.SetPermissions("/", map[string]int{"Datastore.Allocate": 1})
	require.False(t, sync())
	pv.SetPermissions("/", map[string]int{"VM.Backup": 1})
	require.True(t, sync())
	pv.SetPermissions("/", map[string]int{"VM.Backup": 0})
	require.False(t, sync(), "a grant that does not propagate does not reach the VMs")
	pv.SetPermissions("/", nil)
	require.True(t, sync())

	pv.SetPermissions("/storage/pbs", map[string]int{"Datastore.Audit": 1})
	require.False(t, sync(), "AllocateSpace missing")
	pv.SetPermissions("/storage/pbs", map[string]int{"Datastore.AllocateSpace": 1})
	require.False(t, sync(), "Audit missing")
	pv.SetPermissions("/storage/pbs", map[string]int{"Datastore.AllocateSpace": 1, "Datastore.Audit": 0})
	require.True(t, sync())
}

func TestBackupWindowValidation(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	in := testutil.LocationInput(pv, "eu-1")
	in.PVE.TokenSecret = nil

	in.BackupWindowStart, in.BackupWindowEnd = new(60), new(60)
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")
	in.BackupWindowStart, in.BackupWindowEnd = new(-1), new(60)
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")
	in.BackupWindowStart, in.BackupWindowEnd = new(60), new(1440)
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")
	// Only the end given: it must differ from the stored start (120).
	in.BackupWindowStart, in.BackupWindowEnd = nil, new(120)
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	requireCode(t, err, 422, "invalid_input")

	in.BackupWindowStart, in.BackupWindowEnd = new(1380), new(120)
	got, err := svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, 1380, got.BackupWindowStart)
	require.Equal(t, 120, got.BackupWindowEnd)

	in.BackupWindowStart, in.BackupWindowEnd = nil, nil
	got, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, 1380, got.BackupWindowStart, "nil keeps the stored window")
}

func TestSnapshotStorageValidatedAgainstImagesContent(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	in := testutil.LocationInput(pv, "eu-1")
	in.SnapshotStorage = new("local")
	_, err := svc.CreateLocation(ctx, in)
	require.ErrorContains(t, err, `snapshot_storage "local" does not allow the images content type`)

	in.SnapshotStorage = new("nope")
	_, err = svc.CreateLocation(ctx, in)
	require.ErrorContains(t, err, `snapshot_storage "nope" does not exist on any online node`)

	in.SnapshotStorage = new(" local-lvm ")
	loc, err := svc.CreateLocation(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "local-lvm", loc.SnapshotStorage)

	// nil keeps the value on update; "" clears it.
	in.PVE.TokenSecret = nil
	in.SnapshotStorage = nil
	got, err := svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, "local-lvm", got.SnapshotStorage)
	in.SnapshotStorage = new("")
	got, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.NoError(t, err)
	require.Equal(t, "", got.SnapshotStorage)
	in.SnapshotStorage = new("local")
	_, err = svc.UpdateLocation(ctx, loc.ID, in)
	require.ErrorContains(t, err, "does not allow the images content type")
}

func TestPasswordResetCheck(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.PasswordResetOK, "the fake grants everything by default")
	cases := []struct {
		name    string
		version string
		perms   map[string]map[string]int
		want    bool
	}{
		{"pve9 on vms", "9.0.1", map[string]map[string]int{"/vms": {"VM.GuestAgent.Unrestricted": 1}, "/": {}}, true},
		{"pve9 on root only", "9.0.1", map[string]map[string]int{"/vms": {}, "/": {"VM.GuestAgent.Unrestricted": 1}}, true},
		{"pve8 monitor", "8.4.1", map[string]map[string]int{"/vms": {"VM.Monitor": 1}, "/": {}}, true},
		{"pve9 needs the new privilege", "9.0.1", map[string]map[string]int{"/vms": {"VM.Monitor": 1}, "/": {}}, false},
		{"pve8 needs monitor", "8.4.1", map[string]map[string]int{"/vms": {"VM.GuestAgent.Unrestricted": 1}, "/": {}}, false},
		{"neither", "9.0.1", map[string]map[string]int{"/vms": {"VM.Audit": 1}, "/": {"VM.Audit": 1}}, false},
		{"flag zero", "9.0.1", map[string]map[string]int{"/vms": {"VM.GuestAgent.Unrestricted": 0}, "/": {}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pv.SetVersion(tc.version)
			for path, p := range tc.perms {
				pv.SetPermissions(path, p)
			}
			got, err := svc.SyncNodes(ctx, loc.ID)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.PasswordResetOK)
		})
	}

	// A failing check keeps the stored value and the sync still succeeds.
	pv.SetVersion("")
	pv.SetPermissions("/vms", nil)
	pv.SetPermissions("/", nil)
	got, err := svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.PasswordResetOK)
	// Stored true, check would say false, but both permission reads fail: the flag stays true.
	pv.SetPermissions("/vms", map[string]int{})
	pv.SetPermissions("/", map[string]int{})
	pv.FailNext("GET /access/permissions", 500)
	pv.FailNext("GET /access/permissions", 500)
	got, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.PasswordResetOK, "an errored check keeps the stored value")
	got, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.False(t, got.PasswordResetOK)
}

func TestLocationRefreshSetsPasswordResetOK(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	pv.SetVersion("9.2.3")
	pv.SetPermissions("/vms", map[string]int{"VM.GuestAgent.Unrestricted": 1})
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.PasswordResetOK)
	got, err := svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.PasswordResetOK)
}

func TestMoveOK(t *testing.T) {
	ctx := context.Background()
	svc, pv, _ := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.True(t, loc.MoveOK, "the fake grants everything by default")
	cases := []struct {
		name  string
		perms map[string]map[string]int
		want  bool
	}{
		{"on vms", map[string]map[string]int{"/vms": {"VM.Migrate": 1}, "/": {}}, true},
		{"neither", map[string]map[string]int{"/vms": {"VM.Audit": 1}, "/": {"VM.Audit": 1}}, false},
		{"on root only", map[string]map[string]int{"/vms": {}, "/": {"VM.Migrate": 1}}, true},
		{"flag zero", map[string]map[string]int{"/vms": {"VM.Migrate": 0}, "/": {}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for path, p := range tc.perms {
				pv.SetPermissions(path, p)
			}
			got, err := svc.SyncNodes(ctx, loc.ID)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.MoveOK)
		})
	}

	// Stored true, then every permission read fails: the flag stays true.
	pv.SetPermissions("/vms", map[string]int{"VM.Migrate": 1})
	got, err := svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.MoveOK)
	for range 10 {
		pv.FailNext("GET /access/permissions", 500)
	}
	got, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.True(t, got.MoveOK, "an errored check keeps the stored value")
}

// lastEntry is the newest audit entry for event.
func lastEntry(t *testing.T, client *ent.Client, event string) *ent.AuditEntry {
	t.Helper()
	all, err := client.AuditEntry.Query().Order(ent.Desc("id")).All(context.Background())
	require.NoError(t, err)
	for _, e := range all {
		if e.Event == event {
			return e
		}
	}
	t.Fatalf("no %s entry", event)
	return nil
}

func TestSetPlacementStrategy(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	require.Equal(t, "spread", loc.PlacementStrategy)

	got, err := svc.SetPlacementStrategy(ctx, loc.ID, "fill")
	require.NoError(t, err)
	require.Equal(t, "fill", got.PlacementStrategy)
	require.Len(t, got.Nodes, len(loc.Nodes))
	e := lastEntry(t, client, "location.update")
	require.Equal(t, audit.Diff("placement_strategy", "spread", "fill"), e.Changes)

	_, err = svc.UpdateLocation(ctx, loc.ID, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	got, err = svc.GetLocation(ctx, loc.ID)
	require.NoError(t, err)
	require.Equal(t, "fill", got.PlacementStrategy, "other edits keep it")

	_, err = svc.SetPlacementStrategy(ctx, loc.ID, "other")
	requireCode(t, err, 422, "invalid_input")
	_, err = svc.SetPlacementStrategy(ctx, 999, "fill")
	requireCode(t, err, 404, "not_found")
}

func TestUpdateNodeMemoryLimit(t *testing.T) {
	ctx := context.Background()
	svc, pv, client := setup(t)
	loc, err := svc.CreateLocation(ctx, testutil.LocationInput(pv, "eu-1"))
	require.NoError(t, err)
	id := loc.Nodes[0].ID
	require.Zero(t, loc.Nodes[0].MemoryLimitPercent)
	set := func(v *int) (catalog.Node, error) {
		return svc.UpdateNode(ctx, loc.ID, id, catalog.NodeUpdate{MemoryLimitPercent: v})
	}

	n, err := set(new(90))
	require.NoError(t, err)
	require.Equal(t, 90, n.MemoryLimitPercent)
	require.Equal(t, audit.Diff("memory_limit_percent", 0.0, 90.0), lastEntry(t, client, "node.update").Changes)
	for _, bad := range []int{-1, 9, 401} {
		_, err = set(new(bad))
		requireCode(t, err, 422, "invalid_input")
		require.ErrorContains(t, err, "memory limit must be between 10 and 400 percent")
	}
	n, err = svc.UpdateNode(ctx, loc.ID, id, catalog.NodeUpdate{Enabled: new(false)})
	require.NoError(t, err)
	require.Equal(t, 90, n.MemoryLimitPercent, "a nil field leaves it alone")
	loc, err = svc.SyncNodes(ctx, loc.ID)
	require.NoError(t, err)
	require.Equal(t, 90, loc.Nodes[0].MemoryLimitPercent, "sync keeps it")
	for _, edge := range []int{10, 400, 0} {
		n, err = set(new(edge))
		require.NoError(t, err)
		require.Equal(t, edge, n.MemoryLimitPercent)
	}
}
