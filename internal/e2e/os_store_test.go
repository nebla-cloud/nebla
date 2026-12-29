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
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// The OS store tests read, besides the usual variables:
//
//	E2E_OS_KEYS  comma separated catalog keys for TestOSStoreLineup
//	E2E_OS_LIST  a list file to sign and serve to the panel; the built-in list when unset
//	E2E_PVE_SSH  root SSH to the node, which the guests are reached through
const (
	osType     = "e2e-os"
	osMemoryMB = 2048
	osCores    = 2
	osDiskGB   = 10
	// The node's own address may not answer DNS.
	osDNS = "1.1.1.1"
	// The node has no IPv6 on the guest bridge, so guests get a private range and only their setup is checked.
	osCIDR6    = "fd6e:6562:6c61::/64"
	osGateway6 = "fd6e:6562:6c61::1"
	osRange6   = "fd6e:6562:6c61::10-fd6e:6562:6c61::50"
	sshWait    = 5 * time.Minute
	cloudWait  = 8 * time.Minute
)

// guestUsers is each distribution's cloud-init default user, by the part of the key before the first dash.
var guestUsers = map[string]string{
	"debian": "debian", "ubuntu": "ubuntu", "rocky": "rocky", "alma": "almalinux", "fedora": "fedora",
	"centos": "cloud-user", "opensuse": "sles", "arch": "arch", "amazon": "ec2-user", "alpine": "alpine",
}

type osStore struct {
	tg       target
	app      *testutil.App
	admin    *testutil.Client
	c        *testutil.Client
	proj     int64
	pc       pve.Client
	sh       pveShell
	loc      int64
	signer   ssh.Signer
	oldVMs   map[int]bool
	oldFiles []string
}

// onlineList signs the file in E2E_OS_LIST with a new key and serves it.
func onlineList(t *testing.T, path string) (url string, key ed25519.PublicKey) {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err, "E2E_OS_LIST")
	var list map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &list))
	// A panel only takes a list newer than the built-in one.
	list["serial"] = json.RawMessage(strconv.FormatInt(time.Now().Unix(), 10))
	b, err = json.Marshal(list)
	require.NoError(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sig := osimages.Sign(priv, b)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/os.json":
			_, _ = w.Write(b)
		case "/os.json.sig":
			_, _ = io.WriteString(w, sig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/os.json", pub
}

func newOSStore(t *testing.T) osStore {
	t.Helper()
	tg := loadTarget(t)
	if strings.Contains(tg.cidr, ":") {
		t.Skip("the OS store e2e needs an IPv4 pool")
	}
	listURL, keys := testutil.NoListURL, []ed25519.PublicKey(nil)
	path := os.Getenv("E2E_OS_LIST")
	if path != "" {
		var key ed25519.PublicKey
		listURL, key = onlineList(t, path)
		keys = []ed25519.PublicKey{key}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	box, err := crypto.NewBox([]byte(testutil.SecretKey))
	require.NoError(t, err)
	workers := func(w *river.Workers, d *httpapi.Deps, _ *fake.Server) {
		servers.RegisterWorkers(w, servers.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log, Box: box,
			PollInterval: time.Second, Jobs: func() *jobs.Jobs { return d.Jobs }})
		snapshots.RegisterWorkers(w, snapshots.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus, Logger: log,
			PollInterval: time.Second})
	}
	app := testutil.NewAppWithWorkers(t, workers, func(d *httpapi.Deps) {
		d.Logger = log
		d.ProjectHooks, d.CatalogHooks = httpapi.ServerHooks(d.ProjectHooks, d.CatalogHooks)
		d.Catalog = catalog.New(d.SQL, d.Ent, catalog.Options{SecretKey: []byte(testutil.SecretKey), PollInterval: time.Second,
			Hooks: d.CatalogHooks})
		d.OSImages = osimages.New(osimages.Options{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Logger: log,
			ListURL: listURL, Keys: keys})
	})
	s := osStore{tg: tg, app: app, pc: pve.New(tg.conn()), sh: newPVEShell(t, tg), oldVMs: map[int]bool{}}
	for _, v := range templateVMs(t, s.pc, nil) {
		s.oldVMs[v.VMID] = true
	}
	s.oldFiles = s.importFiles(t)

	const email = "e2e-os@example.com"
	res := app.PostJSON("/v1/setup", map[string]string{"email": email, "password": testutil.Password, "name": "e2e"})
	require.Equal(t, http.StatusCreated, res.StatusCode, app.Body(res))
	res.Body.Close()
	s.admin = app.Login(email)

	var id struct {
		ID int64 `json:"id"`
	}
	call(t, app, s.admin, http.MethodPost, "/v1/admin/locations", map[string]any{
		"name": "e2e-os", "disk_storage": tg.diskStorage, "iso_storage": tg.isoStorage, "import_storage": tg.importStorage,
		"pve": map[string]any{"url": tg.url, "token_id": tg.tokenID, "token_secret": tg.secret,
			"ca_fingerprint": tg.fingerprint, "insecure_tls": tg.insecure && tg.fingerprint == ""},
	}, http.StatusCreated, &id)
	s.loc = id.ID
	call(t, app, s.admin, http.MethodPost, "/v1/admin/server_types",
		map[string]any{"name": osType, "cores": osCores, "memory_mb": osMemoryMB, "disk_gb": osDiskGB}, http.StatusCreated, nil)
	call(t, app, s.admin, http.MethodPost, "/v1/admin/ip_pools", map[string]any{"location_id": s.loc, "family": "ipv4",
		"bridge": tg.bridge, "cidr": tg.cidr, "gateway": tg.gateway, "dns": []string{osDNS},
		"range_start": tg.rangeStart, "range_end": tg.rangeEnd}, http.StatusCreated, nil)
	start6, end6, _ := strings.Cut(osRange6, "-")
	call(t, app, s.admin, http.MethodPost, "/v1/admin/ip_pools", map[string]any{"location_id": s.loc, "family": "ipv6",
		"bridge": tg.bridge, "cidr": osCIDR6, "gateway": osGateway6, "dns": []string{osDNS},
		"range_start": start6, "range_end": end6}, http.StatusCreated, nil)

	s.proj = s.admin.CreateProject("e2e")
	s.c = s.admin.WithProject(s.proj)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	s.signer, err = ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	sshPub, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	call(t, app, s.c, http.MethodPost, "/v1/ssh_keys",
		map[string]string{"name": "e2e", "public_key": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))},
		http.StatusCreated, nil)

	if path != "" {
		s.check(t)
		src := s.catalog(t).Source
		require.False(t, src.BuiltIn, "the served list is not in use: %q", src.Error)
	}
	return s
}

