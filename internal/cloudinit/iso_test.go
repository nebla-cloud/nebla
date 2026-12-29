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

package cloudinit_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kdomanski/iso9660"
	"github.com/nebla-cloud/nebla/internal/cloudinit"
	"github.com/nebla-cloud/nebla/internal/ipam"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

const keyA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA a@example"
const keyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB b@example"

func input() cloudinit.Input {
	vlan := 20
	return cloudinit.Input{
		InstanceID: "nb-srv-7-1", Hostname: "web", SSHKeys: []string{keyA}, MAC: "BC:24:11:0A:1B:2C",
		IPs: []ipam.Assignment{
			{Family: "ipv4", IP: netip.MustParseAddr("10.0.0.10"), Prefix: 24, Gateway: netip.MustParseAddr("10.0.0.1"),
				DNS: []netip.Addr{netip.MustParseAddr("1.1.1.1")}, Bridge: "vmbr0", VLAN: &vlan},
			{Family: "ipv6", IP: netip.MustParseAddr("2001:db8::10"), Prefix: 64, Gateway: netip.MustParseAddr("2001:db8::1"),
				DNS: []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111"), netip.MustParseAddr("1.1.1.1")}, Bridge: "vmbr0"},
		},
	}
}

func readISO(t *testing.T, in cloudinit.Input) (string, map[string]string) {
	t.Helper()
	r, err := cloudinit.Build(in)
	require.NoError(t, err)
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	img, err := iso9660.OpenImage(bytes.NewReader(raw))
	require.NoError(t, err)
	label, err := img.Label()
	require.NoError(t, err)
	root, err := img.RootDir()
	require.NoError(t, err)
	kids, err := root.GetChildren()
	require.NoError(t, err)
	files := map[string]string{}
	for _, f := range kids {
		b, err := io.ReadAll(f.Reader())
		require.NoError(t, err)
		files[f.Name()] = string(b)
	}
	return label, files
}

func TestISOContents(t *testing.T) {
	label, files := readISO(t, input())
	require.Equal(t, "cidata", label)
	require.Len(t, files, 3)
	require.Contains(t, files, "meta-data")
	require.Contains(t, files, "user-data")
	require.Contains(t, files, "network-config")

	var meta map[string]string
	require.NoError(t, yaml.Unmarshal([]byte(files["meta-data"]), &meta))
	require.Equal(t, map[string]string{"instance-id": "nb-srv-7-1", "local-hostname": "web"}, meta)

	var net struct {
		Version   int `yaml:"version"`
		Ethernets map[string]struct {
			Match struct {
				MAC string `yaml:"macaddress"`
			} `yaml:"match"`
			SetName   string   `yaml:"set-name"`
			DHCP4     bool     `yaml:"dhcp4"`
			DHCP6     bool     `yaml:"dhcp6"`
			Addresses []string `yaml:"addresses"`
			Routes    []struct {
				To  string `yaml:"to"`
				Via string `yaml:"via"`
			} `yaml:"routes"`
			Nameservers struct {
				Addresses []string `yaml:"addresses"`
			} `yaml:"nameservers"`
		} `yaml:"ethernets"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(files["network-config"]), &net), files["network-config"])
	require.Equal(t, 2, net.Version)
	require.Len(t, net.Ethernets, 1)
	for _, eth := range net.Ethernets {
		require.Equal(t, "bc:24:11:0a:1b:2c", eth.Match.MAC)
		require.Equal(t, []string{"10.0.0.10/24", "2001:db8::10/64"}, eth.Addresses)
		require.Len(t, eth.Routes, 2)
		require.Equal(t, "0.0.0.0/0", eth.Routes[0].To)
		require.Equal(t, "10.0.0.1", eth.Routes[0].Via)
		require.Equal(t, "::/0", eth.Routes[1].To)
		require.Equal(t, "2001:db8::1", eth.Routes[1].Via)
		require.Equal(t, []string{"1.1.1.1", "2606:4700:4700::1111"}, eth.Nameservers.Addresses)
		require.False(t, eth.DHCP4)
	}

	require.True(t, strings.HasPrefix(files["user-data"], "#cloud-config\n"), files["user-data"])
	var ud map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(files["user-data"]), &ud))
	require.Equal(t, []any{keyA}, ud["ssh_authorized_keys"])
}

func userData(t *testing.T, in cloudinit.Input) string {
	t.Helper()
	_, files := readISO(t, in)
	return files["user-data"]
}

func TestUserDataMergesKeys(t *testing.T) {
	in := input()
	in.SSHKeys = []string{keyA, keyB}
	in.UserData = "#cloud-config\npackages: [htop]\nssh_authorized_keys:\n  - " + keyB + "\n"
	ud := userData(t, in)
	require.True(t, strings.HasPrefix(ud, "#cloud-config\n"), ud)
	var got struct {
		Packages []string `yaml:"packages"`
		Keys     []string `yaml:"ssh_authorized_keys"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(ud), &got), ud)
	require.Equal(t, []string{"htop", "qemu-guest-agent"}, got.Packages)
	require.Equal(t, []string{keyB, keyA}, got.Keys, "existing keys kept, new ones appended without duplicates")

	in.UserData = "#cloud-config\n"
	require.NoError(t, yaml.Unmarshal([]byte(userData(t, in)), &got))
	require.Equal(t, []string{keyA, keyB}, got.Keys)

	in.UserData = "#cloud-config\n- not\n- a map\n"
	_, err := cloudinit.Build(in)
	require.Error(t, err)
}

