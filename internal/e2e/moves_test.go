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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/backups"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/networks"
	"github.com/nebla-cloud/nebla/internal/reconcile"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/internal/volumes"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
)

// The move tests need a cluster of two nodes, the datacenter firewall switched on, and root SSH to both:
//
//	E2E_NODE, E2E_PVE_SSH                  the node with the template, which servers are created on
//	E2E_MOVE_NODE, E2E_MOVE_SSH            the node they move to
//	E2E_SSH_KEY                            an identity file for both; optional
//	E2E_SHARED_STORAGE                     storage with images content that both nodes share; only for TestMoveShared and TestEmptyNode
//	E2E_SDN_ZONE, E2E_VNET_PREFIX          a VXLAN zone and its VNets, for the connection over a private network
//	E2E_MOVE_NET                           that network's range, a /24
//	E2E_MOVE_OTHER_CPU                     1 when the two nodes have different CPU models; only for TestMoveOtherCPU
//	E2E_VZDUMP_STORAGE                     storage for a backup, "local" when unset
//
// Probes run on E2E_NODE, which gets E2E_GATEWAY on E2E_BRIDGE for as long as a test runs. The ISO storage has to be local
// to each node, and the image needs Python.
const (
	movePort    = 7000 // answers, and the firewall lets it through
	blockedPort = 7001 // answers, but the firewall blocks it
	moveNS      = "nbe2e"
	moveProbe   = "/run/nebla-e2e-probe.py"
	// moveSlow is a bandwidth limit in KiB/s that makes the copy of a 5 GB disk take about a minute.
	moveSlow = 80 << 10
)

// probeScript holds or tries connections from a node until its stdin closes, then prints what it saw as JSON.
const probeScript = `
import json, socket, sys, threading, time
mode, ip, ports = sys.argv[1], sys.argv[2], [int(p) for p in sys.argv[3:]]
done = threading.Event()
def hold():
    s = socket.create_connection((ip, ports[0]), 10)
    s.settimeout(20)
    out = {"sent": 0, "got": 0, "gap": 0.0, "error": "", "alive": False}
    def read():
        last = time.time()
        try:
            while True:
                b = s.recv(4096)
                if not b:
                    raise OSError("closed")
                now = time.time()
                out["gap"], last = max(out["gap"], now - last), now
                out["got"] += len(b)
        except OSError as e:
            if not out["alive"]:
                out["error"] = out["error"] or str(e)
    threading.Thread(target=read, daemon=True).start()
    print("ready", flush=True)
    try:
        while not done.wait(0.05):
            s.sendall(b"x")
            out["sent"] += 1
        end = time.time() + 15
        while out["got"] < out["sent"] and time.time() < end:
            time.sleep(0.05)
    except OSError as e:
        out["error"] = str(e)
    out["alive"] = not out["error"] and out["got"] == out["sent"]
    return out
def knock():
    # A refused connection counts as well: the packet got through.
    t0, hits, tries = time.time(), {p: [] for p in ports}, [0]
    def one(p):
        at = time.time()
        s = socket.socket()
        s.settimeout(0.4)
        try:
            s.connect((ip, p))
            hits[p].append(at)
        except ConnectionRefusedError:
            hits[p].append(at)
        except OSError:
            pass
        finally:
            s.close()
    print("ready", flush=True)
    while not done.wait(0.1):
        for p in ports:
            threading.Thread(target=one, args=(p,), daemon=True).start()
        tries[0] += 1
    time.sleep(0.5)
    return {"tries": tries[0], "secs": time.time() - t0, "start": t0, "hits": {str(p): sorted(h) for p, h in hits.items()}}
def wait():
    sys.stdin.read()
    done.set()
threading.Thread(target=wait, daemon=True).start()
print(json.dumps({"hold": hold, "knock": knock}[mode]()), flush=True)
`

// moveUserData answers on both ports and counts first boots.
var moveUserData = fmt.Sprintf(`#cloud-config
write_files:
  - path: /usr/local/bin/e2e-echo.py
    content: |
      import socketserver
      class Echo(socketserver.BaseRequestHandler):
          def handle(self):
              while b := self.request.recv(4096):
                  self.request.sendall(b)
      class Server(socketserver.ThreadingTCPServer):
          allow_reuse_address = daemon_threads = True
      import threading
      threading.Thread(target=Server(("", %d), Echo).serve_forever).start()
      Server(("", %d), Echo).serve_forever()
  - path: /etc/systemd/system/e2e-echo.service
    content: |
      [Service]
      ExecStart=/usr/bin/python3 /usr/local/bin/e2e-echo.py
      Restart=always
      [Install]
      WantedBy=multi-user.target
runcmd:
  - "date >> /var/log/e2e-first-boots"
  - [systemctl, daemon-reload]
  - [systemctl, enable, --now, e2e-echo.service]
`, blockedPort, movePort)

// moveNode is one node of the cluster, with a root shell.
type moveNode struct {
	name, dest string
	key        string
}

func (n moveNode) ssh(ctx context.Context, cmd string) *exec.Cmd {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=5"}
	if n.key != "" {
		args = append(args, "-i", n.key)
	}
	return exec.CommandContext(ctx, "ssh", append(args, n.dest, cmd)...)
}

