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
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// The app test reads, besides the variables of the OS store tests:
//
//	E2E_APPS  comma separated app keys to run instead of every app
const (
	appsAtOnce = 3 // guests installing on the node at the same time
	appImage   = "debian-13"
	appWait    = 25 * time.Minute
	webWait    = 3 * time.Minute
)

// appMoves are the commands the guides give for an app that remembers its address; $new is the server's new one.
var appMoves = map[string]string{
	"wordpress": `cd /var/www/wordpress && for o in home siteurl; do
  sudo -u www-data wp option update $o "https://$new" || exit 1
done`,
	"nextcloud": `cd /var/www/nextcloud &&
sudo -u www-data php occ config:system:set trusted_domains 0 --value="$new" &&
sudo -u www-data php occ config:system:set overwrite.cli.url --value="https://$new"`,
	"gitea": `sudo sed -i -e "s#^DOMAIN = .*#DOMAIN = $new#" -e "s#^ROOT_URL = .*#ROOT_URL = https://$new/#" /etc/gitea/app.ini &&
sudo systemctl restart gitea`,
	"grafana": `sudo sed -i "s#GF_SERVER_ROOT_URL=[^\"]*#GF_SERVER_ROOT_URL=https://$new/#" /etc/systemd/system/grafana-server.service.d/nebla.conf &&
sudo systemctl daemon-reload && sudo systemctl restart grafana-server`,
}

// web is a browser-like client that reaches guests through the node.
func (s osStore) web() *http.Client {
	return &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // apps start with their own certificate
			DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				return s.tunnel(addr)
			},
		},
	}
}

// signIn tries user and pw on the app at ip; ok is false only when the app itself refused them.
func (s osStore) signIn(key, ip, user string, pw secret) (ok bool, err error) {
	var req *http.Request
	base := "https://" + ip
	switch key {
	case "wordpress":
		form := url.Values{"log": {user}, "pwd": {string(pw)}, "testcookie": {"1"}, "redirect_to": {base + "/wp-admin/"}}
		req, err = http.NewRequest(http.MethodPost, base+"/wp-login.php", strings.NewReader(form.Encode()))
		if err != nil {
			return false, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Cookie", "wordpress_test_cookie=WP%20Cookie%20check")
	default:
		path := map[string]string{"gitea": "/api/v1/user", "grafana": "/api/user", "nextcloud": "/ocs/v2.php/cloud/user?format=json"}[key]
		if path == "" {
			return false, fmt.Errorf("the test doesn't know how to sign in to %s", key)
		}
		if req, err = http.NewRequest(http.MethodGet, base+path, nil); err != nil {
			return false, err
		}
		req.SetBasicAuth(user, string(pw))
		req.Header.Set("OCS-APIRequest", "true")
	}
	res, err := s.web().Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return false, err
	}
	if key == "wordpress" {
		signedIn := slices.ContainsFunc(res.Cookies(), func(c *http.Cookie) bool { return strings.HasPrefix(c.Name, "wordpress_logged_in") })
		switch {
		case res.StatusCode == http.StatusFound && signedIn && res.Header.Get("Location") == base+"/wp-admin/":
			return true, nil
		case res.StatusCode == http.StatusOK && !signedIn && strings.Contains(string(body), "login_error"):
			return false, nil
		}
		return false, fmt.Errorf("status %d, location %q", res.StatusCode, res.Header.Get("Location"))
	}
	switch {
	case res.StatusCode == http.StatusOK && strings.Contains(string(body), user):
		return true, nil
	case res.StatusCode == http.StatusUnauthorized:
		return false, nil
	}
	return false, fmt.Errorf("status %d: %.300s", res.StatusCode, body)
}

// appLogin checks that user can sign in with pw, and waits for the app to answer first.
func (s osStore) appLogin(t *testing.T, a apps.App, ip string, pw secret) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(5 * time.Second) {
		ok, err := s.signIn(a.Key, ip, a.Username, pw)
		if err == nil {
			require.True(t, ok, "%s refused the password", a.Key)
			return
		}
		require.Less(t, time.Since(start), webWait, "%s doesn't answer: %v", a.Key, err)
	}
}