type osCatalog struct {
	Catalog []struct {
		Key       string `json:"key"`
		Locations []struct {
			LocationID      int64 `json:"location_id"`
			UpdateAvailable bool  `json:"update_available"`
		} `json:"locations"`
	} `json:"catalog"`
	Source struct {
		BuiltIn  bool   `json:"built_in"`
		Checking bool   `json:"checking"`
		Error    string `json:"error"`
	} `json:"source"`
}

func (s osStore) catalog(t *testing.T) osCatalog {
	t.Helper()
	var out osCatalog
	call(t, s.app, s.admin, http.MethodGet, "/v1/admin/catalog", nil, http.StatusOK, &out)
	return out
}

func (s osStore) updateAvailable(t *testing.T, key string) bool {
	t.Helper()
	for _, e := range s.catalog(t).Catalog {
		for _, l := range e.Locations {
			if e.Key == key && l.LocationID == s.loc {
				return l.UpdateAvailable
			}
		}
	}
	t.Fatalf("catalog entry %s has no state", key)
	return false
}

// check runs the panel's check and waits for it to finish.
func (s osStore) check(t *testing.T) {
	t.Helper()
	call(t, s.app, s.admin, http.MethodPost, "/v1/admin/catalog/check", nil, http.StatusAccepted, nil)
	deadline := time.Now().Add(5 * time.Minute)
	for s.catalog(t).Source.Checking {
		require.True(t, time.Now().Before(deadline), "the check is still running")
		time.Sleep(time.Second)
	}
}

func (s osStore) importFiles(t *testing.T) []string {
	t.Helper()
	out, err := s.sh.run("pvesm list " + s.tg.importStorage + " --content import")
	require.NoError(t, err, out)
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && strings.Contains(f[0], ":import/nebla-") {
			files = append(files, f[0])
		}
	}
	return files
}

