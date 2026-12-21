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
	"encoding/base64"
	"errors"
	"net/textproto"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nebla-cloud/nebla/internal/mail/mailtest"
)

func TestParseURL(t *testing.T) {
	_, ok, err := ParseURL("")
	require.NoError(t, err)
	require.False(t, ok)

	c, ok, err := ParseURL("smtps://u:p%40ss@mail.example.com")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, Config{Host: "mail.example.com", Port: 465, Security: EncryptionTLS, Username: "u", Password: "p@ss"}, c)

	c, _, err = ParseURL("smtp://mail.example.com:2525?from=ops@example.com")
	require.NoError(t, err)
	require.Equal(t, Config{Host: "mail.example.com", Port: 2525, Security: EncryptionStartTLS, From: "ops@example.com", Opportunistic: true}, c)

	c, _, err = ParseURL("smtp://h")
	require.NoError(t, err)
	require.Equal(t, 587, c.Port)
	require.Equal(t, EncryptionStartTLS, c.Security)
	require.True(t, c.Opportunistic)

	c, _, err = ParseURL("smtps://h")
	require.NoError(t, err)
	require.Equal(t, 465, c.Port)
	require.Equal(t, EncryptionTLS, c.Security)
	require.False(t, c.Opportunistic)

	for _, bad := range []string{"http://mail.example.com", "smtp://", "smtp://h?from=a@b.c%0d%0aBcc:x"} {
		_, _, err = ParseURL(bad)
		require.ErrorContains(t, err, "PANEL_SMTP_URL", bad)
	}
}

func TestDefaultFrom(t *testing.T) {
	require.Equal(t, "nebla@panel.example.com", DefaultFrom("https://panel.example.com:8443"))
	require.Equal(t, "nebla@localhost", DefaultFrom(""))
}

func TestValidate(t *testing.T) {
	long := strings.Repeat("a", 256)
	good := Config{Host: "mail.example.com", Port: 587, Security: EncryptionStartTLS, Username: "u", Password: "p", From: "ops@example.com"}
	with := func(f func(*Config)) Config { c := good; f(&c); return c }
	for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
		require.NoError(t, Config{Host: host, Port: 25, Security: EncryptionNone, Username: "u"}.Validate(), host)
	}
	require.NoError(t, good.Validate())
	invalid := map[string]Config{
		"empty host":     with(func(c *Config) { c.Host = "" }),
		"host space":     with(func(c *Config) { c.Host = "a b" }),
		"host slash":     with(func(c *Config) { c.Host = "a/b" }),
		"host newline":   with(func(c *Config) { c.Host = "a\nb" }),
		"port 0":         with(func(c *Config) { c.Port = 0 }),
		"port 65536":     with(func(c *Config) { c.Port = 65536 }),
		"security":       with(func(c *Config) { c.Security = "ssl" }),
		"none with auth": with(func(c *Config) { c.Security = EncryptionNone }),
		"from word":      with(func(c *Config) { c.From = "nope" }),
		"from display":   with(func(c *Config) { c.From = "Ops <ops@example.com>" }),
		"from injection": with(func(c *Config) { c.From = "a@b.c\r\nBcc: x" }),
		"long host":      with(func(c *Config) { c.Host = long }),
		"long username":  with(func(c *Config) { c.Username = long }),
		"long password":  with(func(c *Config) { c.Password = long }),
	}
	for name, c := range invalid {
		require.Error(t, c.Validate(), name)
	}
}

