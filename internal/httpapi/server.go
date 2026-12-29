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

// Package httpapi wires the /v1 API and the embedded SPA.
package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/backups"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/config"
	"github.com/nebla-cloud/nebla/internal/console"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/enroll"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/floatingips"
	"github.com/nebla-cloud/nebla/internal/ipam"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/networks"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/placementgroups"
	"github.com/nebla-cloud/nebla/internal/primaryips"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/sshkeys"
	"github.com/nebla-cloud/nebla/internal/sso"
	"github.com/nebla-cloud/nebla/internal/volumes"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/nebla-cloud/nebla/web"
	"golang.org/x/time/rate"
)

type Deps struct {
	Pool *pgxpool.Pool
	// SQL is the *sql.DB shared by Ent and db.WithTx.
	SQL    *sql.DB
	Ent    *ent.Client
	Config config.Config
	Logger *slog.Logger
	Ext    ext.Extensions
	// Bus carries domain events to Ext.BillingSink; workers publish on it.
	Bus *ext.Bus
	// Mail sends the panel's email; it defaults to MailSettings.
	Mail mail.Sender
	// MailSettings holds the outgoing email configuration; it defaults to a service over Config.SMTPURL and the database.
	MailSettings *mailsettings.Service
	ProjectHooks projects.Hooks
	// Catalog defaults to a service keyed by Config.SecretKey with CatalogHooks.
	Catalog      *catalog.Service
	CatalogHooks catalog.Hooks
	// OSImages serves the built-in OS image catalog; defaults to one over Catalog with no job runtime.
	OSImages *osimages.Service
	// Enroll defaults to a service over Catalog keyed by Config.SecretKey.
	Enroll *enroll.Service
	// Jobs enqueues background work; nil makes server create and delete return 503 service_unavailable.
	Jobs *jobs.Jobs
	// ScopedRoutes mounts extra non-strict routes under /v1 behind the project scope.
	ScopedRoutes func(r chi.Router)
	// APILimiter overrides the 3600/hour, burst 100 API limiter (tests).
	APILimiter *ratelimit.Limiter
	// Passkeys defaults to a service over the API's auth service and Config.PasskeyOrigin.
	Passkeys *auth.Passkeys
	// ConsoleRecheck overrides how often open consoles re-check access (tests).
	ConsoleRecheck time.Duration
	// Uploads holds the image uploads in progress, shared with the snapshot workers.
	Uploads *snapshots.Uploads
}

type server struct {
	deps        Deps
	log         *slog.Logger
	auth        *auth.Service
	passkeys    *auth.Passkeys
	sso         *sso.Service
	projects    *projects.Service
	settings    *settings.Store
	catalog     *catalog.Service
	osimages    *osimages.Service
	ipam        *ipam.Service
	sshkeys     *sshkeys.Service
	servers     *servers.Service
	firewalls   *firewalls.Service
	volumes     *volumes.Service
	backups     *backups.Service
	snapshots   *snapshots.Service
	floatingIPs *floatingips.Service
	networks    *networks.Service
	groups      *placementgroups.Service
	primaryIPs  *primaryips.Service
	console     *console.Service
	enroll      *enroll.Service
	webhooks    *webhooks.Service
	alerts      *alerts.Service
	loginLimit  *ratelimit.Limiter
	mailLimit   *ratelimit.Limiter
	mailIPLimit *ratelimit.Limiter
	resetLimit  *ratelimit.Limiter
	apiLimit    *ratelimit.Limiter
	enrollLimit *ratelimit.Limiter
}

const maxBodyBytes = 1 << 20

// uploadReadTimeout is how long one image chunk may take to arrive, in place of the server's ReadTimeout.
const uploadReadTimeout = 10 * time.Minute

