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

// Package mailsettings stores the outgoing email configuration an admin enters
// in the panel and decides on every send which configuration applies: the panel
// row first, then PANEL_SMTP_URL, then nothing.
package mailsettings

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/settings"
)

// Key is the settings row that holds the panel's SMTP configuration.
const Key = "smtp"

// Source says where the effective configuration comes from.
type Source string

const (
	SourcePanel Source = "panel"
	SourceEnv   Source = "env"
	SourceNone  Source = "none"
)

var errUnreadable = errors.New("mailsettings: saved mail settings cannot be read; enter the password again")

type Options struct {
	Settings *settings.Store
	Box      *crypto.Box // nil makes saving a password and reading a saved one fail
	Env      *mail.Config
	BaseURL  string
	Logger   *slog.Logger
}

// View is what the admin settings page shows. It never carries the password.
type View struct {
	Source                                   Source
	Host                                     string
	Port                                     int
	Security                                 mail.Encryption
	Username, From                           string
	PasswordSet, EnvAvailable, NeedsPassword bool
}

// Input is the form an admin submits.
type Input struct {
	Host           string
	Port           int
	Security       mail.Encryption
	Username, From string
	Password       *string // nil keeps the effective one, "" means none
}

type Service struct {
	settings *settings.Store
	box      *crypto.Box
	env      *mail.Config
	baseURL  string
	log      *slog.Logger
}

func New(o Options) *Service {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Service{settings: o.Settings, box: o.Box, env: o.Env, baseURL: o.BaseURL, log: o.Logger}
}

// row is the JSON stored under Key. Password is the sealed password, base64 encoded.
type row struct {
	Host     string          `json:"host"`
	Port     int             `json:"port"`
	Security mail.Encryption `json:"security"`
	Username string          `json:"username"`
	Password string          `json:"password,omitempty"`
	From     string          `json:"from"`
}

// effective is the configuration that applies right now.
type effective struct {
	source Source
	cfg    mail.Config
	// unreadable means a panel row exists but cannot be used: its JSON is
	// malformed, it is not a usable configuration, or its password cannot be decrypted. cfg.Password is empty.
	unreadable  bool
	passwordSet bool
}

// current decides which configuration applies, reading the row through store.
// A lookup error is returned as is and never falls back to the env config.
func (s *Service) current(ctx context.Context, store *settings.Store) (effective, error) {
	raw, ok, err := store.Lookup(ctx, Key)
	if err != nil {
		return effective{}, err
	}
	if !ok {
		if s.env == nil {
			return effective{source: SourceNone}, nil
		}
		return effective{source: SourceEnv, cfg: *s.env, passwordSet: s.env.Password != ""}, nil
	}
	var r row
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return effective{source: SourcePanel, unreadable: true}, nil
	}
	e := effective{source: SourcePanel, passwordSet: r.Password != "", cfg: mail.Config{
		Host: r.Host, Port: r.Port, Security: r.Security, Username: r.Username, From: r.From,
	}}
	if e.cfg.Validate() != nil {
		e.unreadable = true
		return e, nil
	}
	if r.Password != "" {
		pw, err := s.open(r.Password)
		if err != nil {
			e.unreadable = true
			return e, nil
		}
		e.cfg.Password = pw
	}
	return e, nil
}

func (s *Service) open(stored string) (string, error) {
	if s.box == nil {
		return "", crypto.ErrDecrypt
	}
	sealed, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return "", crypto.ErrDecrypt
	}
	plain, err := s.box.Open(sealed)
	return string(plain), err
}

func (s *Service) View(ctx context.Context) (View, error) {
	e, err := s.current(ctx, s.settings)
	if err != nil {
		return View{}, err
	}
	return View{
		Source: e.source, Host: e.cfg.Host, Port: e.cfg.Port, Security: e.cfg.Security,
		Username: e.cfg.Username, From: e.cfg.From,
		PasswordSet: e.passwordSet, EnvAvailable: s.env != nil, NeedsPassword: e.unreadable,
	}, nil
}

// Enabled reports whether Send can deliver: a configuration applies and is
// readable. An error means unknown, never off.
func (s *Service) Enabled(ctx context.Context) (bool, error) {
	e, err := s.current(ctx, s.settings)
	if err != nil {
		return false, err
	}
	return e.source != SourceNone && !e.unreadable, nil
}

// Configured reports whether any configuration exists, reading through db so
// it can run inside a transaction. An unreadable row counts as configured.
func (s *Service) Configured(ctx context.Context, db *ent.Client) (bool, error) {
	e, err := s.current(ctx, settings.New(db))
	if err != nil {
		return false, err
	}
	return e.source != SourceNone, nil
}

