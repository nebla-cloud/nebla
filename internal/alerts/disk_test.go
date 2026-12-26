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

package alerts_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/pve"
)

const gb = 1 << 30

func fsys(mount, typ string, used, total int64) pve.Filesystem {
	return pve.Filesystem{Mount: mount, Type: typ, Used: used, Total: total}
}

func TestFullest(t *testing.T) {
	boot := fsys("/boot/efi", "vfat", 9322496, 129718272)
	for name, tc := range map[string]struct {
		in      []pve.Filesystem
		percent float64
		mount   string
	}{
		"a new Debian server":   {[]pve.Filesystem{boot, fsys("/", "ext4", 889061376, 9884434432)}, 8.99, "/"},
		"the fullest, not /":    {[]pve.Filesystem{fsys("/", "ext4", 40, 100), fsys("/var", "xfs", 92, 100)}, 92, "/var"},
		"snaps are always full": {[]pve.Filesystem{fsys("/", "ext4", 40, 100), fsys("/snap/core", "squashfs", 100, 100)}, 40, "/"},
		"nor other read-only and temporary ones": {[]pve.Filesystem{fsys("/", "btrfs", 1, 100), fsys("/media", "iso9660", 9, 9), fsys("/dvd", "udf", 9, 9),
			fsys("/run", "tmpfs", 9, 9), fsys("/dev", "devtmpfs", 9, 9), fsys("/ovl", "overlay", 9, 9), fsys("/img", "erofs", 9, 9)}, 1, "/"},
		"no size":     {[]pve.Filesystem{fsys("/x", "ext4", 0, 0)}, 0, ""},
		"none at all": {nil, 0, ""},
		"windows":     {[]pve.Filesystem{fsys(`C:\`, "NTFS", 90, 100)}, 90, `C:\`},
		"windows with CDs": {[]pve.Filesystem{fsys(`C:\`, "NTFS", 40, 100), fsys(`D:\`, "CDFS", 9, 9), fsys(`E:\`, "UDF", 9, 9)},
			40, `C:\`},
	} {
		t.Run(name, func(t *testing.T) {
			percent, mount, ok := alerts.Fullest(tc.in)
			require.Equal(t, tc.mount != "", ok)
			require.InDelta(t, tc.percent, percent, 0.01)
			require.Equal(t, tc.mount, mount)
		})
	}
}

// disk adds "disk above 85%" on all servers of the project, changed by edit.
func (e *env) diskAlert(edit func(*ent.AlertCreate)) *ent.Alert {
	return e.alert(func(c *ent.AlertCreate) {
		c.SetName("Disk").SetMetric(string(alerts.ServerDiskFull)).SetLimitValue(85).SetForMinutes(0)
		if edit != nil {
			edit(c)
		}
	})
}

// agent gives a server a working guest agent that reports one filesystem.
func (e *env) agent(s *ent.Server, mount string, percent int64) {
	e.App.PVE.SetVMConfig(*s.Vmid, "agent", "1")
	e.App.PVE.SetFilesystems(*s.Vmid, fsys(mount, "ext4", percent, 100))
}

func (e *env) readDisks() {
	e.t.Helper()
	require.NoError(e.t, e.c.ReadDisks(bg, e.Location))
}

func (e *env) asked() []string {
	out := []string{}
	for _, c := range e.App.PVE.Calls() {
		if strings.HasSuffix(c, "/agent/get-fsinfo") {
			out = append(out, c)
		}
	}
	return out
}

func TestDiskJobOnlyReadsWatched(t *testing.T) {
	e := newEnv(t)
	prod := map[string]string{"env": "prod"}
	a, b := e.server(e.Project, "a", prod), e.server(e.Project, "b", nil)
	e.agent(a, "/", 10)
	e.agent(b, "/", 10)
	e.alert(nil)
	before := e.reads()
	e.readDisks()
	require.Empty(t, e.asked())
	require.Equal(t, before, e.reads(), "without a disk alert Proxmox isn't asked anything")

	paused := e.diskAlert(func(c *ent.AlertCreate) { c.SetEnabled(false) })
	e.readDisks()
	require.Empty(t, e.asked())
	require.NoError(t, e.App.Ent.Alert.DeleteOne(paused).Exec(bg))

	e.diskAlert(func(c *ent.AlertCreate) { c.SetScope(alert.ScopeLabel).SetSelector("env=prod") })
	e.readDisks()
	require.Equal(t, []string{fmt.Sprintf("GET /nodes/pve1/qemu/%d/agent/get-fsinfo", *a.Vmid)}, e.asked())
}

// A VM that took over a server's VMID is never asked.
func TestDiskJobSkipsForeignVM(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "a", nil)
	e.agent(s, "/", 99)
	e.diskAlert(nil)
	e.App.PVE.SetVMConfig(*s.Vmid, "tags", "someone-else")
	e.readDisks()
	require.Empty(t, e.asked())
}

func TestDiskTriggersOnce(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "web-1", nil)
	e.person(e.diskAlert(nil), "jo@example.test", "member")
	e.agent(s, "/var", 92)
	e.run(2)
	require.Empty(t, e.incidents(), "nothing is known before the first reading")

	e.readDisks()
	e.run(5)
	require.Len(t, e.incidents(), 1)
	require.Equal(t, []string{"triggered"}, e.kinds())
	require.Equal(t, "/var", e.mails()[0].Lines[0].Detail)
	require.Equal(t, "92%", e.mails()[0].Lines[0].Value)
	require.Equal(t, "/var", e.incidents()[0].Detail)

	// Two points under the limit ends it; another filesystem may have become the fullest.
	e.agent(s, "/", 84)
	e.readDisks()
	e.run(1)
	require.Nil(t, e.incidents()[0].EndedAt)
	require.Equal(t, "/", e.incidents()[0].Detail)
	require.Equal(t, "/var", e.incidents()[0].PeakDetail, "the disk that was at 92%")
	e.agent(s, "/", 80)
	e.readDisks()
	e.run(5)
	require.Equal(t, "recovered", reason(e.incidents()[0]))
	require.Equal(t, "/var", e.incidents()[0].PeakDetail)
	require.Equal(t, []string{"triggered", "recovered"}, e.kinds())
}

// A reading left from before, such as from an alert deleted long ago, says nothing about now.
func TestOldDiskReadingIsIgnored(t *testing.T) {
	e := newEnv(t)
	e.agent(e.server(e.Project, "a", nil), "/", 99)
	e.diskAlert(nil)
	e.readDisks()
	e.now = e.now.Add(16 * time.Minute)
	e.run(1)
	require.Empty(t, e.incidents())
}

func TestDiskReasons(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "a", nil)
	e.agent(s, "/", 95)
	e.diskAlert(nil)
	e.readDisks()
	e.run(1)
	require.Len(t, e.open(), 1)

	pv := e.App.PVE
	for _, tc := range []struct {
		name, want string
		set, reset func()
	}{
		{"no option", "agent_off", func() { pv.SetVMConfig(*s.Vmid, "agent", "") }, func() { pv.SetVMConfig(*s.Vmid, "agent", "1") }},
		{"option 0", "agent_off", func() { pv.SetVMConfig(*s.Vmid, "agent", "0") }, func() { pv.SetVMConfig(*s.Vmid, "agent", "1") }},
		{"not running", "agent_not_answering", func() { pv.AgentDown = map[int]bool{*s.Vmid: true} }, func() { pv.AgentDown = nil }},
		{"403", "not_allowed", func() { pv.DenyAgentRead = true }, func() { pv.DenyAgentRead = false }},
		{"on, but not since the last power cycle", "agent_off", func() {
			pv.SetVMConfig(*s.Vmid, "agent", "0")
			pc, err := e.App.Catalog.ProxmoxFor(bg, e.Location)
			require.NoError(t, err)
			require.NoError(t, pc.SetConfig(bg, "pve1", *s.Vmid, map[string]string{"agent": "1"}))
		}, func() { pv.SetVMConfig(*s.Vmid, "agent", "1") }},
		{"nothing listed", "agent_not_answering", func() { pv.SetFilesystems(*s.Vmid) }, func() { e.agent(s, "/", 95) }},
	} {
		tc.set()
		e.readDisks()
		row := e.App.Ent.ServerDiskReading.Query().OnlyX(bg)
		require.Nil(t, row.Percent, tc.name)
		require.Equal(t, tc.want, string(*row.Reason), tc.name)
		e.run(5)
		require.Len(t, e.open(), 1, "%s: it stays open", tc.name)
		tc.reset()
		e.readDisks()
		row = e.App.Ent.ServerDiskReading.Query().OnlyX(bg)
		require.Nil(t, row.Reason, tc.name)
		require.InDelta(t, 95, *row.Percent, 0.01)
	}
}

// When Proxmox itself is down it isn't the agent's fault, so what is known stays.
func TestDiskProxmoxDown(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "a", nil)
	e.agent(s, "/", 50)
	e.diskAlert(nil)
	e.readDisks()
	kept := func() {
		t.Helper()
		require.Error(t, e.c.ReadDisks(bg, e.Location))
		row := e.App.Ent.ServerDiskReading.Query().OnlyX(bg)
		require.Nil(t, row.Reason)
		require.NotNil(t, row.Percent)
	}
	e.App.PVE.FailNext("GET /nodes/pve1/qemu/"+itoa(int64(*s.Vmid))+"/agent/get-fsinfo", 502) // it goes down in the middle
	kept()
	e.App.PVE.SetDown(true)
	kept()
}

// What was read before a server was stopped says nothing about it once it runs again.
func TestDiskReadingEndsWithTheServerStopping(t *testing.T) {
	e := newEnv(t)
	s := e.server(e.Project, "a", nil)
	e.agent(s, "/", 92)
	e.person(e.diskAlert(nil), "jo@example.test", "member")
	e.readDisks()
	e.run(1)
	for _, st := range []server.Status{server.StatusOff, server.StatusRunning} {
		require.NoError(t, e.App.Ent.Server.UpdateOneID(s.ID).SetStatus(st).Exec(bg))
		e.run(2)
	}
	require.Equal(t, []string{"triggered"}, e.kinds())
	require.Empty(t, e.open())
	e.agent(s, "/", 40)
	e.readDisks()
	e.run(1)
	require.Equal(t, []string{"triggered"}, e.kinds())
}

// Four are asked at once and each gets one timeout, so 20 that never answer take five timeouts, and others aren't held up.
func TestHungAgents(t *testing.T) {
	e := newEnv(t)
	for i := range 20 {
		s := e.server(e.Project, fmt.Sprintf("s%d", i), nil)
		e.agent(s, "/", 10)
		e.App.PVE.HangFilesystems(*s.Vmid)
	}
	e.diskAlert(nil)
	ctx, cancel := context.WithTimeout(bg, 30*time.Second)
	defer cancel()
	start, done := time.Now(), make(chan error, 1)
	at := e.now // the other checker's clock moves meanwhile
	c := e.checkerAt(func() time.Time { return at })
	go func() { done <- c.ReadDisks(ctx, e.Location) }()
	require.Eventually(t, func() bool { return len(e.asked()) > 0 }, 5*time.Second, 10*time.Millisecond)
	e.run(1)
	require.Empty(t, done, "the minute check doesn't wait for the agents")
	require.NoError(t, <-done)
	require.Less(t, time.Since(start), 30*time.Second)
	require.Equal(t, 20, e.App.Ent.ServerDiskReading.Query().CountX(bg))
}

func TestDisksAreReadEveryFiveMinutes(t *testing.T) {
	e := newEnv(t)
	insert := func() {
		tx, err := e.App.SQL.BeginTx(bg, nil)
		require.NoError(t, err)
		_, err = e.App.Jobs.InsertTx(bg, tx, alerts.DisksArgs{LocationID: e.Location}, nil)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}
	count := func() (n int) {
		require.NoError(t, e.App.SQL.QueryRowContext(bg, `SELECT count(*) FROM river_job WHERE kind = 'alerts_disks'`).Scan(&n))
		return n
	}
	// The every-minute fan-out adds one each time; those within the same five minutes are dropped.
	for range 3 {
		insert()
	}
	require.LessOrEqual(t, count(), 2, "at most one more when the five minutes ended in between")
}