func TestNoKeysNoKeyList(t *testing.T) {
	for _, ud := range []string{"", "#cloud-config\n", "#cloud-config\npackages: [htop]\n", "#!/bin/sh\necho hi\n"} {
		in := input()
		in.SSHKeys = nil
		in.UserData = ud
		require.NotContains(t, userData(t, in), "ssh_authorized_keys", ud)
	}
}

func TestUserDataScriptBecomesMultipart(t *testing.T) {
	in := input()
	in.UserData = "#!/bin/sh\necho hi\n"
	ud := userData(t, in)
	header, rest, ok := strings.Cut(ud, "\n\n")
	require.True(t, ok, ud)
	var ct string
	for _, l := range strings.Split(header, "\n") {
		if v, ok := strings.CutPrefix(l, "Content-Type: "); ok {
			ct = v
		}
	}
	mt, params, err := mime.ParseMediaType(ct)
	require.NoError(t, err)
	require.Equal(t, "multipart/mixed", mt)
	mr := multipart.NewReader(strings.NewReader(rest), params["boundary"])
	var types, bodies []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		b, err := io.ReadAll(p)
		require.NoError(t, err)
		if p.Header.Get("Content-Transfer-Encoding") == "base64" {
			b, err = base64.StdEncoding.DecodeString(strings.ReplaceAll(string(b), "\r\n", ""))
			require.NoError(t, err)
		}
		mt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		types = append(types, mt)
		bodies = append(bodies, string(b))
	}
	require.Equal(t, []string{"text/cloud-config", "text/x-shellscript"}, types)
	require.Contains(t, bodies[0], keyA)
	require.Equal(t, in.UserData, bodies[1])
}

func TestNetworkConfigFloating(t *testing.T) {
	in := input()
	in.Floating = []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("2001:db8:1::7")}
	_, files := readISO(t, in)
	const want = `ethernets:
    eth0:
        match:
            macaddress: bc:24:11:0a:1b:2c
        set-name: eth0
        dhcp4: false
        dhcp6: false
        addresses:
            - 10.0.0.10/24
            - 2001:db8::10/64
            - 192.0.2.7/32
            - 2001:db8:1::7/128
        routes:
            - to: 0.0.0.0/0
              via: 10.0.0.1
            - to: ::/0
              via: 2001:db8::1
        nameservers:
            addresses:
                - 1.1.1.1
                - 2606:4700:4700::1111
version: 2
`
	require.Equal(t, want, files["network-config"])
}

func TestNetworkFingerprintStable(t *testing.T) {
	fp, err := cloudinit.NetworkFingerprint(input())
	require.NoError(t, err)
	again, err := cloudinit.NetworkFingerprint(input())
	require.NoError(t, err)
	require.Equal(t, fp, again)

	in := input()
	in.Floating = []netip.Addr{netip.MustParseAddr("203.0.113.5")}
	withFIP, err := cloudinit.NetworkFingerprint(in)
	require.NoError(t, err)
	require.NotEqual(t, fp, withFIP)

	in = input()
	in.Hostname, in.UserData, in.InstanceID = "other", "#!/bin/sh\necho hi\n", "nb-srv-7-9"
	same, err := cloudinit.NetworkFingerprint(in)
	require.NoError(t, err)
	require.Equal(t, fp, same)

	in = input()
	in.Private = []cloudinit.PrivateNIC{{MAC: "BC:24:11:AA:00:01", Index: 1, Addr: netip.MustParsePrefix("10.9.0.2/24"), MTU: 1500}}
	withPriv, err := cloudinit.NetworkFingerprint(in)
	require.NoError(t, err)
	require.NotEqual(t, fp, withPriv)
}

