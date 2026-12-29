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

// Package cloudinit builds NoCloud seed ISOs.
package cloudinit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/netip"
	"net/textproto"
	"slices"
	"strings"

	"github.com/kdomanski/iso9660"
	"github.com/nebla-cloud/nebla/internal/ipam"
	"go.yaml.in/yaml/v4"
)

const cloudConfigHeader = "#cloud-config"

// vendorData opts the guest into re-applying network-config on every boot.
const vendorData = cloudConfigHeader + "\nupdates:\n  network:\n    when: [boot]\n"

type Input struct {
	InstanceID, Hostname string
	SSHKeys              []string
	UserData             string
	MAC                  string
	IPs                  []ipam.Assignment
	// Floating are extra single addresses on eth0, with no routes.
	Floating []netip.Addr
	// Private are the server's private NICs, eth1 and up.
	Private []PrivateNIC
	// NetRefresh writes vendor-data that re-applies network-config on boot.
	NetRefresh bool
	// RootPasswordHash lets root log in with this password, to be changed at first login; "" sets none.
	RootPasswordHash string
	// ClearRootLogin empties the sshd settings an earlier root password left on the disk; ignored with RootPasswordHash.
	ClearRootLogin bool
	// AppScript is a bash script that installs an app once, after first boot; "" for none. It is not part of NetHash.
	AppScript string
	// AppPassword reaches the script as NEBLA_APP_PASSWORD; "" for none.
	AppPassword string
}

func (in Input) rootLogin() rootLogin {
	return rootLogin{hash: in.RootPasswordHash, clear: in.ClearRootLogin}
}

// rootLogin is what first boot does about root's password login; the zero value leaves it alone.
type rootLogin struct {
	hash  string
	clear bool
}

// PrivateNIC is one private NIC: matched by MAC, addressed inside its network's range.
type PrivateNIC struct {
	MAC   string
	Index int
	Addr  netip.Prefix
	MTU   int
}

func (in Input) vendorData() []byte {
	if !in.NetRefresh {
		return nil
	}
	return []byte(vendorData)
}

// NetHash is the hex sha256 of the network settings and vendor-data Build writes; "" if they can't render.
func NetHash(in Input) string {
	netcfg, err := hashedNetworkConfig(in)
	if err != nil {
		return ""
	}
	h := sha256.New()
	h.Write(netcfg)
	h.Write([]byte{0})
	h.Write(in.vendorData())
	return hex.EncodeToString(h.Sum(nil))
}

