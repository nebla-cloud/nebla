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

// Package mailtest provides a loopback SMTP server for tests.
package mailtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// Options configures a Server.
type Options struct {
	// StartTLS advertises STARTTLS and upgrades with a self-signed certificate,
	// which clients that verify certificates will reject.
	StartTLS bool
	// RejectRcpt is the full reply line sent to RCPT, for example "550 no such user".
	RejectRcpt string
	// Auth advertises AUTH PLAIN and records the credentials it receives.
	Auth bool
	// RejectAuth is a reply code, for example 535. AUTH PLAIN gets it with the whole command quoted back.
	RejectAuth int
	// EchoUnknown quotes a command the server doesn't know in its reply, as some servers do.
	EchoUnknown bool
	// DropAfterData closes the connection once a message is accepted, before QUIT.
	DropAfterData bool
}

// Message is one delivered message.
type Message struct {
	From, To, Data string
}

// Server is a loopback SMTP server that records what it receives.
type Server struct {
	opts     Options
	listener net.Listener
	tlsCfg   *tls.Config

	mu       sync.Mutex
	messages []Message
	auths    []string
	conns    int
}

// Start listens on a loopback port until the test ends.
func Start(t testing.TB, o Options) *Server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("mailtest: listen: %v", err)
	}
	s := &Server{opts: o, listener: l}
	if o.StartTLS {
		s.tlsCfg = &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}, MinVersion: tls.VersionTLS12}
	}
	t.Cleanup(func() { _ = l.Close() })
	go s.accept()
	return s
}

func (s *Server) Host() string { return "127.0.0.1" }

func (s *Server) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

// Messages returns the messages accepted so far.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// Auths returns the "username:password" pairs received through AUTH PLAIN.
func (s *Server) Auths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auths...)
}

// Conns returns how many connections have been accepted.
func (s *Server) Conns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

func (s *Server) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns++
		s.mu.Unlock()
		go s.serve(conn)
	}
}

func (s *Server) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	tp := textproto.NewConn(conn)
	_ = tp.PrintfLine("220 mailtest ESMTP")
	var from, to string
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO "):
			ext := []string{}
			if s.tlsCfg != nil {
				ext = append(ext, "STARTTLS")
			}
			if s.opts.Auth {
				ext = append(ext, "AUTH PLAIN")
			}
			_ = tp.PrintfLine("250%smailtest", map[bool]string{true: "-", false: " "}[len(ext) > 0])
			for i, e := range ext {
				sep := "-"
				if i == len(ext)-1 {
					sep = " "
				}
				_ = tp.PrintfLine("250%s%s", sep, e)
			}
		case s.opts.Auth && strings.HasPrefix(upper, "AUTH PLAIN "):
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN "):]))
			parts := strings.Split(string(raw), "\x00")
			if err != nil || len(parts) != 3 {
				_ = tp.PrintfLine("501 Bad AUTH PLAIN")
				continue
			}
			s.mu.Lock()
			s.auths = append(s.auths, parts[1]+":"+parts[2])
			s.mu.Unlock()
			if s.opts.RejectAuth != 0 {
				_ = tp.PrintfLine("%d Refused: %s", s.opts.RejectAuth, line)
				continue
			}
			_ = tp.PrintfLine("235 Authenticated")
		case upper == "STARTTLS" && s.tlsCfg != nil:
			_ = tp.PrintfLine("220 Ready to start TLS")
			tc := tls.Server(conn, s.tlsCfg)
			if tc.Handshake() != nil {
				return
			}
			conn = tc
			tp = textproto.NewConn(tc)
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = addr(line)
			_ = tp.PrintfLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			if s.opts.RejectRcpt != "" {
				_ = tp.PrintfLine("%s", s.opts.RejectRcpt)
				continue
			}
			to = addr(line)
			_ = tp.PrintfLine("250 OK")
		case upper == "DATA":
			_ = tp.PrintfLine("354 Start mail input")
			data, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.messages = append(s.messages, Message{From: from, To: to, Data: string(data)})
			s.mu.Unlock()
			_ = tp.PrintfLine("250 Accepted")
			if s.opts.DropAfterData {
				return
			}
		case upper == "RSET", upper == "NOOP":
			_ = tp.PrintfLine("250 OK")
		case upper == "QUIT":
			_ = tp.PrintfLine("221 Bye")
			return
		default:
			if s.opts.EchoUnknown {
				_ = tp.PrintfLine("500 Unknown command: %s", line)
				continue
			}
			_ = tp.PrintfLine("500 Unexpected SMTP command")
			return
		}
	}
}

// addr extracts the address from "MAIL FROM:<a@b>" style lines.
func addr(line string) string {
	_, rest, _ := strings.Cut(line, ":")
	rest = strings.TrimSpace(rest)
	if i := strings.Index(rest, ">"); i >= 0 {
		rest = rest[:i]
	}
	return strings.TrimPrefix(rest, "<")
}

func selfSigned(t testing.TB) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("mailtest: key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "mailtest"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("mailtest: certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
