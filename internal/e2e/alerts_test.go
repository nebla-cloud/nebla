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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alertincident"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/internal/webhooks"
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

// alertEnv is a panel with a checker the test runs, whose emails end up in box.
type alertEnv struct {
	env
	checker *alerts.Checker
	box     *inbox
	me      int64
}

func newAlertEnv(t *testing.T) *alertEnv {
	t.Helper()
	a := &alertEnv{box: newInbox(t)}
	a.env = newEnv(t, func(w *river.Workers, d *httpapi.Deps) {
		a.checker = alerts.NewChecker(alerts.CheckerOptions{SQL: d.SQL, Ent: d.Ent, Logger: d.Logger, Proxmox: d.Catalog.ProxmoxFor,
			Jobs: func() alerts.Inserter { return d.Jobs }})
		alerts.RegisterMail(w, alerts.MailOptions{Ent: d.Ent, Mail: d.MailSettings, BaseURL: d.Config.BaseURL, Logger: d.Logger})
	})
	call(t, a.app, a.admin, http.MethodPut, "/v1/admin/settings/email",
		map[string]any{"host": "127.0.0.1", "port": a.box.port, "security": "none", "username": "", "from": ""}, http.StatusOK, nil)
	var me struct {
		ID int64 `json:"id"`
	}
	call(t, a.app, a.admin, http.MethodGet, "/v1/me", nil, http.StatusOK, &me)
	a.me = me.ID
	return a
}

// server creates one that runs userData, and returns its id.
func (a *alertEnv) server(t *testing.T, userData string) int64 {
	t.Helper()
	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, a.app, a.c, http.MethodPost, "/v1/servers", map[string]any{"name": fmt.Sprintf("nebla-e2e-%d", time.Now().Unix()),
		"server_type": "e2e-small", "image": "e2e-debian", "location": "e2e", "ssh_keys": []string{"e2e"}, "public_net": a.pubNet,
		"user_data": userData}, http.StatusCreated, &created)
	t.Cleanup(func() { cleanupServer(t, a.app, a.c, created.Server.ID) })
	waitAction(t, a.app, a.c, created.Action.ID)
	return created.Server.ID
}

// watch adds an alert that emails the admin; edit has what differs from one on everything.
func (a *alertEnv) watch(t *testing.T, c *testutil.Client, path string, edit map[string]any) {
	t.Helper()
	body := map[string]any{"scope": "all", "remind": "never", "recipients": []int64{a.me}, "enabled": true}
	maps.Copy(body, edit)
	call(t, a.app, c, http.MethodPost, path, body, http.StatusCreated, nil)
}

// check runs one check of the location and returns every incident so far.
func (a *alertEnv) check(t *testing.T) []*ent.AlertIncident {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, a.checker.ReadDisks(ctx, a.loc))
	require.NoError(t, a.checker.Run(ctx, a.loc))
	incidents, err := a.app.Ent.AlertIncident.Query().Order(alertincident.ByID()).All(ctx)
	require.NoError(t, err)
	return incidents
}

// watchAlert creates a server and an alert for it, and checks every minute until it was emailed about twice.
func watchAlert(t *testing.T, userData string, alert map[string]any) *ent.AlertIncident {
	t.Helper()
	a := newAlertEnv(t)
	a.server(t, userData)
	a.watch(t, a.c, "/v1/alerts", alert)

	ctx := context.Background()
	var incidents []*ent.AlertIncident
	for deadline := time.Now().Add(25 * time.Minute); ; {
		incidents = a.check(t)
		usage, err := a.pc.Usage(ctx)
		require.NoError(t, err)
		disks, err := a.app.Ent.ServerDiskReading.Query().All(ctx)
		require.NoError(t, err)
		t.Logf("%s incidents=%d mails=%d cpu=%s disks=%v", time.Now().Format(time.TimeOnly), len(incidents), len(a.box.all()), readings(usage), disks)
		if len(a.box.all()) == 2 {
			break
		}
		require.True(t, time.Now().Before(deadline), "both emails should have arrived; got %d", len(a.box.all()))
		time.Sleep(time.Minute)
	}
	require.Len(t, incidents, 1)
	require.NotNil(t, incidents[0].EndedAt)
	require.EqualValues(t, "recovered", *incidents[0].EndReason)
	for _, m := range a.box.all() {
		require.Contains(t, m, alert["name"])
	}
	return incidents[0]
}