// runIn runs cmd with stdin and returns its output, stderr included.
func (n moveNode) runIn(stdin, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := n.ssh(ctx, cmd)
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (n moveNode) must(t *testing.T, cmd string) string {
	t.Helper()
	out, err := n.runIn("", cmd)
	require.NoError(t, err, "%s on %s: %s", cmd, n.name, out)
	return out
}

// volumesOf lists the disks of vmid on the node's storage.
func (n moveNode) volumesOf(t *testing.T, storage string, vmid int) []string {
	t.Helper()
	return strings.Fields(n.must(t, fmt.Sprintf("pvesm list %s --vmid %d | awk 'NR>1 {print $1}'", storage, vmid)))
}

func (n moveNode) hasISO(t *testing.T, volid string) bool {
	t.Helper()
	storage, _, _ := strings.Cut(volid, ":")
	return slices.Contains(strings.Fields(n.must(t, "pvesm list "+storage+" --content iso | awk 'NR>1 {print $1}'")), volid)
}

type moveEnv struct {
	env
	from, to moveNode
	member   *testutil.Client
	register func(*river.Workers)
	deps     *httpapi.Deps
	nets     bool
	rec      *reconcile.Reconciler
}

func newMoveEnv(t *testing.T) *moveEnv {
	tg := loadTarget(t)
	name, dest := os.Getenv("E2E_MOVE_NODE"), os.Getenv("E2E_MOVE_SSH")
	if name == "" || dest == "" {
		t.Skip("E2E_MOVE_NODE or E2E_MOVE_SSH is unset; skipping the move tests")
	}
	e := &moveEnv{to: moveNode{name: name, dest: dest, key: os.Getenv("E2E_SSH_KEY")}}
	e.from = moveNode{name: tg.node, dest: newPVEShell(t, tg).dest, key: e.to.key}

	// The probes' own address, and the script.
	bits := tg.cidr[strings.Index(tg.cidr, "/"):]
	e.from.must(t, fmt.Sprintf("ip addr add %s%s dev %s", tg.gateway, bits, tg.bridge))
	t.Cleanup(func() {
		if out, err := e.from.runIn("", fmt.Sprintf("rm -f %s; ip addr del %s%s dev %s", moveProbe, tg.gateway, bits, tg.bridge)); err != nil {
			t.Errorf("cleanup: %v: %s", err, out)
		}
	})
	out, err := e.from.runIn(probeScript, "cat > "+moveProbe)
	require.NoError(t, err, out)

	e.env = newEnv(t, func(_ *river.Workers, d *httpapi.Deps) { e.deps = d })
	e.register = func(w *river.Workers) {
		d := e.deps
		servers.RegisterWorkers(w, servers.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: e.log,
			PollInterval: time.Second, Jobs: func() *jobs.Jobs { return d.Jobs }})
		volumes.RegisterWorkers(w, volumes.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: e.log})
		backups.RegisterWorkers(w, backups.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: e.log,
			Jobs: func() *jobs.Jobs { return d.Jobs }})
	}
	// Registered before any server, so that a restarted panel still deletes them.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := e.app.Jobs.Stop(ctx); err != nil {
			t.Errorf("stop jobs: %v", err)
		}
	})
	call(t, e.app, e.admin, http.MethodPost, "/v1/admin/server_types",
		map[string]any{"name": "e2e-move", "cores": 1, "memory_mb": 512, "disk_gb": 5}, http.StatusCreated, nil)
	call(t, e.app, e.c, http.MethodPost, "/v1/ssh_keys", map[string]string{"name": "node",
		"public_key": e.from.must(t, "cat /root/.ssh/id_rsa.pub")}, http.StatusCreated, nil)

	const email = "e2e-member@example.com"
	e.app.CreateUser(email, false)
	member := e.app.Login(email)
	call(t, e.app, member, http.MethodPost, "/v1/invites/"+e.admin.Invite(e.proj, email, "member")+"/accept", map[string]any{}, http.StatusOK, nil)
	e.member = member.WithProject(e.proj)

	// The reconciler reads the datacenter's firewall switch and the private networks.
	nets := networks.New(networks.Options{SQL: e.app.SQL, Ent: e.app.Ent, Catalog: e.app.Catalog, Jobs: e.app.Jobs, Logger: e.log})
	e.rec = reconcile.New(reconcile.Options{SQL: e.app.SQL, Ent: e.app.Ent, Catalog: e.app.Catalog, Jobs: e.app.Jobs, Logger: e.log,
		NetworkPool: nets.Reconcile})
	if zone := os.Getenv("E2E_SDN_ZONE"); zone != "" {
		call(t, e.app, e.admin, http.MethodPut, fmt.Sprintf("/v1/admin/locations/%d", e.loc), map[string]any{
			"name": "e2e", "disk_storage": e.tg.diskStorage, "iso_storage": e.tg.isoStorage,
			"pve": map[string]any{"url": tg.url, "token_id": tg.tokenID, "token_secret": tg.secret,
				"ca_fingerprint": tg.fingerprint, "insecure_tls": tg.insecure && tg.fingerprint == ""},
			"sdn_zone": zone, "vnet_prefix": envOr("E2E_VNET_PREFIX", "nb")}, http.StatusOK, nil)
		e.nets = true
	}
	require.NoError(t, e.rec.Run(context.Background(), e.loc))
	return e
}

// restartPanel stops the job client and starts a new one on the same database.
func (e *moveEnv) restartPanel(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, e.app.Jobs.Stop(ctx))
	time.Sleep(3 * time.Second)
	w := river.NewWorkers()
	e.register(w)
	j, err := jobs.New(e.app.Pool, e.app.SQL, w, jobs.WithPollInterval(20*time.Millisecond))
	require.NoError(t, err)
	require.NoError(t, j.Start(context.Background()))
	e.app.Jobs = j
}

type moveServer struct {
	id        int64
	vmid      int
	ip        string
	privateIP string
	instance  string
	created   int64 // the action
}

// create builds a server on the first node and waits until its guest is up. network is "" for none.
func (e *moveEnv) create(t *testing.T, network string) *moveServer {
	t.Helper()
	s := e.order(t, network)
	e.ready(t, s, network)
	return s
}

// order starts building a server; ready waits for it.
func (e *moveEnv) order(t *testing.T, network string) *moveServer {
	t.Helper()
	body := map[string]any{"name": fmt.Sprintf("nebla-move-%d", time.Now().UnixMilli()), "server_type": "e2e-move", "image": "e2e-debian",
		"location": "e2e", "ssh_keys": []string{"node"}, "user_data": moveUserData, "public_net": e.pubNet}
	if network != "" {
		body["networks"] = []map[string]string{{"network": network}}
	}
	var made struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/servers", body, http.StatusCreated, &made)
	s := &moveServer{id: made.Server.ID, created: made.Action.ID}
	t.Cleanup(func() {
		cleanupServer(t, e.app, e.c, s.id)
		if left := taggedVMs(t, e.pc, s.id); len(left) > 0 {
			t.Errorf("VMs left on the target: %+v", left)
		}
	})
	return s
}

func (e *moveEnv) ready(t *testing.T, s *moveServer, network string) {
	t.Helper()
	waitAction(t, e.app, e.c, s.created)
	waitStatus(t, e.app, e.c, s.id, "running")
	vms := taggedVMs(t, e.pc, s.id)
	require.Len(t, vms, 1)
	require.Equal(t, e.from.name, vms[0].Node)
	s.vmid = vms[0].VMID
	var got serverNets
	call(t, e.app, e.c, http.MethodGet, fmt.Sprintf("/v1/servers/%d", s.id), nil, http.StatusOK, &got)
	require.NotNil(t, got.PublicNet.IPv4)
	s.ip = got.PublicNet.IPv4.IP
	if network != "" {
		require.Len(t, got.PrivateNet, 1)
		s.privateIP = got.PrivateNet[0].IP
	}
	e.waitGuest(t, s)
	s.instance = e.guest(t, s, "cat /var/lib/cloud/data/instance-id")
	require.Equal(t, "1", e.guest(t, s, "wc -l < /var/log/e2e-first-boots"))
}

func (e *moveEnv) tryGuest(s *moveServer, cmd string) (string, error) {
	return e.from.runIn(cmd, "ssh -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR "+
		"-o ConnectTimeout=3 debian@"+s.ip+" 'bash -s'")
}