// Build returns a NoCloud ISO (label cidata) with meta-data, network-config, user-data and, with NetRefresh, vendor-data.
func Build(in Input) (io.Reader, error) {
	meta, err := yaml.Marshal(map[string]string{"instance-id": in.InstanceID, "local-hostname": in.Hostname})
	if err != nil {
		return nil, err
	}
	netcfg, err := networkConfig(in)
	if err != nil {
		return nil, err
	}
	ud, err := userData(in.UserData, in.SSHKeys, in.rootLogin())
	if err != nil {
		return nil, err
	}
	w, err := iso9660.NewWriter()
	if err != nil {
		return nil, err
	}
	defer w.Cleanup()
	files := map[string][]byte{"meta-data": meta, "network-config": netcfg, "user-data": ud}
	vd, err := in.seedVendorData()
	if err != nil {
		return nil, err
	}
	if vd != nil {
		files["vendor-data"] = vd
	}
	for name, b := range files {
		if err := w.AddFile(bytes.NewReader(b), name); err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	if err := w.WriteTo(&out, "cidata"); err != nil {
		return nil, err
	}
	return &out, nil
}

type route struct {
	To  string `yaml:"to"`
	Via string `yaml:"via"`
}

type ethernet struct {
	Match       map[string]string   `yaml:"match"`
	SetName     string              `yaml:"set-name"`
	DHCP4       bool                `yaml:"dhcp4"`
	DHCP6       bool                `yaml:"dhcp6"`
	Addresses   []string            `yaml:"addresses,omitempty"`
	Routes      []route             `yaml:"routes,omitempty"`
	Nameservers map[string][]string `yaml:"nameservers,omitempty"`
	MTU         int                 `yaml:"mtu,omitempty"`
}

// networkConfig is the seed's network-config. Default routes are written as a range: some cloud-init versions reject
// the word "default" and leave the server without a network.
func networkConfig(in Input) ([]byte, error) {
	return renderNetwork(in, func(gw netip.Addr) string {
		if gw.Is4() {
			return "0.0.0.0/0"
		}
		return "::/0"
	})
}

// hashedNetworkConfig keeps the older "default" spelling, so hashes stored for existing servers, backups and snapshots
// still match.
func hashedNetworkConfig(in Input) ([]byte, error) {
	return renderNetwork(in, func(netip.Addr) string { return "default" })
}

func renderNetwork(in Input, defaultRoute func(gateway netip.Addr) string) ([]byte, error) {
	eth := ethernet{Match: map[string]string{"macaddress": strings.ToLower(in.MAC)}, SetName: "eth0"}
	var dns []string
	for _, a := range in.IPs {
		eth.Addresses = append(eth.Addresses, fmt.Sprintf("%s/%d", a.IP, a.Prefix))
		if a.Gateway.IsValid() {
			eth.Routes = append(eth.Routes, route{To: defaultRoute(a.Gateway), Via: a.Gateway.String()})
		}
		for _, d := range a.DNS {
			if s := d.String(); !slices.Contains(dns, s) {
				dns = append(dns, s)
			}
		}
	}
	for _, a := range in.Floating {
		eth.Addresses = append(eth.Addresses, netip.PrefixFrom(a, a.BitLen()).String())
	}
	if len(dns) > 0 {
		eth.Nameservers = map[string][]string{"addresses": dns}
	}
	eths := map[string]ethernet{"eth0": eth}
	for _, p := range in.Private {
		name := fmt.Sprintf("eth%d", p.Index)
		e := ethernet{Match: map[string]string{"macaddress": strings.ToLower(p.MAC)}, SetName: name, Addresses: []string{p.Addr.String()}}
		if p.MTU != 1500 {
			e.MTU = p.MTU
		}
		eths[name] = e
	}
	return yaml.Marshal(map[string]any{"version": 2, "ethernets": eths})
}

// NetworkFingerprint is the hex sha256 of the network settings the seed ISO carries.
func NetworkFingerprint(in Input) (string, error) {
	b, err := hashedNetworkConfig(in)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func isCloudConfig(ud string) bool {
	first, _, _ := strings.Cut(ud, "\n")
	return strings.TrimSpace(first) == cloudConfigHeader
}

// ValidateUserData checks user data builds; #cloud-config must be a YAML mapping with lists where Nebla adds items.
func ValidateUserData(ud string) error {
	if _, err := userData(ud, nil, rootLogin{}); err != nil || !isCloudConfig(ud) {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(ud), &doc); err != nil {
		return err
	}
	root := mapping(&doc)
	if root == nil {
		return nil
	}
	if err := resolveAliases(root); err != nil {
		return err
	}
	for _, key := range []string{"bootcmd", "write_files"} {
		if v := value(root, key); v != nil && v.Kind != yaml.SequenceNode && v.ShortTag() != "!!null" {
			return fmt.Errorf("cloudinit: %s must be a list", key)
		}
	}
	return nil
}

// SetsLogin reports whether #cloud-config user data already says how to log in.
func SetsLogin(userData string) bool {
	var doc map[string]any
	if !isCloudConfig(userData) || yaml.Unmarshal([]byte(userData), &doc) != nil {
		return false
	}
	for _, key := range []string{"ssh_authorized_keys", "users", "chpasswd", "password", "ssh_pwauth"} {
		if _, ok := doc[key]; ok {
			return true
		}
	}
	return false
}

func userData(ud string, keys []string, login rootLogin) ([]byte, error) {
	switch {
	case strings.TrimSpace(ud) == "":
		return keysConfig(keys, login)
	case isCloudConfig(ud):
		return mergeKeys(ud, keys, login)
	default:
		return multipartUserData(ud, keys, login)
	}
}

func keysConfig(keys []string, login rootLogin) ([]byte, error) {
	doc := yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	// cloud-init reports an empty list as an error.
	if len(keys) > 0 {
		var list yaml.Node
		if err := list.Encode(keys); err != nil {
			return nil, err
		}
		doc.Content = append(doc.Content, strNode("ssh_authorized_keys"), &list)
	}
	addAgent(&doc)
	if err := addRootLogin(&doc, login); err != nil {
		return nil, err
	}
	b, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}
	return append([]byte(cloudConfigHeader+"\n"), b...), nil
}

const agentPackage = "qemu-guest-agent"

// startAgent starts the guest agent. cloud-init tries a download only once, so while the agent is missing this repeats its
// package step, which works on every distribution. cloud-init also refreshes apt's lists only once, even when that failed.
const startAgent = `for i in 1 2 3 4 5; do
  systemctl enable --now qemu-guest-agent && exit 0
  [ $i = 5 ] && exit 1
  sleep 20
  if command -v apt-get; then apt-get update; fi
  cloud-init single --name package_update_upgrade_install --frequency always
done`

func strNode(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

// mapping is the top-level mapping of root, or nil.
func mapping(root *yaml.Node) *yaml.Node {
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	return root
}

func lookup(root *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			return root.Content[i+1]
		}
	}
	return nil
}

