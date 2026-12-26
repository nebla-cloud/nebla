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

// Package mail sends outbound email over SMTP.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"time"
)

type Sender interface {
	Send(ctx context.Context, to string, message Message) error
}

// Noop drops every message; it is used when PANEL_SMTP_URL is empty.
type Noop struct{}

func (Noop) Send(context.Context, string, Message) error { return nil }

// New returns an SMTP sender for smtp:// or smtps:// URLs, or Noop when smtpURL is empty.
func New(smtpURL, baseURL string) (Sender, error) {
	c, ok, err := ParseURL(smtpURL)
	if err != nil {
		return nil, err
	}
	if !ok {
		return Noop{}, nil
	}
	return NewSMTP(c, baseURL), nil
}

type SMTP struct {
	c    Config
	from string
}

// NewSMTP returns a sender for c; baseURL supplies the default From host.
func NewSMTP(c Config, baseURL string) *SMTP {
	from := c.From
	if from == "" {
		from = DefaultFrom(baseURL)
	}
	return &SMTP{c: c, from: from}
}

func (s *SMTP) Send(ctx context.Context, to string, message Message) error {
	msg, err := encodeMessage(s.from, to, message)
	if err != nil {
		return err
	}
	switch s.c.Security {
	case EncryptionStartTLS, EncryptionTLS, EncryptionNone:
	default:
		return errors.New("mail: encryption must be starttls, tls or none")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.c.Host, strconv.Itoa(s.c.Port)))
	if err != nil {
		return fmt.Errorf("mail: dial: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	tlsCfg := &tls.Config{ServerName: s.c.Host, MinVersion: tls.VersionTLS12}
	if s.c.Security == EncryptionTLS {
		conn = tls.Client(conn, tlsCfg)
	}
	c, err := smtp.NewClient(conn, s.c.Host)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	defer c.Close()
	// Extension hides a failed greeting, so greet here to report it.
	if err := c.Hello("localhost"); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if s.c.Security == EncryptionStartTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		} else if !s.c.Opportunistic {
			return errors.New("mail: server does not offer STARTTLS")
		}
	}
	if s.c.Username != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return errors.New("mail: server does not offer AUTH, so the username and password can't be used")
		}
		if err := c.Auth(smtp.PlainAuth("", s.c.Username, s.c.Password, s.c.Host)); err != nil {
			return authError(err)
		}
	}
	if err := c.Mail(s.from); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	// The server has the message now, so a failed goodbye must not make the caller send it again.
	_ = c.Quit()
	return nil
}

// WithoutReply drops the mail server's own words from a Send error, because job errors are stored and logged, and a
// server that refuses a message may quote it.
func WithoutReply(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Errorf("the mail server replied with code %d", reply.Code)
	}
	var malformed textproto.ProtocolError
	if errors.As(err, &malformed) {
		return errors.New("the mail server sent a malformed reply")
	}
	return err
}

// authError drops the mail server's own words, and doesn't wrap them either: a server may quote the AUTH command,
// which carries the password, and callers log these errors or show them to admins.
func authError(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		if reply.Code == 535 {
			return errors.New("mail: the mail server refused the username or password (code 535)")
		}
		return fmt.Errorf("mail: the mail server refused the login (code %d)", reply.Code)
	}
	var malformed textproto.ProtocolError
	if errors.As(err, &malformed) {
		return errors.New("mail: the mail server sent a malformed reply to the login")
	}
	return fmt.Errorf("mail: auth: %w", err)
}