func (s osStore) post(t *testing.T, key, op string) {
	t.Helper()
	call(t, s.app, s.admin, http.MethodPost, fmt.Sprintf("/v1/admin/catalog/%s/locations/%d/%s", key, s.loc, op), nil,
		http.StatusOK, nil)
}

// enable builds key's template and removes it, with its files, when the test ends.
func (s osStore) enable(t *testing.T, key string) {
	t.Helper()
	// Cleanups run last first: disable, then check that nothing is left.
	s.checkLeftovers(t)
	s.build(t, key)
}

// checkLeftovers checks, when the test ends, that no template or import file of this run is left.
func (s osStore) checkLeftovers(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		waitNoTemplateVMs(t, s.pc, s.oldVMs)
		left := slices.DeleteFunc(s.importFiles(t), func(f string) bool { return slices.Contains(s.oldFiles, f) })
		if len(left) > 0 {
			t.Errorf("import files left on the target: %v", left)
		}
	})
}

// build builds key's template and disables it when the test ends.
func (s osStore) build(t *testing.T, key string) {
	t.Helper()
	t.Cleanup(func() {
		path := fmt.Sprintf("/v1/admin/catalog/%s/locations/%d/disable", key, s.loc)
		for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Second) {
			res := s.admin.Send(http.MethodPost, path, nil)
			b := s.app.Body(res)
			if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusNotFound {
				return
			}
			t.Logf("cleanup disable: %d %s; retrying", res.StatusCode, b)
		}
		t.Errorf("cleanup: %s was not disabled", key)
	})
	start := time.Now()
	s.post(t, key, "enable")
	waitCatalogReady(t, s.app, s.admin, key, s.loc)
	t.Logf("%s: template built in %s", key, time.Since(start).Round(time.Second))
}

// stdioConn is the pipe of an `ssh -W` process.
type stdioConn struct {
	io.Reader
	io.WriteCloser
	cmd *exec.Cmd
}

