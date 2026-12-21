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
	"context"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	s, err := New("", "https://panel.example.com")
	require.NoError(t, err)
	require.IsType(t, Noop{}, s)

	s, err = New("smtps://u:p%40ss@mail.example.com", "https://panel.example.com:8443")
	require.NoError(t, err)
	m := s.(*SMTP)
	require.Equal(t, "465", m.port)
	require.Equal(t, "p@ss", m.pass)
	require.Equal(t, "nebla@panel.example.com", m.from)

	s, err = New("smtp://mail.example.com:2525?from=ops@example.com", "")
	require.NoError(t, err)
	require.Equal(t, "ops@example.com", s.(*SMTP).from)

	_, err = New("http://mail.example.com", "")
	require.Error(t, err)
	require.Error(t, s.Send(context.Background(), "a@example.com\r\nBcc: x", Welcome("https://panel.example.test")))
}

func TestSMTPDelivery(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	captured := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		tp := textproto.NewConn(conn)
		_ = tp.PrintfLine("220 local mail")
		for {
			line, err := tp.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO "), line == "MAIL FROM:<nebla@example.test>", line == "RCPT TO:<person@example.test>":
				_ = tp.PrintfLine("250 OK")
			case line == "DATA":
				_ = tp.PrintfLine("354 Start mail input")
				data, err := tp.ReadDotBytes()
				if err != nil {
					return
				}
				captured <- data
				_ = tp.PrintfLine("250 Accepted")
			case line == "QUIT":
				_ = tp.PrintfLine("221 Bye")
				return
			default:
				_ = tp.PrintfLine("500 Unexpected SMTP command")
				return
			}
		}
	}()
	sender, err := New("smtp://"+listener.Addr().String()+"?from=nebla@example.test", "https://panel.example.test")
	require.NoError(t, err)
	require.NoError(t, sender.Send(t.Context(), "person@example.test", Verification("https://panel.example.test/signup#token=example", false)))
	raw := string(<-captured)
	require.Contains(t, raw, "Subject: Verify your email for Nebla")
	require.Contains(t, raw, "multipart/alternative")
	require.Contains(t, raw, "text/plain")
	require.Contains(t, raw, "text/html")
	require.Contains(t, raw, "Content-Id: <lockup@nebla>")
}