// loadUserData keeps the CPU busy for 8 minutes and writes 4 GiB that no storage can shrink.
const loadUserData = `#cloud-config
bootcmd:
  - [systemd-run, --no-block, --unit=busy, timeout, "480", sh, -c, "while :; do :; done"]
  - [systemd-run, --no-block, --unit=grow, dd, if=/dev/urandom, of=/grow, bs=1M, count=4096, conv=fsync]
`

// hookMessage is a webhook message as a receiver sees it.
type hookMessage struct {
	Type  string `json:"type"`
	Alert struct {
		Name string `json:"name"`
	} `json:"alert"`
	Resource struct {
		Type   string `json:"type"`
		ID     *int64 `json:"id"`
		Target string `json:"target"`
		Name   string `json:"name"`
	} `json:"resource"`
	Value float64 `json:"value"`
}

// receiver answers webhooks and keeps the messages whose signature is right.
type receiver struct {
	*httptest.Server
	mu  sync.Mutex
	key []byte
	got []hookMessage
	bad []string
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		mac := hmac.New(sha256.New, r.key)
		fmt.Fprintf(mac, "%s.%s.%s", req.Header.Get("webhook-id"), req.Header.Get("webhook-timestamp"), body)
		var m hookMessage
		if err != nil || req.Header.Get("webhook-signature") != "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)) || json.Unmarshal(body, &m) != nil {
			r.bad = append(r.bad, string(body))
			return
		}
		if m.Alert.Name != "" { // changes to alerts, such as alert.create, have the same topic
			r.got = append(r.got, m)
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

// about lists the types of the messages one alert sent, in order.
func (r *receiver) about(alert string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, m := range r.got {
		if m.Alert.Name == alert {
			out = append(out, m.Type)
		}
	}
	return out
}

// TestPanelAlerts loads a real node and fills a real storage, and waits for the emails and signed webhooks about them and
// about the server that did it. It runs in real time and takes about 20 minutes. Nothing else may use the target meanwhile.
func TestPanelAlerts(t *testing.T) {
	a := newAlertEnv(t)
	ctx := context.Background()

	hook := newReceiver(t)
	var made struct {
		Secret string `json:"secret"`
	}
	call(t, a.app, a.admin, http.MethodPost, "/v1/admin/webhooks",
		map[string]any{"name": "receiver", "url": hook.URL, "topics": []string{"alert"}}, http.StatusCreated, &made)
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(made.Secret, "whsec_"))
	require.NoError(t, err)
	hook.mu.Lock()
	hook.key = key
	hook.mu.Unlock()
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	sctx, stop := context.WithCancel(ctx)
	sent := make(chan struct{})
	go func() {
		webhooks.NewSender(webhooks.SenderOptions{Ent: a.app.Ent, Box: box, Mail: mail.Noop{}, Logger: a.log}).Run(sctx)
		close(sent)
	}()
	t.Cleanup(func() { stop(); <-sent })

	node := fmt.Sprintf("node:%d/%s", a.loc, a.tg.node)
	disk := fmt.Sprintf("storage:%d/%s/%s", a.loc, a.tg.node, a.tg.diskStorage)
	var list struct {
		Targets []struct {
			Target string `json:"target"`
		} `json:"targets"`
	}
	call(t, a.app, a.admin, http.MethodGet, "/v1/admin/alert_targets", nil, http.StatusOK, &list)
	offered := map[string]int{}
	for _, l := range list.Targets {
		offered[l.Target]++
	}
	require.Equal(t, 1, offered[node], "%v", offered)
	require.Equal(t, 1, offered[disk], "%v", offered)

	used := func() float64 {
		usage, err := a.pc.Usage(ctx)
		require.NoError(t, err)
		for _, s := range usage.Storages {
			if s.Node == a.tg.node && s.ID == a.tg.diskStorage {
				return *s.Used / *s.Total * 100
			}
		}
		t.Fatalf("%s isn't there: %+v", a.tg.diskStorage, usage.Storages)
		return 0
	}
	// The server's copy of the template and its 4 GiB go over this; once it is deleted the storage is 2 points under again.
	full := int(used()) + 4
	a.watch(t, a.admin, "/v1/admin/alerts", map[string]any{"name": "Node CPU", "metric": "node_cpu", "limit": 15, "for_minutes": 5})
	a.watch(t, a.admin, "/v1/admin/alerts", map[string]any{"name": "Node memory", "metric": "node_memory", "limit": 5, "for_minutes": 5,
		"scope": "chosen", "targets": []string{node}})
	a.watch(t, a.admin, "/v1/admin/alerts", map[string]any{"name": "Storage", "metric": "storage_full", "limit": full, "for_minutes": 0,
		"scope": "chosen", "targets": []string{disk}})
	a.watch(t, a.c, "/v1/alerts", map[string]any{"name": "Server CPU", "metric": "server_cpu", "limit": 80, "for_minutes": 5})
	sid := a.server(t, loadUserData)

	both := []string{"alert.triggered", "alert.recovered"}
	var incidents []*ent.AlertIncident
	wait := func(what string, done func() bool) {
		t.Helper()
		for deadline := time.Now().Add(25 * time.Minute); ; {
			incidents = a.check(t)
			usage, err := a.pc.Usage(ctx)
			require.NoError(t, err)
			t.Logf("%s incidents=%d mails=%d hooks=%d node=%.1f%% storage=%.1f%% (limit %d%%) vms=%s", time.Now().Format(time.TimeOnly), len(incidents),
				len(a.box.all()), hook.count(), *usage.Nodes[0].CPU*100, used(), full, readings(usage))
			if done() {
				return
			}
			require.True(t, time.Now().Before(deadline), "still waiting for %s", what)
			time.Sleep(time.Minute)
		}
	}
	wait("the node and the server to recover", func() bool {
		return slices.Equal(hook.about("Node CPU"), both) && slices.Equal(hook.about("Server CPU"), both) && len(hook.about("Storage")) == 1 &&
			len(hook.about("Node memory")) == 1
	})
	cleanupServer(t, a.app, a.c, sid)
	wait("the storage to recover", func() bool { return slices.Equal(hook.about("Storage"), both) })
	require.Equal(t, []string{"alert.triggered"}, hook.about("Node memory"), "it is still over its limit")

	require.Len(t, incidents, 4)
	require.Eventually(t, func() bool { return len(a.box.all()) >= 7 }, time.Minute, time.Second)
	mails := strings.Join(a.box.all(), "\n")
	for _, name := range []string{"Node CPU", "Node memory", "Storage", "Server CPU"} {
		require.Contains(t, mails, name)
	}
	hook.mu.Lock()
	defer hook.mu.Unlock()
	require.Empty(t, hook.bad, "messages with a wrong signature")
	require.Len(t, hook.got, 7)
	for _, m := range hook.got {
		t.Logf("%+v", m)
		switch m.Alert.Name {
		case "Storage":
			require.Equal(t, "storage", m.Resource.Type)
			require.Equal(t, disk, m.Resource.Target)
			require.Nil(t, m.Resource.ID)
		case "Server CPU":
			require.Equal(t, "server", m.Resource.Type)
			require.Equal(t, sid, *m.Resource.ID)
		default:
			require.Equal(t, "node", m.Resource.Type)
			require.Equal(t, node, m.Resource.Target)
			require.Nil(t, m.Resource.ID)
		}
		require.Positive(t, m.Value)
	}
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