func (e *moveEnv) guest(t *testing.T, s *moveServer, cmd string) string {
	t.Helper()
	out, err := e.tryGuest(s, cmd)
	require.NoError(t, err, "%s in the guest: %s", cmd, out)
	return out
}

func (e *moveEnv) waitGuest(t *testing.T, s *moveServer) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := e.tryGuest(s, "cloud-init status --wait > /dev/null; systemctl is-active e2e-echo")
		return err == nil
	}, 4*time.Minute, time.Second, "the guest never came up")
}

// probe runs in the background until its stdin closes.
type probe struct {
	in     io.WriteCloser
	out    *json.Decoder
	cancel context.CancelFunc
	cmd    *exec.Cmd
}

func (e *moveEnv) probe(t *testing.T, prefix, mode, ip string, ports ...int) *probe {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	line := prefix + " python3 " + moveProbe + " " + mode + " " + ip
	for _, p := range ports {
		line += " " + strconv.Itoa(p)
	}
	cmd := e.from.ssh(ctx, line)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	ready := make([]byte, len("ready\n"))
	_, err = io.ReadFull(out, ready)
	require.NoError(t, err, "%s: %s", line, &stderr)
	return &probe{in: in, out: json.NewDecoder(out), cancel: cancel, cmd: cmd}
}

func (p *probe) end(t *testing.T, out any) {
	t.Helper()
	require.NoError(t, p.in.Close())
	require.NoError(t, p.out.Decode(out))
	_ = p.cmd.Wait()
	p.cancel()
}

type held struct {
	Sent  int     `json:"sent"`
	Got   int     `json:"got"`
	Gap   float64 `json:"gap"`
	Error string  `json:"error"`
	Alive bool    `json:"alive"`
}

type knocked struct {
	Tries int                  `json:"tries"`
	Secs  float64              `json:"secs"`
	Hits  map[string][]float64 `json:"hits"`
}

// spread describes when a port answered.
func (k knocked) spread(port int) string {
	h := k.Hits[strconv.Itoa(port)]
	if len(h) == 0 {
		return "never"
	}
	return fmt.Sprintf("%d of %d tries, over %.1f s", len(h), k.Tries, h[len(h)-1]-h[0])
}

// move starts a move and returns its action's id.
func (e *moveEnv) move(t *testing.T, s *moveServer, to moveNode, running string) int64 {
	t.Helper()
	body := map[string]any{"node": to.name}
	if running != "" {
		body["running"] = running
	}
	var out struct {
		Action struct {
			ID int64 `json:"id"`
		} `json:"action"`
	}
	call(t, e.app, e.admin, http.MethodPost, fmt.Sprintf("/v1/admin/servers/%d/move", s.id), body, http.StatusCreated, &out)
	return out.Action.ID
}

func (e *moveEnv) moveRow(t *testing.T, action int64) *ent.ServerMove {
	t.Helper()
	m, err := e.app.Ent.ServerMove.Query().Where(servermove.ActionID(action)).Only(context.Background())
	require.NoError(t, err)
	return m
}

// waitMove waits until the action ends, whatever its result.
func (e *moveEnv) waitMove(t *testing.T, id int64) action {
	t.Helper()
	for deadline := time.Now().Add(actionTimeout); ; time.Sleep(time.Second) {
		var a action
		call(t, e.app, e.c, http.MethodGet, fmt.Sprintf("/v1/actions/%d", id), nil, http.StatusOK, &a)
		if a.Status != "running" {
			m := e.moveRow(t, id)
			t.Logf("move %s -> %s (%s) ended as %s after %s: %+v note %q", m.Source, m.Target, m.Mode, a.Status,
				m.FinishedAt.Sub(m.CreatedAt).Round(time.Second), a.Error, m.Note)
			return a
		}
		require.True(t, time.Now().Before(deadline), "the move still runs: %+v", e.moveRow(t, id))
	}
}

// waitCopy waits until the move's task has copied part of the disk, and returns the task.
func (e *moveEnv) waitCopy(t *testing.T, id int64, source moveNode) string {
	t.Helper()
	upid := ""
	require.Eventually(t, func() bool {
		if u := e.moveRow(t, id).Upid; u != nil {
			upid = *u
		}
		return upid != "" && strings.Contains(source.must(t, "pvesh get /nodes/"+source.name+"/tasks/"+upid+"/log --limit 2000 --output-format json"), "%)")
	}, time.Minute, 2*time.Second, "the copy never began")
	time.Sleep(5 * time.Second)
	return upid
}

// slowCopies limits what a migration may use until the test ends.
func (e *moveEnv) slowCopies(t *testing.T) (undo func()) {
	t.Helper()
	var opts map[string]any
	require.NoError(t, json.Unmarshal([]byte(e.from.must(t, "pvesh get /cluster/options --output-format json")), &opts))
	require.NotContains(t, opts, "bwlimit", "the cluster already has a bandwidth limit, which this test would replace")
	e.from.must(t, fmt.Sprintf("pvesh set /cluster/options --bwlimit migration=%d", moveSlow))
	var gone atomic.Bool
	undo = func() {
		if gone.CompareAndSwap(false, true) {
			if out, err := e.from.runIn("", "pvesh set /cluster/options --delete bwlimit"); err != nil {
				t.Errorf("remove the bandwidth limit: %v: %s", err, out)
			}
		}
	}
	t.Cleanup(undo)
	return undo
}

// checkAt checks that s is on node here, as Nebla and Proxmox see it, and that nothing of it is on there.
func (e *moveEnv) checkAt(t *testing.T, s *moveServer, here, there moveNode, status string) {
	t.Helper()
	ctx := context.Background()
	vms := taggedVMs(t, e.pc, s.id)
	require.Len(t, vms, 1)
	require.Equal(t, here.name, vms[0].Node)
	row, err := e.app.Ent.Server.Get(ctx, s.id)
	require.NoError(t, err)
	require.Equal(t, here.name, row.Node)
	require.Equal(t, status, string(row.Status))
	cfg, err := e.pc.CurrentConfig(ctx, here.name, s.vmid)
	require.NoError(t, err)
	require.Empty(t, cfg["lock"])

	require.NotNil(t, row.IsoVolid)
	iso, _, _ := strings.Cut(cfg["ide2"], ",")
	require.Equal(t, *row.IsoVolid, iso, "the ISO in Nebla's data and in the drive")
	require.True(t, here.hasISO(t, iso), "%s isn't on %s", iso, here.name)
	require.False(t, there.hasISO(t, iso), "%s is still on %s", iso, there.name)
	moves, err := e.app.Ent.ServerMove.Query().Where(servermove.ServerID(s.id), servermove.Or(servermove.IsoPending(true), servermove.FinishedAtIsNil())).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, moves, "moves that are open or owe an ISO")

	disk, _, _ := strings.Cut(cfg["scsi0"], ",")
	storage, _, _ := strings.Cut(disk, ":")
	require.Equal(t, e.tg.diskStorage, storage)
	require.Contains(t, here.volumesOf(t, storage, s.vmid), disk)
	t.Logf("on %s: disk %s, iso %s, status %s", here.name, disk, iso, status)
}