// listAt is the list under key, added if missing; nil if key holds something else.
func listAt(root *yaml.Node, key string) *yaml.Node {
	if v := lookup(root, key); v != nil {
		if v.Kind != yaml.SequenceNode {
			return nil
		}
		return v
	}
	list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	root.Content = append(root.Content, strNode(key), list)
	return list
}

// addAgent makes cloud-init install and start the guest agent; non-list keys are left alone.
func addAgent(root *yaml.Node) {
	if root = mapping(root); root == nil {
		return
	}
	if pkgs := listAt(root, "packages"); pkgs != nil {
		pkgs.Style = 0
		if !slices.ContainsFunc(pkgs.Content, func(n *yaml.Node) bool { return n.Value == agentPackage }) {
			pkgs.Content = append(pkgs.Content, strNode(agentPackage))
		}
	}
	if cmds := listAt(root, "runcmd"); cmds != nil {
		cmds.Style = 0
		cmd := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, w := range []string{"sh", "-c", startAgent} {
			cmd.Content = append(cmd.Content, strNode(w))
		}
		cmds.Content = append(cmds.Content, cmd)
	}
}

// rootPasswordScript replaces cloud-init's chpasswd, which on Ubuntu 22.04 doesn't expire hashed passwords.
const rootPasswordScript = `printf 'root:%s\n' "$1" | chpasswd -e && passwd --expire root
r=$?
[ $r = 0 ] || echo "nebla: root's password was not set up (status $r)" >&2
exit $r`

// allowPasswdScript allows the forced password change where SELinux forbids it, as on Fedora 45, and passes on NEBLA_STATUS.
const allowPasswdScript = `s=${NEBLA_STATUS:-0}; d=/sys/fs/selinux; c=system_u:system_r:sshd_session_t:s0
[ "$(cat $d/enforce 2>/dev/null)" = 1 ] || exit $s
exec 3<>$d/access
echo "$c $c $(cat $d/class/passwd/index)" 2>/dev/null >&3 || exit $s
read -r allowed _ _ _ _ flags <&3
[ $((0x$flags & 1)) = 0 ] || exit $s # permissive
[ $((0x$allowed >> ($(cat $d/class/passwd/perms/passwd) - 1) & 1)) = 0 ] || exit $s
exec 3>&-
f=/run/nebla-passwd.cil
echo '(optional nebla_passwd (allow sshd_session_t self (passwd (passwd))))' > $f
# In its own scope, running out of memory can't stop cloud-init. Loading apart from semodule needs less memory at once.
timeout 180 systemd-run --quiet --scope -p DefaultDependencies=no sh -c 'semodule -n -i "$1" || exit
for try in 1 2 3; do echo 3 > /proc/sys/vm/drop_caches; load_policy && exit; done; exit 1' sh $f
r=$?
rm -f $f
[ $r = 0 ] && exit $s
echo "nebla: SELinux may refuse the root password change (status $r); trying again at next boot" >&2
exit $r`