// isChunkPut reports whether r is PUT /v1/snapshots/{id}/upload, the one route whose body is not limited to
// maxBodyBytes (the upload manager caps a chunk) and whose requests take no API rate-limit tokens.
func isChunkPut(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/snapshots/")
	if r.Method != http.MethodPut || !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/upload")
	if !ok || id == "" {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

var _ apigen.StrictServerInterface = (*server)(nil)

const healthzTimeout = 2 * time.Second

func (s *server) GetHealthz(ctx context.Context, _ apigen.GetHealthzRequestObject) (apigen.GetHealthzResponseObject, error) {
	if s.deps.Pool != nil {
		pctx, cancel := context.WithTimeout(ctx, healthzTimeout)
		defer cancel()
		if err := s.deps.Pool.Ping(pctx); err != nil {
			s.log.Warn("healthz: database ping", "err", err)
			return apigen.GetHealthz503JSONResponse{Status: apigen.Unavailable}, nil
		}
	}
	return apigen.GetHealthz200JSONResponse{Status: apigen.Ok}, nil
}

// New builds the root handler: /v1 API plus the SPA.
func New(deps Deps) http.Handler {
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	st := settings.New(deps.Ent)
	deps.Ext = deps.Ext.WithDefaults(st)
	// A short secret leaves box nil, which makes image imports fail instead of the whole server.
	box, err := crypto.NewBox(deps.Config.SecretKey)
	if err != nil {
		log.Warn("httpapi: image imports disabled", "err", err)
	}
	if deps.MailSettings == nil {
		// main refuses to start on an invalid PANEL_SMTP_URL, so an error here means no env configuration.
		env, ok, err := mail.ParseURL(deps.Config.SMTPURL)
		var envCfg *mail.Config
		if err != nil {
			log.Error("httpapi: PANEL_SMTP_URL ignored", "err", err)
		} else if ok {
			envCfg = &env
		}
		deps.MailSettings = mailsettings.New(mailsettings.Options{Settings: st, Box: box, Env: envCfg, BaseURL: deps.Config.BaseURL, Logger: log})
	}
	if deps.Mail == nil {
		deps.Mail = deps.MailSettings
	}
	au := auth.New(deps.Ent, deps.Ext.Registration)
	au.EnableEmail(deps.Mail, deps.Config.BaseURL, log, deps.MailSettings.Configured)
	deps.ProjectHooks, deps.CatalogHooks = ServerHooks(deps.ProjectHooks, deps.CatalogHooks)
	if deps.Catalog == nil {
		deps.Catalog = catalog.New(deps.SQL, deps.Ent, catalog.Options{SecretKey: deps.Config.SecretKey, Hooks: deps.CatalogHooks})
	}
	if deps.OSImages == nil {
		deps.OSImages = osimages.New(osimages.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Jobs: deps.Jobs, Logger: log})
	}
	if deps.Enroll == nil {
		deps.Enroll = enroll.New(deps.SQL, deps.Ent, enroll.Options{SecretKey: deps.Config.SecretKey, BaseURL: deps.Config.BaseURL,
			Catalog: deps.Catalog, Logger: log})
	}
	if deps.Passkeys == nil {
		var err error
		if deps.Passkeys, err = auth.NewPasskeys(deps.Ent, au, deps.Config.PasskeyOrigin()); err != nil {
			log.Error("passkeys disabled", "err", err)
			deps.Passkeys, _ = auth.NewPasskeys(deps.Ent, au, "")
		}
	}
	proj := projects.New(deps.Ent, projects.Options{
		Auth: au, Mail: deps.Mail, BaseURL: deps.Config.BaseURL, Logger: log, Hooks: deps.ProjectHooks,
		DefaultQuota: deps.Config.DefaultQuota, MaxOwnedProjects: deps.Config.MaxProjectsPerUser,
	})
	bk := backups.New(backups.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Jobs: deps.Jobs, Logger: log})
	nets := newNetworks(deps, proj, log)
	s := &server{
		deps:        deps,
		log:         log,
		auth:        au,
		passkeys:    deps.Passkeys,
		sso:         sso.New(sso.Options{Ent: deps.Ent, Box: box, BaseURL: deps.Config.BaseURL, Logger: log}),
		projects:    proj,
		settings:    st,
		catalog:     deps.Catalog,
		osimages:    deps.OSImages,
		ipam:        ipam.New(deps.SQL, deps.Ent),
		sshkeys:     sshkeys.New(deps.Ent),
		servers:     newServers(deps, proj, bk, nets, box),
		firewalls:   firewalls.New(firewalls.Options{Ent: deps.Ent, SQL: deps.SQL, Jobs: deps.Jobs}),
		backups:     bk,
		volumes:     volumes.New(volumes.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs, Logger: log}),
		snapshots:   snapshots.New(snapshots.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs, Logger: log, Box: box, Settings: st, Uploads: deps.Uploads}),
		floatingIPs: newFloatingIPs(deps, proj, log),
		networks:    nets,
		groups:      placementgroups.New(placementgroups.Options{SQL: deps.SQL, Ent: deps.Ent}),
		primaryIPs:  newPrimaryIPs(deps, proj, log),
		enroll:      deps.Enroll,
		webhooks:    webhooks.New(webhooks.Options{Ent: deps.Ent, Box: box}),
		alerts:      alerts.New(deps.Ent, alerts.NewTargets(deps.Ent, deps.Catalog.ProxmoxFor)),
		mailIPLimit: ratelimit.New(rate.Every(10*time.Second), 10),
		mailLimit:   ratelimit.New(rate.Every(time.Minute), 2),
		resetLimit:  newResetLimiter(),
		loginLimit:  ratelimit.New(rate.Every(90*time.Second), 10),
		apiLimit:    newAPILimiter(deps.APILimiter),
		enrollLimit: ratelimit.New(rate.Every(6*time.Second), 10),
	}
	s.console = console.New(console.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, BaseURL: deps.Config.BaseURL,
		Logger: log, WriteError: func(w http.ResponseWriter, err error) { s.responseError(w, nil, err) }, Recheck: deps.ConsoleRecheck})
	strict := apigen.NewStrictHandlerWithOptions(s, []apigen.StrictMiddlewareFunc{s.authMiddleware}, apigen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  requestError,
		ResponseErrorHandlerFunc: s.responseError,
	})

	r := chi.NewRouter()
	api := chi.NewRouter()
	cop := http.NewCrossOriginProtection()
	// Behind a host-rewriting proxy, the configured panel origin is still trusted.
	if u, err := url.Parse(deps.Config.BaseURL); err == nil && u.Host != "" {
		if err := cop.AddTrustedOrigin(u.Scheme + "://" + u.Host); err != nil {
			log.Error("trust panel origin", "base_url", deps.Config.BaseURL, "err", err)
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.responseError(w, r, apierr.New(http.StatusForbidden, "forbidden", "cross-origin request rejected"))
	}))
	api.Use(cop.Handler)
	api.Use(s.rateLimitMiddleware)
	api.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.Header().Set("Cache-Control", "no-store")
			}
			if !isChunkPut(r) {
				r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
			}
			next.ServeHTTP(w, r)
		})
	})
	limited := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err := rlFrom(r.Context()).byIP(); err != nil {
				s.responseError(w, r, err)
				return
			}
			h(w, r)
		}
	}
	api.NotFound(limited(notFound))
	api.MethodNotAllowed(limited(methodNotAllowed))
	apigen.HandlerWithOptions(strict, apigen.ChiServerOptions{
		BaseRouter:       api,
		ErrorHandlerFunc: requestError,
	})
	// The browser is redirected through these two, so they answer with redirects instead of JSON.
	api.Get(strings.TrimPrefix(ssoStartPath, "/v1"), limited(s.ssoStart))
	api.Get(strings.TrimPrefix(sso.CallbackPath, "/v1"), limited(s.ssoCallback))
	// The console websocket is outside the spec and auth: the one-time token in the path is its only credential.
	api.Get("/console/{token}", func(w http.ResponseWriter, r *http.Request) {
		if err := rlFrom(r.Context()).byIP(); err != nil {
			s.responseError(w, r, err)
			return
		}
		s.console.Serve(w, r, chi.URLParam(r, "token"))
	})
	if deps.ScopedRoutes != nil {
		api.Group(func(g chi.Router) {
			g.Use(s.ScopeHandler)
			deps.ScopedRoutes(g)
		})
	}
	r.Mount("/v1", api)
	r.NotFound(spaHandler(web.Dist, web.Placeholder).ServeHTTP)
	return r
}

