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

package osimages_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/stretchr/testify/require"
)

func appList(t *testing.T, serial int64, keys ...string) []byte {
	t.Helper()
	var list []apps.App
	for _, k := range keys {
		list = append(list, apps.App{Key: k, Name: k, Summary: "s", Website: "https://example.com", OS: []apps.OS{{Flavor: "debian", Version: "13"}},
			MinMemoryMB: 1, MinDiskGB: 1, Script: "#!/bin/bash\n"})
	}
	b, err := apps.Pack(list)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(b, &doc))
	doc["serial"] = serial
	b, err = json.Marshal(doc)
	require.NoError(t, err)
	return b
}

func appKeys(t *testing.T, s *osimages.Service) []string {
	t.Helper()
	list, err := s.Apps(context.Background())
	require.NoError(t, err)
	var out []string
	for _, a := range list {
		out = append(out, a.Key)
	}
	return out
}

func TestAppsPicksNewest(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	newer := apps.BuiltinSerial() + 10
	var builtin []string
	for _, a := range apps.Builtin() {
		builtin = append(builtin, a.Key)
	}
	require.Equal(t, builtin, appKeys(t, e.svc))
	save := func(body []byte, priv ed25519.PrivateKey) (bool, error) {
		return osimages.SaveApps(e.svc, ctx, body, osimages.Sign(priv, body))
	}

	saved, err := save(appList(t, apps.BuiltinSerial(), "old"), testPriv)
	require.NoError(t, err)
	require.False(t, saved)
	saved, err = save(appList(t, newer, "a", "b"), testPriv)
	require.NoError(t, err)
	require.True(t, saved)
	require.Equal(t, []string{"a", "b"}, appKeys(t, e.svc))
	// An older or equal list never comes back.
	for _, serial := range []int64{newer - 1, newer} {
		saved, err = save(appList(t, serial, "c"), testPriv)
		require.NoError(t, err)
		require.False(t, saved)
	}

	pub2, priv2, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	_, err = save(appList(t, newer+1, "c"), priv2)
	require.ErrorIs(t, err, osimages.ErrSignature)
	_, err = save(successor(t, newer+1), testPriv)
	require.ErrorContains(t, err, "kind", "an OS list signed with the same key")
	_, err = save(appList(t, time.Now().Add(48*time.Hour).Unix(), "c"), testPriv)
	require.ErrorContains(t, err, "ahead")
	require.Equal(t, []string{"a", "b"}, appKeys(t, e.svc))

	// The later key takes over with any serial above the built-in one, and the first can't take it back.
	osimages.SetKeys(e.svc, testPub, pub2)
	saved, err = save(appList(t, newer-5, "c"), priv2)
	require.NoError(t, err)
	require.True(t, saved)
	_, err = save(appList(t, newer+5, "a"), testPriv)
	require.ErrorContains(t, err, "replaced key")
	require.Equal(t, []string{"c"}, appKeys(t, e.svc))

	e.offline()
	require.Equal(t, builtin, appKeys(t, e.svc))
	require.NoError(t, e.store().SetBool(ctx, osimages.KeyOnline, true))
	require.Equal(t, []string{"c"}, appKeys(t, e.svc))
	// A list changed in the database is not used.
	require.NoError(t, e.store().SetString(ctx, osimages.KeyApps, `{"list":"{}","sig":"AAAA"}`))
	require.Equal(t, builtin, appKeys(t, e.svc))
}

func TestOSListRefusesAppList(t *testing.T) {
	_, err := osimages.ParseList(appList(t, 5, "a"))
	require.ErrorContains(t, err, "apps")
}

func TestCheckDownloadsApps(t *testing.T) {
	e := newEnv(t)
	l := newListServer(t)
	l.publish(successor(t, time.Now().Unix()))
	svc := e.checker(l)
	body := appList(t, time.Now().Unix(), "online")
	sig, status := osimages.Sign(testPriv, body), http.StatusNotFound
	l.handle = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path != "/apps.json" && r.URL.Path != "/apps.json.sig":
			return false
		case status != http.StatusOK:
			w.WriteHeader(status)
		case r.URL.Path == "/apps.json":
			_, _ = w.Write(body)
		default:
			_, _ = w.Write([]byte(sig + "\n"))
		}
		return true
	}
	require.Empty(t, check(t, svc).Error, "no app list published")
	status = http.StatusBadGateway
	require.Equal(t, "could not reach the app list", check(t, svc).Error)
	status = http.StatusOK
	good := sig
	sig = osimages.Sign(testPriv, []byte("other"))
	require.Equal(t, "the app list has a bad signature", check(t, svc).Error)
	require.NotContains(t, appKeys(t, svc), "online")
	sig = good
	require.Empty(t, check(t, svc).Error)
	require.Equal(t, []string{"online"}, appKeys(t, svc))
}
