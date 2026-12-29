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
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// The keyless login test reads, besides the variables of the OS store tests:
//
//	E2E_KEYLESS_KEYS  comma separated catalog keys to run instead of keylessImages
const (
	keylessAtOnce = 2 // guests running on the node at the same time
	// sshd blocks an address that fails too often, so logins are not retried faster.
	passwordRetry = 7 * time.Second
	keylessLong   = "debian-13"
)

var keylessImages = []string{
	"debian-13", "debian-12", "ubuntu-22.04", "ubuntu-24.04", "ubuntu-26.04", "rocky-9", "rocky-10", "alma-9", "alma-10",
	"centos-9", "centos-10", "fedora-44", "fedora-45", "opensuse-16.0", "opensuse-tumbleweed", "arch",
}

// secret is a password that test output can't print.
type secret string

func (secret) String() string   { return "[secret]" }
func (secret) GoString() string { return "[secret]" }

type keylessServer struct {
	id   int64
	name string
	ip   string
	pw   secret
}

func newSecret(t *testing.T) secret {
	t.Helper()
	b := make([]byte, 12)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return secret("Nb-" + hex.EncodeToString(b) + "+Zq7")
}

func (s osStore) publicIP(t *testing.T, sid int64) (id int64, ip string) {
	t.Helper()
	var got pipServerOut
	call(t, s.app, s.c, http.MethodGet, fmt.Sprintf("/v1/servers/%d", sid), nil, http.StatusOK, &got)
	require.NotNil(t, got.PublicNet.IPv4)
	ip, _, _ = strings.Cut(got.PublicNet.IPv4.IP, "/")
	require.NotEmpty(t, ip)
	return got.PublicNet.IPv4.ID, ip
}

// newServer creates a server with an API token and waits until it runs; it is deleted when the test ends.
func (s osStore) newServer(t *testing.T, c *testutil.Client, key, prefix string, sshKeys []string) keylessServer {
	t.Helper()
	name := fmt.Sprintf("nebla-e2e-%s-%s-%d", prefix, strings.ReplaceAll(key, ".", "-"), time.Now().Unix()%100000)
	var created struct {
		Server struct {
			ID int64 `json:"id"`
		} `json:"server"`
		Action       action `json:"action"`
		RootPassword secret `json:"root_password"`
	}
	body := map[string]any{"name": name, "server_type": osType, "image": key, "location": "e2e-os",
		"public_net": map[string]bool{"ipv4": true, "ipv6": true}}
	if len(sshKeys) > 0 {
		body["ssh_keys"] = sshKeys
	}
	call(t, s.app, c, http.MethodPost, "/v1/servers", body, http.StatusCreated, &created)
	sid := created.Server.ID
	t.Cleanup(func() {
		cleanupServer(t, s.app, s.c, sid)
		if left := taggedVMs(t, s.pc, sid); len(left) > 0 {
			t.Errorf("VMs tagged %s left on the target: %+v", servers.ServerTag(sid), left)
		}
	})
	waitAction(t, s.app, s.c, created.Action.ID)
	waitStatus(t, s.app, s.c, sid, "running")
	_, ip := s.publicIP(t, sid)
	return keylessServer{id: sid, name: name, ip: ip, pw: created.RootPassword}
}

// dialPassword offers the methods in the order OpenSSH does: it uses keyboard-interactive if the server has it.
func (s osStore) dialPassword(ip string, pw secret) (*ssh.Client, error) {
	return s.dialAuth(ip, "root", ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i := range answers {
			answers[i] = string(pw)
		}
		return answers, nil
	}), ssh.Password(string(pw)))
}

func (s osStore) waitPassword(t *testing.T, ip string, pw secret) *ssh.Client {
	t.Helper()
	start := time.Now()
	for {
		c, err := s.dialPassword(ip, pw)
		if err == nil {
			t.Logf("root password accepted after %s", time.Since(start).Round(time.Second))
			return c
		}
		if time.Since(start) > sshWait {
			t.Fatalf("no password login as root after %s: %v", sshWait, err)
		}
		time.Sleep(passwordRetry)
	}
}

var (
	retypePrompt  = regexp.MustCompile(`(?i)(retype|re-enter|repeat|again)[^\n]*:\s*$`)
	newPrompt     = regexp.MustCompile(`(?i)new[^\n]*password[^\n]*:\s*$`)
	currentPrompt = regexp.MustCompile(`(?i)(current|old)[^\n]*password[^\n]*:\s*$`)
)