func (c stdioConn) Close() error {
	_ = c.WriteCloser.Close()
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
	return nil
}
func (stdioConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (stdioConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (stdioConn) SetDeadline(time.Time) error      { return nil }
func (stdioConn) SetReadDeadline(time.Time) error  { return nil }
func (stdioConn) SetWriteDeadline(time.Time) error { return nil }

// dial logs in to the guest with the run's key.
func (s osStore) dial(ip, user string) (*ssh.Client, error) {
	return s.dialAuth(ip, user, ssh.PublicKeys(s.signer))
}

// tunnel connects to addr through the node.
func (s osStore) tunnel(addr string) (stdioConn, error) {
	cmd := exec.Command("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-W", addr, s.sh.dest)
	in, err := cmd.StdinPipe()
	if err != nil {
		return stdioConn{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return stdioConn{}, err
	}
	if err := cmd.Start(); err != nil {
		return stdioConn{}, err
	}
	return stdioConn{Reader: out, WriteCloser: in, cmd: cmd}, nil
}

// dialAuth logs in to the guest through the node. Guest host keys are new each run, so none is checked or saved.
func (s osStore) dialAuth(ip, user string, auth ...ssh.AuthMethod) (*ssh.Client, error) {
	conn, err := s.tunnel(net.JoinHostPort(ip, "22"))
	if err != nil {
		return nil, err
	}
	stuck := time.AfterFunc(30*time.Second, func() { _ = conn.cmd.Process.Kill() })
	defer stuck.Stop()
	c, chans, reqs, err := ssh.NewClientConn(conn, ip, &ssh.ClientConfig{User: user,
		Auth: auth, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

func guestRun(c *ssh.Client, limit time.Duration, cmd string) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	stuck := time.AfterFunc(limit, func() { _ = c.Close() })
	defer stuck.Stop()
	out, err := sess.CombinedOutput(cmd)
	return strings.TrimSpace(string(out)), err
}

var loginAsRe = regexp.MustCompile(`login as the user "([^"]+)" rather than`)

// waitSSH waits for a key login. If root's login names another default user, that one is used.
func (s osStore) waitSSH(t *testing.T, ip, user string) (*ssh.Client, string) {
	t.Helper()
	deadline := time.Now().Add(sshWait)
	for {
		c, err := s.dial(ip, user)
		if err == nil {
			return c, user
		}
		if root, rerr := s.dial(ip, "root"); rerr == nil {
			out, _ := guestRun(root, time.Minute, "true")
			_ = root.Close()
			if m := loginAsRe.FindStringSubmatch(out); m != nil && m[1] != user {
				t.Logf("the image's default user is %q, not %q", m[1], user)
				user = m[1]
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no SSH login as %s at %s after %s: %v", user, ip, sshWait, err)
		}
		time.Sleep(3 * time.Second)
	}
}

// reachScript prints how an outside address answered; not every distribution lets a user ping.
const reachScript = `t=1.1.1.1
if ping -c 3 -W 5 $t >/dev/null 2>&1; then echo ping
elif sudo -n ping -c 3 -W 5 $t >/dev/null 2>&1; then echo "sudo ping"
elif doas -n ping -c 3 -W 5 $t >/dev/null 2>&1; then echo "doas ping"
elif curl -sS -m 10 -o /dev/null https://$t/ >/dev/null 2>&1; then echo curl
elif wget -q -T 10 -O /dev/null https://$t/ >/dev/null 2>&1; then echo wget
else echo unreachable; exit 1; fi`

const dfScript = `for m in / /boot /boot/efi /efi; do if [ -d $m ]; then df -Pk $m | tail -n 1; fi; done`

func checkDisk(t *testing.T, key string, c *ssh.Client) {
	t.Helper()
	out, err := guestRun(c, time.Minute, dfScript)
	require.NoError(t, err, out)
	sizes := map[string]int64{}
	var root int64
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		kb, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			continue
		}
		if f[5] == "/" {
			root = kb
		}
		sizes[f[0]] = kb
	}
	var all int64
	for _, kb := range sizes {
		all += kb
	}
	const plan, gib = float64(osDiskGB << 20), float64(1 << 20)
	t.Logf("%s: root filesystem %.2f GiB, %.2f GiB with boot partitions, plan %d GiB", key, float64(root)/gib, float64(all)/gib, osDiskGB)
	require.NotZero(t, root, out)
	require.GreaterOrEqual(t, float64(all), plan*0.85, "the disk did not grow:\n%s", out)
	require.LessOrEqual(t, float64(root), plan*1.15, out)
}

// checkGuest waits for SSH and first boot, then checks hostname, network and disk.
func (s osStore) checkGuest(t *testing.T, key, ip, name, user string) {
	t.Helper()
	start := time.Now()
	c, user := s.waitSSH(t, ip, user)
	t.Logf("%s: SSH answered as %s after %s", key, user, time.Since(start).Round(time.Second))

	// Shutting down during first boot is not a fair test, and the disk may still be growing.
	wait, err := s.dial(ip, user)
	require.NoError(t, err)
	out, err := guestRun(wait, cloudWait, "cloud-init status --wait 2>&1 | tail -n 3")
	_ = wait.Close()
	t.Logf("%s: cloud-init after %s: %q %v", key, time.Since(start).Round(time.Second), strings.TrimLeft(out, ".\n "), err)
	if strings.Contains(out, "error") {
		long, _ := guestRun(c, time.Minute, "cloud-init status --long 2>&1")
		t.Errorf("%s: cloud-init reported:\n%s", key, long)
	}
	_ = c.Close()
	c, _ = s.waitSSH(t, ip, user)
	defer c.Close()

	out, err = guestRun(c, time.Minute, "uname -n")
	require.NoError(t, err, out)
	require.Equal(t, name, strings.Split(out, ".")[0], "hostname")
	out, err = guestRun(c, 2*time.Minute, reachScript)
	require.NoError(t, err, "no answer from outside: %s", out)
	t.Logf("%s: outside address answered (%s)", key, out)
	// An answering address says nothing about DNS. The rest of the checks still run without it.
	if out, err = guestRun(c, time.Minute, "getent hosts one.one.one.one || nslookup one.one.one.one"); err != nil {
		t.Errorf("%s: the guest can't resolve names: %s", key, out)
	}
	out, err = guestRun(c, time.Minute, `uname -r; . /etc/os-release; echo "$PRETTY_NAME"`)
	require.NoError(t, err, out)
	t.Logf("%s: kernel and system: %s", key, strings.ReplaceAll(out, "\n", ", "))
	checkIPv6(t, key, c)
	checkDisk(t, key, c)
}

// checkIPv6 checks the address and the default route the guest set up.
func checkIPv6(t *testing.T, key string, c *ssh.Client) {
	t.Helper()
	out, err := guestRun(c, time.Minute, "PATH=$PATH:/sbin:/usr/sbin; ip -6 addr show dev eth0 scope global; ip -6 route show default")
	require.NoError(t, err, out)
	prefix, _, _ := strings.Cut(osCIDR6, "/")
	if !strings.Contains(out, "inet6 "+prefix) || !strings.Contains(out, "default via "+osGateway6) {
		t.Errorf("%s: the guest has no IPv6 address or default route:\n%s", key, out)
		return
	}
	t.Logf("%s: IPv6 address and default route are set", key)
}

// checkAgent checks that the guest agent, which some panel features need, is answering.
func (s osStore) checkAgent(t *testing.T, key string, sid int64) {
	t.Helper()
	vms := taggedVMs(t, s.pc, sid)
	require.Len(t, vms, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.pc.AgentPing(ctx, vms[0].Node, vms[0].VMID); err != nil {
		t.Errorf("%s: no guest agent: %v", key, err)
		return
	}
	t.Logf("%s: guest agent answers", key)
}

// shutdown asks the guest to shut down, which fails unless it really does; Proxmox doesn't force it off.
func (s osStore) shutdown(t *testing.T, key string, sid int64) {
	t.Helper()
	var a actionBody
	start := time.Now()
	call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/shutdown", sid), nil, http.StatusCreated, &a)
	var got action
	for deadline := time.Now().Add(actionTimeout); ; time.Sleep(2 * time.Second) {
		call(t, s.app, s.c, http.MethodGet, fmt.Sprintf("/v1/actions/%d", a.Action.ID), nil, http.StatusOK, &got)
		if got.Status != "running" {
			break
		}
		require.True(t, time.Now().Before(deadline), "shutdown still running")
	}
	if got.Status == "success" {
		waitStatus(t, s.app, s.c, sid, "off")
		t.Logf("%s: clean shutdown in %s", key, time.Since(start).Round(time.Second))
		return
	}
	t.Errorf("%s: shutdown was not clean: %+v", key, got.Error)
	call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/poweroff", sid), nil, http.StatusCreated, &a)
	waitAction(t, s.app, s.c, a.Action.ID)
}

func (s osStore) lineup(t *testing.T, key string) {
	s.enable(t, key)
	require.False(t, s.updateAvailable(t, key), "a new template is already out of date")

	name := fmt.Sprintf("nebla-e2e-%s-%d", strings.ReplaceAll(key, ".", "-"), time.Now().Unix()%100000)
	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action action `json:"action"`
	}
	call(t, s.app, s.c, http.MethodPost, "/v1/servers", map[string]any{"name": name, "server_type": osType,
		"image": key, "location": "e2e-os", "ssh_keys": []string{"e2e"}, "public_net": map[string]bool{"ipv4": true, "ipv6": true}},
		http.StatusCreated, &created)
	sid := created.Server.ID
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			cleanupServer(t, s.app, s.c, sid)
		}
		if left := taggedVMs(t, s.pc, sid); len(left) > 0 {
			t.Errorf("VMs tagged %s left on the target: %+v", servers.ServerTag(sid), left)
		}
	})
	waitAction(t, s.app, s.c, created.Action.ID)
	waitStatus(t, s.app, s.c, sid, "running")
	var got struct {
		PublicNet struct {
			IPv4 struct {
				IP string `json:"ip"`
			} `json:"ipv4"`
		} `json:"public_net"`
	}
	call(t, s.app, s.c, http.MethodGet, fmt.Sprintf("/v1/servers/%d", sid), nil, http.StatusOK, &got)
	ip := got.PublicNet.IPv4.IP
	require.NotEmpty(t, ip)
	family, _, _ := strings.Cut(key, "-")
	user := guestUsers[family]

	s.checkGuest(t, key, ip, name, user)
	s.checkAgent(t, key, sid)
	s.shutdown(t, key, sid)

	var a actionBody
	call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/rebuild", sid), map[string]string{"image": key},
		http.StatusCreated, &a)
	waitAction(t, s.app, s.c, a.Action.ID)
	require.Len(t, taggedVMs(t, s.pc, sid), 1)
	// A server that was off stays off after a rebuild.
	if serverStatus(t, s.app, s.c, sid) == "off" {
		call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/poweron", sid), nil, http.StatusCreated, &a)
		waitAction(t, s.app, s.c, a.Action.ID)
	}
	waitStatus(t, s.app, s.c, sid, "running")
	start := time.Now()
	c, _ := s.waitSSH(t, ip, user)
	_ = c.Close()
	t.Logf("%s: SSH answered %s after the rebuild", key, time.Since(start).Round(time.Second))

	call(t, s.app, s.c, http.MethodDelete, fmt.Sprintf("/v1/servers/%d", sid), nil, http.StatusOK, &a)
	waitAction(t, s.app, s.c, a.Action.ID)
	deleted = true
	require.Empty(t, taggedVMs(t, s.pc, sid))
}

