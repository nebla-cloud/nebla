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
	"io"
	"mime"
	"mime/multipart"
	stdmail "net/mail"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmailAlternatives(t *testing.T) {
	m := Invitation("https://panel.test/invite/abc", "Dev <script>\r\nBcc: hidden", "read_only", "24 Dec 2026")
	html, plain, err := m.render()
	require.NoError(t, err)
	require.NotContains(t, html, "<script>")
	require.Contains(t, html, "Dev &lt;script&gt;")
	require.False(t, strings.ContainsAny(m.Subject, "\r\n"))
	for _, part := range []string{html, plain} {
		for _, value := range []string{"Read-only", "24 Dec 2026", "https://panel.test/invite/abc"} {
			require.Contains(t, part, value)
		}
	}
}

func TestWireMessage(t *testing.T) {
	msg := Invitation("https://panel.test/invite/abc", "Développement", "member", "28 Dec 2026")
	raw, err := encodeMessage("ops@example.test", "me@example.test", msg)
	require.NoError(t, err)
	env, err := stdmail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	subj, err := new(mime.WordDecoder).DecodeHeader(env.Header.Get("Subject"))
	require.NoError(t, err)
	require.Equal(t, msg.Subject, subj)
	require.Regexp(t, `^<[A-Z2-7]{26}@example\.test>$`, env.Header.Get("Message-ID"))
	parts := func(h string, r io.Reader, want string) *multipart.Reader {
		typ, params, err := mime.ParseMediaType(h)
		require.NoError(t, err)
		require.Equal(t, want, typ)
		return multipart.NewReader(r, params["boundary"])
	}
	alt := parts(env.Header.Get("Content-Type"), env.Body, "multipart/alternative")
	plain, err := alt.NextPart()
	require.NoError(t, err)
	body, err := io.ReadAll(plain)
	require.NoError(t, err)
	require.Contains(t, string(body), msg.URL)
	rich, err := alt.NextPart()
	require.NoError(t, err)
	related := parts(rich.Header.Get("Content-Type"), rich, "multipart/related")
	html, err := related.NextPart()
	require.NoError(t, err)
	body, err = io.ReadAll(html)
	require.NoError(t, err)
	require.Contains(t, string(body), "Développement")
	require.Contains(t, string(body), `href="`+msg.URL+`"`)
	pic, err := related.NextPart()
	require.NoError(t, err)
	require.Equal(t, "<lockup@nebla>", pic.Header.Get("Content-ID"))
	content, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, pic))
	require.NoError(t, err)
	require.Equal(t, logo, content)
}

func TestTestEmail(t *testing.T) {
	m := TestEmail()
	html, plain, err := m.render()
	require.NoError(t, err)
	require.Equal(t, "Nebla test email", m.Subject)
	for _, part := range []string{html, plain} {
		require.Contains(t, part, "Nebla test email")
		require.Contains(t, part, "Outgoing email from your Nebla panel works.")
	}
}

func TestResetLink(t *testing.T) {
	const link = "https://panel.test/reset-password#token=abc"
	m := ResetLink(link)
	html, plain, err := m.render()
	require.NoError(t, err)
	require.Equal(t, "Reset your Nebla password", m.Subject)
	require.Contains(t, html, `href="`+link+`"`)
	for _, part := range []string{html, plain} {
		for _, value := range []string{"Reset your password", "Choose a new password for your Nebla account.", "Choose a new password",
			"Link expires", "In one hour", "If you didn’t ask for this, ignore this email. Your password hasn’t changed.", link} {
			require.Contains(t, part, value)
		}
	}
}

func TestAlert(t *testing.T) {
	a := AlertMail{Kind: "triggered", Alert: "High CPU", What: "CPU", Limit: "90%", Lasting: "10 minutes", Noun: "server", Project: "Production",
		Link: "https://panel.test/p/1/alerts", Lines: []AlertLine{{Name: "web-<b>1</b>", Value: "97%"}}}
	m := Alert(a)
	require.Equal(t, "web-<b>1</b>: CPU above 90%", m.Subject)
	require.Equal(t, "CPU has been above 90% for 10 minutes on web-<b>1</b> in Production.", m.Body)
	html, plain, err := m.render()
	require.NoError(t, err)
	require.Contains(t, html, "web-&lt;b&gt;1&lt;/b&gt;")
	require.NotContains(t, html, "<b>1</b>")
	require.Contains(t, plain, "web-<b>1</b>: 97%")

	a.Lines = []AlertLine{{Name: "web-1", Value: "97%"}, {Name: "web-3", Value: "94%", Detail: "/var"}}
	require.Equal(t, "2 servers: CPU above 90%", Alert(a).Subject)
	a.More = 5
	m = Alert(a)
	require.Equal(t, "7 servers: CPU above 90%", m.Subject)
	html, plain, err = m.render()
	require.NoError(t, err)
	for _, part := range []string{html, plain} {
		require.Contains(t, part, "and 5 more")
		require.Contains(t, part, "94% on /var")
		require.Contains(t, part, "High CPU")
	}
	a.Kind = "recovered"
	require.Equal(t, "Recovered: 7 servers: CPU above 90%", Alert(a).Subject)
	require.Equal(t, "CPU is back under 90% on 7 servers in Production.", Alert(a).Body)
	a.Kind = "reminder"
	require.Equal(t, "Still active: 7 servers: CPU above 90%", Alert(a).Subject)
	require.Equal(t, "CPU is still above 90% on 7 servers in Production.", Alert(a).Body)
	a.Kind, a.Lasting, a.Project = "triggered", "", ""
	require.Equal(t, "CPU went above 90% on 7 servers.", Alert(a).Body)
}

func TestServerReady(t *testing.T) {
	const link = "https://panel.test/p/1/servers/2"
	m := ServerReady(ServerMail{Server: "web-1", IPv4: "192.0.2.10", IPv6: "2001:db8::10", Password: "abcde-fghij-kmnpq-rstuv", Link: link})
	require.Equal(t, "Your server web-1 is ready", m.Subject)
	require.Equal(t, "Your server web-1 is ready", m.Title)
	require.Equal(t, []detail{{"Server", "web-1"}, {"IPv4", "192.0.2.10"}, {"IPv6", "2001:db8::10"}, {"User", "root"},
		{"Password", "abcde-fghij-kmnpq-rstuv"}}, m.Details)
	html, plain, err := m.render()
	require.NoError(t, err)
	require.Contains(t, html, `href="`+link+`"`)
	for _, part := range []string{html, plain} {
		for _, value := range []string{"Log in with the root password below. You’ll be asked to choose a new one the first time.",
			"Server", "web-1", "IPv4", "192.0.2.10", "IPv6", "2001:db8::10", "User", "root", "Password", "abcde-fghij-kmnpq-rstuv",
			"Open server", link, "Didn’t get in? Use Reset root password on the server page."} {
			require.Contains(t, part, value)
		}
	}

	_, plain, err = ServerReady(ServerMail{Server: "web-1", Off: true}).render()
	require.NoError(t, err)
	require.Contains(t, plain, "Start it first, then log in with the root password below. You’ll be asked to choose a new one the first time.")

	_, plain, err = ServerReady(ServerMail{Server: "web-1", IPv4: "192.0.2.10"}).render()
	require.NoError(t, err)
	require.NotContains(t, plain, "IPv6")
	_, plain, err = ServerReady(ServerMail{Server: "web-1", IPv6: "2001:db8::10"}).render()
	require.NoError(t, err)
	require.NotContains(t, plain, "IPv4")
}
