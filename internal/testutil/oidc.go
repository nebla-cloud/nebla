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

package testutil

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// OIDCUser is who the fake provider says signs in next.
type OIDCUser struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	EmailVerified bool   `json:"email_verified"`
}

// OIDC is a fake OpenID Connect provider that signs its current user in without asking.
type OIDC struct {
	URL, ClientID, Secret string

	mu     sync.Mutex
	key    *rsa.PrivateKey
	user   OIDCUser
	codes  map[string]oidcCode
	tokens map[string]OIDCUser
	// The fields below break one thing each; set them with Set.
	Deny           bool                 // refuse at the login page
	ProfileOnly    bool                 // send the profile from userinfo only
	WrongKey       bool                 // sign with a key the provider doesn't publish
	Claims         func(map[string]any) // edit the ID token
	UserInfoClaims func(map[string]any) // edit the userinfo answer
}

type oidcCode struct {
	user                       OIDCUser
	nonce, challenge, redirect string
}

func NewOIDC(t testing.TB) *OIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &OIDC{ClientID: "nebla", Secret: "s3cret-client", key: key, codes: map[string]oidcCode{}, tokens: map[string]OIDCUser{}}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p.URL = srv.URL
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		oidcJSON(w, 200, map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "userinfo_endpoint": p.URL + "/userinfo", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		oidcJSON(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", p.userinfo)
	return p
}

// SignInAs sets who signs in next.
func (p *OIDC) SignInAs(u OIDCUser) { p.Set(func(p *OIDC) { p.user = u }) }

// Set changes the provider's behaviour.
func (p *OIDC) Set(f func(p *OIDC)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *OIDC) authorize(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("client_id") != p.ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	out := url.Values{"state": {q.Get("state")}}
	if p.Deny {
		out.Set("error", "access_denied")
	} else {
		code := rand.Text()
		p.codes[code] = oidcCode{user: p.user, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: back.String()}
		out.Set("code", code)
	}
	back.RawQuery = out.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *OIDC) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id, secret, _ := r.BasicAuth()
	if id != p.ClientID || secret != p.Secret {
		oidcJSON(w, 401, map[string]string{"error": "invalid_client"})
		return
	}
	c, ok := p.codes[r.FormValue("code")]
	delete(p.codes, r.FormValue("code"))
	sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	if !ok || c.redirect != r.FormValue("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		oidcJSON(w, 400, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now()
	claims := map[string]any{"iss": p.URL, "aud": p.ClientID, "sub": c.user.Subject, "nonce": c.nonce, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
	if !p.ProfileOnly {
		claims["email"], claims["email_verified"], claims["name"] = c.user.Email, c.user.EmailVerified, c.user.Name
	}
	if p.Claims != nil {
		p.Claims(claims)
	}
	key := p.key
	if p.WrongKey {
		key, _ = rsa.GenerateKey(rand.Reader, 2048)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}}, nil)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	body, _ := json.Marshal(claims)
	sig, err := signer.Sign(body)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	raw, _ := sig.CompactSerialize()
	access := rand.Text()
	p.tokens[access] = c.user
	oidcJSON(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 60, "id_token": raw})
}

func (p *OIDC) userinfo(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := r.Header.Get("Authorization")
	u, ok := OIDCUser{}, false
	if len(h) > 7 {
		u, ok = p.tokens[h[7:]]
	}
	if !ok {
		oidcJSON(w, 401, map[string]string{"error": "invalid_token"})
		return
	}
	out := map[string]any{"sub": u.Subject, "email": u.Email, "email_verified": u.EmailVerified, "name": u.Name}
	if p.UserInfoClaims != nil {
		p.UserInfoClaims(out)
	}
	oidcJSON(w, 200, out)
}

func oidcJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
