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

package snapshots_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/stretchr/testify/require"
)

const goodURL = "https://user:pw@images.example/ubuntu-24.04.qcow2?sig=abc"

// importEnv is an env whose location has import storage.
func importEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	require.NoError(t, e.App.Ent.Location.UpdateOneID(e.Location).SetImportStorage("local").Exec(context.Background()))
	return e
}

func (e *env) importIn() snapshots.ImportInput {
	return snapshots.ImportInput{URL: goodURL, Location: "eu-1"}
}

func TestImportHappyPath(t *testing.T) {
	ctx := context.Background()
	e := importEnv(t)
	in := e.importIn()
	in.Checksum = "SHA256:" + strings.Repeat("AB", 32)
	in.Description = "base image"
	in.OSFlavor, in.OSVersion = "ubuntu", "24.04"
	in.Labels = map[string]string{"env": "prod"}
	in.DeleteProtected = true
	snap, act, err := e.svc.Import(ctx, e.Project, in)
	require.NoError(t, err)

	require.Equal(t, "ubuntu-24-04-20261123-1405", snap.Name)
	require.Equal(t, "creating", snap.Status)
	require.Equal(t, "import", snap.Source)
	require.Equal(t, &snapshots.ImportFacts{File: "ubuntu-24.04.qcow2", Format: "qcow2", Checksum: "sha256:" + strings.Repeat("ab", 32)}, snap.Import)
	require.Nil(t, snap.ServerID)
	require.Equal(t, "", snap.ServerName)
	require.Nil(t, snap.ImageID)
	require.Nil(t, snap.RestoreKeepsIdentity)
	require.True(t, snap.DeleteProtected)
	require.Equal(t, "ubuntu", snap.OSFlavor)
	require.Equal(t, map[string]string{"env": "prod"}, snap.Labels)

	require.Equal(t, "import_snapshot", act.Command)
	require.Equal(t, []actions.Resource{{ID: snap.ID, Type: snapshots.ResourceType}}, act.Resources)
	e.requireJob(t, act, "import_snapshot", snap.ID)

	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Equal(t, snapshot.SourceImport, row.Source)
	require.Equal(t, 0, row.SizeGB)
	require.Equal(t, e.Location, row.LocationID)
	require.Equal(t, "qcow2", row.ImportFormat)
	require.NotNil(t, row.ImportURL)
	require.NotContains(t, string(*row.ImportURL), "images.example")
	plain, err := e.box.Open(*row.ImportURL)
	require.NoError(t, err)
	require.Equal(t, goodURL, string(plain))
}

func TestImportDefaultsAndExplicitFormat(t *testing.T) {
	e := importEnv(t)
	in := snapshots.ImportInput{URL: "https://h.example/download?id=3", Location: "eu-1", Name: "mine", Format: "raw"}
	snap, _, err := e.svc.Import(context.Background(), e.Project, in)
	require.NoError(t, err)
	require.Equal(t, "mine", snap.Name)
	require.Equal(t, "download", snap.Import.File)
	require.Equal(t, "raw", snap.Import.Format)
	require.Empty(t, snap.Import.Checksum)
}

func TestImportDisabled(t *testing.T) {
	e := importEnv(t)
	require.NoError(t, e.settings.SetString(context.Background(), settings.KeyImageImports, "off"))
	_, _, err := e.svc.Import(context.Background(), e.Project, e.importIn())
	ae := requireAPIErr(t, err, http.StatusForbidden, "import_disabled")
	require.Equal(t, "Your admin has turned off image imports.", ae.Msg)
}

func TestImportInvalidFields(t *testing.T) {
	e := importEnv(t)
	long := strings.Repeat("a", 33)
	cases := []struct {
		field string
		mod   func(*snapshots.ImportInput)
	}{
		{"name", func(in *snapshots.ImportInput) { in.Name = "Bad Name" }},
		{"label", func(in *snapshots.ImportInput) { in.Labels = map[string]string{"bad key": "v"} }},
		{"os_flavor", func(in *snapshots.ImportInput) { in.OSFlavor = "Ubuntu" }},
		{"os_flavor", func(in *snapshots.ImportInput) { in.OSFlavor = long }},
		{"os_version", func(in *snapshots.ImportInput) { in.OSVersion = "24_04" }},
		{"format", func(in *snapshots.ImportInput) { in.Format = "iso" }},
		{"format", func(in *snapshots.ImportInput) { in.URL = "https://h.example/disk" }},
		{"checksum", func(in *snapshots.ImportInput) { in.Checksum = "md5:abcd" }},
		{"checksum", func(in *snapshots.ImportInput) { in.Checksum = "sha256:xyz" }},
		{"location", func(in *snapshots.ImportInput) { in.Location = "" }},
	}
	for _, c := range cases {
		in := e.importIn()
		c.mod(&in)
		_, _, err := e.svc.Import(context.Background(), e.Project, in)
		ae := requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
		require.Contains(t, ae.Msg, c.field)
	}
}