// value is what cloud-init reads under key: the last one written, or one merged in with <<.
func value(root *yaml.Node, key string) *yaml.Node {
	var v *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			v = root.Content[i+1]
		}
	}
	if v == nil {
		var merged map[string]yaml.Node
		if root.Decode(&merged) != nil {
			return nil
		}
		n, ok := merged[key]
		if !ok {
			return nil
		}
		v = &n
	}
	return v
}

// maxWritten bounds the output of a document, which aliases and nesting can make far larger than the input.
const maxWritten = 2 << 20

var errTooLarge = errors.New("cloudinit: user data has aliases that refer to themselves, or repeats or nests too much")

// writtenBytes is at least what n takes in the output, without its children: escaping, comments, and
// 4 spaces per level on each line.
func writtenBytes(n *yaml.Node, depth int) int {
	size, lines := 16+3*len(n.Tag)+4*len(n.Value), 1+strings.Count(n.Value, "\n")
	for _, c := range []string{n.HeadComment, n.LineComment, n.FootComment} {
		if c != "" {
			size, lines = size+len(c)+2, lines+2+strings.Count(c, "\n")
		}
	}
	return size + lines*4*(depth+1)
}

// resolveAliases replaces every alias under root with a copy of what it names and removes all anchors.
func resolveAliases(root *yaml.Node) error {
	left := maxWritten
	open := map[*yaml.Node]bool{}
	var resolve func(n *yaml.Node, depth int, aliased bool) (*yaml.Node, error)
	resolve = func(n *yaml.Node, depth int, aliased bool) (*yaml.Node, error) {
		if n.Kind == yaml.AliasNode {
			return resolve(n.Alias, depth, true)
		}
		if open[n] {
			return nil, errTooLarge
		}
		open[n] = true
		defer delete(open, n)
		cp := *n
		cp.Anchor, cp.Content = "", nil
		if aliased {
			// A comment copied into a [flow] list would hide the rest of it.
			cp.HeadComment, cp.LineComment, cp.FootComment = "", "", ""
		}
		if left -= writtenBytes(&cp, depth); left < 0 {
			return nil, errTooLarge
		}
		if (aliased || n.Anchor != "") && n.Value == "" && n.ShortTag() == "!!null" {
			// Without its anchor, an empty null in a [flow] list would be written as ''.
			cp.Value = "null"
		}
		for _, c := range n.Content {
			child, err := resolve(c, depth+1, aliased)
			if err != nil {
				return nil, err
			}
			cp.Content = append(cp.Content, child)
		}
		return &cp, nil
	}
	cp, err := resolve(root, 0, false)
	if err != nil {
		return err
	}
	*root = *cp
	return nil
}

// prepend puts items first in the list under key; anything else there, which cloud-init can't use, is replaced.
func prepend(root *yaml.Node, key string, items ...any) error {
	list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, item := range items {
		var n yaml.Node
		if err := n.Encode(item); err != nil {
			return err
		}
		list.Content = append(list.Content, &n)
	}
	if v := value(root, key); v != nil && v.Kind == yaml.SequenceNode {
		list.Content = append(list.Content, v.Content...)
	}
	found := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			root.Content[i+1], found = list, true
		}
	}
	if !found {
		root.Content = append(root.Content, strNode(key), list)
	}
	return nil
}

// addRootLogin sets up or clears root's password login; root must have no aliases.
func addRootLogin(root *yaml.Node, login rootLogin) error {
	if root = mapping(root); root == nil || login == (rootLogin{}) {
		return nil
	}
	content := "# Nebla: no root password on this server\n"
	if login.hash != "" {
		// Keyboard-interactive is off because the forced password change fails through it on some distributions.
		content = "PermitRootLogin yes\nPasswordAuthentication yes\nKbdInteractiveAuthentication no\n"
		if err := prepend(root, "bootcmd",
			[]string{"cloud-init-per", "instance", "nebla-root-password", "sh", "-c", rootPasswordScript, "sh", login.hash},
			"export NEBLA_STATUS=$?",
			[]string{"sh", "-c", allowPasswdScript},
		); err != nil {
			return err
		}
	}
	// 00- sorts before the drop-ins cloud images ship, and sshd keeps the first value it reads.
	return prepend(root, "write_files", map[string]string{"path": "/etc/ssh/sshd_config.d/00-nebla.conf", "permissions": "0600",
		"content": content})
}

