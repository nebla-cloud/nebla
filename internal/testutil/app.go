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
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/config"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/enroll"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/riverqueue/river"
)

// App is a running API server backed by a throwaway Postgres.
type App struct {
	URL  string
	Pool *pgxpool.Pool
	SQL  *sql.DB
	Ent  *ent.Client
	Auth *auth.Service
	PVE  *fake.Server
	// Catalog is the catalog service the API uses.
	Catalog *catalog.Service
	// Jobs is started with fast polling and stopped at cleanup.
	Jobs *jobs.Jobs
	t    *testing.T
}

// Password is the password used by fixture users.
const Password = "correct-horse-battery"

// NewApp starts the API; opts may adjust Deps (hooks, extra scoped routes) before it is built.
func NewApp(t *testing.T, opts ...func(*httpapi.Deps)) *App {
	t.Helper()
	return NewAppWithWorkers(t, nil, opts...)
}

const localhostBase = "http://localhost:auto"

// Localhost serves the app at http://localhost:<port>, where passkeys work; it sets Config.BaseURL and App.URL.
func Localhost(d *httpapi.Deps) { d.Config.BaseURL = localhostBase }

// WorkerSetup registers River workers; deps already has Pool, SQL and Ent, and pve is the app's fake Proxmox.
type WorkerSetup func(w *river.Workers, deps *httpapi.Deps, pve *fake.Server)

