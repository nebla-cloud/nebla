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

// Package sso signs people in through the panel's OpenID Connect provider.
package sso

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/session"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/settings"
)

const (
	// CallbackPath is where the provider sends people back to.
	CallbackPath = "/v1/auth/sso/callback"
	// FlowTTL is how long a sign-in, or the confirmation after it, may take.
	FlowTTL = 10 * time.Minute

	providerTTL = time.Hour
	httpTimeout = 10 * time.Second
)

var (
	// ErrUnavailable means SSO isn't set up, or the provider can't be reached.
	ErrUnavailable = apierr.New(http.StatusServiceUnavailable, "sso_unavailable", "Single sign-on isn't available right now.")
	// ErrExpired means the browser has no live flow for this step.
	ErrExpired = apierr.New(http.StatusUnprocessableEntity, "sso_expired", "That sign-in took too long. Try again.")
	// ErrCancelled means the person or the provider declined.
	ErrCancelled = apierr.New(http.StatusForbidden, "sso_cancelled", "The sign-in was cancelled.")
	// ErrFailed covers every answer from the provider that doesn't check out; the log has the reason.
	ErrFailed = apierr.New(http.StatusUnprocessableEntity, "sso_failed", "The sign-in didn't work. Try again, or ask your administrator.")

	errNotProved = apierr.New(http.StatusUnprocessableEntity, "sso_not_tested", "Sign in with SSO once before you make it the only way in.")
)

type Options struct {
	Ent     *ent.Client
	Box     *crypto.Box // nil turns SSO off
	BaseURL string
	Logger  *slog.Logger
}

type Service struct {
	ent      *ent.Client
	settings *settings.Store
	box      *crypto.Box
	base     string
	log      *slog.Logger
	client   *http.Client

	mu       sync.Mutex
	provider *oidc.Provider
	issuer   string
	fetched  time.Time
}

func New(o Options) *Service {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	client := &http.Client{Timeout: httpTimeout, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return checkURL(r.URL)
	}}
	return &Service{ent: o.Ent, settings: settings.New(o.Ent), box: o.Box, base: strings.TrimRight(o.BaseURL, "/"), log: o.Logger, client: client}
}

// CallbackURL is the address to register with the provider.
func (s *Service) CallbackURL() string { return s.base + CallbackPath }

// View is what the settings page shows. It never carries the secret.
type View struct {
	Configured, NeedsSecret bool
	settings.SSO
}

func (s *Service) View(ctx context.Context) (View, error) {
	c, err := settings.GetSSO(ctx, s.settings)
	if err != nil {
		return View{}, err
	}
	if c == nil {
		return View{SSO: settings.SSO{CreateAccounts: true}}, nil
	}
	_, err = s.secret(*c)
	v := View{Configured: true, NeedsSecret: err != nil, SSO: *c}
	v.Secret = ""
	return v, nil
}

// Input is the form an admin submits.
type Input struct {
	Name, Issuer, ClientID           string
	Secret                           *string // nil keeps the saved one
	CreateAccounts, TrustEmail, Only bool
}