// ServerHooks fills unset project and catalog hooks with the servers implementations.
func ServerHooks(p projects.Hooks, c catalog.Hooks) (projects.Hooks, catalog.Hooks) {
	if p.HasServers == nil {
		p.HasServers = networks.HasWith(floatingips.HasWith(volumes.HasVolumesWith(snapshots.HasSnapshotsWith(servers.HasServers))))
	}
	if p.Usage == nil {
		p.Usage = networks.UsageWith(floatingips.UsageWith(backups.UsageWith(volumes.UsageWith(snapshots.UsageWith(servers.Usage)))))
	}
	if c.LocationInUse == nil {
		c.LocationInUse = networks.LocationInUseWith(servers.LocationInUse)
	}
	if c.TemplatesPending == nil {
		c.TemplatesPending = osimages.TemplatesPending
	}
	return p, c
}

func spaHandler(dist fs.FS, placeholder []byte) http.Handler {
	files := http.FileServerFS(dist)
	_, err := fs.Stat(dist, "index.html")
	built := err == nil
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			notFound(w, r)
			return
		}
		if !built {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(placeholder))
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" && name != "index.html" {
			if f, err := dist.Open(name); err == nil {
				st, serr := f.Stat()
				f.Close()
				if serr == nil && !st.IsDir() {
					if strings.HasPrefix(name, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
		}
		if strings.HasPrefix(name, "assets/") {
			// A stale hashed chunk must not be answered with the index.
			notFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		files.ServeHTTP(w, r2)
	})
}

func newFloatingIPs(deps Deps, proj *projects.Service, log *slog.Logger) *floatingips.Service {
	o := floatingips.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs, Logger: log}
	if deps.Bus != nil {
		o.Bus = deps.Bus
	}
	return floatingips.New(o)
}

func newNetworks(deps Deps, proj *projects.Service, log *slog.Logger) *networks.Service {
	o := networks.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs, Logger: log}
	if deps.Bus != nil {
		o.Bus = deps.Bus
	}
	return networks.New(o)
}

func newPrimaryIPs(deps Deps, proj *projects.Service, log *slog.Logger) *primaryips.Service {
	o := primaryips.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs}
	if deps.Bus != nil {
		o.Bus = deps.Bus
	}
	return primaryips.New(o)
}

func newServers(deps Deps, proj *projects.Service, bk *backups.Service, nets *networks.Service, box *crypto.Box) *servers.Service {
	o := servers.Options{SQL: deps.SQL, Ent: deps.Ent, Catalog: deps.Catalog, Projects: proj, Jobs: deps.Jobs, BackupInfo: bk.BackupInfo,
		Networks: nets, Box: box, Apps: deps.OSImages.Apps}
	if deps.Bus != nil {
		o.Bus = deps.Bus
	}
	return servers.New(o)
}

// newResetLimiter allows 10 forgot or reset requests per client IP in 15 minutes: a burst of 10, one more every 90 seconds.
func newResetLimiter() *ratelimit.Limiter { return ratelimit.New(rate.Every(90*time.Second), 10) }