// These values are stored for servers, backups and snapshots. If they change, every seed ISO is written again and older
// backups look like they come from another network.
func TestNetworkHashesNeverChange(t *testing.T) {
	fp, err := cloudinit.NetworkFingerprint(input())
	require.NoError(t, err)
	require.Equal(t, "7dd656d4761dca8008caa4157ef1bb1bf865010539899f6136da3ed48c771428", fp)
	in := input()
	in.NetRefresh = true
	require.Equal(t, "12bebe6843363ec4f69e1a1336051faa1e44782f5ff38b833fd54a2d5b90310a", cloudinit.NetHash(in))
}

func TestNetworkConfigPrivate(t *testing.T) {
	in := input()
	in.Private = []cloudinit.PrivateNIC{
		{MAC: "BC:24:11:AA:00:01", Index: 1, Addr: netip.MustParsePrefix("10.9.0.2/24"), MTU: 1450},
		{MAC: "BC:24:11:AA:00:02", Index: 2, Addr: netip.MustParsePrefix("172.16.0.5/16"), MTU: 1500},
	}
	_, files := readISO(t, in)
	const want = `ethernets:
    eth0:
        match:
            macaddress: bc:24:11:0a:1b:2c
        set-name: eth0
        dhcp4: false
        dhcp6: false
        addresses:
            - 10.0.0.10/24
            - 2001:db8::10/64
        routes:
            - to: 0.0.0.0/0
              via: 10.0.0.1
            - to: ::/0
              via: 2001:db8::1
        nameservers:
            addresses:
                - 1.1.1.1
                - 2606:4700:4700::1111
    eth1:
        match:
            macaddress: bc:24:11:aa:00:01
        set-name: eth1
        dhcp4: false
        dhcp6: false
        addresses:
            - 10.9.0.2/24
        mtu: 1450
    eth2:
        match:
            macaddress: bc:24:11:aa:00:02
        set-name: eth2
        dhcp4: false
        dhcp6: false
        addresses:
            - 172.16.0.5/16
version: 2
`
	require.Equal(t, want, files["network-config"])
}

func TestVendorDataWhenNetRefresh(t *testing.T) {
	in := input()
	in.NetRefresh = true
	_, files := readISO(t, in)
	require.Len(t, files, 4)
	require.Equal(t, "#cloud-config\nupdates:\n  network:\n    when: [boot]\n", files["vendor-data"])

	in.NetRefresh = false
	_, files = readISO(t, in)
	require.NotContains(t, files, "vendor-data")
}

func TestNetHashChangesWithFloating(t *testing.T) {
	in := input()
	h := cloudinit.NetHash(in)
	require.Len(t, h, 64)
	require.Equal(t, h, cloudinit.NetHash(input()))

	other := input()
	other.InstanceID, other.UserData, other.SSHKeys = "nb-srv-7-9", "#!/bin/sh\n", []string{keyB}
	require.Equal(t, h, cloudinit.NetHash(other), "only network-config and vendor-data count")

	in.Floating = []netip.Addr{netip.MustParseAddr("192.0.2.7")}
	require.NotEqual(t, h, cloudinit.NetHash(in))

	refresh := input()
	refresh.NetRefresh = true
	require.NotEqual(t, h, cloudinit.NetHash(refresh))
}

var agentCmd = []any{"sh", "-c", cloudinit.StartAgent}

func parseCfg(t *testing.T, s string) map[string]any {
	t.Helper()
	var got map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(s), &got), s)
	return got
}

func TestAgentBlockEmptyUserData(t *testing.T) {
	got := parseCfg(t, userData(t, input()))
	require.Equal(t, []any{"qemu-guest-agent"}, got["packages"])
	require.Equal(t, []any{agentCmd}, got["runcmd"])
}

func TestAgentBlockMergesLists(t *testing.T) {
	in := input()
	in.UserData = "#cloud-config\npackages: [curl]\nruncmd: [\"echo hi\"]\n"
	got := parseCfg(t, userData(t, in))
	require.Equal(t, []any{"curl", "qemu-guest-agent"}, got["packages"])
	require.Equal(t, []any{"echo hi", agentCmd}, got["runcmd"])

	in.UserData = "#cloud-config\npackages: [qemu-guest-agent]\n"
	got = parseCfg(t, userData(t, in))
	require.Equal(t, []any{"qemu-guest-agent"}, got["packages"])
}

func TestAgentBlockSkipsNonListKeys(t *testing.T) {
	in := input()
	in.UserData = "#cloud-config\npackages: curl\nruncmd: {a: b}\n"
	_, err := cloudinit.Build(in)
	require.NoError(t, err)
	require.NoError(t, cloudinit.ValidateUserData(in.UserData))
	got := parseCfg(t, userData(t, in))
	require.Equal(t, "curl", got["packages"])
	require.Equal(t, map[string]any{"a": "b"}, got["runcmd"])
}

