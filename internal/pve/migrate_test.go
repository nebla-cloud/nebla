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
package pve_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
)

const gib = int64(1) << 30

// migrateSetup is two nodes with local storage and a running VM 801 on pve1.
func migrateSetup(t *testing.T) (*fake.Server, pve.Client) {
	t.Helper()
	f := fake.New(t)
	for _, n := range []string{"pve1", "pve2"} {
		f.AddNode(n, 8, 32768)
		f.AddStorage(n, "local-lvm", []string{"images"}, false)
		f.AddStorage(n, "local", []string{"iso"}, false)
		f.AddStorage(n, "nfs", []string{"images", "iso"}, true)
	}
	f.AddVM("pve1", 801, "web")
	f.SetVMStatus(801, "running")
	return f, pve.New(f.Conn())
}

var online = pve.MigrateParams{Target: "pve2", Online: true, TargetStorage: "local-lvm", ConntrackState: true}

func alloc(t *testing.T, c pve.Client, node, storage string, vmid int, name string) {
	t.Helper()
	if _, err := c.AllocVolume(ctx(t), node, storage, vmid, name, 10); err != nil {
		t.Fatal(err)
	}
}

func volids(t *testing.T, c pve.Client, node, storage string) []string {
	t.Helper()
	items, err := c.StorageContent(ctx(t), node, storage, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, i := range items {
		out = append(out, i.Volid)
	}
	return out
}

// migrate runs one move of VM 801 to its end and returns the task's exit status.
func migrate(t *testing.T, c pve.Client, p pve.MigrateParams) string {
	t.Helper()
	up, err := c.Migrate(ctx(t), "pve1", 801, p)
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.TaskState(ctx(t), "pve1", up)
	if err != nil || st.Running {
		t.Fatalf("state = %+v err=%v", st, err)
	}
	return st.Exit
}

// stayed fails unless VM 801 is still running on pve1 with its disk.
func stayed(t *testing.T, f *fake.Server, lock string) {
	t.Helper()
	vm, _ := f.VM(801)
	if vm.Node != "pve1" || vm.Status != "running" || vm.Config["lock"] != lock {
		t.Fatalf("vm = %+v", vm)
	}
}

func TestMigrateSendsForm(t *testing.T) {
	var method, path string
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		method, path, form = r.Method, r.URL.Path, r.PostForm
		_, _ = w.Write([]byte(`{"data":"UPID:pve1:1:1:1:qmigrate:801:root@pam:"}`))
	}))
	t.Cleanup(srv.Close)
	c := pve.New(pve.Conn{BaseURL: srv.URL})
	for _, tc := range []struct {
		p    pve.MigrateParams
		want url.Values
	}{
		{online, url.Values{"target": {"pve2"}, "online": {"1"}, "with-local-disks": {"1"}, "targetstorage": {"local-lvm"}, "with-conntrack-state": {"1"}}},
		{pve.MigrateParams{Target: "pve2"}, url.Values{"target": {"pve2"}}},
	} {
		up, err := c.Migrate(ctx(t), "pve1", 801, tc.p)
		if err != nil || up == "" {
			t.Fatalf("upid = %q err=%v", up, err)
		}
		if method != "POST" || path != "/api2/json/nodes/pve1/qemu/801/migrate" || !reflect.DeepEqual(form, tc.want) {
			t.Fatalf("%s %s %v", method, path, form)
		}
	}
}