func (s osStore) appRefuses(t *testing.T, a apps.App, ip, user string, pw secret) {
	t.Helper()
	ok, err := s.signIn(a.Key, ip, user, pw)
	require.NoError(t, err)
	require.False(t, ok, "%s let %s in with a password that should not work", a.Key, user)
}

// guestInput runs cmd with in on its standard input, so in shows up in no command line.
func guestInput(c *ssh.Client, in, cmd string) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	stuck := time.AfterFunc(5*time.Minute, func() { _ = c.Close() })
	defer stuck.Stop()
	sess.Stdin = strings.NewReader(in)
	out, err := sess.CombinedOutput(cmd)
	return strings.TrimSpace(string(out)), err
}

func guestMust(t *testing.T, c *ssh.Client, cmd string) string {
	t.Helper()
	out, err := guestRun(c, 5*time.Minute, cmd)
	require.NoError(t, err, "%s: %s", cmd, out)
	return out
}

// waitApp waits for the install to end and returns when it did, as the guest saw it.
func (s osStore) waitApp(t *testing.T, a apps.App, srv keylessServer) string {
	t.Helper()
	start := time.Now()
	c, _ := s.waitSSH(t, srv.ip, "debian")
	defer c.Close()
	checkCloudInit(t, c)
	for {
		out, err := guestRun(c, time.Minute, "sudo stat -c %Y /var/lib/nebla/app-done 2>/dev/null || systemctl is-active nebla-app")
		if err == nil && out != "active" {
			t.Logf("%s: installed %s after SSH was first tried", a.Key, time.Since(start).Round(time.Second))
			return out
		}
		if strings.Contains(out, "failed") || time.Since(start) > appWait {
			journal, _ := guestRun(c, time.Minute, "sudo journalctl -u nebla-app --no-pager | tail -n 60; free -m; df -h /")
			if srv.app != "" {
				journal = strings.ReplaceAll(journal, string(srv.app), "[app password]")
			}
			t.Fatalf("%s: not installed (%s) after %s:\n%s", a.Key, out, time.Since(start).Round(time.Second), journal)
		}
		time.Sleep(10 * time.Second)
	}
}

var portRe = regexp.MustCompile(`:(\d+)$`)

// openPorts lists the TCP ports the guest answers on from outside.
func openPorts(t *testing.T, c *ssh.Client) []string {
	t.Helper()
	var ports []string
	for _, line := range strings.Split(guestMust(t, c, "sudo ss -Hltn"), "\n") {
		f := strings.Fields(line)
		require.GreaterOrEqual(t, len(f), 4, line)
		if strings.HasPrefix(f[3], "127.") || strings.HasPrefix(f[3], "[::1]") {
			continue
		}
		if m := portRe.FindStringSubmatch(f[3]); m != nil && !slices.Contains(ports, m[1]) {
			ports = append(ports, m[1])
		}
	}
	slices.Sort(ports)
	return ports
}