func TestAgentBlockMultipart(t *testing.T) {
	in := input()
	in.UserData = "#!/bin/sh\necho hi\n"
	header, rest, ok := strings.Cut(userData(t, in), "\n\n")
	require.True(t, ok)
	_, params, err := mime.ParseMediaType(strings.TrimPrefix(strings.Split(header, "\n")[0], "Content-Type: "))
	require.NoError(t, err)
	p, err := multipart.NewReader(strings.NewReader(rest), params["boundary"]).NextPart()
	require.NoError(t, err)
	b, err := io.ReadAll(p)
	require.NoError(t, err)
	got := parseCfg(t, string(b))
	require.Equal(t, []any{"qemu-guest-agent"}, got["packages"])
	require.Equal(t, []any{agentCmd}, got["runcmd"])
}

const sshdDropIn = "/etc/ssh/sshd_config.d/00-nebla.conf"

// requireRootPassword checks that boot commands before the member's set and expire root's hash, once per instance.
func requireRootPassword(t *testing.T, got map[string]any, ud string) {
	t.Helper()
	cmds, _ := got["bootcmd"].([]any)
	require.GreaterOrEqual(t, len(cmds), 3, ud)
	set, _ := cmds[0].([]any)
	require.Len(t, set, 8, ud)
	require.Equal(t, []any{"cloud-init-per", "instance", "nebla-root-password", "sh", "-c"}, set[:5], ud)
	require.Equal(t, []any{"sh", "$y$h"}, set[6:], ud)
	require.Equal(t, "export NEBLA_STATUS=$?", cmds[1], ud)
	allow, _ := cmds[2].([]any)
	require.Len(t, allow, 3, ud)
	require.Equal(t, []any{"sh", "-c"}, allow[:2], ud)
	require.NotContains(t, got, "ssh_pwauth", ud)
	require.Contains(t, got["write_files"], rootLoginFile, ud)
}

var rootLoginFile = map[string]any{"path": sshdDropIn, "permissions": "0600", "content": "PermitRootLogin yes\nPasswordAuthentication yes\nKbdInteractiveAuthentication no\n"}

func withPassword(ud string) cloudinit.Input {
	in := input()
	in.UserData = ud
	in.RootPasswordHash = "$y$h"
	return in
}

func multipartBodies(t *testing.T, ud string) []string {
	t.Helper()
	header, rest, ok := strings.Cut(ud, "\n\n")
	require.True(t, ok, ud)
	_, params, err := mime.ParseMediaType(strings.TrimPrefix(strings.Split(header, "\n")[0], "Content-Type: "))
	require.NoError(t, err)
	mr := multipart.NewReader(strings.NewReader(rest), params["boundary"])
	var bodies []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return bodies
		}
		require.NoError(t, err)
		b, err := io.ReadAll(p)
		require.NoError(t, err)
		bodies = append(bodies, string(b))
	}
}

func TestRootPasswordEmptyUserData(t *testing.T) {
	for _, ud := range []string{"", "#cloud-config\n", "#cloud-config\nnull\n"} {
		got := parseCfg(t, userData(t, withPassword(ud)))
		requireRootPassword(t, got, ud)
		require.Equal(t, []any{rootLoginFile}, got["write_files"], ud)
	}
}

func TestRootPasswordMergesCloudConfig(t *testing.T) {
	got := parseCfg(t, userData(t, withPassword("#cloud-config\nwrite_files:\n  - path: /etc/motd\n    content: hi\nruncmd: [\"echo hi\"]\nbootcmd: [\"echo boot\"]\n")))
	require.Equal(t, []any{rootLoginFile, map[string]any{"path": "/etc/motd", "content": "hi"}}, got["write_files"])
	require.Equal(t, []any{"echo hi", agentCmd}, got["runcmd"])
	require.Len(t, got["bootcmd"], 4)
	require.Equal(t, "echo boot", got["bootcmd"].([]any)[3])
	requireRootPassword(t, got, "")
}

func TestRootPasswordMemberLists(t *testing.T) {
	for _, v := range []string{"", " ~", " []", " echo hi", " {a: b}"} {
		ud := "#cloud-config\nbootcmd:" + v + "\nwrite_files:" + v + "\n"
		requireRootPassword(t, parseCfg(t, userData(t, withPassword(ud))), ud)
	}
}

func TestRootPasswordMultipart(t *testing.T) {
	script := "#!/bin/sh\necho hi\n"
	bodies := multipartBodies(t, userData(t, withPassword(script)))
	require.Len(t, bodies, 3)
	require.NotContains(t, bodies[0], "bootcmd")
	got := parseCfg(t, bodies[2])
	requireRootPassword(t, got, "")
	require.Equal(t, []any{rootLoginFile}, got["write_files"])
	require.Equal(t, script, bodies[1])
}