// Save checks the provider when its connection details changed, then stores the configuration.
func (s *Service) Save(ctx context.Context, in Input) error {
	if s.box == nil {
		return errors.New("sso: no secret key is configured to store the client secret")
	}
	name, clientID := strings.TrimSpace(in.Name), strings.TrimSpace(in.ClientID)
	if name == "" || len(name) > 40 {
		return invalid("Enter a button name of up to 40 characters.")
	}
	if clientID == "" || len(clientID) > 500 {
		return invalid("Enter the client ID.")
	}
	issuer, err := parseIssuer(in.Issuer)
	if err != nil {
		return err
	}
	old, err := settings.GetSSO(ctx, s.settings)
	if err != nil {
		return err
	}
	c := settings.SSO{Name: name, Issuer: issuer, ClientID: clientID, CreateAccounts: in.CreateAccounts, TrustEmail: in.TrustEmail, Only: in.Only}
	sameIssuer := old != nil && strings.TrimSuffix(old.Issuer, "/") == strings.TrimSuffix(issuer, "/")
	if sameIssuer {
		c.Issuer = old.Issuer
	}
	switch {
	case in.Secret != nil && *in.Secret != "":
		c.Secret = base64.StdEncoding.EncodeToString(s.box.Seal([]byte(*in.Secret)))
	case !sameIssuer:
		return apierr.New(http.StatusUnprocessableEntity, "secret_required", "Enter the client secret.")
	default:
		if _, err := s.secret(*old); err != nil {
			return apierr.New(http.StatusUnprocessableEntity, "secret_required", "The saved client secret can't be read. Enter it again.")
		}
		c.Secret = old.Secret
	}
	if !sameIssuer || c.ClientID != old.ClientID || c.Secret != old.Secret {
		if c.Issuer, err = s.discover(c.Issuer); err != nil {
			return err
		}
	}
	if sameIssuer && c.ClientID == old.ClientID {
		c.Proved = old.Proved
	}
	if c.Only && !c.Proved {
		// Pointing a working setup at another provider turns the switch off instead of failing.
		if old == nil || !old.Only {
			return errNotProved
		}
		c.Only = false
	}
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := settings.SetSSO(ctx, settings.New(tx.Client()), c); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx.Client(), audit.Entry{Event: audit.SSOSettingsUpdate, Changes: changes(old, c)}); err != nil {
		return err
	}
	if c.Only {
		// The session check refuses these too; deleting them also closes open consoles.
		_, err := tx.Session.Delete().Where(session.MethodNEQ(session.MethodSSO), session.HasUserWith(user.IsAdmin(false))).Exec(ctx)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Remove deletes the configuration. Accounts keep their connection for when the same provider is set up again.
func (s *Service) Remove(ctx context.Context) error {
	return s.settings.InTx(ctx, func(st *settings.Store, tx *ent.Client) error {
		if _, ok, err := st.Lookup(ctx, settings.KeySSO); err != nil || !ok {
			return err
		}
		if err := st.Delete(ctx, settings.KeySSO); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Event: audit.SSOSettingsDelete})
	})
}

// changes compares the settings that are safe to show, naming the client secret only as changed.
func changes(old *settings.SSO, c settings.SSO) []audit.Change {
	if old == nil {
		old = &settings.SSO{}
	}
	out := slices.Concat(
		audit.Diff("name", old.Name, c.Name),
		audit.Diff("issuer", old.Issuer, c.Issuer),
		audit.Diff("client_id", old.ClientID, c.ClientID),
		audit.Diff("create_accounts", old.CreateAccounts, c.CreateAccounts),
		audit.Diff("trust_email", old.TrustEmail, c.TrustEmail),
		audit.Diff("only", old.Only, c.Only))
	if old.Secret != c.Secret {
		out = append(out, audit.SecretChanged("client_secret"))
	}
	return out
}

func (s *Service) secret(c settings.SSO) (string, error) {
	if s.box == nil {
		return "", crypto.ErrDecrypt
	}
	b, err := base64.StdEncoding.DecodeString(c.Secret)
	if err != nil {
		return "", err
	}
	plain, err := s.box.Open(b)
	return string(plain), err
}

// Flow is what the browser carries, sealed, from the start of a sign-in to its end.
type Flow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	Next     string `json:"next"`
	// ConnectUser is the signed-in user who asked to connect their account, or 0.
	ConnectUser int64 `json:"connect_user,omitempty"`
}

// Pending is a finished provider sign-in that waits for the owner of UserID to confirm the connection.
type Pending struct {
	UserID  int64  `json:"user_id"`
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Next    string `json:"next"`
}

// Identity is who the provider says signed in.
type Identity struct {
	Issuer, Subject, Email, Name string
	EmailVerified                bool
	// CreateAccounts is the admin's switch when the flow finished.
	CreateAccounts bool
}

// envelope keeps the two cookie kinds apart, so one can't stand in for the other.
type envelope struct {
	Kind    string          `json:"kind"`
	Expires int64           `json:"expires"`
	Data    json.RawMessage `json:"data"`
}

func (s *Service) seal(kind string, v any) (string, error) {
	if s.box == nil {
		return "", ErrUnavailable
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(envelope{Kind: kind, Expires: time.Now().Add(FlowTTL).Unix(), Data: data})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.box.Seal(b)), nil
}

func (s *Service) open(kind, cookie string, v any) error {
	if s.box == nil {
		return ErrUnavailable
	}
	b, err := base64.RawURLEncoding.DecodeString(cookie)
	if err != nil {
		return ErrExpired
	}
	plain, err := s.box.Open(b)
	if err != nil {
		return ErrExpired
	}
	var e envelope
	if json.Unmarshal(plain, &e) != nil || e.Kind != kind || time.Now().Unix() > e.Expires || json.Unmarshal(e.Data, v) != nil {
		return ErrExpired
	}
	return nil
}

