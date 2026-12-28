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

//go:build uiharness

package uiharness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/backups"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/pve/fake"
	"github.com/nebla-cloud/nebla/internal/ratelimit"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/nebla-cloud/nebla/internal/volumes"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/riverqueue/river"
	"golang.org/x/time/rate"
)

type pveOut struct {
	URL           string `json:"url"`
	TokenID       string `json:"token_id"`
	TokenSecret   string `json:"token_secret"`
	CAFingerprint string `json:"ca_fingerprint"`
}

type ssoOut struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	Secret   string `json:"secret"`
}

type harnessOut struct {
	URL string `json:"url"`
	PVE pveOut `json:"pve"`
	// FailChecksum arms the upstream to 404 the next checksum request on each POST.
	FailChecksum string `json:"fail_checksum"`
	// AddToken registers a token with the fake Proxmox: POST {id, secret}.
	AddToken string `json:"add_token"`
	// FailNext fails the next fake Proxmox request ending in pattern: POST {pattern, status}.
	FailNext string `json:"fail_next"`
	// EnableBackups points every location at the PBS storage and lifts the project backup limit: POST.
	EnableBackups string `json:"enable_backups"`
	// HoldBackups keeps new backup tasks running until ReleaseBackups: POST each.
	HoldBackups    string `json:"hold_backups"`
	ReleaseBackups string `json:"release_backups"`
	// HoldMoves keeps new migration tasks running until ReleaseMoves: POST each.
	HoldMoves    string `json:"hold_moves"`
	ReleaseMoves string `json:"release_moves"`
	// ManageHA has Proxmox HA manage a server's VM or not, so that it can't move: POST {server_id, managed}.
	ManageHA string `json:"manage_ha"`
	// CheckAlerts sets a server's CPU, then checks alerts once a minute for some minutes ahead: POST {server_id, cpu, minutes}.
	CheckAlerts string `json:"check_alerts"`
	// SSO is a fake identity provider; SSOUser sets who it signs in next: POST {sub, email, name, email_verified}.
	SSO     ssoOut `json:"sso"`
	SSOUser string `json:"sso_user"`
}

