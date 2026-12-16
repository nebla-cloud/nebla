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

package reconcile_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/schema"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

// snapRow adds a snapshot row at vmid; the template VM is added only when withVM is set.
func snapRow(t *testing.T, e *testutil.ServerEnv, name string, vmid int, st snapshot.Status, withVM bool) int64 {
	t.Helper()
	ctx := context.Background()
	row, err := e.App.Ent.Snapshot.Create().SetProjectID(e.Project).SetLocationID(e.Location).SetName(name).
		SetLabels(map[string]string{}).SetSizeGB(10).SetVmid(vmid).SetNode("pve1").SetNonce("n0nce").SetStatus(st).Save(ctx)
	require.NoError(t, err)
	if withVM {
		e.App.PVE.AddTemplate("pve1", vmid, "local-lvm")
		e.App.PVE.SetVMConfig(vmid, "tags", fmt.Sprintf("nebla-snapshot;nebla-snapshot-%d", row.ID))
		e.App.PVE.SetVMConfig(vmid, "description", fmt.Sprintf("nebla snapshot %d n0nce", row.ID))
	}
	return row.ID
}

func snapStatus(t *testing.T, e *testutil.ServerEnv, id int64) snapshot.Status {
	t.Helper()
	row, err := e.App.Ent.Snapshot.Get(context.Background(), id)
	require.NoError(t, err)
	return row.Status
}

func TestReconcileSnapshotMissing(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	id := snapRow(t, e, "gold", 9100, snapshot.StatusAvailable, true)

	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, snapshot.StatusAvailable, snapStatus(t, e, id))

	e.App.PVE.DeleteVM(9100)
	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, snapshot.StatusMissing, snapStatus(t, e, id))
}

func TestReconcileSnapshotLeavesJobOwnedRows(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	creating := snapRow(t, e, "a", 9101, snapshot.StatusCreating, false)
	deleting := snapRow(t, e, "b", 9102, snapshot.StatusDeleting, false)
	busy := snapRow(t, e, "c", 9103, snapshot.StatusAvailable, false)
	_, err := e.App.Ent.Action.Create().SetProjectID(e.Project).SetCommand("delete_snapshot").SetStatus(action.StatusRunning).
		SetResources([]schema.ActionResource{{ID: busy, Type: "snapshot"}}).Save(ctx)
	require.NoError(t, err)
	stuck := snapRow(t, e, "d", 9104, snapshot.StatusError, false)
	_, err = e.App.Ent.Action.Create().SetProjectID(e.Project).SetCommand("delete_snapshot").SetStatus(action.StatusRunning).
		SetResources([]schema.ActionResource{{ID: stuck, Type: "snapshot"}}).Save(ctx)
	require.NoError(t, err)

	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, snapshot.StatusCreating, snapStatus(t, e, creating))
	require.Equal(t, snapshot.StatusDeleting, snapStatus(t, e, deleting))
	require.Equal(t, snapshot.StatusAvailable, snapStatus(t, e, busy))
	require.Equal(t, snapshot.StatusError, snapStatus(t, e, stuck))
}

func TestReconcileUntrackedSnapshotTemplateLogged(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	logs := &lockedBuffer{}
	r := newReconciler(e, newLogger(logs))
	_, _ = running(t, e, "web")
	e.App.PVE.AddTemplate("pve1", 9200, "local-lvm")
	e.App.PVE.SetVMConfig(9200, "tags", "nebla-snapshot;nebla-snapshot-777")

	require.NoError(t, r.Run(ctx, e.Location))
	require.Contains(t, logs.String(), "snapshot template without a row")
	require.Contains(t, logs.String(), "vmid=9200")
	_, found := e.App.PVE.VM(9200)
	require.True(t, found, "never deleted")
}

func TestReconcileRetriesErrorCleanup(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	gone := snapRow(t, e, "gone", 9300, snapshot.StatusError, false)
	ours := snapRow(t, e, "ours", 9301, snapshot.StatusError, true)
	foreign := snapRow(t, e, "foreign", 9302, snapshot.StatusError, true)
	e.App.PVE.SetVMConfig(9302, "description", "someone else")

	usage := func() projects.Usage {
		u, err := snapshots.UsageWith(func(context.Context, *ent.Client, int64) (projects.Usage, error) {
			return projects.Usage{}, nil
		})(ctx, e.App.Ent, e.Project)
		require.NoError(t, err)
		return u
	}
	require.Equal(t, 3, usage().Snapshots)

	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, 0, usage().Snapshots)
	require.Equal(t, 0, usage().SnapshotGB)
	for _, id := range []int64{gone, ours, foreign} {
		_, err := e.App.Ent.Snapshot.Get(ctx, id)
		require.Error(t, err, "row %d released", id)
	}
	_, found := e.App.PVE.VM(9301)
	require.False(t, found, "our vm destroyed")
	_, found = e.App.PVE.VM(9302)
	require.True(t, found, "foreign vm left alone")
}

func TestReconcileRetryRestartsSourceServer(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	srv, vmid := running(t, e, "web")
	id := snapRow(t, e, "gone", 9400, snapshot.StatusError, false)
	require.NoError(t, e.App.Ent.Snapshot.UpdateOneID(id).SetServerID(srv.ID).SetWasRunning(true).Exec(ctx))
	e.App.PVE.SetVMStatus(vmid, "stopped")

	require.NoError(t, r.Run(ctx, e.Location))
	v, _ := e.App.PVE.VM(vmid)
	require.Equal(t, "running", v.Status)
	_, err := e.App.Ent.Snapshot.Get(ctx, id)
	require.Error(t, err)
}

