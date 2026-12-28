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
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/auth"
)

const sessionCookie = "nb_session"

type ctxKey int

const (
	userKey ctxKey = iota
	requestKey
	scopeKey
	abortReadKey
	opKey
)

var errUnauthorized = apierr.New(http.StatusUnauthorized, "unauthorized", "authentication required")

// publicOps are the operations that need no authentication.
var publicOps = map[string]bool{
	"PostRequestVerification": true,
	"PostVerifyEmail":         true,
	"PostAuthPasswordForgot":  true,
	"PostAuthPasswordReset":   true,
	"GetHealthz":              true,
	"GetUiManifest":           true,
	"PostSetup":               true,
	"PostAuthLogin":           true,
	"PostAuthPasskeyBegin":    true,
	"PostAuthPasskeyFinish":   true,
	"PostSignup":              true,
	"PostInviteAccept":        true,
	"GetInvite":               true,
	"GetEnrollScript":         true,
	"GetEnrollCheck":          true,
	"PostEnrollReport":        true,
	"GetAuthSsoConnect":       true,
	"PostAuthSsoConnect":      true,
}

// heldOps are what a session held by the two-factor rule may still do.
var heldOps = map[string]bool{
	"GetMe":              true,
	"PostAuthLogout":     true,
	"PostAuthTotpEnroll": true,
	"PostAuthTotpVerify": true,
}

var errSetupRequired = apierr.New(http.StatusForbidden, "two_factor_setup_required", "Set up two-factor to continue.")

// adminOps need a panel admin; TestAdminOpsMatchSpec keeps it equal to the spec's /admin/ paths.
var adminOps = map[string]bool{
	"GetAdminSettings": true,
	"PutAdminSettings": true,

	"GetAdminSettingsEmail":      true,
	"PutAdminSettingsEmail":      true,
	"DeleteAdminSettingsEmail":   true,
	"PostAdminSettingsEmailTest": true,

	"GetAdminSettingsSso":    true,
	"PutAdminSettingsSso":    true,
	"DeleteAdminSettingsSso": true,

	"GetAdminUsers":          true,
	"PostAdminUsers":         true,
	"PutAdminProjectQuota":   true,
	"GetAdminProjects":       true,
	"GetAdminActions":        true,
	"GetAdminAuditLog":       true,
	"GetAdminAuditLogExport": true,
	"GetAdminAction":         true,

	"PutAdminUser":            true,
	"DeleteAdminUser":         true,
	"PostAdminUserPassword":   true,
	"DeleteAdminUserTotp":     true,
	"DeleteAdminUserPasskeys": true,
	"DeleteAdminUserSso":      true,
	"GetAdminProject":         true,
	"DeleteAdminProject":      true,

	"GetAdminLocations":              true,
	"PostAdminLocations":             true,
	"GetAdminLocation":               true,
	"PutAdminLocation":               true,
	"DeleteAdminLocation":            true,
	"PostAdminLocationSyncNodes":     true,
	"PutAdminLocationNode":           true,
	"PutAdminLocationPlacement":      true,
	"GetAdminLocationNodeServers":    true,
	"GetAdminLocationNodeEmpty":      true,
	"PostAdminLocationNodeEmpty":     true,
	"GetAdminLocationNodeEmptyRun":   true,
	"PostAdminLocationNodeEmptyStop": true,
	"GetAdminServerMove":             true,
	"PostAdminServerMove":            true,
	"GetAdminServerTypes":            true,
	"PostAdminServerTypes":           true,
	"GetAdminServerType":             true,
	"PutAdminServerType":             true,
	"DeleteAdminServerType":          true,
	"GetAdminImages":                 true,
	"PostAdminImages":                true,
	"GetAdminImage":                  true,
	"PutAdminImage":                  true,
	"DeleteAdminImage":               true,
	"GetAdminIpPools":                true,
	"PostAdminIpPools":               true,
	"GetAdminIpPool":                 true,
	"PutAdminIpPool":                 true,
	"DeleteAdminIpPool":              true,
	"GetAdminCatalog":                true,
	"PostAdminCatalogCheck":          true,
	"PostAdminCatalogEnable":         true,
	"PostAdminCatalogRefresh":        true,
	"PostAdminCatalogDisable":        true,

	"GetAdminLocationEnrollments":       true,
	"PostAdminLocationEnrollments":      true,
	"GetAdminLocationEnrollment":        true,
	"DeleteAdminLocationEnrollment":     true,
	"PostAdminLocationEnrollmentToken":  true,
	"PostAdminLocationEnrollmentReport": true,
	"PostAdminLocationEnrollmentFinish": true,

	"GetAdminWebhooks":           true,
	"PostAdminWebhooks":          true,
	"PutAdminWebhook":            true,
	"DeleteAdminWebhook":         true,
	"PauseAdminWebhook":          true,
	"ResumeAdminWebhook":         true,
	"RotateAdminWebhookSecret":   true,
	"TestAdminWebhook":           true,
	"GetAdminWebhookDeliveries":  true,
	"ResendAdminWebhookDelivery": true,

	"GetAdminAlerts":         true,
	"PostAdminAlerts":        true,
	"GetAdminAlert":          true,
	"PutAdminAlert":          true,
	"DeleteAdminAlert":       true,
	"GetAdminAlertIncidents": true,
	"GetAdminAlertTargets":   true,
}