// checkInstalled checks what the install left on the guest, and that the app works with the password Nebla gave.
func (s osStore) checkInstalled(t *testing.T, a apps.App, srv keylessServer) {
	t.Helper()
	c, _ := s.waitSSH(t, srv.ip, "debian")
	defer c.Close()
	guestMust(t, c, "sudo test ! -e /var/lib/nebla/app.env")
	t.Logf("%s: %s", a.Key, strings.ReplaceAll(guestMust(t, c, "free -m | sed -n 2,3p; df -h / | tail -n 1"), "\n", "; "))

	ports := openPorts(t, c)
	if a.Port == 0 {
		require.NotContains(t, ports, "80")
		require.NotContains(t, ports, "443")
	} else {
		require.Contains(t, ports, "80")
		require.Contains(t, ports, "443")
	}
	for _, p := range ports {
		// 5355 is systemd-resolved, which the image itself may run.
		require.Contains(t, []string{"22", "80", "443", "5355"}, p, "an unexpected port is open: %v", ports)
	}

	// The setup disk and cloud-init's copy hold the app password; only root may read them.
	guestMust(t, c, "sudo grep -aq nebla-app.sh /dev/sr0")
	out, err := guestRun(c, time.Minute, "sudo -u nobody sh -c 'head -c 1 /dev/sr0; grep -rl nebla-app.sh /var/lib/cloud /run/cloud-init' 2>/dev/null")
	require.Error(t, err)
	require.Empty(t, out, "a user without rights can read the app's setup data")

	if a.Key == "docker" {
		require.Contains(t, guestMust(t, c, "sudo docker run --rm hello-world"), "Hello from Docker!")
		guestMust(t, c, "sudo docker compose version")
	}
	if a.Username == "" {
		return
	}
	out, err = guestInput(c, string(srv.app)+"\n", "sudo sh -c 'cat > /run/pw; journalctl --no-pager -a -o export | grep -acFf /run/pw; "+
		"grep -rlFf /run/pw /etc /var/log /var/lib/nebla /var/lib/cloud /tmp /root /home; rm /run/pw'")
	require.NoError(t, err, out)
	require.Equal(t, "0", out, "the app password is in a log or a file")

	s.appLogin(t, a, srv.ip, srv.app)
	s.appRefuses(t, a, srv.ip, a.Username, newSecret(t))
	s.appRefuses(t, a, srv.ip, "admin", "admin")
	res, err := s.web().Get("http://" + srv.ip + "/")
	require.NoError(t, err)
	_ = res.Body.Close()
	require.Equal(t, http.StatusMovedPermanently, res.StatusCode)
	require.Equal(t, "https://"+srv.ip+"/", res.Header.Get("Location"))
	if res, err = s.web().Get("https://" + srv.ip + "/"); err == nil {
		_ = res.Body.Close()
		require.Less(t, res.StatusCode, 400)
		require.NoError(t, res.TLS.PeerCertificates[0].VerifyHostname(srv.ip))
	}
	require.NoError(t, err)
}

// checkSecretGone checks that Nebla forgot the app password once the server ran.
func (s osStore) checkSecretGone(t *testing.T, sid int64) {
	t.Helper()
	row, err := s.app.Ent.Server.Get(context.Background(), sid)
	require.NoError(t, err)
	require.Empty(t, row.AppSecret, "the app password is still stored")
	require.Empty(t, row.RebuildAppSecret, "the rebuild's app password is still stored")
}

// checkKept checks, after a restart, that the app is the one installed at done and that it works.
func (s osStore) checkKept(t *testing.T, a apps.App, srv keylessServer, done string) {
	t.Helper()
	c, _ := s.waitSSH(t, srv.ip, "debian")
	defer c.Close()
	checkCloudInit(t, c)
	require.Equal(t, done, guestMust(t, c, "sudo stat -c %Y /var/lib/nebla/app-done"), "the app was installed again")
	require.Equal(t, "inactive", guestMust(t, c, "systemctl is-active nebla-app || true"))
	if a.Key == "docker" {
		guestMust(t, c, "sudo docker run --rm hello-world")
	}
}