// checkGuest checks that the guest is the one that was created.
func (e *moveEnv) checkGuest(t *testing.T, s *moveServer) {
	t.Helper()
	require.Equal(t, s.instance, e.guest(t, s, "cat /var/lib/cloud/data/instance-id"))
	require.Equal(t, "1", e.guest(t, s, "wc -l < /var/log/e2e-first-boots"), "first boots")
}

// checkHidden checks that a member sees neither nodes nor storage, whatever became of the move.
func (e *moveEnv) checkHidden(t *testing.T, s *moveServer, action int64) {
	t.Helper()
	for c, paths := range map[*testutil.Client][]string{
		e.member: {fmt.Sprintf("/v1/actions/%d", action), fmt.Sprintf("/v1/servers/%d", s.id), fmt.Sprintf("/v1/servers/%d/actions", s.id),
			"/v1/servers", "/v1/actions"},
		// The project's log needs an owner's session, and shows what an owner sees.
		e.admin: {fmt.Sprintf("/v1/projects/%d/audit_log", e.proj)},
	} {
		for _, p := range paths {
			res := c.Send(http.MethodGet, p, nil)
			b := e.app.Body(res)
			require.Equal(t, http.StatusOK, res.StatusCode, "%s: %s", p, b)
			for _, secret := range []string{e.from.name, e.to.name, e.tg.diskStorage, e.tg.isoStorage + ":", "UPID", "qm unlock"} {
				require.NotContains(t, b, secret, "%s", p)
			}
			t.Logf("%s names no node or storage (%d bytes)", p, len(b))
		}
	}
	var a json.RawMessage
	call(t, e.app, e.member, http.MethodGet, fmt.Sprintf("/v1/actions/%d", action), nil, http.StatusOK, &a)
	t.Logf("a member sees: %s", a)
}

func (e *moveEnv) power(t *testing.T, s *moveServer, what, want string) {
	t.Helper()
	var a actionBody
	call(t, e.app, e.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/%s", s.id, what), nil, http.StatusCreated, &a)
	waitAction(t, e.app, e.c, a.Action.ID)
	waitStatus(t, e.app, e.c, s.id, want)
}

// migrations counts the VM's migration tasks on both nodes.
func (e *moveEnv) migrations(t *testing.T, s *moveServer) int {
	t.Helper()
	n := 0
	for _, node := range []moveNode{e.from, e.to} {
		var tasks []struct {
			UPID string `json:"upid"`
		}
		out := node.must(t, fmt.Sprintf("pvesh get /nodes/%s/tasks --vmid %d --typefilter qmigrate --source all --output-format json", node.name, s.vmid))
		require.NoError(t, json.Unmarshal([]byte(out), &tasks))
		n += len(tasks)
	}
	return n
}

// privateNetwork makes a network and gives the first node an address on it, in a namespace of its own.
func (e *moveEnv) privateNetwork(t *testing.T) string {
	t.Helper()
	if !e.nets {
		return ""
	}
	cidr := os.Getenv("E2E_MOVE_NET")
	require.NotEmpty(t, cidr, "E2E_MOVE_NET is required with E2E_SDN_ZONE")
	var out struct {
		Network struct {
			ID int64 `json:"id"`
		} `json:"network"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/networks", map[string]any{"name": "move", "location": "e2e", "ip_range": cidr},
		http.StatusCreated, &out)
	return "move"
}

func (e *moveEnv) joinNetwork(t *testing.T, s *moveServer) {
	t.Helper()
	cfg, err := e.pc.CurrentConfig(context.Background(), e.from.name, s.vmid)
	require.NoError(t, err)
	_, rest, ok := strings.Cut(cfg["net1"], "bridge=")
	require.True(t, ok, "net1 is %q", cfg["net1"])
	vnet, _, _ := strings.Cut(rest, ",")
	// The highest address, far from the ones Nebla gives out first.
	host := s.privateIP[:strings.LastIndex(s.privateIP, ".")] + ".254/24"
	t.Cleanup(func() {
		if out, err := e.from.runIn("", "ip netns del "+moveNS); err != nil {
			t.Errorf("cleanup: %v: %s", err, out)
		}
	})
	e.from.must(t, fmt.Sprintf("set -e; ip netns add %[1]s; ip link add %[1]s0 type veth peer name %[1]s1 netns %[1]s; "+
		"ip link set %[1]s0 mtu 1450 master %[2]s up; ip -n %[1]s link set %[1]s1 mtu 1450 up; ip -n %[1]s addr add %[3]s dev %[1]s1",
		moveNS, vnet, host))
}

// TestMoveLive moves a running server with its disk on local storage there and back.
func TestMoveLive(t *testing.T) {
	e := newMoveEnv(t)
	network := e.privateNetwork(t)
	s := e.create(t, network)
	probes := map[string]*probe{"primary": e.probe(t, "", "hold", s.ip, movePort)}
	if network != "" {
		e.joinNetwork(t, s)
		probes["private"] = e.probe(t, "ip netns exec "+moveNS, "hold", s.privateIP, movePort)
	}
	boot := e.guest(t, s, "cat /proc/sys/kernel/random/boot_id")

	// The disk's name is taken on the target, so it gets another one.
	stray := fmt.Sprintf("vm-%d-disk-0", s.vmid)
	e.to.must(t, fmt.Sprintf("pvesm alloc %s %d %s 4M", e.tg.diskStorage, s.vmid, stray))
	free := func() { e.to.must(t, fmt.Sprintf("pvesm free %s:%s", e.tg.diskStorage, stray)) }
	freed := false
	t.Cleanup(func() {
		if !freed {
			free()
		}
	})
	id := e.move(t, s, e.to, "")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	e.checkAt(t, s, e.to, e.from, "running")
	require.Empty(t, e.from.volumesOf(t, e.tg.diskStorage, s.vmid), "disks left on the source")
	require.Len(t, e.to.volumesOf(t, e.tg.diskStorage, s.vmid), 2, "the disk and the stray one")
	free()
	freed = true
	e.checkGuest(t, s)
	e.checkHidden(t, s, id)

	id = e.move(t, s, e.from, "")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	e.checkAt(t, s, e.from, e.to, "running")
	require.Empty(t, e.to.volumesOf(t, e.tg.diskStorage, s.vmid), "disks left on the source")
	for name, p := range probes {
		var h held
		p.end(t, &h)
		t.Logf("connection on the %s network over two moves: longest silence %.2f s, %d of %d bytes came back", name, h.Gap, h.Got, h.Sent)
		require.True(t, h.Alive, "the connection on the %s network broke: %+v", name, h)
	}
	require.Equal(t, boot, e.guest(t, s, "cat /proc/sys/kernel/random/boot_id"), "the guest restarted")

	// Another boot reads the ISO that was written again.
	e.power(t, s, "shutdown", "off")
	e.power(t, s, "poweron", "running")
	e.waitGuest(t, s)
	require.NotEqual(t, boot, e.guest(t, s, "cat /proc/sys/kernel/random/boot_id"))
	e.checkGuest(t, s)
}

// TestMoveShared moves a running server whose disk and volume are on shared storage.
func TestMoveShared(t *testing.T) {
	shared := os.Getenv("E2E_SHARED_STORAGE")
	if shared == "" {
		t.Skip("E2E_SHARED_STORAGE is unset")
	}
	t.Setenv("E2E_DISK_STORAGE", shared)
	e := newMoveEnv(t)
	s := e.create(t, "")
	var vc struct {
		Volume volumeOut `json:"volume"`
		Action action    `json:"action"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/volumes", map[string]any{"name": "e2e-move", "size": 10, "location": "e2e",
		"server": fmt.Sprint(s.id)}, http.StatusCreated, &vc)
	t.Cleanup(func() { cleanupVolume(t, e.app, e.c, vc.Volume.ID) })
	waitAction(t, e.app, e.c, vc.Action.ID)
	dev := fmt.Sprintf("/dev/disk/by-id/virtio-nb-vol-%d", vc.Volume.ID)
	e.guest(t, s, fmt.Sprintf("for i in $(seq 20); do [ -e %[1]s ] && break; sleep 1; done; echo before | sudo dd of=%[1]s conv=fsync status=none", dev))
	disks := e.from.volumesOf(t, shared, s.vmid)
	p := e.probe(t, "", "hold", s.ip, movePort)

	id := e.move(t, s, e.to, "")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	e.checkAt(t, s, e.to, e.from, "running")
	require.Equal(t, disks, e.to.volumesOf(t, shared, s.vmid), "the disk stays where it is")
	require.Empty(t, e.moveRow(t, id).DiskStorage)
	v, err := e.app.Ent.Volume.Get(context.Background(), vc.Volume.ID)
	require.NoError(t, err)
	cfg, err := e.pc.CurrentConfig(context.Background(), e.to.name, s.vmid)
	require.NoError(t, err)
	key := volumeKey(t, e.pc, s.id, vc.Volume.ID)
	require.NotEmpty(t, key, "the volume is no longer attached")
	require.True(t, strings.HasPrefix(cfg[key], v.Volid+","), "Nebla has %s, Proxmox %s", v.Volid, cfg[key])
	require.Equal(t, "attached", getVolume(t, e.app, e.c, vc.Volume.ID).Status)
	require.Equal(t, "before", e.guest(t, s, fmt.Sprintf("sudo head -n 1 %[1]s; echo after | sudo dd of=%[1]s oflag=direct conv=sync status=none", dev)))
	e.checkGuest(t, s)
	var h held
	p.end(t, &h)
	t.Logf("longest silence %.2f s", h.Gap)
	require.True(t, h.Alive, "%+v", h)
}