func TestStrictStartTLS(t *testing.T) {
	srv := mailtest.Start(t, mailtest.Options{})
	c := Config{Host: srv.Host(), Port: srv.Port(), Security: EncryptionStartTLS, From: "nebla@example.test"}
	err := NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test"))
	require.ErrorContains(t, err, "STARTTLS")
	require.Empty(t, srv.Messages())

	c.Opportunistic = true
	require.NoError(t, NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test")))
	require.Len(t, srv.Messages(), 1)
}

func TestNoneSkipsStartTLS(t *testing.T) {
	srv := mailtest.Start(t, mailtest.Options{StartTLS: true})
	c := Config{Host: srv.Host(), Port: srv.Port(), Security: EncryptionNone, From: "nebla@example.test"}
	require.NoError(t, NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test")))
	require.Len(t, srv.Messages(), 1)

	c.Security = EncryptionStartTLS
	require.Error(t, NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test")))
	require.Len(t, srv.Messages(), 1)
}

func TestParseURLErrorsHideCredentials(t *testing.T) {
	for _, raw := range []string{
		"smtp://u:s3cr3t@h:abc",
		"smtp://u:s3/cr3t@h",
		"smtp://u:s3%zzcr3t@h",
		"smtp://u:s3cr3t@h:99999999999999999999",
	} {
		_, _, err := ParseURL(raw)
		if err == nil {
			continue
		}
		require.ErrorContains(t, err, "PANEL_SMTP_URL", raw)
		for _, leak := range []string{"s3cr3t", "s3", "cr3t"} {
			require.NotContains(t, err.Error(), leak, raw)
		}
	}
	_, _, err := ParseURL("smtp://u:s3cr3t@h:abc")
	require.Error(t, err)
}

func TestSendFailsClosedOnUnknownEncryption(t *testing.T) {
	srv := mailtest.Start(t, mailtest.Options{})
	for _, sec := range []Encryption{"", "ssl"} {
		c := Config{Host: srv.Host(), Port: srv.Port(), Security: sec, From: "nebla@example.test"}
		err := NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test"))
		require.ErrorContains(t, err, "encryption")
	}
	require.Zero(t, srv.Conns())
	require.Empty(t, srv.Messages())
}

func TestAuthErrorsHideCredentials(t *testing.T) {
	const user, password = "mailer", "s3cret-value"
	for name, tc := range map[string]struct {
		opts mailtest.Options
		want string
		sent int
	}{
		"no AUTH":          {mailtest.Options{EchoUnknown: true}, "does not offer AUTH", 0},
		"refused":          {mailtest.Options{Auth: true, RejectAuth: 535}, "the mail server refused the username or password (code 535)", 1},
		"temporary":        {mailtest.Options{Auth: true, RejectAuth: 454}, "the mail server refused the login (code 454)", 1},
		"no such command":  {mailtest.Options{Auth: true, RejectAuth: 500}, "the mail server refused the login (code 500)", 1},
		"malformed answer": {mailtest.Options{Auth: true, RejectAuth: 9}, "the mail server sent a malformed reply to the login", 1},
	} {
		t.Run(name, func(t *testing.T) {
			srv := mailtest.Start(t, tc.opts)
			c := Config{Host: srv.Host(), Port: srv.Port(), Security: EncryptionNone, Username: user, Password: password, From: "nebla@example.test"}
			err := NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test"))
			require.ErrorContains(t, err, tc.want)
			for _, leak := range []string{password, user + ":" + password, base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + password))} {
				require.NotContains(t, err.Error(), leak)
			}
			var reply *textproto.Error
			require.False(t, errors.As(err, &reply), "the server's own words must not be reachable")
			var malformed textproto.ProtocolError
			require.False(t, errors.As(err, &malformed), "the server's own words must not be reachable")
			require.Len(t, srv.Auths(), tc.sent)
			require.Empty(t, srv.Messages())
		})
	}
}

func TestDeliveredWithoutQuit(t *testing.T) {
	srv := mailtest.Start(t, mailtest.Options{DropAfterData: true})
	c := Config{Host: srv.Host(), Port: srv.Port(), Security: EncryptionNone, From: "nebla@example.test"}
	require.NoError(t, NewSMTP(c, "").Send(t.Context(), "person@example.test", Welcome("https://panel.example.test")))
	require.Len(t, srv.Messages(), 1)
}
