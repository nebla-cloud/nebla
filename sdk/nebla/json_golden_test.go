// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// assertWireJSON decodes a fixture (or the part of it extract picks; nil means the
// whole file) into the wire type W and, through conv, into the SDK type T, then
// requires both to marshal to identical bytes. The CLI prints SDK types and must
// keep emitting what the wire types emit: same keys, order, null/[]/missing and times.
func assertWireJSON[W, T any](t *testing.T, fixture string, extract func(raw map[string]json.RawMessage) json.RawMessage, conv func(W) T) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture+".json"))
	require.NoError(t, err)
	if extract != nil {
		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(data, &raw))
		data = extract(raw)
	}
	var w W
	require.NoError(t, json.Unmarshal(data, &w))
	want, err := json.Marshal(w)
	require.NoError(t, err)
	got, err := json.Marshal(conv(w))
	require.NoError(t, err)
	require.Equal(t, string(want), string(got))
}

// field extracts one top-level key of a fixture.
func field(key string) func(map[string]json.RawMessage) json.RawMessage {
	return func(raw map[string]json.RawMessage) json.RawMessage { return raw[key] }
}

func TestJSONMatchesWire_Action(t *testing.T) {
	for _, f := range []string{"getAction", "getAction_null"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, actionFromWire) })
	}
	for _, f := range []string{
		"poweronServer", "poweroffServer", "shutdownServer", "rebootServer", "resetServer", "exitServerRescue", "rebuildServer",
		"changeServerType", "deleteServer", "deleteServerBackup", "restoreServerBackup", "attachServerToNetwork", "detachServerFromNetwork",
	} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, field("action"), actionFromWire) })
	}
	assertWireJSON(t, "getActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
}

func TestJSONMatchesWire_Catalog(t *testing.T) {
	assertWireJSON(t, "getLocation", nil, locationFromWire)
	assertWireJSON(t, "getLocations", field("locations"), func(ws []wire.Location) []Location { return mapSlice(ws, locationFromWire) })
	assertWireJSON(t, "getServerType", nil, serverTypeFromWire)
	assertWireJSON(t, "getServerTypes", field("server_types"), func(ws []wire.ServerType) []ServerType { return mapSlice(ws, serverTypeFromWire) })
	assertWireJSON(t, "getApps", field("apps"), func(ws []wire.App) []App { return mapSlice(ws, appFromWire) })
	assertWireJSON(t, "getImage", nil, imageFromWire)
	assertWireJSON(t, "getImages", field("images"), func(ws []wire.Image) []Image { return mapSlice(ws, imageFromWire) })
}

func TestJSONMatchesWire_SSHKey(t *testing.T) {
	for _, f := range []string{"getSshKey", "postSshKeys", "putSshKey"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, sshKeyFromWire) })
	}
	assertWireJSON(t, "getSshKeys", field("ssh_keys"), func(ws []wire.SSHKey) []SSHKey { return mapSlice(ws, sshKeyFromWire) })
}

func TestJSONMatchesWire_Server(t *testing.T) {
	for _, f := range []string{"getServer", "getServer_empty", "getServer_null", "putServer"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, serverFromWire) })
	}
	assertWireJSON(t, "getServers", field("servers"), func(ws []wire.Server) []Server { return mapSlice(ws, serverFromWire) })
}

// createdWire mirrors the anonymous 201 body struct in ServersService.Create (servers.go).
type createdWire struct {
	Action              wire.Action   `json:"action"`
	AppPassword         *string       `json:"app_password"`
	NextActions         []wire.Action `json:"next_actions"`
	RootPassword        *string       `json:"root_password"`
	RootPasswordEmailed bool          `json:"root_password_emailed"`
	Server              wire.Server   `json:"server"`
}

func TestJSONMatchesWire_ServerCreateResult(t *testing.T) {
	conv := func(w createdWire) ServerCreateResult {
		return ServerCreateResult{Server: serverFromWire(w.Server), Action: actionFromWire(w.Action), NextActions: mapSlice(w.NextActions, actionFromWire),
			RootPassword: w.RootPassword, RootPasswordEmailed: w.RootPasswordEmailed, AppPassword: w.AppPassword}
	}
	for _, f := range []string{"postServers", "postServers_empty", "postServers_null"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, conv) })
	}
}

func TestJSONMatchesWire_ServerRebuildResult(t *testing.T) {
	assertWireJSON(t, "rebuildServer", nil, rebuildResultFromWire)
}

func TestJSONMatchesWire_ServerPasswordReset(t *testing.T) {
	assertWireJSON(t, "enterServerRescue", nil, func(w wire.RescueResponse) ServerRescueResult {
		return ServerRescueResult{Action: actionFromWire(w.Action), RescuePassword: w.RescuePassword}
	})
	assertWireJSON(t, "resetServerPassword", nil, func(w wire.ResetPasswordResponse) ServerPasswordReset {
		return ServerPasswordReset{Action: actionFromWire(w.Action), RootPassword: w.RootPassword}
	})
}

