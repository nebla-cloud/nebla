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
	"fmt"
	"net"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
)

// inbox is a mail server that keeps what it is sent.
type inbox struct {
	port int
	mu   sync.Mutex
	got  []string
}

func newInbox(t *testing.T) *inbox {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	in := &inbox{port: l.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go in.serve(c)
		}
	}()
	return in
}

func (in *inbox) serve(c net.Conn) {
	defer c.Close()
	tp := textproto.NewConn(c)
	_ = tp.PrintfLine("220 inbox ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		switch line {
		case "DATA":
			_ = tp.PrintfLine("354 go")
			mail, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			in.mu.Lock()
			in.got = append(in.got, string(mail))
			in.mu.Unlock()
			_ = tp.PrintfLine("250 queued")
		case "QUIT":
			_ = tp.PrintfLine("221 bye")
			return
		default:
			_ = tp.PrintfLine("250 ok")
		}
	}
}

func (in *inbox) all() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return slices.Clone(in.got)
}

// busyUserData keeps the CPU busy for 8 minutes from early in the boot: runcmd would wait for the guest agent's package install.
const busyUserData = `#cloud-config
bootcmd:
  - [systemd-run, --no-block, --unit=busy, timeout, "480", sh, -c, "while :; do :; done"]
`

// fillUserData fills most of the disk a while after the boot, and frees it again 5 minutes later.
const fillUserData = `#cloud-config
bootcmd:
  - |
    cat > /run/fill.sh <<'EOF'
    sleep 90
    fallocate -l $(($(df --output=avail -B1 / | tail -1) * 92 / 100)) /fill
    sync
    sleep 300
    rm /fill
    EOF
    systemd-run --no-block --unit=fill sh /run/fill.sh
`

// TestAlerts loads a real server's CPU and waits for both emails. It runs in real time and takes about 15 minutes.
func TestAlerts(t *testing.T) {
	i := watchAlert(t, busyUserData, map[string]any{"name": "Busy", "metric": "server_cpu", "limit": 80, "for_minutes": 5})
	require.Greater(t, i.Peak, 80.0)
}

// TestDiskAlert fills a real server's disk, as its guest agent sees it, and waits for both emails. It takes about 10 minutes.
func TestDiskAlert(t *testing.T) {
	i := watchAlert(t, fillUserData, map[string]any{"name": "Full", "metric": "server_disk_full", "limit": 85, "for_minutes": 0})
	require.Greater(t, i.Peak, 85.0)
	require.Equal(t, "/", i.Detail)
}

// watchAlert creates a server and an alert for it, and checks every minute until it was emailed about twice.
func watchAlert(t *testing.T, userData string, alert map[string]any) *ent.AlertIncident {
	t.Helper()
	var checker *alerts.Checker
	e := newEnv(t, func(w *river.Workers, d *httpapi.Deps) {
		checker = alerts.NewChecker(alerts.CheckerOptions{SQL: d.SQL, Ent: d.Ent, Logger: d.Logger, Proxmox: d.Catalog.ProxmoxFor,
			Jobs: func() alerts.Inserter { return d.Jobs }})
		alerts.RegisterMail(w, alerts.MailOptions{Ent: d.Ent, Mail: d.MailSettings, BaseURL: d.Config.BaseURL, Logger: d.Logger})
	})
	box := newInbox(t)
	call(t, e.app, e.admin, http.MethodPut, "/v1/admin/settings/email",
		map[string]any{"host": "127.0.0.1", "port": box.port, "security": "none", "username": "", "from": ""}, http.StatusOK, nil)
	var me struct {
		ID int64 `json:"id"`
	}
	call(t, e.app, e.admin, http.MethodGet, "/v1/me", nil, http.StatusOK, &me)

	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/servers", map[string]any{"name": fmt.Sprintf("nebla-e2e-%d", time.Now().Unix()),
		"server_type": "e2e-small", "image": "e2e-debian", "location": "e2e", "ssh_keys": []string{"e2e"}, "public_net": e.pubNet,
		"user_data": userData}, http.StatusCreated, &created)
	t.Cleanup(func() { cleanupServer(t, e.app, e.c, created.Server.ID) })
	waitAction(t, e.app, e.c, created.Action.ID)
	for k, v := range map[string]any{"scope": "all", "remind": "never", "recipients": []int64{me.ID}, "enabled": true} {
		alert[k] = v
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/alerts", alert, http.StatusCreated, nil)

	ctx := context.Background()
	var incidents []*ent.AlertIncident
	for deadline := time.Now().Add(25 * time.Minute); ; {
		require.NoError(t, checker.ReadDisks(ctx, e.loc))
		require.NoError(t, checker.Run(ctx, e.loc))
		var err error
		incidents, err = e.app.Ent.AlertIncident.Query().All(ctx)
		require.NoError(t, err)
		usage, err := e.pc.Usage(ctx)
		require.NoError(t, err)
		disks, err := e.app.Ent.ServerDiskReading.Query().All(ctx)
		require.NoError(t, err)
		t.Logf("%s incidents=%d mails=%d cpu=%s disks=%v", time.Now().Format(time.TimeOnly), len(incidents), len(box.all()), readings(usage), disks)
		if len(box.all()) == 2 {
			break
		}
		require.True(t, time.Now().Before(deadline), "both emails should have arrived; got %d", len(box.all()))
		time.Sleep(time.Minute)
	}
	require.Len(t, incidents, 1)
	require.NotNil(t, incidents[0].EndedAt)
	require.EqualValues(t, "recovered", *incidents[0].EndReason)
	for _, m := range box.all() {
		require.Contains(t, m, alert["name"])
	}
	return incidents[0]
}

func readings(u pve.Usage) string {
	var b strings.Builder
	for _, v := range u.VMs {
		if v.CPU != nil {
			fmt.Fprintf(&b, " %d:%.0f%%", v.VMID, *v.CPU*100)
		}
	}
	return b.String()
}
