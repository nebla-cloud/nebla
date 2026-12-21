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
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Encryption is how the connection to the SMTP server is protected. It is not
// called Security because that is the account-notice template.
type Encryption string

const (
	EncryptionStartTLS Encryption = "starttls"
	EncryptionTLS      Encryption = "tls"
	EncryptionNone     Encryption = "none"
)

const maxFieldLen = 255

// Config describes an SMTP server.
type Config struct {
	Host     string
	Port     int
	Security Encryption
	Username string
	Password string
	From     string // empty means nebla@<panel host>
	// Opportunistic uses STARTTLS only when offered; set for smtp:// URLs.
	Opportunistic bool
}

// ParseURL reads PANEL_SMTP_URL. The bool is false when smtpURL is empty.
// It does not call Validate, so it accepts whatever New always has.
func ParseURL(smtpURL string) (Config, bool, error) {
	if smtpURL == "" {
		return Config{}, false, nil
	}
	// Parser errors quote the URL, password included, so none of their text is kept.
	u, err := url.Parse(smtpURL)
	if err != nil {
		return Config{}, false, errors.New("PANEL_SMTP_URL: not a valid URL; percent-encode special characters in the username and password")
	}
	c := Config{Host: u.Hostname(), From: u.Query().Get("from")}
	switch u.Scheme {
	case "smtp":
		c.Security, c.Port, c.Opportunistic = EncryptionStartTLS, 587, true
	case "smtps":
		c.Security, c.Port = EncryptionTLS, 465
	default:
		return Config{}, false, errors.New("PANEL_SMTP_URL: scheme must be smtp or smtps")
	}
	if c.Host == "" {
		return Config{}, false, errors.New("PANEL_SMTP_URL: host is required")
	}
	if p := u.Port(); p != "" {
		if c.Port, err = strconv.Atoi(p); err != nil {
			return Config{}, false, errors.New("PANEL_SMTP_URL: invalid port")
		}
	}
	if u.User != nil {
		c.Username = u.User.Username()
		c.Password, _ = u.User.Password()
	}
	if strings.ContainsAny(c.From, "\r\n") {
		return Config{}, false, errors.New("PANEL_SMTP_URL: invalid from address")
	}
	return c, true, nil
}

// Validate checks a Config built from user input. The messages are fit to show to users.
func (c Config) Validate() error {
	if c.Host == "" {
		return errors.New("host is required")
	}
	if len(c.Host) > maxFieldLen || strings.ContainsAny(c.Host, " \t\r\n/\\") {
		return errors.New("host is not valid")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	switch c.Security {
	case EncryptionStartTLS, EncryptionTLS, EncryptionNone:
	default:
		return errors.New("encryption must be starttls, tls or none")
	}
	if len(c.Username) > maxFieldLen || len(c.Password) > maxFieldLen {
		return errors.New("username and password must be at most 255 bytes")
	}
	if c.Security == EncryptionNone && c.Username != "" && !isLoopback(c.Host) {
		return errors.New("credentials cannot be sent without encryption")
	}
	if c.From != "" && !ValidAddress(c.From) {
		return errors.New("from must be a plain email address")
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DefaultFrom is the sender address used when none is configured.
func DefaultFrom(baseURL string) string {
	host := "localhost"
	if b, err := url.Parse(baseURL); err == nil && b.Hostname() != "" {
		host = b.Hostname()
	}
	return "nebla@" + host
}
