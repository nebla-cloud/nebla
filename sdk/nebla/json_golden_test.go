// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	assertWireJSON(t, "getAction", nil, actionFromWire)
	for _, f := range []string{
		"poweronServer", "poweroffServer", "shutdownServer", "rebootServer", "resetServer", "rebuildServer",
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

// createdWire is the anonymous 201 body of POST /servers.
type createdWire struct {
	Action      wire.Action   `json:"action"`
	NextActions []wire.Action `json:"next_actions"`
	Server      wire.Server   `json:"server"`
}

func TestJSONMatchesWire_ServerCreateResult(t *testing.T) {
	conv := func(w createdWire) ServerCreateResult {
		return ServerCreateResult{Server: serverFromWire(w.Server), Action: actionFromWire(w.Action), NextActions: mapSlice(w.NextActions, actionFromWire)}
	}
	for _, f := range []string{"postServers", "postServers_empty"} {
		t.Run(f, func(t *testing.T) { assertWireJSON(t, f, nil, conv) })
	}
	t.Run("null next_actions", func(t *testing.T) {
		got, err := json.Marshal(ServerCreateResult{})
		require.NoError(t, err)
		require.Contains(t, string(got), `"next_actions":null`)
	})
}

func TestJSONMatchesWire_ServerPasswordReset(t *testing.T) {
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