// Begin returns the provider address to send the browser to and the cookie it must bring back.
func (s *Service) Begin(ctx context.Context, next string, connectUser int64) (redirect, cookie string, err error) {
	c, conf, _, err := s.connection(ctx)
	if err != nil {
		return "", "", err
	}
	f := Flow{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), Issuer: c.Issuer, ClientID: c.ClientID,
		Next: next, ConnectUser: connectUser}
	if cookie, err = s.seal("flow", f); err != nil {
		return "", "", err
	}
	return conf.AuthCodeURL(f.State, oidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier)), cookie, nil
}

// Finish checks the provider's answer in q against the browser's cookie. The flow is returned whenever the cookie is
// valid, so a failure can still go back to the right page.
func (s *Service) Finish(ctx context.Context, cookie string, q url.Values) (Identity, Flow, error) {
	var f Flow
	if err := s.open("flow", cookie, &f); err != nil {
		return Identity{}, Flow{}, err
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.State)) != 1 {
		return Identity{}, f, ErrExpired
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return Identity{}, f, ErrCancelled
		}
		return Identity{}, f, s.fail("provider refused the sign-in", fmt.Errorf("%.100q: %.300q", e, q.Get("error_description")))
	}
	c, conf, p, err := s.connection(ctx)
	if err != nil {
		return Identity{}, f, err
	}
	if c.Issuer != f.Issuer || c.ClientID != f.ClientID {
		return Identity{}, f, ErrExpired
	}
	ctx = oidc.ClientContext(ctx, s.client)
	tok, err := conf.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return Identity{}, f, s.fail("exchange the code", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return Identity{}, f, s.fail("read the ID token", errors.New("the provider sent none"))
	}
	idt, err := p.VerifierContext(ctx, &oidc.Config{ClientID: c.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Identity{}, f, s.fail("verify the ID token", err)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(f.Nonce)) != 1 {
		return Identity{}, f, s.fail("verify the ID token", errors.New("nonce mismatch"))
	}
	if idt.Subject == "" {
		return Identity{}, f, s.fail("verify the ID token", errors.New("no subject"))
	}
	var cl claims
	if err := idt.Claims(&cl); err != nil {
		return Identity{}, f, s.fail("read the ID token", err)
	}
	// Some providers only send the profile from the userinfo endpoint.
	if (cl.Email == "" || cl.EmailVerified == nil || cl.name() == "") && p.UserInfoEndpoint() != "" {
		info, err := p.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err != nil {
			return Identity{}, f, s.fail("read the user info", err)
		}
		if info.Subject != idt.Subject {
			return Identity{}, f, s.fail("read the user info", errors.New("it is for a different user"))
		}
		var more claims
		if err := info.Claims(&more); err != nil {
			return Identity{}, f, s.fail("read the user info", err)
		}
		cl.fill(more)
	}
	if err := settings.ProveSSO(ctx, s.settings, c); err != nil {
		return Identity{}, f, err
	}
	return Identity{Issuer: c.Issuer, Subject: idt.Subject, Email: strings.TrimSpace(cl.Email), Name: cl.name(),
		EmailVerified: c.TrustEmail || (cl.EmailVerified != nil && bool(*cl.EmailVerified)), CreateAccounts: c.CreateAccounts}, f, nil
}

// SealPending returns the cookie for p.
func (s *Service) SealPending(p Pending) (string, error) { return s.seal("pending", p) }

// OpenPending returns the live confirmation in cookie, if it is still for the current provider.
func (s *Service) OpenPending(ctx context.Context, cookie string) (Pending, error) {
	var p Pending
	if err := s.open("pending", cookie, &p); err != nil {
		return Pending{}, err
	}
	c, err := settings.GetSSO(ctx, s.settings)
	if err != nil {
		return Pending{}, err
	}
	if c == nil || c.Issuer != p.Issuer {
		return Pending{}, ErrExpired
	}
	return p, nil
}

type flexBool bool

// UnmarshalJSON also takes "true", which some providers send.
func (b *flexBool) UnmarshalJSON(raw []byte) error {
	*b = string(raw) == "true" || string(raw) == `"true"`
	return nil
}