// TestMoveOff moves a server that is off. It stays off until it is started.
func TestMoveOff(t *testing.T) {
	e := newMoveEnv(t)
	s := e.create(t, "")
	e.power(t, s, "shutdown", "off")
	id := e.move(t, s, e.to, "")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	time.Sleep(15 * time.Second)
	e.checkAt(t, s, e.to, e.from, "off")
	vms := taggedVMs(t, e.pc, s.id)
	require.Equal(t, "stopped", vms[0].Status)
	require.Empty(t, e.from.volumesOf(t, e.tg.diskStorage, s.vmid), "disks left on the source")
	e.power(t, s, "poweron", "running")
	e.waitGuest(t, s)
	e.checkGuest(t, s)
}

// TestMoveOtherCPU needs nodes with different CPU models: a running server of type host then has to restart, both ways.
func TestMoveOtherCPU(t *testing.T) {
	if os.Getenv("E2E_MOVE_OTHER_CPU") != "1" {
		t.Skip("E2E_MOVE_OTHER_CPU isn't 1; the nodes may have the same CPU")
	}
	e := newMoveEnv(t)
	s := e.create(t, "")
	e.power(t, s, "shutdown", "off")
	e.from.must(t, fmt.Sprintf("qm set %d --cpu host", s.vmid))
	e.power(t, s, "poweron", "running")
	e.waitGuest(t, s)
	path := fmt.Sprintf("/v1/admin/servers/%d/move", s.id)
	for _, to := range []moveNode{e.to, e.from} {
		var check struct {
			How           string `json:"how"`
			Node          string `json:"node"`
			RestartReason string `json:"restart_reason"`
		}
		call(t, e.app, e.admin, http.MethodGet, path, nil, http.StatusOK, &check)
		t.Logf("to %s: %+v", to.name, check)
		require.Equal(t, "restart", check.How)
		require.Equal(t, to.name, check.Node)
		require.NotEmpty(t, check.RestartReason)
		for _, body := range []map[string]any{{}, {"running": "live"}} {
			var refused struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			call(t, e.app, e.admin, http.MethodPost, path, body, http.StatusConflict, &refused)
			require.Equal(t, "move_choice_needed", refused.Error.Code)
		}
		require.Equal(t, "success", e.waitMove(t, e.move(t, s, to, "restart")).Status)
		other := e.from
		if to.name == e.from.name {
			other = e.to
		}
		e.checkAt(t, s, to, other, "running")
		if to.name == e.to.name {
			t.Logf("guest CPU there: %s", to.must(t, fmt.Sprintf("qm config %d | grep ^cpu", s.vmid)))
		}
		e.waitGuest(t, s)
		e.checkGuest(t, s)
	}
}