func TestNoRootPasswordUnchanged(t *testing.T) {
	for _, ud := range []string{"", "#cloud-config\npackages: [htop]\n", "#!/bin/sh\necho hi\n"} {
		in := input()
		in.UserData = ud
		got := userData(t, in)
		for _, key := range []string{"bootcmd", "ssh_pwauth", "write_files"} {
			require.NotContains(t, got, key, ud)
		}
	}
}

func TestRootPasswordScriptsParse(t *testing.T) {
	got := parseCfg(t, userData(t, withPassword("")))
	cmds := got["bootcmd"].([]any)
	for _, script := range []string{cmds[0].([]any)[5].(string), cmds[2].([]any)[2].(string)} {
		out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput()
		require.NoError(t, err, "%s\n%s", out, script)
	}
}

var clearedLoginFile = map[string]any{"path": sshdDropIn, "permissions": "0600", "content": "# Nebla: no root password on this server\n"}

func withClear(ud string) cloudinit.Input {
	in := input()
	in.UserData = ud
	in.ClearRootLogin = true
	return in
}

func TestClearRootLogin(t *testing.T) {
	for _, ud := range []string{"", "#cloud-config\n", "#cloud-config\nwrite_files:\n", "#cloud-config\nwrite_files: ~\n", "#cloud-config\nwrite_files: nope\n"} {
		got := parseCfg(t, userData(t, withClear(ud)))
		require.Equal(t, []any{clearedLoginFile}, got["write_files"], ud)
		require.NotContains(t, got, "bootcmd", ud)
		require.NotContains(t, got, "ssh_pwauth", ud)
	}
	member := map[string]any{"path": "/etc/motd", "content": "hi"}
	got := parseCfg(t, userData(t, withClear("#cloud-config\nwrite_files:\n  - path: /etc/motd\n    content: hi\n")))
	require.Equal(t, []any{clearedLoginFile, member}, got["write_files"])
	got = parseCfg(t, userData(t, withClear("#cloud-config\nx: &a [{path: /etc/motd, content: hi}]\nwrite_files: *a\n")))
	require.Equal(t, []any{clearedLoginFile, member}, got["write_files"])
	require.Equal(t, []any{member}, got["x"])
	got = parseCfg(t, userData(t, withClear("#cloud-config\nx: &a {write_files: [{path: /etc/motd, content: hi}]}\n<<: *a\n")))
	require.Equal(t, []any{clearedLoginFile, member}, got["write_files"])
}

func TestClearRootLoginKeepsAnchoredList(t *testing.T) {
	got := parseCfg(t, userData(t, withClear("#cloud-config\nwrite_files: &a [{path: /etc/motd, content: hi}]\nx: *a\n")))
	member := map[string]any{"path": "/etc/motd", "content": "hi"}
	require.Equal(t, []any{clearedLoginFile, member}, got["write_files"])
	require.Equal(t, []any{member}, got["x"])
}

func TestClearRootLoginMultipart(t *testing.T) {
	ud := "## template: jinja\n#cloud-config\nwrite_files: [{path: /etc/motd, content: hi}]\n"
	raw := userData(t, withClear(ud))
	bodies := multipartBodies(t, raw)
	require.Len(t, bodies, 3)
	require.Equal(t, ud, bodies[1])
	require.Equal(t, map[string]any{"write_files": []any{clearedLoginFile}}, parseCfg(t, bodies[2]))
	require.Equal(t, 1, strings.Count(raw, "X-Merge-Type: list(prepend)+dict(no_replace,recurse_list)+str()\r\n"))
}

func TestClearRootLoginIgnoredWithPassword(t *testing.T) {
	for _, ud := range []string{"", "#cloud-config\npackages: [htop]\n"} {
		in := withPassword(ud)
		in.ClearRootLogin = true
		require.Equal(t, userData(t, withPassword(ud)), userData(t, in), ud)
	}
}

func TestRootPasswordNotInNetHash(t *testing.T) {
	require.Equal(t, cloudinit.NetHash(input()), cloudinit.NetHash(withPassword("")))
}

func TestSetsLogin(t *testing.T) {
	for _, key := range []string{"ssh_authorized_keys", "users", "chpasswd", "password", "ssh_pwauth"} {
		require.True(t, cloudinit.SetsLogin("#cloud-config\npackages: [htop]\n"+key+": x\n"), key)
	}
	for _, ud := range []string{
		"",
		"#!/bin/sh\npassword: x\n",
		"password: x\n",
		"#cloud-config\n",
		"#cloud-config\npackages: [htop]\n",
		"#cloud-config\nphone_home: {password: x}\n",
		"#cloud-config\n- password\n",
		"#cloud-config\npassword: [\n",
	} {
		require.False(t, cloudinit.SetsLogin(ud), ud)
	}
}