func TestMigrateCheckReadsWhatProxmoxSends(t *testing.T) {
	var query url.Values
	body := `{"data":{"running":"1","allowed_nodes":[],"not_allowed_nodes":{"pve2":{"unavailable_storages":["x","y"]}},` +
		`"local_disks":[{"volid":"local:iso/a.iso","drivename":"ide2","size":"1024","cdrom":"1"}],"local_resources":["hostpci0"],"mapped-resources":[]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	got, err := pve.New(pve.Conn{BaseURL: srv.URL}).MigrateCheck(ctx(t), "pve1", 801, "pve2")
	want := pve.MigrateCheck{LocalDisks: []pve.LocalDisk{{Volid: "local:iso/a.iso", Drive: "ide2", CDROM: true, Size: 1024}},
		LocalResources: []string{"hostpci0"}, NotAllowed: "unavailable_storages: x, y"}
	if err != nil || query.Get("target") != "pve2" || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v query=%v err=%v", got, query, err)
	}
}

func TestMigrateMovesVMAndLocalDisk(t *testing.T) {
	f, c := migrateSetup(t)
	alloc(t, c, "pve1", "local-lvm", 801, "vm-801-disk-0")
	f.SetVMConfig(801, "ide2", "local-lvm:vm-801-cloudinit,media=cdrom")
	alloc(t, c, "pve1", "local-lvm", 801, "vm-801-cloudinit")
	if exit := migrate(t, c, online); exit != "OK" {
		t.Fatalf("exit = %q", exit)
	}
	vm, _ := f.VM(801)
	if vm.Node != "pve2" || vm.Status != "running" || vm.Config["lock"] != "" || vm.Config["scsi0"] != "local-lvm:vm-801-disk-0,size=10G" {
		t.Fatalf("vm = %+v", vm)
	}
	if got := volids(t, c, "pve1", "local-lvm"); len(got) != 0 {
		t.Fatalf("source keeps %v", got)
	}
	want := []string{"local-lvm:vm-801-cloudinit", "local-lvm:vm-801-disk-0"}
	if got := volids(t, c, "pve2", "local-lvm"); !slices.Equal(got, want) {
		t.Fatalf("target = %v", got)
	}
}

func TestMigrateRenamesTakenDisk(t *testing.T) {
	f, c := migrateSetup(t)
	alloc(t, c, "pve1", "local-lvm", 801, "vm-801-disk-0")
	alloc(t, c, "pve2", "local-lvm", 801, "vm-801-disk-0")
	if exit := migrate(t, c, online); exit != "OK" {
		t.Fatalf("exit = %q", exit)
	}
	if vm, _ := f.VM(801); vm.Config["scsi0"] != "local-lvm:vm-801-disk-1,size=10G" {
		t.Fatalf("scsi0 = %q", vm.Config["scsi0"])
	}
	want := []string{"local-lvm:vm-801-disk-0", "local-lvm:vm-801-disk-1"}
	if got := volids(t, c, "pve2", "local-lvm"); !slices.Equal(got, want) {
		t.Fatalf("target = %v", got)
	}
}

func TestMigrateAbortsOnLocalISO(t *testing.T) {
	f, c := migrateSetup(t)
	f.SetVMConfig(801, "ide2", "local:iso/x.iso,media=cdrom")
	got, err := c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	if err != nil || got.NotAllowed != "" || len(got.LocalDisks) != 2 || !got.LocalDisks[0].CDROM {
		t.Fatalf("check = %+v err=%v", got, err)
	}
	if exit := migrate(t, c, online); exit != "migration aborted" {
		t.Fatalf("exit = %q", exit)
	}
	stayed(t, f, "")
}

func TestMigrateAbortsOnForeignDisk(t *testing.T) {
	f, c := migrateSetup(t)
	f.SetVMConfig(801, "scsi1", "local-lvm:vm-999999999-disk-0,size=1G")
	got, err := c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	if err != nil || got.NotAllowed != "" {
		t.Fatalf("check = %+v err=%v", got, err)
	}
	if exit := migrate(t, c, online); exit != "migration aborted" {
		t.Fatalf("exit = %q", exit)
	}
	stayed(t, f, "")
}

func TestMigrateLeavesSharedDisksAlone(t *testing.T) {
	f, c := migrateSetup(t)
	f.SetVMConfig(801, "scsi0", "nfs:vm-999-disk-0,size=10G")
	f.SetVMConfig(801, "ide2", "nfs:iso/x.iso,media=cdrom")
	got, err := c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	if err != nil || len(got.LocalDisks) != 0 {
		t.Fatalf("check = %+v err=%v", got, err)
	}
	if exit := migrate(t, c, pve.MigrateParams{Target: "pve2", Online: true}); exit != "OK" {
		t.Fatalf("exit = %q", exit)
	}
	if vm, _ := f.VM(801); vm.Node != "pve2" || vm.Config["scsi0"] != "nfs:vm-999-disk-0,size=10G" {
		t.Fatalf("vm = %+v", vm)
	}
}

func TestMigrateNeedsPermission(t *testing.T) {
	f, c := migrateSetup(t)
	f.SetPermissions("/vms/801", map[string]int{"VM.Audit": 1})
	_, postErr := c.Migrate(ctx(t), "pve1", 801, online)
	_, getErr := c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	for _, err := range []error{postErr, getErr} {
		var pe *pve.Error
		if !errors.As(err, &pe) || pe.Status != 403 || pe.Message != "Permission check failed (/vms/801, VM.Migrate)" {
			t.Fatalf("err = %v", err)
		}
	}
	perms, err := c.Permissions(ctx(t), "/vms")
	if err != nil || perms["/vms"]["VM.Migrate"] != 1 {
		t.Fatalf("perms = %v err=%v", perms, err)
	}
}

func TestTaskStateRunningThenOK(t *testing.T) {
	f, c := migrateSetup(t)
	f.HoldTasks("qmigrate")
	up, err := c.Migrate(ctx(t), "pve1", 801, online)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := c.TaskState(ctx(t), "pve1", up); err != nil || !st.Running || st.Exit != "" {
		t.Fatalf("state = %+v err=%v", st, err)
	}
	stayed(t, f, "migrate")
	_, err = c.Migrate(ctx(t), "pve1", 801, online)
	var pe *pve.Error
	if !errors.As(err, &pe) || pe.Status != 500 || pe.Message != "VM is locked (migrate)" {
		t.Fatalf("second = %v", err)
	}
	f.ReleaseTasks("qmigrate")
	if st, err := c.TaskState(ctx(t), "pve1", up); err != nil || st != (pve.TaskState{Exit: "OK"}) {
		t.Fatalf("state = %+v err=%v", st, err)
	}
}

func TestActiveMigrationFindsRunningTask(t *testing.T) {
	f, c := migrateSetup(t)
	f.HoldTasks("qmigrate")
	f.HoldTasks("vzdump")
	f.AddStorage("pve1", "bak", []string{"backup"}, false)
	if _, err := c.Vzdump(ctx(t), "pve1", 801, "bak", ""); err != nil {
		t.Fatal(err)
	}
	if up, ok, err := c.ActiveMigration(ctx(t), "pve1", 801); err != nil || ok {
		t.Fatalf("before: %q %v %v", up, ok, err)
	}
	f.SetVMConfig(801, "lock", "")
	want, err := c.Migrate(ctx(t), "pve1", 801, online)
	if err != nil {
		t.Fatal(err)
	}
	if up, ok, err := c.ActiveMigration(ctx(t), "pve1", 801); err != nil || !ok || up != want {
		t.Fatalf("running: %q %v %v", up, ok, err)
	}
	if _, ok, err := c.ActiveMigration(ctx(t), "pve1", 802); err != nil || ok {
		t.Fatalf("other vm: %v %v", ok, err)
	}
	f.ReleaseTasks("qmigrate")
	if up, ok, err := c.ActiveMigration(ctx(t), "pve1", 801); err != nil || ok {
		t.Fatalf("after: %q %v %v", up, ok, err)
	}
}

// Proxmox's active list can hold a finished task for a moment, with its end time and result.
func TestActiveMigrationSkipsEndedTask(t *testing.T) {
	f, c := migrateSetup(t)
	f.ListEndedTasks(true)
	if exit := migrate(t, c, online); exit != "OK" {
		t.Fatalf("exit = %q", exit)
	}
	if up, ok, err := c.ActiveMigration(ctx(t), "pve1", 801); err != nil || ok {
		t.Fatalf("ended: %q %v %v", up, ok, err)
	}
}

func TestMigrateCheckListsLocalDisks(t *testing.T) {
	f, c := migrateSetup(t)
	f.SetVMConfig(801, "scsi1", "nfs:vm-801-disk-1,size=1G")
	f.SetVMConfig(801, "ide2", "none,media=cdrom")
	got, err := c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	want := []pve.LocalDisk{{Volid: "local-lvm:vm-801-disk-0", Drive: "scsi0", Size: 10 * gib}}
	if err != nil || got.NotAllowed != "" || len(got.LocalResources) != 0 || !reflect.DeepEqual(got.LocalDisks, want) {
		t.Fatalf("check = %+v err=%v", got, err)
	}
	f.RemoveStorage("pve2", "local-lvm")
	got, err = c.MigrateCheck(ctx(t), "pve1", 801, "pve2")
	if err != nil || got.NotAllowed != "unavailable_storages: local-lvm" {
		t.Fatalf("check = %+v err=%v", got, err)
	}
}

func TestMigrateFailKnobs(t *testing.T) {
	for _, tc := range []struct {
		name, exit, lock string
		arm              func(*fake.Server)
		copies           int
	}{
		{"stopped copy", "migration problems", "", func(f *fake.Server) { f.FailMigrate(801, "migration problems") }, 0},
		{"killed", "unexpected status", "migrate", func(f *fake.Server) { f.KillMigrate(801) }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := migrateSetup(t)
			alloc(t, c, "pve1", "local-lvm", 801, "vm-801-disk-0")
			tc.arm(f)
			if exit := migrate(t, c, online); exit != tc.exit {
				t.Fatalf("exit = %q", exit)
			}
			stayed(t, f, tc.lock)
			if vm, _ := f.VM(801); vm.Config["scsi0"] != "local-lvm:vm-801-disk-0,size=10G" {
				t.Fatalf("scsi0 = %q", vm.Config["scsi0"])
			}
			if src, dst := volids(t, c, "pve1", "local-lvm"), volids(t, c, "pve2", "local-lvm"); len(src) != 1 || len(dst) != tc.copies {
				t.Fatalf("source = %v target = %v", src, dst)
			}
		})
	}
}

func TestDropMigrateReplyStartsTheTask(t *testing.T) {
	f, c := migrateSetup(t)
	f.HoldTasks("qmigrate")
	f.DropMigrateReply(801)
	_, err := c.Migrate(ctx(t), "pve1", 801, online)
	var pe *pve.Error
	if err == nil || errors.As(err, &pe) {
		t.Fatalf("err = %v", err)
	}
	if _, ok, err := c.ActiveMigration(ctx(t), "pve1", 801); err != nil || !ok {
		t.Fatalf("active: %v %v", ok, err)
	}
	stayed(t, f, "migrate")
}

func TestNodeCPU(t *testing.T) {
	f, c := migrateSetup(t)
	got, err := c.NodeCPU(ctx(t), "pve1")
	if err != nil || got.Vendor != "AuthenticAMD" || got.Model != "AMD EPYC 7401P 24-Core Processor" || !slices.Contains(got.Flags, "vme") {
		t.Fatalf("cpu = %+v err=%v", got, err)
	}
	want := pve.CPU{Vendor: "GenuineIntel", Model: "Xeon", Flags: []string{"fpu", "avx"}}
	f.SetCPU("pve2", want)
	if got, err := c.NodeCPU(ctx(t), "pve2"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("cpu = %+v err=%v", got, err)
	}
}

func TestBridgesIncludeVNets(t *testing.T) {
	f, c := migrateSetup(t)
	f.AddSDN(pve.SDNZone{Zone: "z", Type: "vlan", Nodes: []string{"pve1"}}, pve.SDNVNet{VNet: "vnet1", Zone: "z"})
	for node, want := range map[string][]string{"pve1": {"vmbr0", "vnet1"}, "pve2": {"vmbr0"}} {
		if got, err := c.Bridges(ctx(t), node); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s = %v err=%v", node, got, err)
		}
	}
	f.SetBridges("pve2", "vmbr1", "vmbr2")
	if got, err := c.Bridges(ctx(t), "pve2"); err != nil || !slices.Equal(got, []string{"vmbr1", "vmbr2"}) {
		t.Fatalf("bridges = %v err=%v", got, err)
	}
}

func TestVMSnapshotsLeavesOutCurrent(t *testing.T) {
	f, c := migrateSetup(t)
	if got, err := c.VMSnapshots(ctx(t), "pve1", 801); err != nil || len(got) != 0 {
		t.Fatalf("snapshots = %v err=%v", got, err)
	}
	snaps := map[string]map[string]string{"a": {}, "b": {}}
	f.AddForeignGuest(pve.GuestRef{VMID: 802, Node: "pve1", Kind: "qemu"}, map[string]string{}, snaps)
	if got, err := c.VMSnapshots(ctx(t), "pve1", 802); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("snapshots = %v err=%v", got, err)
	}
}