func TestImportURLForbidden(t *testing.T) {
	e := importEnv(t)
	for _, u := range []string{"http://127.0.0.1/x.qcow2", "ftp://h.example/x.qcow2"} {
		in := e.importIn()
		in.URL = u
		_, _, err := e.svc.Import(context.Background(), e.Project, in)
		ae := requireAPIErr(t, err, http.StatusUnprocessableEntity, "import_url_forbidden")
		require.Contains(t, ae.Msg, "The URL isn't allowed: ")
	}
	_, _, err := e.svc.Import(context.Background(), e.Project, snapshots.ImportInput{URL: "http://127.0.0.1/x.qcow2", Location: "eu-1"})
	require.Contains(t, err.Error(), "address not allowed")
	require.NotContains(t, err.Error(), "127.0.0.1")
}

func TestImportSanitisesFileName(t *testing.T) {
	ctx := context.Background()
	long := strings.Repeat("é", 150) // 300 bytes
	cases := []struct{ name, url, wantFile string }{
		{"nul", "https://h.example/a%00b.qcow2", "ab.qcow2"},
		{"invalid utf-8", "https://h.example/a%FFb.qcow2", "ab.qcow2"},
		{"long multibyte", "https://h.example/" + long + ".qcow2", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := importEnv(t)
			in := e.importIn()
			in.URL = c.url
			snap, _, err := e.svc.Import(ctx, e.Project, in)
			require.NoError(t, err)
			file := e.App.Ent.Snapshot.GetX(ctx, snap.ID).ImportFile
			require.True(t, utf8.ValidString(file))
			require.NotContains(t, file, "\x00")
			require.LessOrEqual(t, len(file), 255)
			require.NotEmpty(t, file)
			if c.wantFile != "" {
				require.Equal(t, c.wantFile, file)
			}
			require.Equal(t, file, snap.Import.File)
		})
	}
}

func TestImportAnyModeAllowsPrivate(t *testing.T) {
	e := importEnv(t)
	require.NoError(t, e.settings.SetString(context.Background(), settings.KeyImageImports, "any"))
	in := e.importIn()
	in.URL = "http://10.1.2.3/x.img"
	_, _, err := e.svc.Import(context.Background(), e.Project, in)
	require.NoError(t, err)
}

func TestImportUnavailable(t *testing.T) {
	ctx := context.Background()
	t.Run("no import storage", func(t *testing.T) {
		e := newEnv(t)
		_, _, err := e.svc.Import(ctx, e.Project, e.importIn())
		ae := requireAPIErr(t, err, http.StatusConflict, "import_unavailable")
		require.Equal(t, "This location has no import storage.", ae.Msg)
		ok, reason, err := e.svc.ImportAvailability(ctx, e.Location)
		require.NoError(t, err)
		require.False(t, ok)
		require.Equal(t, "This location has no import storage.", reason)
	})
	t.Run("no online node", func(t *testing.T) {
		e := importEnv(t)
		e.App.Ent.Node.Update().Where(node.LocationID(e.Location)).SetStatus("offline").ExecX(ctx)
		_, _, err := e.svc.Import(ctx, e.Project, e.importIn())
		ae := requireAPIErr(t, err, http.StatusConflict, "import_unavailable")
		require.Equal(t, "No host in this location is online.", ae.Msg)
	})
	t.Run("off", func(t *testing.T) {
		e := importEnv(t)
		require.NoError(t, e.settings.SetString(ctx, settings.KeyImageImports, "off"))
		ok, reason, err := e.svc.ImportAvailability(ctx, e.Location)
		require.NoError(t, err)
		require.False(t, ok)
		require.Equal(t, "Your admin has turned off image imports.", reason)
	})
	t.Run("ok", func(t *testing.T) {
		e := importEnv(t)
		ok, reason, err := e.svc.ImportAvailability(ctx, e.Location)
		require.NoError(t, err)
		require.True(t, ok)
		require.Empty(t, reason)
	})
	t.Run("unknown location", func(t *testing.T) {
		e := importEnv(t)
		in := e.importIn()
		in.Location = "nowhere"
		_, _, err := e.svc.Import(ctx, e.Project, in)
		requireAPIErr(t, err, http.StatusNotFound, "not_found")
	})
}