// TestUIHarness serves the app until the stop file exists; run with -tags uiharness.
func TestUIHarness(t *testing.T) {
	outPath, stopPath := os.Getenv("NEBLA_UI_HARNESS_OUT"), os.Getenv("NEBLA_UI_HARNESS_STOP")
	if outPath == "" || stopPath == "" {
		t.Skip("set NEBLA_UI_HARNESS_OUT and NEBLA_UI_HARNESS_STOP")
	}
	sum := strings.Repeat("ab12", 32)
	sum256 := strings.Repeat("cd34", 16)
	var failNext atomic.Int32
	var app *testutil.App
	idp := testutil.NewOIDC(t)
	var checker *alerts.Checker
	var checking sync.Mutex // one request at a time moves the clock
	now := time.Now()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_harness/fail-checksum" && r.Method == http.MethodPost:
			failNext.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/sso-user" && r.Method == http.MethodPost:
			var in testutil.OIDCUser
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Subject == "" {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			idp.SignInAs(in)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/pve-token" && r.Method == http.MethodPost:
			var in struct{ ID, Secret string }
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ID == "" || in.Secret == "" {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			app.PVE.AddToken(in.ID, in.Secret)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/pve-fail-next" && r.Method == http.MethodPost:
			var in struct {
				Pattern string
				Status  int
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Pattern == "" || in.Status == 0 {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			app.PVE.FailNext(in.Pattern, in.Status)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/check-alerts" && r.Method == http.MethodPost:
			var in struct {
				ServerID int64 `json:"server_id"`
				CPU      float64
				Minutes  int
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ServerID == 0 || in.Minutes < 1 {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			s, err := app.Ent.Server.Get(r.Context(), in.ServerID)
			if err != nil || s.Vmid == nil {
				http.Error(w, "no such server", http.StatusNotFound)
				return
			}
			checking.Lock()
			defer checking.Unlock()
			app.PVE.SetVMUsage(*s.Vmid, pve.VMUsage{CPU: &in.CPU})
			for range in.Minutes {
				now = now.Add(time.Minute)
				if err := checker.Run(r.Context(), s.LocationID); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/enable-backups" && r.Method == http.MethodPost:
			ctx := r.Context()
			if err := app.Ent.Location.Update().SetBackupStorage("pbs").SetBackupStorageOk(true).Exec(ctx); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := app.Ent.Project.Update().SetMaxBackups(35).Exec(ctx); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/hold-backups" && r.Method == http.MethodPost:
			app.PVE.HoldTasks("vzdump")
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/release-backups" && r.Method == http.MethodPost:
			app.PVE.ReleaseTasks("vzdump")
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/hold-moves" && r.Method == http.MethodPost:
			app.PVE.HoldTasks("qmigrate")
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/release-moves" && r.Method == http.MethodPost:
			app.PVE.ReleaseTasks("qmigrate")
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/_harness/manage-ha" && r.Method == http.MethodPost:
			var in struct {
				ServerID int64 `json:"server_id"`
				Managed  bool
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			s, err := app.Ent.Server.Get(r.Context(), in.ServerID)
			if err != nil || s.Vmid == nil {
				http.Error(w, "no such server", http.StatusNotFound)
				return
			}
			app.PVE.SetHAManaged(*s.Vmid, in.Managed)
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/debian/SHA512SUMS":
			if n := failNext.Load(); n > 0 && failNext.CompareAndSwap(n, n-1) {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, "%s  debian.qcow2\n", sum)
		case r.URL.Path == "/ubuntu/SHA256SUMS":
			fmt.Fprintf(w, "%s  ubuntu.qcow2\n", sum256)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.Close)
	entries := []osimages.Entry{{Key: "debian-13", System: "Debian", Summary: "Stable, general purpose", Description: "Debian 13", OSFlavor: "debian", OSVersion: "13",
		Dirs: []string{up.URL + "/debian/"}, ChecksumName: "SHA512SUMS", File: regexp.MustCompile(`^debian\.qcow2$`),
		Algorithm: "sha512", Format: "qcow2"},
		{Key: "ubuntu-24.04", System: "Ubuntu", Summary: "Popular, long-term support", Description: "Ubuntu 24.04", OSFlavor: "ubuntu", OSVersion: "24.04",
			Dirs: []string{up.URL + "/ubuntu/"}, ChecksumName: "SHA256SUMS", File: regexp.MustCompile(`^ubuntu\.qcow2$`),
			Algorithm: "sha256", Format: "qcow2"}}
	var sender *webhooks.Sender
	workers := func(w *river.Workers, d *httpapi.Deps, pv *fake.Server) {
		testutil.ServerWorkers(w, d, pv)
		volumes.RegisterWorkers(w, volumes.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		backups.RegisterWorkers(w, backups.WorkerOptions{SQL: d.SQL, Ent: d.Ent, Catalog: d.Catalog, Bus: d.Bus,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Jobs: func() *jobs.Jobs { return d.Jobs }})
		auth.RegisterResetJobs(w, auth.ResetJobOptions{Auth: auth.New(d.Ent, ext.Defaults(nil).Registration), Mail: d.MailSettings, BaseURL: d.Config.BaseURL})
		checker = alerts.NewChecker(alerts.CheckerOptions{SQL: d.SQL, Ent: d.Ent, Logger: slog.New(slog.DiscardHandler), Proxmox: d.Catalog.ProxmoxFor,
			Jobs: func() alerts.Inserter { return d.Jobs }, Now: func() time.Time { return now }})
		alerts.RegisterMail(w, alerts.MailOptions{Ent: d.Ent, Mail: d.MailSettings, BaseURL: d.Config.BaseURL, Logger: slog.New(slog.DiscardHandler)})
		box, err := crypto.NewBox(d.Config.SecretKey)
		if err != nil {
			t.Fatal(err)
		}
		sender = webhooks.NewSender(webhooks.SenderOptions{Ent: d.Ent, Box: box, Mail: d.MailSettings, BaseURL: d.Config.BaseURL})
	}
	app = testutil.NewAppWithWorkers(t, workers, testutil.WithOSImages(entries, up.Client()), testutil.Localhost,
		// The specs share one admin principal; the production limit would starve later specs.
		func(d *httpapi.Deps) { d.APILimiter = ratelimit.New(rate.Limit(10000), 100000) })
	app.SeedPVE()
	// A zone and two VNets for private networks; the networks spec sets the zone on the location through the admin page.
	app.PVE.AddSDN(pve.SDNZone{Zone: "nebula", Type: "vxlan"},
		pve.SDNVNet{VNet: "nb0001", Zone: "nebula"}, pve.SDNVNet{VNet: "nb0002", Zone: "nebula"})
	for _, n := range []string{"pve1", "pve2"} {
		app.PVE.SetNodeVersion(n, "9.2.32")
		app.PVE.AddStorage(n, "imp", []string{"import"}, false)
		app.PVE.AddStorage(n, "pbs", []string{"backup"}, true)
		app.PVE.SetStorageType(n, "pbs", "pbs")
	}

	sctx, stopSender := context.WithCancel(context.Background())
	senderDone := make(chan struct{})
	t.Cleanup(func() { stopSender(); <-senderDone })
	go func() { sender.Run(sctx); close(senderDone) }()

	// Stands in for the reconciler's datacenter firewall read, which the harness doesn't run.
	fwDone, fwExited := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(fwDone); <-fwExited })
	go func() {
		defer close(fwExited)
		for {
			select {
			case <-fwDone:
				return
			case <-time.After(200 * time.Millisecond):
				_ = app.Ent.Location.Update().Where(location.FirewallEnabledIsNil()).SetFirewallEnabled(true).Exec(context.Background())
			}
		}
	}()

	conn := app.PVE.Conn()
	b, err := json.Marshal(harnessOut{URL: app.URL, FailChecksum: up.URL + "/_harness/fail-checksum", AddToken: up.URL + "/_harness/pve-token",
		FailNext: up.URL + "/_harness/pve-fail-next", EnableBackups: up.URL + "/_harness/enable-backups",
		HoldBackups: up.URL + "/_harness/hold-backups", ReleaseBackups: up.URL + "/_harness/release-backups",
		HoldMoves: up.URL + "/_harness/hold-moves", ReleaseMoves: up.URL + "/_harness/release-moves",
		ManageHA:    up.URL + "/_harness/manage-ha",
		CheckAlerts: up.URL + "/_harness/check-alerts",
		SSO:         ssoOut{Issuer: idp.URL, ClientID: idp.ClientID, Secret: idp.Secret}, SSOUser: up.URL + "/_harness/sso-user",
		PVE: pveOut{URL: conn.BaseURL, TokenID: conn.TokenID, TokenSecret: conn.Secret, CAFingerprint: conn.CAFingerprint}})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(filepath.Dir(outPath), ".harness-out.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, outPath); err != nil {
		t.Fatal(err)
	}
	t.Logf("serving %s", app.URL)
	for {
		if _, err := os.Stat(stopPath); err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}