// changePassword answers the forced password change the way a person would, in a terminal.
func changePassword(c *ssh.Client, old, chosen secret) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	stuck := time.AfterFunc(2*time.Minute, func() { _ = c.Close() })
	defer stuck.Stop()
	if err := sess.RequestPty("xterm", 40, 200, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return "", err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		return "", err
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := sess.Shell(); err != nil {
		return "", err
	}
	var all, unanswered strings.Builder
	redact := func() string {
		return strings.NewReplacer(string(old), "[old]", string(chosen), "[new]").Replace(all.String())
	}
	buf := make([]byte, 1024)
	for retyped := false; ; {
		n, rerr := out.Read(buf)
		all.Write(buf[:n])
		unanswered.Write(buf[:n])
		if rerr != nil {
			if !retyped {
				return redact(), fmt.Errorf("the session ended before the change: %w", rerr)
			}
			return redact(), nil
		}
		var answer secret
		switch text := unanswered.String(); {
		case retypePrompt.MatchString(text):
			answer, retyped = chosen, true
		case newPrompt.MatchString(text):
			answer = chosen
		case currentPrompt.MatchString(text):
			answer = old
		default:
			continue
		}
		unanswered.Reset()
		if _, err := io.WriteString(in, string(answer)+"\n"); err != nil {
			return redact(), err
		}
		if retyped {
			// Where the change is followed by a shell, this leaves it.
			time.AfterFunc(5*time.Second, func() { _, _ = io.WriteString(in, "exit\n") })
		}
	}
}

// refused checks that root can't log in with pw. A dropped connection is retried: sshd drops an address for a while
// after failed logins, which says nothing about pw.
func (s osStore) refused(t *testing.T, ip string, pw secret) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(passwordRetry) {
		c, err := s.dialPassword(ip, pw)
		if err == nil {
			_ = c.Close()
			t.Fatal("root logged in with a password that should not work")
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return
		}
		require.Less(t, time.Since(start), 2*time.Minute, "no answer to the login: %v", err)
	}
}

// login logs in as root with pw and checks that commands run, so no password change is due.
func (s osStore) login(t *testing.T, ip string, pw secret) *ssh.Client {
	t.Helper()
	c := s.waitPassword(t, ip, pw)
	out, err := guestRun(c, time.Minute, "id -u")
	require.NoError(t, err, out)
	require.Equal(t, "0", out)
	return c
}

// firstLogin logs in with the generated password, goes through the forced change and logs in with the new one.
func (s osStore) firstLogin(t *testing.T, srv keylessServer) secret {
	t.Helper()
	require.NotEmpty(t, srv.pw, "no root_password in the answer")
	c := s.waitPassword(t, srv.ip, srv.pw)
	out, err := guestRun(c, time.Minute, "id -u")
	_ = c.Close()
	require.Error(t, err, "a command ran before the password change: %s", out)

	chosen := newSecret(t)
	c = s.waitPassword(t, srv.ip, srv.pw)
	out, err = changePassword(c, srv.pw, chosen)
	_ = c.Close()
	t.Logf("password change:\n%s", out)
	require.NoError(t, err)

	c = s.login(t, srv.ip, chosen)
	defer c.Close()
	s.refused(t, srv.ip, srv.pw)
	out, err = guestRun(c, time.Minute, `uname -n; . /etc/os-release; echo "$PRETTY_NAME"; PATH=$PATH:/usr/sbin sshd -T | grep -iE "^(permitrootlogin|passwordauthentication|kbdinteractiveauthentication)"`)
	require.NoError(t, err, out)
	require.Equal(t, srv.name, strings.Split(strings.Split(out, "\n")[0], ".")[0], "hostname")
	t.Logf("logged in with the new password: %s", strings.ReplaceAll(out, "\n", ", "))
	checkCloudInit(t, c)
	c2 := s.login(t, srv.ip, chosen)
	_ = c2.Close()
	return chosen
}

// checkCloudInit waits for first boot to end, logs its status and checks that the user data was valid.
func checkCloudInit(t *testing.T, c *ssh.Client) {
	t.Helper()
	out, err := guestRun(c, cloudWait, "cloud-init status --wait --long 2>&1 | tr -s '.'")
	t.Logf("cloud-init (%v):\n%s", err, out)
	out, _ = guestRun(c, time.Minute, "$(command -v sudo) cloud-init schema --system 2>&1")
	if strings.Contains(out, "Invalid schema: user-data") {
		t.Errorf("cloud-init rejects the user data:\n%s", out)
	}
}

func (s osStore) power(t *testing.T, sid int64, act, want string) {
	t.Helper()
	var a actionBody
	call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/%s", sid, act), nil, http.StatusCreated, &a)
	waitAction(t, s.app, s.c, a.Action.ID)
	waitStatus(t, s.app, s.c, sid, want)
}