func TestImportQuota(t *testing.T) {
	ctx := context.Background()
	e := importEnv(t)
	e.setQuota(t, 1, 100)
	_, _, err := e.svc.Import(ctx, e.Project, e.importIn())
	require.NoError(t, err)
	in := e.importIn()
	in.Name = "second"
	_, _, err = e.svc.Import(ctx, e.Project, in)
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "quota_exceeded")
	n, err := e.App.Ent.Snapshot.Query().Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestImportNameTaken(t *testing.T) {
	e := importEnv(t)
	_, _, err := e.svc.Import(context.Background(), e.Project, e.importIn())
	require.NoError(t, err)
	e.settle(t)
	_, _, err = e.svc.Import(context.Background(), e.Project, e.importIn())
	requireAPIErr(t, err, http.StatusConflict, "uniqueness_error")
}

func TestImportName(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	cases := []struct{ url, want string }{
		{"https://h/ubuntu-24.04.qcow2", "ubuntu-24-04-20261216-0930"},
		// The query string is not part of the file name, so a download endpoint names the image after its path.
		{"https://h/download?id=3", "download-20261216-0930"},
		{"https://h/", "image-20261216-0930"},
		{"https://h", "image-20261216-0930"},
		{"https://h/Debian_12__Generic.RAW", "debian-12-generic-20261216-0930"},
		{"https://h/---.img", "image-20261216-0930"},
		{"https://h/%C3%BCber-%E6%97%A5%E6%9C%AC.vmdk", "ber-20261216-0930"},
		{"https://h/日本語.qcow2", "image-20261216-0930"},
	}
	for _, c := range cases {
		require.Equal(t, c.want, snapshots.ImportName(c.url, now), c.url)
	}
	for _, base := range []string{strings.Repeat("a", 200), strings.Repeat("a", 41) + "-" + strings.Repeat("b", 40), strings.Repeat("a", 42) + "-b"} {
		got := snapshots.ImportName("https://h/"+base+".qcow2", now)
		require.LessOrEqual(t, len(got), 63)
		require.True(t, strings.HasSuffix(got, "-20261216-0930"), got)
		require.NotContains(t, got, "--")
		require.Regexp(t, `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`, got)
	}
}

func TestInferFormat(t *testing.T) {
	cases := []struct{ url, given, want string }{
		{"https://h/a.img", "", "raw"},
		{"https://h/a.raw", "", "raw"},
		{"https://h/a.VMDK", "", "vmdk"},
		{"https://h/a.qcow2?x=1", "", "qcow2"},
		{"https://h/a.img", "qcow2", "qcow2"},
		{"https://h/a", "vmdk", "vmdk"},
	}
	for _, c := range cases {
		got, err := snapshots.InferFormat(c.url, c.given)
		require.NoError(t, err, c.url)
		require.Equal(t, c.want, got, c.url)
	}
	for _, c := range []struct{ url, given string }{{"https://h/a", ""}, {"https://h/a.iso", ""}, {"https://h/a.img", "iso"}} {
		_, err := snapshots.InferFormat(c.url, c.given)
		require.Error(t, err, c.url)
	}
}

func TestFormatRequiredMessages(t *testing.T) {
	e := importEnv(t)
	in := e.importIn()
	in.URL = "https://h.example/disk"
	_, _, err := e.svc.Import(context.Background(), e.Project, in)
	ae := requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	require.Equal(t, "format is required when the URL doesn't end in .qcow2, .img, .raw or .vmdk", ae.Msg)

	up := e.uploadIn()
	up.FileName = "disk.bin"
	_, _, err = e.svc.Upload(context.Background(), e.Project, up)
	ae = requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	require.Equal(t, "format is required when the file name doesn't end in .qcow2, .img, .raw or .vmdk", ae.Msg)
}

