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

package servers_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

var noIP = map[string]any{"ipv4": false}

func serverServiceLog(e *testutil.ServerEnv, l *slog.Logger) *servers.Service {
	return servers.New(servers.Options{SQL: e.App.SQL, Ent: e.App.Ent, Catalog: e.App.Catalog,
		Projects: projects.New(e.App.Ent, projects.Options{}), Jobs: e.App.Jobs, Logger: l})
}

func nodeOf(t *testing.T, e *testutil.ServerEnv, id int64) string {
	t.Helper()
	return e.App.Ent.Server.GetX(context.Background(), id).Node
}

// localDisks moves the location's server disks to local-lvm with room on each node, in GB.
func localDisks(t *testing.T, e *testutil.ServerEnv, pve1, pve2 int64) {
	t.Helper()
	e.App.Ent.Location.UpdateOneID(e.Location).SetDiskStorage("local-lvm").ExecX(context.Background())
	e.App.PVE.SetStorageAvail("pve1", "local-lvm", pve1<<10)
	e.App.PVE.SetStorageAvail("pve2", "local-lvm", pve2<<10)
}

// refusedForRoom checks a 422 that tells members nothing about nodes or storages.
func refusedForRoom(t *testing.T, res *http.Response) {
	t.Helper()
	raw := body(t, res)
	require.Equal(t, http.StatusUnprocessableEntity, res.StatusCode, raw)
	require.Contains(t, raw, `"resource_unavailable"`)
	for _, secret := range []string{"pve1", "pve2", "ceph", "local-lvm"} {
		require.NotContains(t, raw, secret)
	}
}

func TestCreateSkipsNodeWithoutDisk(t *testing.T) {
	e := newEnv(t)
	localDisks(t, e, 5, 100)
	s := e.CreateServer("a", map[string]any{"public_net": noIP})
	require.Equal(t, "pve2", nodeOf(t, e, s.ServerID), "pve1 wins on memory but has 5 GB of disk")
}

func TestCreateCountsDisksBeingCreated(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	localDisks(t, e, 30, 5)
	a := e.CreateServer("a", map[string]any{"public_net": noIP})
	refusedForRoom(t, post(e, map[string]any{"name": "b", "public_net": noIP}))
	e.App.Ent.Server.UpdateOneID(a.ServerID).SetStatus(server.StatusOff).ExecX(ctx)
	e.CreateServer("b", map[string]any{"public_net": noIP})
}

func TestCreateCountsSharedStorageOnce(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"pve1", "pve2"} {
		e.App.PVE.SetStorageAvail(n, "ceph", 30<<10)
	}
	e.CreateServer("a", map[string]any{"public_net": noIP})
	refusedForRoom(t, post(e, map[string]any{"name": "b", "public_net": noIP}))
}

func TestCreateConcurrentDisk(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"pve1", "pve2"} {
		e.App.PVE.SetStorageAvail(n, "ceph", 30<<10)
	}
	start := make(chan struct{})
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			<-start
			res := post(e, map[string]any{"name": "s" + strconv.Itoa(i), "public_net": noIP})
			defer res.Body.Close()
			_, _ = io.Copy(io.Discard, res.Body)
			statuses[i] = res.StatusCode
		})
	}
	close(start)
	wg.Wait()
	slices.Sort(statuses)
	require.Equal(t, []int{http.StatusCreated, http.StatusUnprocessableEntity}, statuses)
}

func TestCreateWhenStorageUnreadable(t *testing.T) {
	var logs bytes.Buffer
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	svc := serverServiceLog(e, slog.New(slog.NewTextHandler(&logs, nil)))
	e.App.PVE.SetDown(true)
	s, _, err := svc.Create(context.Background(), e.Project, servers.CreateInput{Name: "a", ServerType: "small", Image: "ubuntu", Location: "eu-1"})
	require.NoError(t, err)
	require.Equal(t, "pve1", nodeOf(t, e, s.ID))
	require.Contains(t, logs.String(), "placement: disk space not checked")
}

// Taking a node out of service must not free up the shared room its new server is about to use.
func TestCreateCountsSharedStorageOfOtherNodes(t *testing.T) {
	for name, takeOut := range map[string]func(e *testutil.ServerEnv){
		"disabled": func(e *testutil.ServerEnv) {
			e.App.Ent.Node.Update().Where(node.Name("pve1")).SetEnabled(false).ExecX(context.Background())
		},
		"unreadable": func(e *testutil.ServerEnv) {
			e.App.Ent.Node.Update().Where(node.Name("pve1")).SetMem(64 << 30).ExecX(context.Background())
			e.App.PVE.FailNext("GET /nodes/pve1/storage", http.StatusInternalServerError)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			for _, n := range []string{"pve1", "pve2"} {
				e.App.PVE.SetStorageAvail(n, "ceph", 30<<10)
			}
			a := e.CreateServer("a", map[string]any{"public_net": noIP})
			require.Equal(t, "pve1", nodeOf(t, e, a.ServerID))
			takeOut(e)
			refusedForRoom(t, post(e, map[string]any{"name": "b", "public_net": noIP}))
		})
	}
}