type claims struct {
	Email         string    `json:"email"`
	EmailVerified *flexBool `json:"email_verified"`
	FullName      string    `json:"name"`
	Username      string    `json:"preferred_username"`
}

func (c claims) name() string {
	if n := strings.TrimSpace(c.FullName); n != "" {
		return n
	}
	return strings.TrimSpace(c.Username)
}

// fill adds what is missing. A verified flag only counts for the address it came with.
func (c *claims) fill(more claims) {
	switch {
	case c.Email == "":
		c.Email, c.EmailVerified = more.Email, more.EmailVerified
	case c.EmailVerified == nil && strings.EqualFold(c.Email, more.Email):
		c.EmailVerified = more.EmailVerified
	}
	if c.name() == "" {
		c.FullName, c.Username = more.FullName, more.Username
	}
}

func (s *Service) fail(step string, err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		// The full error quotes the response body, which could hold a token.
		status := 0
		if re.Response != nil {
			status = re.Response.StatusCode
		}
		err = fmt.Errorf("status %d: %.100q: %.300q", status, re.ErrorCode, re.ErrorDescription)
	}
	s.log.Warn("sso: "+step, "err", err)
	return ErrFailed
}

// connection loads the configuration and what is needed to talk to the provider.
func (s *Service) connection(ctx context.Context) (settings.SSO, *oauth2.Config, *oidc.Provider, error) {
	c, err := settings.GetSSO(ctx, s.settings)
	if err != nil {
		return settings.SSO{}, nil, nil, err
	}
	if c == nil {
		return settings.SSO{}, nil, nil, ErrUnavailable
	}
	secret, err := s.secret(*c)
	if err != nil {
		s.log.Error("sso: the saved client secret can't be read; enter it again in the settings", "err", err)
		return settings.SSO{}, nil, nil, ErrUnavailable
	}
	p, err := s.cached(c.Issuer)
	if err != nil {
		s.log.Warn("sso: contact the provider", "err", err)
		return settings.SSO{}, nil, nil, ErrUnavailable
	}
	return *c, &oauth2.Config{ClientID: c.ClientID, ClientSecret: secret, Endpoint: p.Endpoint(), RedirectURL: s.CallbackURL(),
		Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}, p, nil
}

func (s *Service) cached(issuer string) (*oidc.Provider, error) {
	s.mu.Lock()
	p, ok := s.provider, s.provider != nil && s.issuer == issuer && time.Since(s.fetched) < providerTTL
	s.mu.Unlock()
	if ok {
		return p, nil
	}
	return s.fetch(issuer)
}

func (s *Service) fetch(issuer string) (*oidc.Provider, error) {
	// The provider outlives this request, so the client's timeout bounds the call instead of the request's context.
	p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), s.client), issuer)
	if err != nil {
		return nil, err
	}
	for _, raw := range []string{p.Endpoint().AuthURL, p.Endpoint().TokenURL} {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		if err := checkURL(u); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	s.provider, s.issuer, s.fetched = p, issuer, time.Now()
	s.mu.Unlock()
	return p, nil
}

// discover contacts the provider at issuer and returns the exact address it uses for itself, which may differ by a
// trailing slash.
func (s *Service) discover(issuer string) (string, error) {
	other := issuer + "/"
	if t, ok := strings.CutSuffix(issuer, "/"); ok {
		other = t
	}
	_, err := s.fetch(issuer)
	if err == nil {
		return issuer, nil
	}
	if _, err2 := s.fetch(other); err2 == nil {
		return other, nil
	}
	s.log.Warn("sso: check the provider address", "err", err)
	return "", apierr.New(http.StatusUnprocessableEntity, "sso_provider_failed",
		"No OpenID Connect provider answered correctly at that address. The panel log has the details.")
}

func parseIssuer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(raw, "/.well-known/openid-configuration")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", invalid("Enter the provider address, like https://auth.example.com.")
	}
	if checkURL(u) != nil {
		return "", invalid("The provider address must start with https://.")
	}
	return raw, nil
}

// checkURL allows https, and http only on this machine.
func checkURL(u *url.URL) error {
	if u.Scheme == "https" {
		return nil
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())) {
		return nil
	}
	return fmt.Errorf("%s://%s doesn't use https", u.Scheme, u.Host)
}

func invalid(msg string) error {
	return apierr.New(http.StatusUnprocessableEntity, "invalid_input", msg)
}