func TestReconcileRetryKeepsRowWhenStartFails(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	srv, vmid := running(t, e, "web")
	id := snapRow(t, e, "gone", 9500, snapshot.StatusError, false)
	require.NoError(t, e.App.Ent.Snapshot.UpdateOneID(id).SetServerID(srv.ID).SetWasRunning(true).Exec(ctx))
	e.App.PVE.SetVMStatus(vmid, "stopped")
	e.App.PVE.FailNext("/status/start", 500)

	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, snapshot.StatusError, snapStatus(t, e, id))

	require.NoError(t, r.Run(ctx, e.Location))
	_, err := e.App.Ent.Snapshot.Get(ctx, id)
	require.Error(t, err, "the next pass finishes the cleanup")
}

func TestReconcileRetrySkipsRowOnOfflineNode(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	id := snapRow(t, e, "ours", 9600, snapshot.StatusError, true)
	e.App.PVE.MoveVM(9600, "pve2")
	require.NoError(t, e.App.Ent.Snapshot.UpdateOneID(id).SetNode("pve2").Exec(ctx))
	e.App.PVE.SetNodeOffline("pve2", true)

	require.NoError(t, r.Run(ctx, e.Location))
	require.Equal(t, snapshot.StatusError, snapStatus(t, e, id))
	_, found := e.App.PVE.VM(9600)
	require.True(t, found)
}

// importSetup gives the location import storage on pve1 and returns a function that uploads a volume named file into it.
func importSetup(t *testing.T, e *testutil.ServerEnv) func(file string, age time.Duration) string {
	t.Helper()
	ctx := context.Background()
	e.App.PVE.AddStorage("pve1", "imp", []string{"import"}, false)
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("imp").Exec(ctx))
	return func(file string, age time.Duration) string {
		t.Helper()
		pc, err := e.App.Catalog.ProxmoxFor(ctx, e.Location)
		require.NoError(t, err)
		require.NoError(t, pc.UploadImport(ctx, "pve1", "imp", file, strings.NewReader("img"), 3))
		volid := "imp:import/" + file
		e.App.PVE.SetVolumeCtime(volid, time.Now().Add(-age))
		return volid
	}
}

func importVolumes(t *testing.T, e *testutil.ServerEnv) []string {
	t.Helper()
	pc, err := e.App.Catalog.ProxmoxFor(context.Background(), e.Location)
	require.NoError(t, err)
	items, err := pc.StorageContent(context.Background(), "pve1", "imp", 0)
	require.NoError(t, err)
	var out []string
	for _, it := range items {
		out = append(out, it.Volid)
	}
	return out
}

// impFile names an import volume the way the import job does, with a real rand.Text nonce.
func impFile(id int64, format string) string {
	return snapshots.ImportVolumeFile(id, rand.Text(), format)
}

func TestReconcileImportVolumeSweep(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	upload := importSetup(t, e)
	old := 3 * time.Hour

	gone := upload(impFile(901, "qcow2"), old)
	young := upload(impFile(902, "raw"), time.Hour)
	catalog := upload("nebla-ubuntu24-abc123.qcow2", old)
	creatingID := snapRow(t, e, "importing", 9200, snapshot.StatusCreating, false)
	owned := upload(impFile(creatingID, "qcow2"), old)
	errID := snapRow(t, e, "failed", 9201, snapshot.StatusError, false)
	keptFile := impFile(errID, "vmdk")
	kept := "imp:import/" + keptFile
	upload(keptFile, old)
	require.NoError(t, e.App.Ent.Snapshot.UpdateOneID(errID).SetImportVolid(kept).SetImportNode("pve1").Exec(ctx))

	require.NoError(t, r.Run(ctx, e.Location))
	got := importVolumes(t, e)
	require.NotContains(t, got, gone, "an old orphan is deleted")
	require.Contains(t, got, young, "an orphan younger than 2h is kept")
	require.Contains(t, got, catalog, "a catalog import volume is never touched")
	require.Contains(t, got, owned, "a creating snapshot's volume is kept")
	require.Contains(t, got, kept, "a volume an error row still references is left to its cleanup")
}

func TestReconcileImportVolumeOfDeletedErrorRow(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t)
	r := newReconciler(e, quiet())
	_, _ = running(t, e, "web")
	upload := importSetup(t, e)

	id := snapRow(t, e, "failed", 9202, snapshot.StatusError, false)
	volid := upload(impFile(id, "qcow2"), time.Minute)
	require.NoError(t, e.App.Ent.Snapshot.UpdateOneID(id).SetImportVolid(volid).SetImportNode("pve1").Exec(ctx))
	require.NoError(t, e.App.Ent.Snapshot.DeleteOneID(id).Exec(ctx))

	require.NoError(t, r.Run(ctx, e.Location))
	require.Contains(t, importVolumes(t, e), volid, "too young to collect")

	e.App.PVE.SetVolumeCtime(volid, time.Now().Add(-3*time.Hour))
	require.NoError(t, r.Run(ctx, e.Location))
	require.NotContains(t, importVolumes(t, e), volid)
}