func (s osStore) appLifecycle(t *testing.T, token *testutil.Client, a apps.App) {
	srvType := "e2e-app-" + a.Key
	srv := s.newServer(t, token, appImage, "app-"+a.Key, map[string]any{"app": a.Key, "server_type": srvType, "ssh_keys": []string{"e2e"}})
	require.Equal(t, a.Username != "", srv.app != "", "app_password in the answer")
	require.True(t, srv.pw == "", "a keyed server returned a root_password")
	s.checkSecretGone(t, srv.id)
	done := s.waitApp(t, a, srv)
	s.checkInstalled(t, a, srv)
	t.Logf("%s: installed and works", a.Key)

	s.power(t, srv.id, "reboot", "running")
	s.checkKept(t, a, srv, done)
	if a.Username != "" {
		s.appLogin(t, a, srv.ip, srv.app)
	}
	t.Logf("%s: works after a reboot", a.Key)

	s.shutdown(t, a.Key, srv.id)
	srv.ip = s.changeIP(t, srv.id)
	s.power(t, srv.id, "poweron", "running")
	s.checkKept(t, a, srv, done)
	c, _ := s.waitSSH(t, srv.ip, "debian")
	guestMust(t, c, "sudo test -s /dev/sr0 || sudo head -c 1 /dev/sr0 >/dev/null; ! sudo grep -aq nebla-app.sh /dev/sr0")
	if move := appMoves[a.Key]; move != "" {
		t.Logf("%s: %s", a.Key, guestMust(t, c, "new="+srv.ip+"\n"+move))
	}
	_ = c.Close()
	if a.Username != "" {
		s.appLogin(t, a, srv.ip, srv.app)
	}
	t.Logf("%s: works on the new address, and the new setup disk has no app data", a.Key)

	var rebuilt struct {
		actionBody
		AppPassword secret `json:"app_password"`
	}
	rebuild := func(body map[string]any) {
		call(t, s.app, token, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/rebuild", srv.id), body, http.StatusCreated, &rebuilt)
		waitAction(t, s.app, s.c, rebuilt.Action.ID)
		waitStatus(t, s.app, s.c, srv.id, "running")
	}
	old := srv.app
	rebuild(map[string]any{"image": appImage})
	srv.app = rebuilt.AppPassword
	require.Equal(t, a.Username != "", srv.app != "", "app_password in the rebuild's answer")
	s.checkSecretGone(t, srv.id)
	require.NotEqual(t, done, s.waitApp(t, a, srv), "the rebuild didn't install the app again")
	s.checkInstalled(t, a, srv)
	if a.Username != "" {
		require.False(t, srv.app == old, "the rebuild returned the first password again")
		s.appRefuses(t, a, srv.ip, a.Username, old)
	}
	t.Logf("%s: works after a rebuild, with a new password", a.Key)

	if a.Key != "docker" {
		return
	}
	rebuild(map[string]any{"image": appImage, "drop_app": true})
	c, _ = s.waitSSH(t, srv.ip, "debian")
	defer c.Close()
	checkCloudInit(t, c)
	guestMust(t, c, "sudo test ! -e /var/lib/nebla && ! command -v docker && ! sudo grep -aq nebla-app.sh /dev/sr0")
	var got struct {
		App *struct{} `json:"app"`
	}
	call(t, s.app, s.c, http.MethodGet, fmt.Sprintf("/v1/servers/%d", srv.id), nil, http.StatusOK, &got)
	require.Nil(t, got.App)
	t.Log("docker: a rebuild without the app leaves a plain system")
}

func (s osStore) setupDisks(t *testing.T) []string {
	t.Helper()
	out, err := s.sh.run("pvesm list " + s.tg.isoStorage + " --content iso")
	require.NoError(t, err, out)
	return regexp.MustCompile(`\S*nb-srv-\S+`).FindAllString(out, -1)
}

func TestApps(t *testing.T) {
	keys := keysFrom("E2E_APPS")
	if len(keys) == 0 {
		for _, a := range apps.Builtin() {
			keys = append(keys, a.Key)
		}
	}
	s := newOSStore(t)
	token := s.app.TokenClient(s.admin.CreateToken(s.proj, "read_write"))
	oldDisks := s.setupDisks(t)
	s.enable(t, appImage)
	t.Cleanup(func() {
		left := slices.DeleteFunc(s.setupDisks(t), func(d string) bool { return slices.Contains(oldDisks, d) })
		if len(left) > 0 {
			t.Errorf("setup disks left on the target: %v", left)
		}
	})
	slots := make(chan struct{}, appsAtOnce)
	// The group ends before the template and disk checks above run.
	t.Run("apps", func(t *testing.T) {
		for _, key := range keys {
			a, ok := apps.Find(apps.Builtin(), key)
			require.True(t, ok, "no app %q", key)
			// The smallest server the app says it runs on.
			call(t, s.app, s.admin, http.MethodPost, "/v1/admin/server_types", map[string]any{"name": "e2e-app-" + key, "cores": osCores,
				"memory_mb": a.MinMemoryMB, "disk_gb": a.MinDiskGB}, http.StatusCreated, nil)
			t.Run(key, func(t *testing.T) {
				t.Parallel()
				slots <- struct{}{}
				start := time.Now()
				t.Cleanup(func() {
					t.Logf("%s: finished in %s", key, time.Since(start).Round(time.Second))
					<-slots
				})
				s.appLifecycle(t, token, a)
			})
		}
	})
}