// UserFrom returns the authenticated user set by RequireUser or a session scope.
func UserFrom(ctx context.Context) (auth.User, bool) {
	u, ok := ctx.Value(userKey).(auth.User)
	return u, ok
}

func requestFrom(ctx context.Context) *http.Request {
	r, _ := ctx.Value(requestKey).(*http.Request)
	return r
}

// principal is who a request authenticates as: a session user or a project API token.
type principal struct {
	user  *auth.User
	token *auth.APIToken
	// session is the SHA-256 of the session cookie when user is set.
	session []byte
}

// withPrincipal makes p the actor of audit entries.
func withPrincipal(ctx context.Context, p principal) context.Context {
	if p.token != nil {
		return audit.WithActor(ctx, audit.As(ctx, audit.KindToken, p.token.ID, p.token.Name))
	}
	return audit.WithActor(ctx, audit.As(ctx, audit.KindUser, p.user.ID, p.user.Email))
}

// authenticate prefers an Authorization bearer token and falls back to the session cookie.
func (s *server) authenticate(ctx context.Context, r *http.Request) (principal, error) {
	p, err := s.authenticateRaw(ctx, r)
	st := rlFrom(ctx)
	if err != nil {
		// Failed auth is limited by IP so bad credentials can't be tried freely.
		if lerr := st.byIP(); lerr != nil {
			return principal{}, lerr
		}
		return principal{}, err
	}
	key := "token:"
	if p.token != nil {
		key += strconv.FormatInt(p.token.ID, 10)
	} else {
		key = "user:" + strconv.FormatInt(p.user.ID, 10)
	}
	if err := st.consume(key); err != nil {
		return principal{}, err
	}
	// A route without an operation name is refused too.
	if op, _ := ctx.Value(opKey).(string); p.user != nil && p.user.SetupRequired && !heldOps[op] {
		return principal{}, errSetupRequired
	}
	return p, nil
}

func (s *server) authenticateRaw(ctx context.Context, r *http.Request) (principal, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok {
			return principal{}, errUnauthorized
		}
		t, err := s.auth.AuthenticateToken(ctx, strings.TrimSpace(tok))
		if err != nil {
			return principal{}, err
		}
		return principal{token: &t}, nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return principal{}, errUnauthorized
	}
	u, err := s.auth.UserFromSession(ctx, c.Value)
	if err != nil {
		return principal{}, err
	}
	return principal{user: &u, session: auth.HashSecret(c.Value)}, nil
}

// RequireUser needs a session; API tokens are rejected as unauthorized.
func (s *server) RequireUser(next apigen.StrictHandlerFunc) apigen.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		p, err := s.authenticate(ctx, r)
		if err != nil {
			return nil, err
		}
		if p.user == nil {
			return nil, apierr.New(http.StatusUnauthorized, "unauthorized", "this endpoint needs a user session")
		}
		return next(context.WithValue(withPrincipal(ctx, p), userKey, *p.user), w, r, req)
	}
}

// RequireAdmin rejects non-admin users; it must run after RequireUser.
func (s *server) RequireAdmin(next apigen.StrictHandlerFunc) apigen.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		if u, ok := UserFrom(ctx); !ok || !u.IsAdmin {
			return nil, apierr.New(http.StatusForbidden, "forbidden", "admin access required")
		}
		a := audit.ActorFrom(ctx)
		a.PanelAdmin = true
		ctx = audit.WithActor(ctx, a)
		return next(ctx, w, r, req)
	}
}

// authMiddleware: publicOps are open, projectScopedOps go through Scope, admin ops need an admin, the rest a session.
func (s *server) authMiddleware(next apigen.StrictHandlerFunc, op string) apigen.StrictHandlerFunc {
	h := next
	if op == "PutSnapshotUpload" {
		// A chunk is up to 64 MiB on a possibly slow link: read it on its own deadline, once the caller is known.
		h = func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(uploadReadTimeout))
			// The upload manager uses this to free a PUT blocked reading a dead connection.
			abort := func() { _ = rc.SetReadDeadline(time.Now()) }
			return next(context.WithValue(ctx, abortReadKey, abort), w, r, req)
		}
	}
	switch {
	case publicOps[op]:
		h = func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			if err := rlFrom(ctx).byIP(); err != nil {
				return nil, err
			}
			return next(ctx, w, r, req)
		}
	case projectScopedOps[op]:
		h = s.RequireScope(h)
	case adminOps[op]:
		h = s.RequireUser(s.RequireAdmin(h))
	default:
		h = s.RequireUser(h)
	}
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
		return h(context.WithValue(context.WithValue(ctx, requestKey, r), opKey, op), w, r, req)
	}
}
