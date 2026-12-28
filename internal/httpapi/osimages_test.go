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

package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

type catalogLocation struct {
	LocationID int64  `json:"location_id"`
	Available  bool   `json:"available"`
	Reason     string `json:"reason"`
	State      string `json:"state"`
	Nodes      []struct {
		Node   string `json:"node"`
		Status string `json:"status"`
		Vmid   *int   `json:"vmid"`
		File   string `json:"file"`
		Error  string `json:"error"`
	} `json:"nodes"`
	UpdateAvailable bool `json:"update_available"`
}

// catalogApp runs the API over one fake catalog entry served by a fake upstream.
func catalogApp(t *testing.T) *testutil.App {
	t.Helper()
	sum := strings.Repeat("ab12", 32)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/debian/SHA512SUMS" {
			fmt.Fprintf(w, "%s  debian.qcow2\n", sum)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(up.Close)
	eol := time.Date(2028, 6, 30, 0, 0, 0, 0, time.UTC)
	entries := []osimages.Entry{{Key: "debian-13", System: "Debian", Summary: "Stable and small", EOL: &eol, Description: "Debian 13", OSFlavor: "debian", OSVersion: "13",
		Dirs: []string{up.URL + "/debian/"}, ChecksumName: "SHA512SUMS", File: regexp.MustCompile(`^debian\.qcow2$`),
		Algorithm: "sha512", Format: "qcow2"}}
	return testutil.NewApp(t, testutil.WithOSImages(entries, up.Client()))
}

func TestCatalogAdminOnly(t *testing.T) {
	app := catalogApp(t)
	app.CreateUser("u@example.com", false)
	c := app.Login("u@example.com")
	require.Equal(t, 403, c.Get("/v1/admin/catalog").StatusCode)
	for _, op := range []string{"enable", "refresh", "disable"} {
		res := c.Send(http.MethodPost, "/v1/admin/catalog/debian-13/locations/1/"+op, nil)
		require.Equal(t, 403, res.StatusCode, op)
	}
}