func TestParseChecksum(t *testing.T) {
	alg, hex, err := snapshots.ParseChecksum("sha512:" + strings.Repeat("0F", 64))
	require.NoError(t, err)
	require.Equal(t, "sha512", alg)
	require.Equal(t, strings.Repeat("0f", 64), hex)
	alg, hex, err = snapshots.ParseChecksum("")
	require.NoError(t, err)
	require.Empty(t, alg+hex)
	for _, bad := range []string{"sha256", "sha256:", "sha256:abc", "sha1:" + strings.Repeat("a", 40), "sha512:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("g", 64)} {
		_, _, err = snapshots.ParseChecksum(bad)
		require.Error(t, err, bad)
	}
}

func (e *env) uploadIn() snapshots.UploadInput {
	return snapshots.UploadInput{FileName: "debian-12.qcow2", Size: 5 << 20, Location: "eu-1"}
}

func TestUploadCreatesImportSnapshot(t *testing.T) {
	ctx := context.Background()
	e := importEnv(t)
	snap, act, err := e.svc.Upload(ctx, e.Project, e.uploadIn())
	require.NoError(t, err)
	require.Equal(t, "debian-12-20261123-1405", snap.Name)
	require.Equal(t, "creating", snap.Status)
	require.Equal(t, "import", snap.Source)
	require.Equal(t, &snapshots.ImportFacts{File: "debian-12.qcow2", Format: "qcow2"}, snap.Import)
	require.Equal(t, "import_snapshot", act.Command)
	e.requireJob(t, act, "import_snapshot", snap.ID)

	row := e.App.Ent.Snapshot.GetX(ctx, snap.ID)
	require.Empty(t, row.ImportURL) // ent loads a NULL bytea as a pointer to a nil slice
	require.NotNil(t, row.ImportUploadSize)
	require.Equal(t, int64(5<<20), *row.ImportUploadSize)
	require.NotNil(t, row.ImportUploadSeenAt)
	require.Equal(t, "debian-12.qcow2", row.ImportFile)
	require.Equal(t, "qcow2", row.ImportFormat)
}

func TestUploadValidation(t *testing.T) {
	cases := []struct {
		name   string
		mod    func(*snapshots.UploadInput)
		status int
		code   string
	}{
		{"zero size", func(in *snapshots.UploadInput) { in.Size = 0 }, http.StatusUnprocessableEntity, "invalid_input"},
		{"no file name", func(in *snapshots.UploadInput) { in.FileName = "" }, http.StatusUnprocessableEntity, "invalid_input"},
		{"no format", func(in *snapshots.UploadInput) { in.FileName = "disk.bin" }, http.StatusUnprocessableEntity, "invalid_input"},
		{"over the cap", func(in *snapshots.UploadInput) { in.Size = 200<<30 + 1 }, http.StatusUnprocessableEntity, "image_too_large"},
		{"no location", func(in *snapshots.UploadInput) { in.Location = "" }, http.StatusUnprocessableEntity, "invalid_input"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := importEnv(t)
			in := e.uploadIn()
			c.mod(&in)
			_, _, err := e.svc.Upload(context.Background(), e.Project, in)
			requireAPIErr(t, err, c.status, c.code)
		})
	}
	t.Run("over the remaining quota", func(t *testing.T) {
		e := importEnv(t)
		e.setQuota(t, 10, 1)
		in := e.uploadIn()
		in.Size = 1<<30 + 1
		_, _, err := e.svc.Upload(context.Background(), e.Project, in)
		requireAPIErr(t, err, http.StatusUnprocessableEntity, "image_too_large")
		in.Size = 1 << 30
		_, _, err = e.svc.Upload(context.Background(), e.Project, in)
		require.NoError(t, err)
	})
	t.Run("imports off", func(t *testing.T) {
		e := importEnv(t)
		require.NoError(t, e.settings.SetString(context.Background(), settings.KeyImageImports, "off"))
		_, _, err := e.svc.Upload(context.Background(), e.Project, e.uploadIn())
		requireAPIErr(t, err, http.StatusForbidden, "import_disabled")
	})
	t.Run("no import storage", func(t *testing.T) {
		e := newEnv(t)
		_, _, err := e.svc.Upload(context.Background(), e.Project, e.uploadIn())
		requireAPIErr(t, err, http.StatusConflict, "import_unavailable")
	})
}