func TestJSONMatchesWire_Backup(t *testing.T) {
	for _, f := range []string{"getServerBackup", "postServerBackups"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, backupFromWire) })
	}
	assertWireJSON(t, "getServerBackups", field("backups"), func(ws []wire.Backup) []Backup { return mapSlice(ws, backupFromWire) })
}

func TestJSONMatchesWire_NetworkGuestConfig(t *testing.T) {
	assertWireJSON(t, "attachServerToNetwork", field("guest_config"), func(w *wire.NetworkGuestConfig) *NetworkGuestConfig { return guestConfigFromWire(w) })
}

func TestJSONMatchesWire_ConsoleGrant(t *testing.T) {
	assertWireJSON(t, "requestServerConsole", nil, func(w wire.ConsoleGrant) ConsoleGrant { return ConsoleGrant{WSSURL: w.WssURL, Password: w.Password} })
}

func TestJSONMatchesWire_ServerActions(t *testing.T) {
	assertWireJSON(t, "getServerActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
}

func TestJSONMatchesWire_Volume(t *testing.T) {
	for _, f := range []string{"getVolume", "getVolume_empty", "putVolume"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, volumeFromWire) })
	}
	assertWireJSON(t, "getVolumes", field("volumes"), func(ws []wire.Volume) []Volume { return mapSlice(ws, volumeFromWire) })
	assertWireJSON(t, "getVolumeActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
	for _, f := range []string{"attachVolume", "detachVolume", "resizeVolume", "deleteVolume"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, field("action"), actionFromWire) })
	}
}

// volumeCreatedWire mirrors the anonymous 201 body struct in VolumesService.Create (volumes.go).
type volumeCreatedWire struct {
	Action wire.Action `json:"action"`
	Volume wire.Volume `json:"volume"`
}

func TestJSONMatchesWire_VolumeCreateResult(t *testing.T) {
	assertWireJSON(t, "postVolumes", nil, func(w volumeCreatedWire) VolumeCreateResult {
		return VolumeCreateResult{Volume: volumeFromWire(w.Volume), Action: actionFromWire(w.Action)}
	})
}

func TestJSONMatchesWire_Snapshot(t *testing.T) {
	for _, f := range []string{"getSnapshot", "getSnapshot_import", "putSnapshot"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, snapshotFromWire) })
	}
	assertWireJSON(t, "getSnapshots", field("snapshots"), func(ws []wire.Snapshot) []Snapshot { return mapSlice(ws, snapshotFromWire) })
	assertWireJSON(t, "getSnapshotActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
	assertWireJSON(t, "deleteSnapshot", field("action"), actionFromWire)
}

// snapshotCreatedWire mirrors the anonymous 201 body struct in SnapshotsService.Create (snapshots.go).
type snapshotCreatedWire struct {
	Action   wire.Action   `json:"action"`
	Snapshot wire.Snapshot `json:"snapshot"`
}

func TestJSONMatchesWire_SnapshotCreateResult(t *testing.T) {
	for _, f := range []string{"postSnapshots", "postSnapshots_upload"} {
		t.Run(f, func(t *testing.T) {
			assertWireJSON(t, f, nil, func(w snapshotCreatedWire) SnapshotCreateResult {
				return SnapshotCreateResult{Snapshot: snapshotFromWire(w.Snapshot), Action: actionFromWire(w.Action)}
			})
		})
	}
}

func TestJSONMatchesWire_UploadStatus(t *testing.T) {
	for _, f := range []string{"getSnapshotUpload", "putSnapshotUpload"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, uploadStatusFromWire) })
	}
}

func TestJSONMatchesWire_Network(t *testing.T) {
	for _, f := range []string{"getNetwork", "getNetwork_empty", "getNetwork_null", "putNetwork"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, networkFromWire) })
	}
	assertWireJSON(t, "postNetworks", field("network"), networkFromWire)
	assertWireJSON(t, "getNetworks", field("networks"), func(ws []wire.Network) []Network { return mapSlice(ws, networkFromWire) })
	assertWireJSON(t, "getNetworkActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
}

func TestJSONMatchesWire_PlacementGroup(t *testing.T) {
	for _, f := range []string{"getPlacementGroup", "getPlacementGroup_empty", "getPlacementGroup_null", "putPlacementGroup"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, placementGroupFromWire) })
	}
	assertWireJSON(t, "postPlacementGroups", field("placement_group"), placementGroupFromWire)
	assertWireJSON(t, "getPlacementGroups", field("placement_groups"), func(ws []wire.PlacementGroup) []PlacementGroup { return mapSlice(ws, placementGroupFromWire) })
}

func TestJSONMatchesWire_Firewall(t *testing.T) {
	for _, f := range []string{"getFirewall", "getFirewall_empty", "getFirewall_null", "getFirewall_panel", "putFirewall"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, firewallFromWire) })
	}
	assertWireJSON(t, "getFirewalls", field("firewalls"), func(ws []wire.Firewall) []Firewall { return mapSlice(ws, firewallFromWire) })
	for _, f := range []string{"getFirewallActions", "deleteFirewall", "applyFirewallToResources", "removeFirewallFromResources", "setFirewallRules"} {
		t.Run(f, func(t *testing.T) {
			assertWireJSON(t, f, field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
		})
	}
}