func TestCatalogEnableFlow(t *testing.T) {
	app := catalogApp(t)
	app.SeedPVE()
	for _, n := range []string{"pve1", "pve2"} {
		app.PVE.AddStorage(n, "imp", []string{"import", "iso"}, false)
	}
	admin := app.LoginAdmin()
	conn := app.PVE.Conn()
	res := admin.Send(http.MethodPost, "/v1/admin/locations", map[string]any{
		"name": "eu-1", "disk_storage": "ceph", "iso_storage": "local", "import_storage": "imp",
		"pve": map[string]any{"url": conn.BaseURL, "token_id": conn.TokenID, "token_secret": conn.Secret, "ca_fingerprint": conn.CAFingerprint}})
	require.Equal(t, 201, res.StatusCode)
	loc := decode[struct {
		ID int64 `json:"id"`
	}](t, app, res).ID
	base := "/v1/admin/catalog/debian-13/locations/" + itoa(loc)

	res = admin.Send(http.MethodPost, base+"/enable", nil)
	require.Equal(t, 200, res.StatusCode)
	st := decode[struct {
		Location catalogLocation `json:"location"`
	}](t, app, res)
	require.Equal(t, "building", st.Location.State)
	require.Equal(t, loc, st.Location.LocationID)

	var cur catalogLocation
	deadline := time.Now().Add(30 * time.Second)
	for {
		res = admin.Get("/v1/admin/catalog")
		require.Equal(t, 200, res.StatusCode)
		list := decode[struct {
			Catalog []struct {
				Key       string            `json:"key"`
				Retired   bool              `json:"retired"`
				Locations []catalogLocation `json:"locations"`
			} `json:"catalog"`
		}](t, app, res)
		require.Len(t, list.Catalog, 1)
		require.Equal(t, "debian-13", list.Catalog[0].Key)
		cur = list.Catalog[0].Locations[0]
		if cur.State != "building" {
			break
		}
		require.True(t, time.Now().Before(deadline), "still building")
		time.Sleep(50 * time.Millisecond)
	}
	require.Equal(t, "ready", cur.State, fmt.Sprintf("%+v", cur.Nodes))
	require.False(t, cur.UpdateAvailable)
	// What the daily check stores when the distro's image has changed.
	require.NoError(t, app.Ent.CatalogBuild.Update().SetAvailableChecksum(strings.Repeat("cd34", 32)).Exec(t.Context()))
	require.True(t, getCatalog(t, app, admin).Catalog[0].Locations[0].UpdateAvailable)

	app.CreateUser("u@example.com", false)
	u := app.Login("u@example.com")
	c := app.TokenClient(u.CreateToken(u.CreateProject("Web"), "read"))
	listed := func() bool {
		res := c.Get("/v1/images?location=" + itoa(loc))
		require.Equal(t, 200, res.StatusCode)
		imgs := decode[struct {
			Images []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"images"`
		}](t, app, res)
		for _, i := range imgs.Images {
			if i.Name == "debian-13" {
				return true
			}
		}
		return false
	}
	require.True(t, listed())

	res = admin.Get("/v1/admin/images")
	imgID := decode[struct {
		Images []struct {
			ID         int64  `json:"id"`
			CatalogKey string `json:"catalog_key"`
		} `json:"images"`
	}](t, app, res).Images[0].ID
	res = admin.Send(http.MethodPut, "/v1/admin/images/"+itoa(imgID), map[string]any{"name": "x", "os_flavor": "debian", "os_version": "13",
		"templates": []map[string]any{{"location_id": loc, "vmid": 1}}})
	require.Equal(t, 409, res.StatusCode)
	require.Contains(t, app.Body(res), "catalog_managed")

	res = admin.Send(http.MethodPost, base+"/disable", nil)
	require.Equal(t, 200, res.StatusCode)
	require.False(t, listed())

	res = admin.Send(http.MethodPost, "/v1/admin/catalog/nope/locations/"+itoa(loc)+"/enable", nil)
	require.Equal(t, 404, res.StatusCode)
}

type catalogSource struct {
	Online      bool    `json:"online"`
	BuiltIn     bool    `json:"built_in"`
	Checking    bool    `json:"checking"`
	Serial      int64   `json:"serial"`
	PublishedAt string  `json:"published_at"`
	CheckedAt   *string `json:"checked_at"`
	Error       string  `json:"error"`
}

type catalogResponse struct {
	Catalog []struct {
		Key       string            `json:"key"`
		System    string            `json:"system"`
		Summary   string            `json:"summary"`
		EOL       *string           `json:"eol"`
		Locations []catalogLocation `json:"locations"`
	} `json:"catalog"`
	Source catalogSource `json:"source"`
}

func getCatalog(t *testing.T, app *testutil.App, c *testutil.Client) catalogResponse {
	t.Helper()
	return decodeJSON[catalogResponse](t, app, c.Get("/v1/admin/catalog"), 200)
}

func TestAdminCatalogSource(t *testing.T) {
	app := catalogApp(t)
	got := getCatalog(t, app, app.LoginAdmin())
	require.True(t, got.Source.Online)
	require.True(t, got.Source.BuiltIn)
	require.False(t, got.Source.Checking)
	require.Nil(t, got.Source.CheckedAt)
	require.Empty(t, got.Source.Error)
	require.Len(t, got.Catalog, 1)
	require.Equal(t, "Debian", got.Catalog[0].System)
	require.Equal(t, "Stable and small", got.Catalog[0].Summary)
	require.NotNil(t, got.Catalog[0].EOL)
	require.Equal(t, "2028-06-30", *got.Catalog[0].EOL)
}

func TestAdminCatalogBuiltInSource(t *testing.T) {
	app := testutil.NewApp(t)
	got := getCatalog(t, app, app.LoginAdmin())
	want := osimages.Builtin()
	require.Equal(t, want.Serial, got.Source.Serial)
	require.Equal(t, want.PublishedAt.Format(time.RFC3339), got.Source.PublishedAt)
}

func TestAdminCatalogCheck(t *testing.T) {
	app := catalogApp(t)
	app.CreateUser("u@example.com", false)
	member := app.Login("u@example.com")
	admin := app.LoginAdmin()
	p := newAuditProbe(t, app)
	require.Equal(t, 403, member.Send(http.MethodPost, "/v1/admin/catalog/check", nil).StatusCode)

	require.Empty(t, p.drain(), "refused")

	p.do(admin, "os_catalog.check", "POST", "/admin/catalog/check", nil)
	res := admin.Send(http.MethodPost, "/v1/admin/catalog/check", nil)
	require.Equal(t, 202, res.StatusCode)
	require.Empty(t, app.Body(res))

	// The list's address in tests can't be connected to, so the finished check says so.
	require.Eventually(t, func() bool {
		s := getCatalog(t, app, admin).Source
		return s.CheckedAt != nil && !s.Checking && s.Error == "could not reach the OS list"
	}, 30*time.Second, 50*time.Millisecond)
}

// An error from the old setting must not stay until the next daily check.
func TestSettingsOSCatalogOnlineQueuesCheck(t *testing.T) {
	app := catalogApp(t)
	admin := app.LoginAdmin()
	// A check finishes with want after online is saved; the list's address in tests can't be connected to.
	save := func(online bool, want string) {
		t.Helper()
		var before string
		if at := getCatalog(t, app, admin).Source.CheckedAt; at != nil {
			before = *at
		}
		res := admin.Send(http.MethodPut, "/v1/admin/settings", map[string]any{"self_signup": false, "os_catalog_online": online})
		require.Equal(t, 200, res.StatusCode)
		require.Eventually(t, func() bool {
			s := getCatalog(t, app, admin).Source
			return !s.Checking && s.CheckedAt != nil && *s.CheckedAt != before && s.Error == want
		}, 30*time.Second, time.Second)
	}
	require.Eventually(t, func() bool { return !getCatalog(t, app, admin).Source.Checking }, 30*time.Second, time.Second)
	save(false, "")
	save(true, "could not reach the OS list")
}

func TestSettingsOSCatalogOnline(t *testing.T) {
	app := testutil.NewApp(t)
	admin := app.LoginAdmin()
	const path = "/v1/admin/settings"
	get := func() bool {
		return decodeJSON[struct {
			Online bool `json:"os_catalog_online"`
		}](t, app, admin.Get(path), 200).Online
	}
	require.True(t, get())
	p := newAuditProbe(t, app)
	_, en := p.do(admin, "settings.update", "PUT", "/admin/settings", map[string]any{"self_signup": false})
	require.Empty(t, en.Changes)
	require.True(t, get())

	_, en = p.do(admin, "settings.update", "PUT", "/admin/settings", map[string]any{"self_signup": false, "os_catalog_online": false})
	require.Equal(t, []string{"os_catalog_online"}, fields(en))
	require.Equal(t, true, change(en, "os_catalog_online").Old)
	require.Equal(t, false, change(en, "os_catalog_online").New)
	require.False(t, get())
	require.False(t, getCatalog(t, app, admin).Source.Online)

	require.Equal(t, 200, admin.Send("PUT", path, map[string]any{"self_signup": false}).StatusCode)
	require.False(t, get(), "left out keeps it")
}