// changeIP gives a stopped server another primary IPv4 and returns its address.
func (s osStore) changeIP(t *testing.T, sid int64) string {
	t.Helper()
	pipAct := func(id int64, act string, body any) {
		var a pipAction
		call(t, s.app, s.c, http.MethodPost, fmt.Sprintf("/v1/primary_ips/%d/actions/%s", id, act), body, http.StatusCreated, &a)
		require.Empty(t, a.Warnings)
		waitAction(t, s.app, s.c, a.Action.ID)
	}
	oldID, oldIP := s.publicIP(t, sid)
	var made struct {
		PrimaryIP pipOut `json:"primary_ip"`
	}
	call(t, s.app, s.c, http.MethodPost, "/v1/primary_ips", map[string]any{"name": "e2e-keyless", "type": "ipv4",
		"location": "e2e-os"}, http.StatusCreated, &made)
	pipAct(oldID, "unassign", nil)
	pipAct(made.PrimaryIP.ID, "assign", map[string]string{"server": strconv.FormatInt(sid, 10)})
	_, ip := s.publicIP(t, sid)
	require.NotEqual(t, oldIP, ip)
	return ip
}

// changesKeepPassword checks that a new primary IP keeps the changed password and a rebuild sets another.
func (s osStore) changesKeepPassword(t *testing.T, token *testutil.Client, key string, srv keylessServer, chosen secret) {
	t.Helper()
	s.shutdown(t, key, srv.id)
	srv.ip = s.changeIP(t, srv.id)
	s.power(t, srv.id, "poweron", "running")
	_ = s.login(t, srv.ip, chosen).Close()
	s.refused(t, srv.ip, srv.pw)
	t.Log("the changed password works on the new primary IP")

	var rebuilt struct {
		actionBody
		RootPassword secret `json:"root_password"`
	}
	call(t, s.app, token, http.MethodPost, fmt.Sprintf("/v1/servers/%d/actions/rebuild", srv.id), map[string]string{"image": key},
		http.StatusCreated, &rebuilt)
	waitAction(t, s.app, s.c, rebuilt.Action.ID)
	waitStatus(t, s.app, s.c, srv.id, "running")
	require.False(t, rebuilt.RootPassword == srv.pw, "the rebuild returned the first password again")
	srv.pw = rebuilt.RootPassword
	s.firstLogin(t, srv)
	s.refused(t, srv.ip, chosen)
	t.Log("the password from the rebuild works")
}

// keyedRefusesPasswords checks that a server with an SSH key gets no password and doesn't offer password login.
func (s osStore) keyedRefusesPasswords(t *testing.T, token *testutil.Client, key string) {
	t.Helper()
	srv := s.newServer(t, token, key, "keyed", []string{"e2e"})
	require.True(t, srv.pw == "", "a keyed server returned a root_password")
	family, _, _ := strings.Cut(key, "-")
	c, _ := s.waitSSH(t, srv.ip, guestUsers[family])
	defer c.Close()
	checkCloudInit(t, c)
	for _, auth := range []ssh.AuthMethod{
		ssh.Password("not-asked-for"),
		ssh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) { return nil, nil }),
	} {
		_, err := s.dialAuth(srv.ip, "root", auth)
		// "none" alone means the server never offered the method.
		require.ErrorContains(t, err, "attempted methods [none]")
	}
	t.Log("the keyed server offers no password login")
}

func TestKeylessLogin(t *testing.T) {
	keys := keysFrom("E2E_KEYLESS_KEYS")
	if len(keys) == 0 {
		keys = keylessImages
	}
	s := newOSStore(t)
	token := s.app.TokenClient(s.admin.CreateToken(s.proj, "read_write"))
	s.checkLeftovers(t)
	slots := make(chan struct{}, keylessAtOnce)
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			start := time.Now()
			// Registered first, so the slot is free only once the guest and its template are gone.
			t.Cleanup(func() {
				t.Logf("%s: finished in %s", key, time.Since(start).Round(time.Second))
				<-slots
			})
			s.build(t, key)
			t.Run("password", func(t *testing.T) {
				srv := s.newServer(t, token, key, "keyless", nil)
				chosen := s.firstLogin(t, srv)
				if key == keylessLong {
					s.changesKeepPassword(t, token, key, srv, chosen)
				}
			})
			if key == keylessLong {
				t.Run("keyed", func(t *testing.T) { s.keyedRefusesPasswords(t, token, key) })
			}
		})
	}
}