// firewall applies a firewall that lets in SSH and movePort only, and waits until Proxmox enforces it.
func (e *moveEnv) firewall(t *testing.T, s *moveServer) {
	t.Helper()
	allow := func(port int) map[string]any {
		return map[string]any{"direction": "in", "protocol": "tcp", "port": strconv.Itoa(port), "source_ips": []string{"0.0.0.0/0"}}
	}
	var made struct {
		Firewall struct {
			ID int64 `json:"id"`
		} `json:"firewall"`
		Actions []action `json:"actions"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/firewalls", map[string]any{"name": "move", "rules": []any{allow(22), allow(movePort)},
		"apply_to": []any{map[string]any{"type": "server", "server": map[string]any{"id": s.id}}}}, http.StatusCreated, &made)
	waitActions(t, e.app, e.c, made.Actions)
	time.Sleep(servers.FirewallSettle)
	p := e.probe(t, "", "knock", s.ip, blockedPort, movePort)
	time.Sleep(3 * time.Second)
	var k knocked
	p.end(t, &k)
	require.Empty(t, k.Hits[strconv.Itoa(blockedPort)], "the firewall doesn't block yet")
	require.NotEmpty(t, k.Hits[strconv.Itoa(movePort)], "the open port doesn't answer")
}

// TestMoveFirewall moves a server with a firewall, first with a restart, then while it runs.
func TestMoveFirewall(t *testing.T) {
	e := newMoveEnv(t)
	s := e.create(t, "")
	e.firewall(t, s)
	var refused struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	call(t, e.app, e.admin, http.MethodPost, fmt.Sprintf("/v1/admin/servers/%d/move", s.id), map[string]any{"node": e.to.name},
		http.StatusConflict, &refused)
	require.Equal(t, "move_choice_needed", refused.Error.Code)

	p := e.probe(t, "", "knock", s.ip, blockedPort, movePort)
	id := e.move(t, s, e.to, "restart")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	time.Sleep(30 * time.Second)
	var k knocked
	p.end(t, &k)
	t.Logf("restart move: blocked port answered %s; open port %s; %.0f s of probing", k.spread(blockedPort), k.spread(movePort), k.Secs)
	require.Empty(t, k.Hits[strconv.Itoa(blockedPort)], "a blocked port answered")
	open := k.Hits[strconv.Itoa(movePort)]
	require.NotEmpty(t, open)
	e.checkAt(t, s, e.to, e.from, "running")
	e.waitGuest(t, s)
	e.checkGuest(t, s)

	p = e.probe(t, "", "knock", s.ip, blockedPort, movePort)
	id = e.move(t, s, e.from, "live")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	time.Sleep(20 * time.Second)
	k = knocked{}
	p.end(t, &k)
	t.Logf("live move: blocked port answered %s; open port %s", k.spread(blockedPort), k.spread(movePort))
	e.checkAt(t, s, e.from, e.to, "running")
}

// TestMoveStoppedCopy stops a copy in Proxmox, then restarts the panel in the middle of the next one.
func TestMoveStoppedCopy(t *testing.T) {
	e := newMoveEnv(t)
	s := e.create(t, "")
	boot := e.guest(t, s, "cat /proc/sys/kernel/random/boot_id")
	e.slowCopies(t)

	id := e.move(t, s, e.to, "")
	upid := e.waitCopy(t, id, e.from)
	e.from.must(t, "pvesh delete /nodes/"+e.from.name+"/tasks/"+upid)
	a := e.waitMove(t, id)
	require.Equal(t, "error", a.Status)
	require.Equal(t, "move_failed", a.Error.Code)
	e.checkAt(t, s, e.from, e.to, "running")
	require.Empty(t, e.to.volumesOf(t, e.tg.diskStorage, s.vmid), "left on the target")
	require.NotContains(t, e.to.must(t, "qm list; ps ax -o args"), fmt.Sprintf("-id %d ", s.vmid))
	e.checkGuest(t, s)
	e.checkHidden(t, s, id)

	before := e.migrations(t, s)
	id = e.move(t, s, e.to, "")
	upid = e.waitCopy(t, id, e.from)
	e.restartPanel(t)
	require.Equal(t, "running", string(must(e.app.Ent.Action.Get(context.Background(), id))(t).Status), "the move ended before the panel was back")
	require.Equal(t, "success", e.waitMove(t, id).Status)
	require.Equal(t, before+1, e.migrations(t, s), "migration tasks")
	require.Equal(t, upid, *e.moveRow(t, id).Upid)
	e.checkAt(t, s, e.to, e.from, "running")
	require.Equal(t, boot, e.guest(t, s, "cat /proc/sys/kernel/random/boot_id"), "the guest restarted")
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		require.NoError(t, err)
		return v
	}
}

// TestMoveKilledCopy kills the task of a copy, which leaves the VM locked in Proxmox.
func TestMoveKilledCopy(t *testing.T) {
	e := newMoveEnv(t)
	s := e.create(t, "")
	undo := e.slowCopies(t)
	advice := fmt.Sprintf("qm unlock %d", s.vmid)

	id := e.move(t, s, e.to, "")
	upid := e.waitCopy(t, id, e.from)
	require.NotContains(t, e.moveRow(t, id).Note, advice, "advice to unlock while the copy runs")
	pid, err := strconv.ParseInt(strings.Split(upid, ":")[2], 16, 64)
	require.NoError(t, err)
	// An admin's part: Nebla never unlocks a VM and never deletes the copy.
	byHand := func() {
		e.from.runIn("", advice)
		out, err := e.to.runIn("", fmt.Sprintf(`pid=$(cat /run/qemu-server/%[1]d.pid 2>/dev/null) && kill -9 $pid && sleep 2
rm -f /run/qemu-server/%[1]d.*
for v in $(pvesm list %[2]s --vmid %[1]d | awk 'NR>1 {print $1}'); do pvesm free $v; done`, s.vmid, e.tg.diskStorage))
		t.Logf("cleaned up on %s: %v %s", e.to.name, err, out)
	}
	cleaned := false
	t.Cleanup(func() {
		if !cleaned {
			byHand()
		}
	})
	killed := time.Now()
	e.from.must(t, fmt.Sprintf("kill -9 %d", pid))
	a := e.waitMove(t, id)
	t.Logf("the move ended %s after the kill", time.Since(killed).Round(time.Second))
	require.Equal(t, "error", a.Status)
	require.Equal(t, "move_failed", a.Error.Code)
	m := e.moveRow(t, id)
	require.Contains(t, m.Note, advice)
	require.Contains(t, m.Note, e.to.name, "the note names where the copy is")
	require.True(t, m.IsoPending)
	require.Equal(t, "running", serverStatus(t, e.app, e.c, s.id))
	t.Logf("left on %s: %v; QEMU: %s", e.to.name, e.to.volumesOf(t, e.tg.diskStorage, s.vmid),
		e.to.must(t, fmt.Sprintf("ps ax -o pid,args | grep -c '[-]id %d ' || true", s.vmid)))
	t.Logf("block jobs on %s: %s", e.from.name, e.from.must(t, fmt.Sprintf("echo 'info block-jobs' | qm monitor %d", s.vmid)))
	e.checkGuest(t, s)
	e.checkHidden(t, s, id)
	undo()

	// Once it is unlocked, the reconciler puts the ISO back.
	cleaned = true
	byHand()
	require.NoError(t, e.rec.Run(context.Background(), e.loc))
	e.checkAt(t, s, e.from, e.to, "running")
	require.Empty(t, e.to.volumesOf(t, e.tg.diskStorage, s.vmid))
}

// TestMoveBackup starts a slow backup in Proxmox as soon as a restart move has shut the server down.
func TestMoveBackup(t *testing.T) {
	e := newMoveEnv(t)
	s := e.create(t, "")
	// Only a server with a firewall restarts by choice; any other moves live.
	e.firewall(t, s)
	storage := envOr("E2E_VZDUMP_STORAGE", "local")
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := e.from.runIn("", fmt.Sprintf(`pid=$(cat /run/qemu-server/%[1]d.pid); while kill -0 $pid 2>/dev/null; do sleep 0.05; done
date +%%T; vzdump %[1]d --storage %[2]s --bwlimit %[3]d --compress 0 2>&1; echo "exit $?"; date +%%T`, s.vmid, storage, moveSlow))
		done <- result{out, err}
	}()
	t.Cleanup(func() {
		e.from.runIn("", fmt.Sprintf("for v in $(pvesm list %s --vmid %d --content backup | awk 'NR>1 {print $1}'); do pvesm free $v; done", storage, s.vmid))
	})
	id := e.move(t, s, e.to, "restart")
	waited := map[string]bool{}
	for e.moveRow(t, id).FinishedAt == nil {
		if n := e.moveRow(t, id).Note; n != "" && !waited[n] {
			waited[n] = true
			t.Logf("note: %s", n)
		}
		time.Sleep(time.Second)
	}
	a := e.waitMove(t, id)
	r := <-done
	t.Logf("backup (%v):\n%s", r.err, r.out)
	require.Equal(t, "success", a.Status)
	require.Equal(t, servermove.ModeRestart, e.moveRow(t, id).Mode)
	e.waitGuest(t, s)
	e.checkAt(t, s, e.to, e.from, "running")
	e.checkGuest(t, s)
}

type emptyRun struct {
	Status   string  `json:"status"`
	Reason   string  `json:"reason"`
	Finished *string `json:"finished"`
	Items    []struct {
		ServerID int64  `json:"server_id"`
		State    string `json:"state"`
		Reason   string `json:"reason"`
		To       string `json:"to"`
	} `json:"items"`
}

// states lists the run's servers by state.
func (r emptyRun) states() map[string][]int64 {
	out := map[string][]int64{}
	for _, it := range r.Items {
		out[it.State] = append(out[it.State], it.ServerID)
	}
	return out
}

func (e *moveEnv) nodePath(t *testing.T, n moveNode) string {
	t.Helper()
	loc, err := e.app.Catalog.GetLocation(context.Background(), e.loc)
	require.NoError(t, err)
	for _, row := range loc.Nodes {
		if row.Name == n.name {
			return fmt.Sprintf("/v1/admin/locations/%d/nodes/%d", e.loc, row.ID)
		}
	}
	t.Fatalf("Nebla doesn't know node %s", n.name)
	return ""
}

func (e *moveEnv) enable(t *testing.T, n moveNode, on bool) {
	t.Helper()
	call(t, e.app, e.admin, http.MethodPut, e.nodePath(t, n), map[string]any{"enabled": on}, http.StatusOK, nil)
}

func (e *moveEnv) emptyRun(t *testing.T, n moveNode) emptyRun {
	t.Helper()
	var out struct {
		Run *emptyRun `json:"run"`
	}
	call(t, e.app, e.admin, http.MethodGet, e.nodePath(t, n)+"/empty/run", nil, http.StatusOK, &out)
	require.NotNil(t, out.Run)
	return *out.Run
}

// waitEmpty waits until the node's run ends.
func (e *moveEnv) waitEmpty(t *testing.T, n moveNode) emptyRun {
	t.Helper()
	began, last := time.Now(), ""
	for {
		r := e.emptyRun(t, n)
		if now := fmt.Sprintf("%s %q %+v", r.Status, r.Reason, r.Items); now != last {
			t.Logf("%4.0f s: %s", time.Since(began).Seconds(), now)
			last = now
		}
		if r.Finished != nil {
			return r
		}
		require.Less(t, time.Since(began), 15*time.Minute, "the run still goes on: %+v", r)
		time.Sleep(time.Second)
	}
}

// sync runs the reconciler every 30 seconds until the test ends, as the panel does. Free memory comes from it.
func (e *moveEnv) sync(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := e.rec.Run(ctx, e.loc); err != nil && ctx.Err() == nil {
				t.Logf("reconcile: %v", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(30 * time.Second):
			}
		}
	}()
}

// explain logs why s can't move now, with the numbers Nebla and Proxmox have.
func (e *moveEnv) explain(t *testing.T, s *moveServer) {
	t.Helper()
	var check json.RawMessage
	call(t, e.app, e.admin, http.MethodGet, fmt.Sprintf("/v1/admin/servers/%d/move", s.id), nil, http.StatusOK, &check)
	t.Logf("move check: %s", check)
	for _, n := range e.app.Ent.Node.Query().AllX(context.Background()) {
		t.Logf("%s: %d of %d MB used, synced %s ago", n.Name, n.Mem>>20, n.Maxmem>>20, time.Since(n.UpdatedAt).Round(time.Second))
	}
	for _, n := range []moveNode{e.from, e.to} {
		t.Logf("%s: %s", n.name, n.must(t, "free -m; pvesm status; pvesm list "+e.tg.diskStorage+"; lvs"))
	}
}

// openMove waits until the run copies the disk of a running server, and returns its move's action.
func (e *moveEnv) openMove(t *testing.T, source moveNode) (server, action int64) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		m, err := e.app.Ent.ServerMove.Query().Where(servermove.FinishedAtIsNil(), servermove.DiskStorageNEQ(""),
			servermove.ModeEQ(servermove.ModeLive)).Only(context.Background())
		if err == nil {
			server, action = m.ServerID, m.ActionID
			break
		}
		r := e.emptyRun(t, source)
		require.Nil(t, r.Finished, "the run ended first: %+v", r)
		require.True(t, time.Now().Before(deadline), "no running server with a local disk began to move: %+v", r)
	}
	e.waitCopy(t, action, source)
	return server, action
}

// TestEmptyNode empties a node while the panel restarts, then the other one, with a stop on the way.
func TestEmptyNode(t *testing.T) {
	shared := os.Getenv("E2E_SHARED_STORAGE")
	if shared == "" {
		t.Skip("E2E_SHARED_STORAGE is unset")
	}
	e := newMoveEnv(t)
	ctx := context.Background()
	storage := func(id string) {
		require.NoError(t, e.app.Ent.Location.UpdateOneID(e.loc).SetDiskStorage(id).Exec(ctx))
	}
	e.enable(t, e.to, false)
	local := e.tg.diskStorage
	storage(shared)
	onShared := e.order(t, "")
	waitAction(t, e.app, e.c, onShared.created)
	storage(local)
	live, off, walled, pinned := e.order(t, ""), e.order(t, ""), e.order(t, ""), e.order(t, "")
	for _, s := range []*moveServer{onShared, live, off, walled, pinned} {
		e.ready(t, s, "")
	}
	e.power(t, off, "shutdown", "off")
	e.firewall(t, walled)
	var vc struct {
		Volume volumeOut `json:"volume"`
		Action action    `json:"action"`
	}
	call(t, e.app, e.c, http.MethodPost, "/v1/volumes", map[string]any{"name": "e2e-pinned", "size": 10, "location": "e2e",
		"server": fmt.Sprint(pinned.id)}, http.StatusCreated, &vc)
	t.Cleanup(func() { cleanupVolume(t, e.app, e.c, vc.Volume.ID) })
	waitAction(t, e.app, e.c, vc.Action.ID)
	e.enable(t, e.to, true)
	require.NoError(t, e.rec.Run(ctx, e.loc))
	e.sync(t)

	bootID := "cat /proc/sys/kernel/random/boot_id"
	running := []*moveServer{live, onShared, walled, pinned}
	// Proxmox keeps the tasks of older VMs with the same number.
	tasks := map[int64]int{}
	for _, s := range []*moveServer{live, onShared, walled, off} {
		tasks[s.id] = e.migrations(t, s)
	}
	boots := map[int64]string{}
	for _, s := range running {
		boots[s.id] = e.guest(t, s, bootID)
	}
	check := func(here, there moveNode) {
		t.Helper()
		for _, s := range []*moveServer{live, off, walled} {
			status := "running"
			if s == off {
				status = "off"
			}
			e.checkAt(t, s, here, there, status)
			require.Empty(t, there.volumesOf(t, local, s.vmid), "disks left on %s", there.name)
		}
		e.tg.diskStorage = shared
		e.checkAt(t, onShared, here, there, "running")
		e.tg.diskStorage = local
		e.checkAt(t, pinned, e.from, e.to, "running")
	}

	var plan struct {
		Targets []string `json:"targets"`
		Reason  string   `json:"reason"`
		Servers []struct {
			ID       int64  `json:"id"`
			How      string `json:"how"`
			Firewall bool   `json:"firewall"`
			Reason   string `json:"reason"`
		} `json:"servers"`
	}
	call(t, e.app, e.admin, http.MethodGet, e.nodePath(t, e.from)+"/empty", nil, http.StatusOK, &plan)
	t.Logf("preview: %+v", plan)
	require.Empty(t, plan.Reason)
	require.Equal(t, []string{e.to.name}, plan.Targets)
	how := map[int64]string{}
	for _, s := range plan.Servers {
		how[s.ID] = s.How
		require.Equal(t, s.ID == walled.id, s.Firewall)
	}
	require.Equal(t, map[int64]string{live.id: "live", onShared.id: "live", walled.id: "live", off.id: "off", pinned.id: "blocked"}, how)
	require.Contains(t, plan.Servers[len(plan.Servers)-1].Reason, "e2e-pinned")
	var refused struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	call(t, e.app, e.admin, http.MethodPost, e.nodePath(t, e.from)+"/empty", map[string]any{}, http.StatusConflict, &refused)
	require.Equal(t, "move_choice_needed", refused.Error.Code)

	// There, with a restart of the panel in the middle of a copy.
	probes := []*probe{e.probe(t, "", "hold", live.ip, movePort), e.probe(t, "", "hold", onShared.ip, movePort)}
	fast := e.slowCopies(t)
	call(t, e.app, e.admin, http.MethodPost, e.nodePath(t, e.from)+"/empty", map[string]any{"firewall": "live"}, http.StatusCreated, nil)
	_, id := e.openMove(t, e.from)
	upid := *e.moveRow(t, id).Upid
	e.restartPanel(t)
	require.Nil(t, e.moveRow(t, id).FinishedAt, "the move ended before the panel was back")
	r := e.waitEmpty(t, e.from)
	require.Equal(t, "done", r.Status)
	require.ElementsMatch(t, []int64{live.id, onShared.id, walled.id, off.id}, r.states()["moved"])
	require.Equal(t, []int64{pinned.id}, r.states()["skipped"])
	require.Contains(t, r.Items[len(r.Items)-1].Reason, "e2e-pinned")
	require.Equal(t, upid, *e.moveRow(t, id).Upid)
	for _, s := range []*moveServer{live, onShared, walled, off} {
		require.Equal(t, tasks[s.id]+1, e.migrations(t, s), "migration tasks of server %d", s.id)
	}
	check(e.to, e.from)
	for _, p := range probes {
		var h held
		p.end(t, &h)
		t.Logf("longest silence %.2f s", h.Gap)
		require.True(t, h.Alive, "%+v", h)
	}
	for _, s := range running {
		require.Equal(t, boots[s.id], e.guest(t, s, bootID), "server %d restarted", s.id)
	}
	loc, err := e.app.Catalog.GetLocation(ctx, e.loc)
	require.NoError(t, err)
	for _, n := range loc.Nodes {
		require.Equal(t, n.Name == e.to.name, n.Enabled, "%s is switched on", n.Name)
	}

	// Back, and stopped during the first copy: that move ends, and no other starts.
	e.enable(t, e.from, true)
	require.NoError(t, e.rec.Run(ctx, e.loc))
	call(t, e.app, e.admin, http.MethodPost, e.nodePath(t, e.to)+"/empty", map[string]any{"firewall": "restart"}, http.StatusCreated, nil)
	first, _ := e.openMove(t, e.to)
	before := e.emptyRun(t, e.to).states()["moved"]
	call(t, e.app, e.admin, http.MethodPost, e.nodePath(t, e.to)+"/empty/stop", nil, http.StatusOK, nil)
	require.Equal(t, "stopping", e.emptyRun(t, e.to).Status)
	r = e.waitEmpty(t, e.to)
	require.Equal(t, "stopped", r.Status)
	require.ElementsMatch(t, append(before, first), r.states()["moved"])
	require.Empty(t, r.states()["moving"])

	// The rest, the one with a firewall by a restart.
	fast()
	call(t, e.app, e.admin, http.MethodPost, e.nodePath(t, e.to)+"/empty", map[string]any{"firewall": "restart"}, http.StatusCreated, nil)
	r = e.waitEmpty(t, e.to)
	require.Equal(t, "done", r.Status)
	if len(r.states()["skipped"]) > 0 {
		e.explain(t, walled)
	}
	require.Len(t, r.states()["moved"], 4-len(before)-1)
	require.Len(t, r.Items, 4-len(before)-1)
	check(e.from, e.to)
	require.Empty(t, e.to.must(t, "qm list | awk 'NR>1'"), "VMs left on the emptied node")
	for _, s := range running {
		e.waitGuest(t, s)
		e.checkGuest(t, s)
		if boot := e.guest(t, s, bootID); s == walled {
			require.NotEqual(t, boots[s.id], boot)
		} else {
			require.Equal(t, boots[s.id], boot, "server %d restarted", s.id)
		}
	}
}