// keysFrom reads comma separated catalog keys from an environment variable.
func keysFrom(name string) []string {
	var keys []string
	for _, k := range strings.Split(os.Getenv(name), ",") {
		if k = strings.TrimSpace(k); k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

func TestOSStoreLineup(t *testing.T) {
	keys := keysFrom("E2E_OS_KEYS")
	if len(keys) == 0 {
		t.Skip("E2E_OS_KEYS is unset")
	}
	s := newOSStore(t)
	for _, key := range keys {
		t.Run(key, func(t *testing.T) { s.lineup(t, key) })
	}
}

func TestOSStoreUpdate(t *testing.T) {
	s := newOSStore(t)
	const key = "debian-13"
	s.enable(t, key)
	ctx := context.Background()
	row := func() (vmid int, checksum string) {
		r, err := s.app.Ent.CatalogBuild.Query().Where(catalogbuild.CatalogKey(key)).Only(ctx)
		require.NoError(t, err)
		require.NotNil(t, r.Vmid)
		require.NotNil(t, r.Checksum)
		return *r.Vmid, *r.Checksum
	}
	oldVMID, sum := row()
	s.check(t)
	require.False(t, s.updateAvailable(t, key), "a new template is already out of date")

	stale := strings.Repeat("0", len(sum))
	n, err := s.app.Ent.CatalogBuild.Update().Where(catalogbuild.CatalogKey(key)).SetChecksum(stale).Save(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s.check(t)
	require.True(t, s.updateAvailable(t, key))

	start := time.Now()
	s.post(t, key, "refresh")
	waitCatalogReady(t, s.app, s.admin, key, s.loc)
	t.Logf("%s: template updated in %s", key, time.Since(start).Round(time.Second))
	require.False(t, s.updateAvailable(t, key))
	newVMID, newSum := row()
	require.NotEqual(t, stale, newSum)
	require.NotEqual(t, oldVMID, newVMID)
	// The old template goes after a delay.
	deadline := time.Now().Add(buildTimeout)
	for slices.ContainsFunc(templateVMs(t, s.pc, s.oldVMs), func(v pve.VM) bool { return v.VMID == oldVMID }) {
		require.True(t, time.Now().Before(deadline), "the old template %d is still there", oldVMID)
		time.Sleep(5 * time.Second)
	}
	require.Len(t, templateVMs(t, s.pc, s.oldVMs), 1)
	t.Logf("%s: old template %d removed", key, oldVMID)
}

// TestOSStoreCPUChange repairs a template that was built before its entry had a CPU type.
func TestOSStoreCPUChange(t *testing.T) {
	s := newOSStore(t)
	const key = "rocky-9"
	s.enable(t, key)
	ctx := context.Background()
	built, err := s.app.Ent.CatalogBuild.Query().Where(catalogbuild.CatalogKey(key)).Only(ctx)
	require.NoError(t, err)
	require.NotNil(t, built.Vmid)
	require.NotEmpty(t, built.CPU)
	require.False(t, s.updateAvailable(t, key))

	require.NoError(t, s.app.Ent.CatalogBuild.UpdateOne(built).SetCPU("").Exec(ctx))
	require.True(t, s.updateAvailable(t, key))
	s.post(t, key, "refresh")
	waitCatalogReady(t, s.app, s.admin, key, s.loc)
	require.False(t, s.updateAvailable(t, key))
	now, err := s.app.Ent.CatalogBuild.Get(ctx, built.ID)
	require.NoError(t, err)
	require.Equal(t, built.CPU, now.CPU)
	require.NotEqual(t, *built.Vmid, *now.Vmid)
}
