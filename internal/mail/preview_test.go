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

package mail

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Set NEBLA_MAIL_PREVIEW to an HTML path to export an offline gallery.
func TestPreviewMessages(t *testing.T) {
	const base = "https://panel.example.test"
	const when = "21 Dec 2026, 09:41 UTC"
	samples := []Message{
		Verification(base+"/signup#token=example&email=hexy%40example.test", false),
		Invitation(base+"/invite/sample-invitation", "hexy-lab", "admin", "28 Dec 2026, 09:41 UTC"),
		Welcome(base),
		TestEmail(),
		Verification(base+"/verify-email#token=example&email=hexy%40example.test", true),
		ResetLink(base + "/reset-password#token=example"),
		RoleChanged(base+"/p/12/servers", "hexy-lab", "read_only"),
		AccessRemoved("hexy-lab"),
		WebhookPaused(base+"/p/12/webhooks", "Deploy bot", "https://hooks.example.com"),
	}
	for _, kind := range []string{"triggered", "recovered", "reminder"} {
		samples = append(samples, Alert(AlertMail{Kind: kind, Alert: "High CPU", What: "CPU", Limit: "90%", Lasting: "10 minutes", Noun: "server",
			Project: "hexy-lab", Link: base + "/p/12/alerts", Lines: []AlertLine{{Name: "web-1", Value: "97%"}, {Name: "web-3", Value: "94.5%"}}, More: 3}))
	}
	for _, event := range []Event{PasswordChanged, PasswordReset, EmailChanged, TOTPEnabled, TOTPDisabled, TOTPReset, PasskeyAdded, PasskeyRemoved, PasskeysReset, SSOConnected, SSODisconnected} {
		samples = append(samples, Security(event, when))
	}
	var previews []map[string]string
	for _, m := range samples {
		html, plain, err := m.render()
		require.NoError(t, err)
		require.Contains(t, plain, m.Title)
		require.NotContains(t, html, "ZgotmplZ")
		require.Contains(t, html, "cid:lockup@nebla")
		if m.Action != "" {
			require.Contains(t, plain, m.URL)
		}
		for _, d := range m.Details {
			require.NotEmpty(t, d.Value)
		}
		previews = append(previews, map[string]string{
			"subject": m.Subject, "title": m.Title, "text": plain,
			"html": strings.ReplaceAll(html, `href="`, `data-href="`),
		})
	}
	if file := os.Getenv("NEBLA_MAIL_PREVIEW"); file != "" {
		page, err := os.ReadFile("testdata/preview.html")
		require.NoError(t, err)
		data, err := json.Marshal(previews)
		require.NoError(t, err)
		page = bytes.Replace(page, []byte("PREVIEW_DATA"), data, 1)
		page = bytes.Replace(page, []byte("LOGO_DATA"), []byte(base64.StdEncoding.EncodeToString(logo)), 1)
		require.NoError(t, os.WriteFile(file, page, 0600))
	}
}