func TestCreateWhenStorageInactive(t *testing.T) {
	var logs bytes.Buffer
	e := testutil.NewServerEnv(testutil.NewApp(t, testutil.QueueOnlyJobs(t)))
	svc := serverServiceLog(e, slog.New(slog.NewTextHandler(&logs, nil)))
	for _, n := range []string{"pve1", "pve2"} {
		e.App.PVE.SetStorageInactive(n, "ceph")
	}
	_, _, err := svc.Create(context.Background(), e.Project, servers.CreateInput{Name: "a", ServerType: "small", Image: "ubuntu", Location: "eu-1"})
	require.NoError(t, err)
	require.Contains(t, logs.String(), "placement: disk space not checked")
}

func TestCreateWhenNodeHangs(t *testing.T) {
	e := newEnv(t)
	localDisks(t, e, 5, 100)
	_, release := e.App.PVE.HangStorages("pve2")
	defer release()
	start := time.Now()
	s := e.CreateServer("a", map[string]any{"public_net": noIP})
	require.Less(t, time.Since(start), 15*time.Second)
	require.Equal(t, "pve2", nodeOf(t, e, s.ServerID), "pve1 answered and is full; pve2 is unknown, which never blocks")
}

// A server that finishes while a slow node is still being asked is in neither the old free space nor the servers being created.
func TestCreateCountsDisksFinishedDuringRead(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	localDisks(t, e, 30, 5)
	a := e.CreateServer("a", map[string]any{"public_net": noIP})
	asked, release := e.App.PVE.HangStorages("pve2")
	defer release()
	done := make(chan *http.Response, 1)
	go func() { done <- post(e, map[string]any{"name": "b", "public_net": noIP}) }()
	<-asked
	e.App.Ent.Server.UpdateOneID(a.ServerID).SetStatus(server.StatusOff).ExecX(ctx)
	release()
	refusedForRoom(t, <-done)
}

func TestCreateFill(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.App.Ent.Location.UpdateOneID(e.Location).SetPlacementStrategy("fill").ExecX(ctx)
	e.App.Ent.Node.Update().Where(node.Name("pve2")).SetMem(32 << 30).ExecX(ctx)
	s := e.CreateServer("a", map[string]any{"public_net": noIP})
	require.Equal(t, "pve2", nodeOf(t, e, s.ServerID))
}

func TestCreateMemoryLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	// 10% of 64 GB is 6.4 GB: room for three servers of 2 GB on pve1, and pve2 is off.
	e.App.Ent.Node.Update().Where(node.Name("pve1")).SetMemoryLimitPercent(10).ExecX(ctx)
	e.App.Ent.Node.Update().Where(node.Name("pve2")).SetEnabled(false).ExecX(ctx)
	create := func(name string) int64 {
		t.Helper()
		return e.CreateServer(name, map[string]any{"public_net": noIP}).ServerID
	}
	off, broken, running := create("off"), create("broken"), create("running")
	e.App.Ent.Server.UpdateOneID(off).SetStatus(server.StatusOff).ExecX(ctx)
	e.App.Ent.Server.UpdateOneID(broken).SetStatus(server.StatusError).SetVmid(501).ExecX(ctx)
	e.App.Ent.Server.UpdateOneID(running).SetStatus(server.StatusRunning).ExecX(ctx)
	refusedForRoom(t, post(e, map[string]any{"name": "d", "public_net": noIP}))

	promised, err := servers.PromisedMemory(ctx, e.App.Ent, e.Location)
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"pve1": 6 << 30}, promised)

	e.App.Ent.Server.UpdateOneID(broken).ClearVmid().ExecX(ctx)
	create("d")
}

func TestCreateFromLocalSnapshotNoDisk(t *testing.T) {
	e := newEnv(t)
	localDisks(t, e, 5, 100)
	addSnapshot(t, e, "gold", "pve1", 10)
	_, _, err := serverService(e).Create(context.Background(), e.Project, snapIn("gold"))
	ae := requireAPI(t, err, http.StatusUnprocessableEntity, "resource_unavailable")
	require.Equal(t, "The host that holds this snapshot is full", ae.Msg)
}
