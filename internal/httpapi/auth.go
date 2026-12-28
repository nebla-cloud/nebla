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
	"net/http"
	"slices"
	"strconv"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/realip"
	"github.com/nebla-cloud/nebla/internal/settings"
)

func apiUser(u auth.User) apigen.User {
	out := apigen.User{Id: u.ID, Email: u.Email, Name: u.Name, IsAdmin: u.IsAdmin, TotpEnabled: u.TOTPEnabled}
	if u.SetupRequired {
		out.TwoFactorSetupRequired = new(true)
	}
	if u.SSOConnected {
		out.SsoConnected = new(true)
	}
	if !u.HasPassword {
		out.PasswordMissing = new(true)
	}
	return out
}

func (s *server) sessionCookie(token string) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(auth.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.deps.Config.HTTPS(),
		SameSite: http.SameSiteLaxMode,
	}
}

func (s *server) PostSetup(ctx context.Context, req apigen.PostSetupRequestObject) (apigen.PostSetupResponseObject, error) {
	u, err := s.auth.Setup(ctx, req.Body.Email, req.Body.Password, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return apigen.PostSetup201JSONResponse(apiUser(u)), nil
}

func (s *server) PostSignup(ctx context.Context, req apigen.PostSignupRequestObject) (apigen.PostSignupResponseObject, error) {
	if !s.deps.Ext.SelfSignupEnabled(ctx) {
		return nil, apierr.New(http.StatusNotFound, "not_found", "not found")
	}
	u, err := s.auth.Signup(ctx, req.Body.Email, req.Body.Password, req.Body.Name, proof(req.Body.VerificationToken))
	if err != nil {
		return nil, err
	}
	tok, err := s.auth.NewSession(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if u, err = s.auth.UserFromSession(ctx, tok); err != nil {
		return nil, err
	}
	return apigen.PostSignup201JSONResponse{
		Body:    apiUser(u),
		Headers: apigen.PostSignup201ResponseHeaders{SetCookie: new(s.sessionCookie(tok).String())},
	}, nil
}

// clientIP is the caller's address with trusted proxies respected, or "" outside a request.
func (s *server) clientIP(ctx context.Context) string {
	if r := requestFrom(ctx); r != nil {
		return realip.ClientIP(r, s.deps.Config.TrustedProxies)
	}
	return ""
}

// limitPassword applies the login limiter to a password check for email from this client.
func (s *server) limitPassword(ctx context.Context, email string) error {
	if !s.loginLimit.Allow(auth.NormalizeEmail(email) + "|" + s.clientIP(ctx)) {
		return apierr.New(http.StatusTooManyRequests, "rate_limited", "too many login attempts, try again later")
	}
	return nil
}

func (s *server) PostAuthLogin(ctx context.Context, req apigen.PostAuthLoginRequestObject) (apigen.PostAuthLoginResponseObject, error) {
	if err := s.limitPassword(ctx, req.Body.Email); err != nil {
		return nil, err
	}
	code := ""
	if req.Body.TotpCode != nil {
		code = *req.Body.TotpCode
	}
	tok, err := s.auth.Login(ctx, req.Body.Email, req.Body.Password, code)
	if err != nil {
		return nil, err
	}
	u, err := s.auth.UserFromSession(ctx, tok)
	if err != nil {
		return nil, err
	}
	return apigen.PostAuthLogin200JSONResponse{
		Body:    apiUser(u),
		Headers: apigen.PostAuthLogin200ResponseHeaders{SetCookie: new(s.sessionCookie(tok).String())},
	}, nil
}

// sessionToken returns the request's session cookie value, or "" when absent.
func sessionToken(ctx context.Context) string {
	if r := requestFrom(ctx); r != nil {
		if c, err := r.Cookie(sessionCookie); err == nil {
			return c.Value
		}
	}
	return ""
}

func (s *server) PostAuthLogout(ctx context.Context, _ apigen.PostAuthLogoutRequestObject) (apigen.PostAuthLogoutResponseObject, error) {
	if r := requestFrom(ctx); r != nil {
		if c, err := r.Cookie(sessionCookie); err == nil {
			if err := s.auth.Logout(ctx, c.Value); err != nil {
				return nil, err
			}
		}
	}
	clear := s.sessionCookie("")
	clear.MaxAge = -1
	return apigen.PostAuthLogout204Response{Headers: apigen.PostAuthLogout204ResponseHeaders{SetCookie: new(clear.String())}}, nil
}

func (s *server) GetMe(ctx context.Context, _ apigen.GetMeRequestObject) (apigen.GetMeResponseObject, error) {
	u, _ := UserFrom(ctx)
	return apigen.GetMe200JSONResponse(apiUser(u)), nil
}

func (s *server) PutMe(ctx context.Context, req apigen.PutMeRequestObject) (apigen.PutMeResponseObject, error) {
	u, _ := UserFrom(ctx)
	out, err := s.auth.SetName(ctx, u.ID, req.Body.Name)
	if err != nil {
		return nil, err
	}
	return apigen.PutMe200JSONResponse(apiUser(out)), nil
}

func (s *server) PostMePassword(ctx context.Context, req apigen.PostMePasswordRequestObject) (apigen.PostMePasswordResponseObject, error) {
	u, _ := UserFrom(ctx)
	if err := s.limitPassword(ctx, u.Email); err != nil {
		return nil, err
	}
	if err := s.auth.ChangePassword(ctx, u.ID, req.Body.CurrentPassword, req.Body.NewPassword, sessionToken(ctx)); err != nil {
		return nil, err
	}
	s.auth.Notify(ctx, u.Email, mail.PasswordChanged)
	return apigen.PostMePassword204Response{}, nil
}

func (s *server) PostAuthTotpEnroll(ctx context.Context, req apigen.PostAuthTotpEnrollRequestObject) (apigen.PostAuthTotpEnrollResponseObject, error) {
	u, _ := UserFrom(ctx)
	if err := s.limitPassword(ctx, u.Email); err != nil {
		return nil, err
	}
	secret, url, err := s.auth.EnrollTOTP(ctx, u.ID, req.Body.Password)
	if err != nil {
		return nil, err
	}
	out := apigen.PostAuthTotpEnroll200JSONResponse{}
	out.Secret, out.OtpauthUrl = secret, url
	return out, nil
}

func (s *server) PostAuthTotpVerify(ctx context.Context, req apigen.PostAuthTotpVerifyRequestObject) (apigen.PostAuthTotpVerifyResponseObject, error) {
	u, _ := UserFrom(ctx)
	if err := s.auth.VerifyTOTP(ctx, u.ID, req.Body.Code, sessionToken(ctx)); err != nil {
		return nil, err
	}
	s.auth.Notify(ctx, u.Email, mail.TOTPEnabled)
	return apigen.PostAuthTotpVerify204Response{}, nil
}

func (s *server) PostAuthTotpDisable(ctx context.Context, req apigen.PostAuthTotpDisableRequestObject) (apigen.PostAuthTotpDisableResponseObject, error) {
	u, _ := UserFrom(ctx)
	if err := s.limitPassword(ctx, u.Email); err != nil {
		return nil, err
	}
	if err := s.auth.DisableTOTP(ctx, u.ID, req.Body.Code, req.Body.Password, sessionToken(ctx)); err != nil {
		return nil, err
	}
	s.auth.Notify(ctx, u.Email, mail.TOTPDisabled)
	return apigen.PostAuthTotpDisable204Response{}, nil
}

func adminSettings(ctx context.Context, st *settings.Store) (apigen.AdminSettings, error) {
	rule, err := settings.RequireTwoFactor(ctx, st)
	if err != nil {
		return apigen.AdminSettings{}, err
	}
	domains, err := settings.SignupDomains(ctx, st)
	if err != nil {
		return apigen.AdminSettings{}, err
	}
	days, err := settings.AuditRetentionDays(ctx, st)
	if err != nil {
		return apigen.AdminSettings{}, err
	}
	online, err := settings.OSCatalogOnline(ctx, st)
	if err != nil {
		return apigen.AdminSettings{}, err
	}
	return apigen.AdminSettings{
		OsCatalogOnline:    online,
		AuditRetentionDays: days,
		SelfSignup:         st.Bool(ctx, "self_signup", false),
		ImageImports:       apigen.AdminSettingsImageImports(settings.ImageImports(ctx, st)),
		RequireTwoFactor:   apigen.AdminSettingsRequireTwoFactor(rule),
		SignupDomains:      domains,
	}, nil
}

func (s *server) GetAdminSettings(ctx context.Context, _ apigen.GetAdminSettingsRequestObject) (apigen.GetAdminSettingsResponseObject, error) {
	out, err := adminSettings(ctx, s.settings)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminSettings200JSONResponse(out), nil
}

// savedSettings are the values before a change. One that can't be read is left out, so an admin can still replace it; a
// database error fails the next query too.
func (s *server) savedSettings(ctx context.Context, st *settings.Store) map[string]any {
	out := map[string]any{"self_signup": st.Bool(ctx, "self_signup", false), "image_imports": string(settings.ImageImports(ctx, st))}
	add := func(key string, v any, err error) {
		if err != nil {
			s.log.Warn("a saved setting is unreadable", "key", key, "err", err)
			return
		}
		out[key] = v
	}
	rule, err := settings.RequireTwoFactor(ctx, st)
	add("require_two_factor", rule, err)
	domains, err := settings.SignupDomains(ctx, st)
	add("signup_domains", domains, err)
	days, err := settings.AuditRetentionDays(ctx, st)
	add("audit_retention_days", days, err)
	online, err := settings.OSCatalogOnline(ctx, st)
	add("os_catalog_online", online, err)
	return out
}

func (s *server) PutAdminSettings(ctx context.Context, req apigen.PutAdminSettingsRequestObject) (apigen.PutAdminSettingsResponseObject, error) {
	b := req.Body
	tx, err := s.deps.Ent.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	st := settings.New(tx.Client())
	old := s.savedSettings(ctx, st)
	if b.ImageImports != nil {
		m, ok := fetch.ParseMode(string(*b.ImageImports))
		if !ok {
			return nil, invalidInput("image_imports must be off, public or any")
		}
		if err := st.SetString(ctx, settings.KeyImageImports, string(m)); err != nil {
			return nil, err
		}
	}
	if b.RequireTwoFactor != nil {
		r, ok := settings.ParseTwoFactorRule(string(*b.RequireTwoFactor))
		if !ok {
			return nil, invalidInput("require_two_factor must be off, admins or everyone")
		}
		if err := st.SetString(ctx, settings.KeyRequireTwoFactor, string(r)); err != nil {
			return nil, err
		}
	}
	if b.SignupDomains != nil {
		domains, err := settings.ParseDomains(*b.SignupDomains)
		if err != nil {
			return nil, invalidInput(err.Error())
		}
		if err := settings.SetSignupDomains(ctx, st, domains); err != nil {
			return nil, err
		}
	}
	if b.AuditRetentionDays != nil {
		if !settings.ValidAuditRetention(*b.AuditRetentionDays) {
			return nil, invalidInput("audit_retention_days must be 0 or 30 to 3650")
		}
		if err := st.SetString(ctx, settings.KeyAuditRetentionDays, strconv.Itoa(*b.AuditRetentionDays)); err != nil {
			return nil, err
		}
	}
	if b.OsCatalogOnline != nil {
		if err := st.SetBool(ctx, settings.KeyOSCatalogOnline, *b.OsCatalogOnline); err != nil {
			return nil, err
		}
	}
	if err := st.SetBool(ctx, "self_signup", b.SelfSignup); err != nil {
		return nil, err
	}
	out, err := adminSettings(ctx, st)
	if err != nil {
		return nil, err
	}
	err = audit.Record(ctx, tx.Client(), audit.Entry{Event: audit.SettingsUpdate, Changes: slices.Concat(
		audit.Diff("self_signup", old["self_signup"], out.SelfSignup),
		audit.Diff("image_imports", old["image_imports"], out.ImageImports),
		audit.Diff("require_two_factor", old["require_two_factor"], out.RequireTwoFactor),
		audit.Diff("signup_domains", old["signup_domains"], out.SignupDomains),
		audit.Diff("audit_retention_days", old["audit_retention_days"], out.AuditRetentionDays),
		audit.Diff("os_catalog_online", old["os_catalog_online"], out.OsCatalogOnline))})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// The last check's error may not hold under the new setting.
	if old["os_catalog_online"] != out.OsCatalogOnline {
		if err := s.osimages.QueueCheck(ctx); err != nil {
			s.log.Warn("could not queue an OS list check", "err", err)
		}
	}
	return apigen.PutAdminSettings200JSONResponse(out), nil
}