// firewallCreatedWire mirrors the anonymous 201 body struct in FirewallsService.Create (firewalls.go).
type firewallCreatedWire struct {
	Actions  []wire.Action `json:"actions"`
	Firewall wire.Firewall `json:"firewall"`
}

func TestJSONMatchesWire_FirewallCreateResult(t *testing.T) {
	assertWireJSON(t, "postFirewalls", nil, func(w firewallCreatedWire) FirewallCreateResult {
		return FirewallCreateResult{Firewall: firewallFromWire(w.Firewall), Actions: mapSlice(w.Actions, actionFromWire)}
	})
}

func TestJSONMatchesWire_FloatingIP(t *testing.T) {
	for _, f := range []string{"getFloatingIp", "getFloatingIp_empty", "putFloatingIp"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, floatingIPFromWire) })
	}
	assertWireJSON(t, "getFloatingIps", field("floating_ips"), func(ws []wire.FloatingIP) []FloatingIP { return mapSlice(ws, floatingIPFromWire) })
	assertWireJSON(t, "getFloatingIpActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
	for _, f := range []string{"assignFloatingIp", "unassignFloatingIp", "deleteFloatingIp"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, field("action"), actionFromWire) })
	}
}

// floatingIPCreatedWire mirrors the anonymous 201 body struct in FloatingIPsService.Create (floating_ips.go).
type floatingIPCreatedWire struct {
	Action     *wire.Action    `json:"action"`
	FloatingIP wire.FloatingIP `json:"floating_ip"`
}

func TestJSONMatchesWire_FloatingIPCreateResult(t *testing.T) {
	conv := func(w floatingIPCreatedWire) FloatingIPCreateResult {
		res := FloatingIPCreateResult{FloatingIP: floatingIPFromWire(w.FloatingIP)}
		if w.Action != nil {
			a := actionFromWire(*w.Action)
			res.Action = &a
		}
		return res
	}
	assertWireJSON(t, "postFloatingIps", nil, conv)
	// Without an assigned server the reply carries no action; both sides must say null.
	got, err := json.Marshal(FloatingIPCreateResult{})
	require.NoError(t, err)
	want, err := json.Marshal(floatingIPCreatedWire{FloatingIP: wire.FloatingIP{}})
	require.NoError(t, err)
	require.Contains(t, string(got), `"action":null`)
	require.Equal(t, string(want), string(got))
}

func TestJSONMatchesWire_PrimaryIP(t *testing.T) {
	for _, f := range []string{"getPrimaryIp", "getPrimaryIp_empty", "putPrimaryIp"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, primaryIPFromWire) })
	}
	assertWireJSON(t, "postPrimaryIps", field("primary_ip"), primaryIPFromWire)
	assertWireJSON(t, "getPrimaryIps", field("primary_ips"), func(ws []wire.PrimaryIP) []PrimaryIP { return mapSlice(ws, primaryIPFromWire) })
	assertWireJSON(t, "getPrimaryIpActions", field("actions"), func(ws []wire.Action) []Action { return mapSlice(ws, actionFromWire) })
	// Assign and Unassign return the warnings separately, so only the action is printed from the SDK type.
	for _, f := range []string{"assignPrimaryIp", "unassignPrimaryIp"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, field("action"), actionFromWire) })
	}
}

// TestEveryFixtureCovered fails when a testdata fixture is not named in this file,
// so a new response cannot be added without a golden test (or an explicit exemption).
func TestEveryFixtureCovered(t *testing.T) {
	exempt := map[string]bool{
		"client_ok":        true, // HTTP client plumbing, not a resource
		"error_not_found":  true, // error envelope
		"getServerMetrics": true, // the CLI does not print metrics, and Metrics is not wire-shaped
	}
	src, err := os.ReadFile("json_golden_test.go")
	require.NoError(t, err)
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		if exempt[name] {
			continue
		}
		require.Containsf(t, string(src), `"`+name+`"`, "fixture %s has no golden test", name)
	}
}

// TestFirewallRuleKeepsPresentEmptyFields pins the panel's real output: description
// is always sent (even ""), port only when set, and the unused direction's CIDR list may be [].
func TestFirewallRuleKeepsPresentEmptyFields(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "getFirewall_panel.json"))
	require.NoError(t, err)
	var w wire.Firewall
	require.NoError(t, json.Unmarshal(data, &w))
	got, err := json.Marshal(firewallFromWire(w).Rules)
	require.NoError(t, err)
	require.JSONEq(t, `[{"description":"","direction":"in","protocol":"tcp","source_ips":["0.0.0.0/0"]},{"description":"https","destination_ips":[],"direction":"out","port":"443","protocol":"tcp"}]`, string(got))
	// A rule built by hand still leaves out what it does not set.
	got, err = json.Marshal(FirewallRule{Direction: FirewallDirectionIn, Protocol: FirewallProtocolTCP, Port: "22"})
	require.NoError(t, err)
	require.Equal(t, `{"direction":"in","port":"22","protocol":"tcp"}`, string(got))
}