// Send implements mail.Sender with whatever configuration applies now.
func (s *Service) Send(ctx context.Context, to string, message mail.Message) error {
	e, err := s.current(ctx, s.settings)
	if err != nil {
		return err
	}
	switch {
	case e.source == SourceNone:
		return nil
	case e.unreadable:
		s.log.Error("saved mail settings cannot be read; email is not being sent")
		return errUnreadable
	}
	return mail.NewSMTP(e.cfg, s.baseURL).Send(ctx, to, message)
}

// Save stores the settings as the panel configuration.
func (s *Service) Save(ctx context.Context, in Input) error {
	cfg, err := s.resolve(ctx, in)
	if err != nil {
		return err
	}
	r := row{Host: cfg.Host, Port: cfg.Port, Security: cfg.Security, Username: cfg.Username, From: cfg.From}
	if cfg.Password != "" {
		if s.box == nil {
			return errors.New("mailsettings: no secret key is configured to store a password")
		}
		r.Password = base64.StdEncoding.EncodeToString(s.box.Seal([]byte(cfg.Password)))
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.settings.InTx(ctx, func(st *settings.Store, tx *ent.Client) error {
		old, err := s.current(ctx, st)
		if err != nil {
			return err
		}
		if err := st.SetString(ctx, Key, string(raw)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Event: audit.EmailSettingsUpdate, Changes: changes(old, cfg)})
	})
}

// Remove deletes the panel configuration; the env config applies again, if any.
func (s *Service) Remove(ctx context.Context) error {
	return s.settings.InTx(ctx, func(st *settings.Store, tx *ent.Client) error {
		if _, ok, err := st.Lookup(ctx, Key); err != nil || !ok {
			return err
		}
		if err := st.Delete(ctx, Key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Event: audit.EmailSettingsDelete})
	})
}

// changes compares what applied before with cfg. The login is only named as changed: some mail services use an API token
// as the username too.
func changes(old effective, cfg mail.Config) []audit.Change {
	out := slices.Concat(
		audit.Diff("host", old.cfg.Host, cfg.Host),
		audit.Diff("port", old.cfg.Port, cfg.Port),
		audit.Diff("security", old.cfg.Security, cfg.Security),
		audit.Diff("from", old.cfg.From, cfg.From))
	if old.cfg.Username != cfg.Username {
		out = append(out, audit.SecretChanged("username"))
	}
	if old.unreadable || old.cfg.Password != cfg.Password {
		out = append(out, audit.SecretChanged("password"))
	}
	return out
}

// Test sends a test email with the given settings without saving them.
func (s *Service) Test(ctx context.Context, in Input, to string) error {
	cfg, err := s.resolve(ctx, in)
	if err != nil {
		return err
	}
	to = strings.TrimSpace(to)
	if !mail.ValidAddress(to) {
		return invalid("Enter a valid email address to send the test to.")
	}
	if err := mail.NewSMTP(cfg, s.baseURL).Send(ctx, to, mail.TestEmail()); err != nil {
		return apierr.New(http.StatusUnprocessableEntity, "mail_failed", strings.TrimPrefix(err.Error(), "mail: "))
	}
	return nil
}

// resolve trims and validates in, then picks the password. The result is
// always strict (not Opportunistic), even when the password comes from env.
func (s *Service) resolve(ctx context.Context, in Input) (mail.Config, error) {
	cfg := mail.Config{
		Host:     strings.TrimSpace(in.Host),
		Port:     in.Port,
		Security: mail.Encryption(strings.TrimSpace(string(in.Security))),
		Username: strings.TrimSpace(in.Username),
		From:     strings.TrimSpace(in.From),
	}
	if in.Password != nil {
		cfg.Password = *in.Password
	}
	if err := cfg.Validate(); err != nil {
		return mail.Config{}, invalid(err.Error())
	}
	if cfg.Username == "" {
		cfg.Password = ""
		return cfg, nil
	}
	if in.Password != nil {
		return cfg, nil
	}
	e, err := s.current(ctx, s.settings)
	if err != nil {
		return mail.Config{}, err
	}
	if e.unreadable {
		return mail.Config{}, apierr.New(http.StatusUnprocessableEntity, "password_required",
			"The saved password can't be read. Enter it again.")
	}
	if !e.passwordSet {
		return cfg, nil
	}
	if !sameServer(e.cfg, cfg) {
		return mail.Config{}, apierr.New(http.StatusUnprocessableEntity, "password_required",
			"Enter the password again to use a different mail server or username.")
	}
	cfg.Password = e.cfg.Password
	return cfg, nil
}

func sameServer(a, b mail.Config) bool {
	return strings.TrimSpace(a.Host) == b.Host && a.Port == b.Port && a.Security == b.Security &&
		strings.TrimSpace(a.Username) == b.Username
}

func invalid(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "invalid_input", msg)
}