// NewAppWithWorkers is NewApp with workers registered before the job runtime starts.
func NewAppWithWorkers(t *testing.T, setup WorkerSetup, opts ...func(*httpapi.Deps)) *App {
	t.Helper()
	pool := NewDB(t)
	client, sqlDB := entFor(t, pool)
	pve := fake.New(t)
	deps := httpapi.Deps{Pool: pool, SQL: sqlDB, Ent: client, Config: config.Config{SecretKey: []byte(SecretKey)}}
	for _, o := range opts {
		o(&deps)
	}
	deps.ProjectHooks, deps.CatalogHooks = httpapi.ServerHooks(deps.ProjectHooks, deps.CatalogHooks)
	if deps.Catalog == nil {
		deps.Catalog = catalog.New(sqlDB, client, CatalogOptions(deps.CatalogHooks))
	}
	if deps.OSImages == nil {
		deps.OSImages = osimages.New(osimages.Options{SQL: sqlDB, Ent: client, Catalog: deps.Catalog, ListURL: NoListURL,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	if deps.Config.BaseURL == "" {
		deps.Config.BaseURL = "http://" + srv.Listener.Addr().String()
	}
	if deps.Config.BaseURL == localhostBase {
		deps.Config.BaseURL = "http://localhost:" + port
	}
	if deps.Enroll == nil {
		log := deps.Logger
		if log == nil {
			log = slog.New(slog.NewTextHandler(io.Discard, nil))
		}
		deps.Enroll = enroll.New(sqlDB, client, enroll.Options{SecretKey: deps.Config.SecretKey, BaseURL: deps.Config.BaseURL,
			Catalog: deps.Catalog, Logger: log})
	}
	if deps.Bus == nil {
		deps.Bus = ext.NewBus(deps.Ext.WithDefaults(nil).BillingSink)
		t.Cleanup(deps.Bus.Close)
	}
	if deps.MailSettings == nil {
		box, _ := crypto.NewBox(deps.Config.SecretKey)
		var env *mail.Config
		if c, ok, err := mail.ParseURL(deps.Config.SMTPURL); err != nil {
			t.Fatal(err)
		} else if ok {
			env = &c
		}
		deps.MailSettings = mailsettings.New(mailsettings.Options{Settings: settings.New(client), Box: box, Env: env, BaseURL: deps.Config.BaseURL})
	}
	if deps.Jobs == nil {
		workers := river.NewWorkers()
		osimages.Register(workers, deps.OSImages)
		enroll.Register(workers, deps.Enroll)
		if setup != nil {
			setup(workers, &deps, pve)
		}
		// Workers read deps.Jobs, so it is set before the runtime starts.
		deps.Jobs = newJobs(t, pool, sqlDB, workers)
		startJobs(t, deps.Jobs)
	}
	deps.OSImages.SetJobs(deps.Jobs)
	srv.Config.Handler = httpapi.New(deps)
	srv.Start()
	t.Cleanup(srv.Close)
	url := srv.URL
	if deps.Config.BaseURL == "http://localhost:"+port {
		url = deps.Config.BaseURL
	}
	return &App{URL: url, Pool: pool, SQL: sqlDB, Ent: client, Auth: auth.New(client, ext.Defaults(nil).Registration),
		PVE: pve, Catalog: deps.Catalog, Jobs: deps.Jobs, t: t}
}

// StartJobs builds and starts a job runtime with fast polling; it is stopped at cleanup.
func StartJobs(t testing.TB, pool *pgxpool.Pool, sqlDB *sql.DB, workers *river.Workers) *jobs.Jobs {
	t.Helper()
	j := newJobs(t, pool, sqlDB, workers)
	startJobs(t, j)
	return j
}

func newJobs(t testing.TB, pool *pgxpool.Pool, sqlDB *sql.DB, workers *river.Workers) *jobs.Jobs {
	t.Helper()
	j, err := jobs.New(pool, sqlDB, workers, jobs.WithPollInterval(20*time.Millisecond),
		jobs.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func startJobs(t testing.TB, j *jobs.Jobs) {
	t.Helper()
	if err := j.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := j.Stop(ctx); err != nil {
			t.Errorf("stop jobs: %v", err)
		}
	})
}

func (a *App) Do(req *http.Request) *http.Response {
	a.t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	return res
}

func (a *App) Get(path string) *http.Response {
	a.t.Helper()
	req, err := http.NewRequest(http.MethodGet, a.URL+path, nil)
	if err != nil {
		a.t.Fatal(err)
	}
	return a.Do(req)
}

func (a *App) Body(res *http.Response) string {
	a.t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return string(b)
}

// PostJSON sends an unauthenticated JSON POST.
func (a *App) PostJSON(path string, body any) *http.Response {
	a.t.Helper()
	return a.Do(newReq(a.t, http.MethodPost, a.URL+path, body))
}

// CreateUser inserts a user with the fixture Password; the name equals the email.
func (a *App) CreateUser(email string, admin bool) auth.User {
	a.t.Helper()
	u, err := a.Auth.CreateUser(context.Background(), email, Password, email, admin)
	if err != nil {
		a.t.Fatal(err)
	}
	return u
}

// Client is a cookie-aware HTTP client bound to an App.
type Client struct {
	app    *App
	hc     *http.Client
	header http.Header
}

func (a *App) NewClient() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{app: a, hc: &http.Client{Jar: jar}, header: http.Header{}}
}

// TokenClient returns a cookieless client that sends Authorization: Bearer token.
func (a *App) TokenClient(token string) *Client {
	c := &Client{app: a, hc: &http.Client{}, header: http.Header{}}
	c.header.Set("Authorization", "Bearer "+token)
	return c
}

// WithProject returns a copy of c, sharing its cookies, that sends the Project-ID header.
func (c *Client) WithProject(id int64) *Client {
	cp := &Client{app: c.app, hc: c.hc, header: c.header.Clone()}
	cp.header.Set(httpapi.ProjectHeader, strconv.FormatInt(id, 10))
	return cp
}

// CreateProject creates a project owned by c's user and returns its id.
func (c *Client) CreateProject(name string) int64 {
	c.app.t.Helper()
	var p struct {
		ID int64 `json:"id"`
	}
	c.decode(c.Send(http.MethodPost, "/v1/projects", map[string]string{"name": name}), http.StatusCreated, &p)
	return p.ID
}

// CreateToken creates an API token (read or read_write) in a project and returns the plaintext.
func (c *Client) CreateToken(projectID int64, permission string) string {
	c.app.t.Helper()
	var tok struct {
		Token string `json:"token"`
	}
	path := "/v1/projects/" + strconv.FormatInt(projectID, 10) + "/tokens"
	c.decode(c.Send(http.MethodPost, path, map[string]string{"name": "test", "permission": permission}), http.StatusCreated, &tok)
	return tok.Token
}

// Invite invites email to a project and returns the raw invite token.
func (c *Client) Invite(projectID int64, email, role string) string {
	c.app.t.Helper()
	var inv struct {
		URL string `json:"invite_url"`
	}
	path := "/v1/projects/" + strconv.FormatInt(projectID, 10) + "/invites"
	c.decode(c.Send(http.MethodPost, path, map[string]string{"email": email, "role": role}), http.StatusCreated, &inv)
	return inv.URL[strings.LastIndex(inv.URL, "/")+1:]
}

func (c *Client) decode(res *http.Response, want int, v any) {
	c.app.t.Helper()
	body := c.app.Body(res)
	if res.StatusCode != want {
		c.app.t.Fatalf("%s %s: status %d: %s", res.Request.Method, res.Request.URL.Path, res.StatusCode, body)
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		c.app.t.Fatal(err)
	}
}

// Login returns a client logged in as an existing fixture user.
func (a *App) Login(email string) *Client {
	a.t.Helper()
	c := a.NewClient()
	res := c.Send(http.MethodPost, "/v1/auth/login", map[string]string{"email": email, "password": Password})
	if res.StatusCode != http.StatusOK {
		a.t.Fatalf("login %s: status %d: %s", email, res.StatusCode, a.Body(res))
	}
	res.Body.Close()
	return c
}

// LoginAdmin creates an admin and returns a logged-in client for it.
func (a *App) LoginAdmin() *Client {
	a.t.Helper()
	a.CreateUser("admin@example.com", true)
	return a.Login("admin@example.com")
}

// Send performs a request with an optional JSON body.
func (c *Client) Send(method, path string, body any) *http.Response {
	c.app.t.Helper()
	req := newReq(c.app.t, method, c.app.URL+path, body)
	for k, v := range c.header {
		req.Header[k] = v
	}
	res, err := c.hc.Do(req)
	if err != nil {
		c.app.t.Fatal(err)
	}
	return res
}

// SendRaw performs a request with a raw body and extra headers.
func (c *Client) SendRaw(method, path string, body io.Reader, hdr map[string]string) *http.Response {
	c.app.t.Helper()
	req, err := http.NewRequest(method, c.app.URL+path, body)
	if err != nil {
		c.app.t.Fatal(err)
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		c.app.t.Fatal(err)
	}
	return res
}

func (c *Client) Get(path string) *http.Response { return c.Send(http.MethodGet, path, nil) }

func newReq(t *testing.T, method, url string, body any) *http.Request {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}
