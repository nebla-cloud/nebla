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
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"
	"time"
)

// ValidAddress accepts a single mailbox without a display name or extra headers.
func ValidAddress(s string) bool {
	if len(s) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s && !strings.ContainsAny(s, "\r\n")
}

func encodeMessage(from, to string, m Message) ([]byte, error) {
	if !ValidAddress(from) || !ValidAddress(to) || strings.ContainsAny(m.Subject, "\r\n") {
		return nil, errors.New("mail: invalid header")
	}
	html, plain, err := m.render()
	if err != nil {
		return nil, err
	}
	// Gmail and others distrust mail without a Message-ID, and not every mail server adds one.
	id := rand.Text() + from[strings.LastIndexByte(from, '@'):]
	var buf bytes.Buffer
	alt := multipart.NewWriter(&buf)
	fmt.Fprintf(&buf, "From: Nebla <%s>\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s>\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n",
		from, to, mime.QEncoding.Encode("UTF-8", m.Subject), time.Now().UTC().Format(time.RFC1123Z), id, alt.Boundary())
	if err := writeText(alt, "text/plain", plain); err != nil {
		return nil, err
	}
	// The HTML alternative carries its own logo so clients need no external images.
	var rich bytes.Buffer
	related := multipart.NewWriter(&rich)
	if err := writeText(related, "text/html", html); err != nil {
		return nil, err
	}
	pic, err := related.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"image/png"},
		"Content-Disposition":       {"inline"},
		"Content-Id":                {"<lockup@nebla>"},
		"Content-Transfer-Encoding": {"base64"},
	})
	if err != nil {
		return nil, err
	}
	for chunk := range slices.Chunk(logo, 57) {
		if _, err := fmt.Fprintf(pic, "%s\r\n", base64.StdEncoding.EncodeToString(chunk)); err != nil {
			return nil, err
		}
	}
	if err := related.Close(); err != nil {
		return nil, err
	}
	part, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": {mime.FormatMediaType("multipart/related", map[string]string{"boundary": related.Boundary(), "type": "text/html"})}})
	if err != nil {
		return nil, err
	}
	if _, err = rich.WriteTo(part); err != nil {
		return nil, err
	}
	if err := alt.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeText(m *multipart.Writer, typ, body string) error {
	part, err := m.CreatePart(textproto.MIMEHeader{"Content-Type": {typ + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
	if err != nil {
		return err
	}
	enc := quotedprintable.NewWriter(part)
	if _, err := enc.Write([]byte(body)); err != nil {
		return err
	}
	return enc.Close()
}