var errNotMapping = errors.New("cloudinit: #cloud-config user data must be a YAML mapping")

// mergeKeys adds keys to ssh_authorized_keys, keeping the rest of the document as written.
func mergeKeys(ud string, keys []string, login rootLogin) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(ud), &doc); err != nil {
		return nil, fmt.Errorf("cloudinit: user data is not valid YAML: %w", err)
	}
	if doc.Kind == 0 {
		return keysConfig(keys, login)
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return keysConfig(keys, login)
	}
	if root.Kind != yaml.MappingNode {
		return nil, errNotMapping
	}
	if login != (rootLogin{}) {
		// Before anything is added, so it counts what ValidateUserData counted.
		if err := resolveAliases(root); err != nil {
			return nil, err
		}
	}
	var list *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "ssh_authorized_keys" {
			list = root.Content[i+1]
		}
	}
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if len(keys) > 0 {
			root.Content = append(root.Content, strNode("ssh_authorized_keys"), list)
		}
	}
	if list.Kind != yaml.SequenceNode {
		return nil, errors.New("cloudinit: ssh_authorized_keys must be a list")
	}
	list.Style = 0
	for _, k := range keys {
		if !slices.ContainsFunc(list.Content, func(n *yaml.Node) bool { return n.Value == k }) {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k})
		}
	}
	addAgent(root)
	if err := addRootLogin(root, login); err != nil {
		return nil, err
	}
	b, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}
	return append([]byte(cloudConfigHeader+"\n"), b...), nil
}

var partTypes = []struct{ prefix, typ string }{
	{"#!", "text/x-shellscript"},
	{"#include", "text/x-include-url"},
	{"#cloud-config-archive", "text/cloud-config-archive"},
	{"#cloud-boothook", "text/cloud-boothook"},
	{"#part-handler", "text/part-handler"},
	{"## template: jinja", "text/jinja2"},
}

func partType(ud string) string {
	for _, p := range partTypes {
		if strings.HasPrefix(ud, p.prefix) {
			return p.typ
		}
	}
	return "text/plain"
}

func multipartUserData(ud string, keys []string, login rootLogin) ([]byte, error) {
	cfg, err := keysConfig(keys, rootLogin{})
	if err != nil {
		return nil, err
	}
	parts := []part{{"text/cloud-config", "nebla-keys.cfg", "", cfg}, {partType(ud), "user-data", "", []byte(ud)}}
	if login != (rootLogin{}) {
		doc := yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if err := addRootLogin(&doc, login); err != nil {
			return nil, err
		}
		b, err := yaml.Marshal(&doc)
		if err != nil {
			return nil, err
		}
		// The last part's merge type decides, so the member's lists stay after ours and their other values win.
		parts = append(parts, part{"text/cloud-config", "nebla-root-login.cfg",
			"list(prepend)+dict(no_replace,recurse_list)+str()", append([]byte(cloudConfigHeader+"\n"), b...)})
	}
	return writeMultipart(parts)
}

type part struct {
	typ, name, merge string
	data             []byte
}

func writeMultipart(parts []part) ([]byte, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, p := range parts {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", p.typ+`; charset="utf-8"`)
		h.Set("MIME-Version", "1.0")
		h.Set("Content-Disposition", `attachment; filename="`+p.name+`"`)
		if p.merge != "" {
			h.Set("X-Merge-Type", p.merge)
		}
		pw, err := mw.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err := pw.Write(p.data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	head := fmt.Sprintf("Content-Type: multipart/mixed; boundary=%q\nMIME-Version: 1.0\n\n", mw.Boundary())
	return append([]byte(head), body.Bytes()...), nil
}