func TestValidateUserDataLists(t *testing.T) {
	for _, key := range []string{"bootcmd", "write_files"} {
		for _, v := range []string{"echo hi", "{a: b}", "3"} {
			require.EqualError(t, cloudinit.ValidateUserData("#cloud-config\n"+key+": "+v+"\n"), "cloudinit: "+key+" must be a list")
		}
		require.Error(t, cloudinit.ValidateUserData("#cloud-config\nx: &a hi\n"+key+": *a\n"))
		for _, v := range []string{"", "~", "[]", "[a]"} {
			require.NoError(t, cloudinit.ValidateUserData("#cloud-config\n"+key+": "+v+"\n"), v)
		}
		require.NoError(t, cloudinit.ValidateUserData("#cloud-config\nx: &a [a]\n"+key+": *a\n"))
	}
	require.NoError(t, cloudinit.ValidateUserData("## template: jinja\n#cloud-config\nbootcmd: hi\n"))
}

// normalized drops what may differ from the base commit: the random boundary and an empty key list.
func normalized(ud string) string {
	if first, _, _ := strings.Cut(ud, "\n"); strings.HasPrefix(first, "Content-Type: multipart/") {
		_, params, _ := mime.ParseMediaType(strings.TrimPrefix(first, "Content-Type: "))
		ud = strings.ReplaceAll(ud, params["boundary"], "BOUNDARY")
	}
	ud = startAgentRE.ReplaceAllString(ud, "[systemctl, enable, --now, qemu-guest-agent]")
	return strings.ReplaceAll(ud, "ssh_authorized_keys: []\n", "")
}

// startAgentRE matches the command that starts the agent, which was a plain systemctl call before it retried.
var startAgentRE = regexp.MustCompile(`\[sh, -c, "for i in (?:[^"\\]|\\.)*"\]`)

// testdata/base holds what commit 85b00ca0, before root passwords, wrote for these inputs.
func TestNoRootLoginMatchesBase(t *testing.T) {
	for name, ud := range map[string]string{
		"empty": "", "null": "#cloud-config\nnull\n", "script": "#!/bin/sh\necho hi\n",
		"jinja":   "## template: jinja\n#cloud-config\nbootcmd: [hi]\n",
		"config":  "#cloud-config\n# note\nusers: [default]\npackages: [htop]\nbootcmd: [\"echo hi\"]\nwrite_files:\n  - {path: /etc/motd, content: hi}\n",
		"nulls":   "#cloud-config\nbootcmd:\nwrite_files: ~\npackages:\nruncmd:\n",
		"scalars": "#cloud-config\nbootcmd: hi\nwrite_files: hi\npackages: hi\nruncmd: hi\n",
		"anchors": "#cloud-config\nx: &a [\"echo hi\"]\nbootcmd: *a\nruncmd: *a\n",
	} {
		for suffix, keys := range map[string][]string{"keyed": {keyA, keyB}, "keyless": nil} {
			in := input()
			in.UserData, in.SSHKeys = ud, keys
			got := normalized(userData(t, in))
			path := "testdata/base/" + name + "-" + suffix
			want, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, string(want), got, path)
		}
	}
}

// requireNoAnchors checks that nothing in ud is an anchor or alias, so none can be repeated or missing.
func requireNoAnchors(t *testing.T, ud string) {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(ud), &doc), ud)
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		require.Empty(t, n.Anchor, ud)
		require.NotEqual(t, yaml.AliasNode, n.Kind, ud)
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
}

func TestRootLoginResolvesAnchors(t *testing.T) {
	motd := map[string]any{"path": "/etc/motd", "content": "hi"}
	for name, tc := range map[string]struct {
		ud, key string
		want    []any
	}{
		"own list":     {"write_files: &a [&b {path: /etc/motd, content: hi}]\ny: *a\nz: *b\n", "write_files", []any{motd}},
		"aliased list": {"x: &a [&b {path: /etc/motd, content: hi}, *b]\nwrite_files: *a\n", "write_files", []any{motd, motd}},
		"bootcmd":      {"x: &a [&b [echo, &c hi], *c]\nbootcmd: *a\nz: *b\n", "bootcmd", []any{[]any{"echo", "hi"}, "hi"}},
		"merged":       {"x: &m {write_files: &a [&b {path: /etc/motd, content: hi}]}\n<<: *m\ny: *a\nz: *b\n", "write_files", []any{motd}},
		"merged list":  {"x: &m {write_files: [&b {path: /etc/motd, content: hi}]}\ny: &n {z: *b}\n<<: [*n, *m]\n", "write_files", []any{motd}},
		"comments":     {"x: &a\n  # one\n  - echo hi # two\nbootcmd: *a\ny: [*a, *a]\n", "bootcmd", []any{"echo hi"}},
		"redefined":    {"x: &a [one]\ny: &a [two]\nbootcmd: *a\n", "bootcmd", []any{"two"}},
	} {
		t.Run(name, func(t *testing.T) {
			ud := "#cloud-config\n" + tc.ud
			require.NoError(t, cloudinit.ValidateUserData(ud))
			before := parseCfg(t, ud)
			for _, in := range []cloudinit.Input{withPassword(ud), withClear(ud)} {
				out := userData(t, in)
				requireNoAnchors(t, out)
				got := parseCfg(t, out)
				if in.RootPasswordHash != "" {
					requireRootPassword(t, got, ud)
				} else {
					require.Equal(t, []any{keyA}, got["ssh_authorized_keys"])
				}
				if in.RootPasswordHash != "" || tc.key == "write_files" {
					list := got[tc.key].([]any)
					require.Equal(t, tc.want, list[len(list)-len(tc.want):])
				}
				for _, k := range []string{"x", "y", "z"} {
					require.Equal(t, before[k], got[k], k)
				}
			}
		})
	}
}

