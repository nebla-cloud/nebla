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
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/cloudinit"
	"github.com/stretchr/testify/require"
)

const appScript = "#!/bin/bash\necho 'it''s' \"$HOME\" @SCRIPT@\n"

// vendorParts returns the vendor-data parts by content type, in order.
func vendorParts(t *testing.T, vd string) (types, bodies []string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(vd))
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return types, bodies
		}
		require.NoError(t, err)
		b, err := io.ReadAll(p)
		require.NoError(t, err)
		mt, _, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		require.NoError(t, err)
		types, bodies = append(types, mt), append(bodies, string(b))
	}
}

func TestAppInVendorData(t *testing.T) {
	in := input()
	_, plain := readISO(t, in)
	in.AppScript, in.AppPassword = appScript, "abc-DEF-123"
	_, files := readISO(t, in)
	types, bodies := vendorParts(t, files["vendor-data"])
	require.Equal(t, []string{"text/x-shellscript"}, types)
	require.Equal(t, plain["user-data"], files["user-data"], "an app leaves user data alone")

	m := regexp.MustCompile(`echo (\S+) \| base64 -d`).FindAllStringSubmatch(bodies[0], -1)
	require.Len(t, m, 2)
	for i, want := range []string{appScript, "NEBLA_APP_PASSWORD=abc-DEF-123\n"} {
		got, err := base64.StdEncoding.DecodeString(m[i][1])
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}

	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(bodies[0])
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestAppKeepsNetRefresh(t *testing.T) {
	in := input()
	in.NetRefresh, in.AppScript = true, appScript
	_, files := readISO(t, in)
	types, bodies := vendorParts(t, files["vendor-data"])
	require.Equal(t, []string{"text/cloud-config", "text/x-shellscript"}, types)
	require.Equal(t, "#cloud-config\nupdates:\n  network:\n    when: [boot]\n", bodies[0])
}

func TestAppNotInNetHash(t *testing.T) {
	in := input()
	in.NetRefresh = true
	h := cloudinit.NetHash(in)
	in.AppScript = appScript
	require.Equal(t, h, cloudinit.NetHash(in), "an app must not cause a new setup disk")
}
