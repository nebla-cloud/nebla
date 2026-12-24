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

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/sso"
)

const (
	ssoStartPath = "/v1/auth/sso/start"
	ssoCookie    = "nebla_sso"
	// maxNext keeps the sealed cookie under the browser's 4 KiB limit.
	maxNext = 1000
)

func (s *server) GetAdminSettingsSso(ctx context.Context, _ apigen.GetAdminSettingsSsoRequestObject) (apigen.GetAdminSettingsSsoResponseObject, error) {
	out, err := s.ssoSettings(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminSettingsSso200JSONResponse(out), nil
}

func (s *server) PutAdminSettingsSso(ctx context.Context, req apigen.PutAdminSettingsSsoRequestObject) (apigen.PutAdminSettingsSsoResponseObject, error) {
	b := req.Body
	if err := s.sso.Save(ctx, sso.Input{Name: b.Name, Issuer: b.Issuer, ClientID: b.ClientId, Secret: b.ClientSecret,
		CreateAccounts: b.CreateAccounts, TrustEmail: b.TrustEmail, Only: b.Only}); err != nil {
		return nil, err
	}
	out, err := s.ssoSettings(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.PutAdminSettingsSso200JSONResponse(out), nil
}

func (s *server) DeleteAdminSettingsSso(ctx context.Context, _ apigen.DeleteAdminSettingsSsoRequestObject) (apigen.DeleteAdminSettingsSsoResponseObject, error) {
	if err := s.sso.Remove(ctx); err != nil {
		return nil, err
	}
	return apigen.DeleteAdminSettingsSso204Response{}, nil
}

func (s *server) ssoSettings(ctx context.Context) (apigen.SsoSettings, error) {
	v, err := s.sso.View(ctx)
	if err != nil {
		return apigen.SsoSettings{}, err
	}
	return apigen.SsoSettings{Configured: v.Configured, Name: v.Name, Issuer: v.Issuer, ClientId: v.ClientID, SecretSet: v.Configured && !v.NeedsSecret,
		NeedsSecret: v.NeedsSecret, CreateAccounts: v.CreateAccounts, TrustEmail: v.TrustEmail, Only: v.Only, Tested: v.Proved,
		CallbackUrl: s.sso.CallbackURL()}, nil
}

// ssoStep is the sealed cookie that carries a sign-in through the provider; an empty value clears it.
func (s *server) ssoStep(value string) *http.Cookie {
	c := &http.Cookie{Name: ssoCookie, Value: value, Path: "/v1/auth/sso", MaxAge: int(sso.FlowTTL.Seconds()), HttpOnly: true,
		Secure: s.deps.Config.HTTPS(), SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

func (s *server) ssoSession(tok string) *http.Cookie {
	c := s.sessionCookie(tok)
	c.MaxAge = int(auth.SSOSessionTTL.Seconds())
	return c
}

// localPath returns next when it is a path in this panel, else "/".
func localPath(next string) string {
	u, err := url.Parse(next)
	if err != nil || len(next) > maxNext || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, "\\") || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	return next
}

// ssoError goes back to the page the sign-in started from with a code it can explain.
func (s *server) ssoError(w http.ResponseWriter, r *http.Request, f sso.Flow, err error) {
	code := "sso_failed"
	var e apierr.E
	if errors.As(err, &e) {
		code = e.Code
	} else {
		s.log.Error("sso sign-in", "err", err)
	}
	page, q := "/login", url.Values{"sso_error": {code}}
	if f.ConnectUser != 0 {
		page = "/account"
	} else if f.Next != "" && f.Next != "/" {
		q.Set("next", f.Next)
	}
	http.Redirect(w, r, page+"?"+q.Encode(), http.StatusSeeOther)
}

// ssoStart sends the browser to the provider. With connect=1 a signed-in user connects their own account.
func (s *server) ssoStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, q := r.Context(), r.URL.Query()
	f := sso.Flow{Next: localPath(q.Get("next"))}
	if q.Get("connect") == "1" {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Redirect(w, r, "/login?next=/account", http.StatusSeeOther)
			return
		}
		u, err := s.auth.UserFromSession(ctx, c.Value)
		if err != nil || u.SetupRequired {
			http.Redirect(w, r, "/login?next=/account", http.StatusSeeOther)
			return
		}
		f = sso.Flow{Next: "/account", ConnectUser: u.ID}
	}
	to, cookie, err := s.sso.Begin(ctx, f.Next, f.ConnectUser)
	if err != nil {
		s.ssoError(w, r, f, err)
		return
	}
	http.SetCookie(w, s.ssoStep(cookie))
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ssoCallback ends the trip to the provider: signed in, asked to confirm an existing account, or back with an error.
func (s *server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, step := r.Context(), ""
	if c, err := r.Cookie(ssoCookie); err == nil {
		step = c.Value
	}
	id, f, err := s.sso.Finish(ctx, step, r.URL.Query())
	if err != nil {
		http.SetCookie(w, s.ssoStep(""))
		s.ssoError(w, r, f, err)
		return
	}
	res, err := s.ssoResult(ctx, id, f)
	if err == nil && res.Confirm != 0 {
		step, err = s.sso.SealPending(sso.Pending{UserID: res.Confirm, Issuer: id.Issuer, Subject: id.Subject, Next: f.Next})
	}
	switch {
	case err != nil:
		http.SetCookie(w, s.ssoStep(""))
		s.ssoError(w, r, f, err)
	case res.Confirm != 0:
		http.SetCookie(w, s.ssoStep(step))
		http.Redirect(w, r, "/sso/connect", http.StatusSeeOther)
	default:
		http.SetCookie(w, s.ssoStep(""))
		if res.Token != "" {
			http.SetCookie(w, s.ssoSession(res.Token))
		}
		http.Redirect(w, r, f.Next, http.StatusSeeOther)
	}
}

func (s *server) ssoResult(ctx context.Context, id sso.Identity, f sso.Flow) (auth.SSOResult, error) {
	if f.ConnectUser != 0 {
		done, err := s.auth.SSOConnect(ctx, f.ConnectUser, id)
		if err != nil || done {
			return auth.SSOResult{}, err
		}
		return auth.SSOResult{Confirm: f.ConnectUser}, nil
	}
	create := id.CreateAccounts
	if tok, ok := strings.CutPrefix(f.Next, "/invite/"); ok && !create {
		// An invite that could create an account with a password can also create one here; it is accepted on its own page.
		pv, err := s.projects.PreviewInvite(ctx, tok, s.deps.Ext.SelfSignupEnabled(ctx))
		create = err == nil && pv.CanCreateAccount && pv.Email == auth.NormalizeEmail(id.Email)
	}
	return s.auth.SSOLogin(ctx, id, create)
}

func (s *server) pendingSSO(ctx context.Context) (sso.Pending, error) {
	c, err := requestFrom(ctx).Cookie(ssoCookie)
	if err != nil {
		return sso.Pending{}, sso.ErrExpired
	}
	return s.sso.OpenPending(ctx, c.Value)
}

func (s *server) GetAuthSsoConnect(ctx context.Context, _ apigen.GetAuthSsoConnectRequestObject) (apigen.GetAuthSsoConnectResponseObject, error) {
	p, err := s.pendingSSO(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.auth.SSOConfirmation(ctx, p)
	if err != nil {
		return nil, err
	}
	return apigen.GetAuthSsoConnect200JSONResponse{Email: c.Email, HasPassword: c.HasPassword, HasPasskeys: c.HasPasskeys, Next: p.Next}, nil
}

// ssoConnected is the 200 response with a second cookie, which ends the confirmation.
type ssoConnected struct {
	user  apigen.User
	step  *http.Cookie
	login *http.Cookie
}

func (r ssoConnected) VisitPostAuthSsoConnectResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	http.SetCookie(w, r.step)
	http.SetCookie(w, r.login)
	w.WriteHeader(http.StatusOK)
	return json.NewEncoder(w).Encode(r.user)
}

func (s *server) PostAuthSsoConnect(ctx context.Context, req apigen.PostAuthSsoConnectRequestObject) (apigen.PostAuthSsoConnectResponseObject, error) {
	p, err := s.pendingSSO(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.auth.SSOConfirmation(ctx, p)
	if err != nil {
		return nil, err
	}
	if err := s.limitPassword(ctx, c.Email); err != nil {
		return nil, err
	}
	var tok string
	if b := req.Body; b.ChallengeId != nil && b.Credential != nil {
		cred, err := json.Marshal(*b.Credential)
		if err != nil {
			return nil, err
		}
		if tok, err = s.passkeys.ConnectWithPasskey(ctx, p, *b.ChallengeId, cred); err != nil {
			return nil, err
		}
	} else {
		pw, code := "", ""
		if b.Password != nil {
			pw = *b.Password
		}
		if b.TotpCode != nil {
			code = *b.TotpCode
		}
		if tok, err = s.auth.ConnectWithPassword(ctx, p, pw, code); err != nil {
			return nil, err
		}
	}
	u, err := s.auth.UserFromSession(ctx, tok)
	if err != nil {
		return nil, err
	}
	return ssoConnected{user: apiUser(u), step: s.ssoStep(""), login: s.ssoSession(tok)}, nil
}