func TestExcessiveAliasesRefused(t *testing.T) {
	bomb := "#cloud-config\na0: &a0 [x, x]\n"
	for i := 1; i < 40; i++ {
		bomb += fmt.Sprintf("a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1)
	}
	big := "#cloud-config\nx: &a " + strings.Repeat("x", 20000) + "\ny: [" + strings.Repeat("*a, ", 5000) + "]\n"
	for name, ud := range map[string]string{
		"self": "#cloud-config\nx: &a [*a]\n", "nested self": "#cloud-config\nbootcmd: &a [{b: *a}]\n", "bomb": bomb, "big": big,
	} {
		require.Error(t, cloudinit.ValidateUserData(ud), name)
		_, err := cloudinit.Build(withPassword(ud))
		require.Error(t, err, name)
		in := input()
		in.UserData = ud
		_, err = cloudinit.Build(in)
		require.NoError(t, err, "saved user data still builds without a root login: %s", name)
	}
}

// TestRootPasswordFailureReported runs the boot commands as cloud-init does, with stand-ins for the guest's tools.
func TestRootPasswordFailureReported(t *testing.T) {
	for name, tc := range map[string]struct {
		chpasswd, passwd string
		status           int
	}{"works": {"exit 0", "exit 0", 0}, "chpasswd": {"exit 3", "exit 0", 3}, "passwd": {"exit 0", "exit 4", 4}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for tool, body := range map[string]string{"cloud-init-per": `shift 2; "$@"`, "chpasswd": "cat >/dev/null; " + tc.chpasswd, "passwd": tc.passwd} {
				require.NoError(t, os.WriteFile(dir+"/"+tool, []byte("#!/bin/sh\n"+body+"\n"), 0o755))
			}
			script := "#!/bin/sh\n"
			for _, c := range parseCfg(t, userData(t, withPassword("")))["bootcmd"].([]any) {
				if line, ok := c.(string); ok {
					script += line + "\n"
					continue
				}
				for _, w := range c.([]any) {
					script += "'" + strings.ReplaceAll(w.(string), "'", `'"'"'`) + "' "
				}
				script += "\n"
			}
			cmd := exec.Command("sh", "-c", script)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, _ := cmd.CombinedOutput()
			require.Equal(t, tc.status, cmd.ProcessState.ExitCode(), string(out))
			require.Equal(t, tc.status != 0, strings.Contains(string(out), "nebla: root's password was not set up"), string(out))
			require.NotContains(t, string(out), "$y$h")
		})
	}
}

// nested is a doubly aliased list of items under depth sequences.
func nested(items, copies, depth int, item string) string {
	return "#cloud-config\na: &a\n" + strings.Repeat("- "+item+"\n", items) + "b: &b\n" + strings.Repeat("- *a\n", copies) +
		"c:\n  " + strings.Repeat("- ", depth) + "*b\n"
}

func TestDeepAliasesRefused(t *testing.T) {
	for name, ud := range map[string]string{
		"list": nested(500, 55, 9000, "x"), "lines": nested(1, 200, 5000, `"`+strings.Repeat(`\n`, 500)+`"`),
		"no alias": "#cloud-config\n" + strings.Repeat("? ", 9000) + "a\n",
	} {
		require.Less(t, len(ud), 32<<10)
		require.Error(t, cloudinit.ValidateUserData(ud), name)
		_, err := cloudinit.Build(withPassword(ud))
		require.Error(t, err, name)
	}
}

// Whatever validation accepts has to build, and to stay within what the alias limit allows.
func TestAcceptedAliasesStaySmall(t *testing.T) {
	deep := func(item string, items, depth int) func(int) string {
		return func(n int) string { return nested(items, n, depth, item) }
	}
	for name, shape := range map[string]func(n int) string{
		"wide": deep("x", 500, 1), "deep": deep("x", 60, 500), "deeper": deep("x", 5, 900), "maps": deep("{a: b}", 50, 500),
		"lines": deep(`"`+strings.Repeat(`\n`, 50)+`"`, 1, 500), "literal": deep("|\n   "+strings.Repeat("a\n   ", 50), 1, 500),
		"escapes": deep(`"`+strings.Repeat(`\x01`, 500)+`"`, 1, 1), "quotes": deep(`"`+strings.Repeat("'", 500)+`#: "`, 1, 1),
		"tags":   deep("!<tag:"+strings.Repeat("%01", 300)+"> x", 1, 1),
		"keys":   func(n int) string { return "#cloud-config\n" + strings.Repeat("? ", n) + "a\n" },
		"runcmd": func(n int) string { return "#cloud-config\nruncmd: &r [ls]\ny: [" + strings.Repeat("*r, ", n) + "]\n" },
		"packages": func(n int) string {
			return "#cloud-config\npackages: &r [ls]\ny: [" + strings.Repeat("*r, ", n) + "]\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			most := sort.Search(32<<10, func(n int) bool {
				ud := shape(n + 1)
				return len(ud) > 32<<10 || cloudinit.ValidateUserData(ud) != nil
			})
			require.NotZero(t, most)
			ud := shape(most)
			for _, in := range []cloudinit.Input{withPassword(ud), withClear(ud)} {
				out := userData(t, in)
				t.Logf("%d copies, %d bytes in, %d out", most, len(ud), len(out))
				require.Less(t, len(out), 2<<20+8<<10)
				requireNoAnchors(t, out)
			}
		})
	}
}

// commented is n comment lines in each place a comment can go, under depth sequences.
func commented(depth, n int) map[string]string {
	lines := strings.Repeat("#\n", n)
	open := "#cloud-config\nc:\n  " + strings.Repeat("- ", depth)
	pad := strings.Repeat(" ", 2*depth+2)
	return map[string]string{
		"head":     open + "\n" + lines + pad + "a\n",
		"foot":     open + "a\n" + strings.Repeat(pad+"#\n", n),
		"map head": open + "k: v\n" + lines + pad + "l: v\n",
		"map foot": open + "k: v\n" + lines + "\n" + pad + "l: v\n",
		"line":     open + "a #" + strings.Repeat("x", n) + "\n",
	}
}

func TestDeepCommentsRefusedOrSmall(t *testing.T) {
	for _, depth := range []int{1, 100, 500, 650} {
		for _, n := range []int{1, 100, 1000, 14000} {
			for name, ud := range commented(depth, n) {
				if len(ud) > 32<<10 || cloudinit.ValidateUserData(ud) != nil {
					continue
				}
				for _, in := range []cloudinit.Input{input(), withPassword(""), withClear("")} {
					in.UserData = ud
					require.Less(t, len(userData(t, in)), 2<<20+8<<10, "%s: depth %d, %d lines", name, depth, n)
				}
			}
		}
	}
	require.Error(t, cloudinit.ValidateUserData(commented(500, 14000)["head"]))
	require.NoError(t, cloudinit.ValidateUserData(commented(1, 14000)["head"]), "ordinary comments are fine")
	require.NoError(t, cloudinit.ValidateUserData("#cloud-config\nx: &a\n  # "+strings.Repeat("c", 1000)+"\n  - b\ny: ["+
		strings.Repeat("*a, ", 2000)+"]\n"), "copies lose their comments, so those don't count")
}

func TestCopiedNullStaysNull(t *testing.T) {
	for _, ud := range []string{"x: &n\ny: [*n, a]\n", "y: [&n , a]\nx: *n\n", "x: &n ~\ny: [*n, a]\n"} {
		got := parseCfg(t, userData(t, withClear("#cloud-config\n"+ud)))
		require.Equal(t, []any{nil, "a"}, got["y"], ud)
		require.Nil(t, got["x"], ud)
	}
}

func TestDenseUserDataAccepted(t *testing.T) {
	for _, ud := range []string{
		"runcmd: [" + strings.Repeat("a,", 16000) + "a]\n", "runcmd:\n" + strings.Repeat("- a\n", 8000),
		"a: {b: {c: {d: {e: [" + strings.Repeat("1,", 16000) + "1]}}}}\n", "a:\n" + strings.Repeat("  - {b: [c, d]}\n", 1900),
	} {
		require.NoError(t, cloudinit.ValidateUserData("#cloud-config\n"+ud))
	}
}
