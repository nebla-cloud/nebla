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

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nebla-cloud/nebla/internal/alerts"
	"github.com/nebla-cloud/nebla/internal/audit/retention"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/backups"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/config"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/enroll"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/floatingips"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
	"github.com/nebla-cloud/nebla/internal/networks"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/nebla-cloud/nebla/internal/primaryips"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/reconcile"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/nebla-cloud/nebla/internal/volumes"
	"github.com/nebla-cloud/nebla/internal/webhooks"
	"github.com/riverqueue/river"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if len(os.Args) > 1 && os.Args[1] == "rescue" {
		conn := db.SQL(pool)
		defer conn.Close()
		return rescueMaintenance(ctx, conn, os.Args[2:], os.Stdout, catalog.New(conn, db.EntFromSQL(conn), catalog.Options{SecretKey: cfg.SecretKey}))
	}
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	envMail, haveEnvMail, err := mail.ParseURL(cfg.SMTPURL)
	if err != nil {
		return err
	}
	client, sqlDB := db.NewEnt(pool)
	defer client.Close()
	log := slog.Default()
	exts := ext.Defaults(settings.New(client))
	bus := ext.NewBus(exts.BillingSink)
	projectHooks, catalogHooks := httpapi.ServerHooks(projects.Hooks{}, catalog.Hooks{})
	cat := catalog.New(sqlDB, client, catalog.Options{SecretKey: cfg.SecretKey, Hooks: catalogHooks})
	osi := osimages.New(osimages.Options{SQL: sqlDB, Ent: client, Catalog: cat, Logger: log})
	workers := river.NewWorkers()
	osimages.Register(workers, osi)
	var runner *jobs.Jobs
	// Each power or rescue worker can hold one session lock, plus a second
	// during media staging. Leave the application pool free for transactions.
	lockConfig := pool.Config().ConnConfig.Copy()
	lockConfig.RuntimeParams["tcp_keepalives_idle"] = "20"
	lockConfig.RuntimeParams["tcp_keepalives_interval"] = "5"
	lockConfig.RuntimeParams["tcp_keepalives_count"] = "3"
	locks := stdlib.OpenDB(*lockConfig)
	locks.SetMaxOpenConns(2 * jobs.MaxWorkers)
	defer locks.Close()
	box, err := crypto.NewBox(cfg.SecretKey)
	if err != nil {
		return err
	}
	servers.RegisterWorkers(workers, servers.WorkerOptions{SQL: sqlDB, BootLocks: locks, Ent: client, Catalog: cat, Bus: bus, Logger: log, Box: box,
		Jobs: func() *jobs.Jobs { return runner }})
	volumes.RegisterWorkers(workers, volumes.WorkerOptions{SQL: sqlDB, Ent: client, Catalog: cat, Bus: bus, Logger: log})
	backups.RegisterWorkers(workers, backups.WorkerOptions{SQL: sqlDB, Ent: client, Catalog: cat, Bus: bus, Logger: log,
		Jobs: func() *jobs.Jobs { return runner }})
	var envMailCfg *mail.Config
	if haveEnvMail {
		envMailCfg = &envMail
	}
	mailSettings := mailsettings.New(mailsettings.Options{Settings: settings.New(client), Box: box, Env: envMailCfg,
		BaseURL: cfg.BaseURL, Logger: log})
	servers.RegisterPasswordMail(workers, servers.PasswordMailOptions{Ent: client, Box: box, Mail: mailSettings, BaseURL: cfg.BaseURL, Logger: log})
	snapOpts := snapshots.WorkerOptions{SQL: sqlDB, Ent: client, Catalog: cat, Bus: bus, Logger: log,
		Box: box, Settings: settings.New(client)}
	uploads := snapshots.NewUploads(snapOpts, snapshots.UploadIdle)
	defer uploads.Close()
	snapOpts.Uploads = uploads
	snapshots.RegisterWorkers(workers, snapOpts)
	var fips *floatingips.Service
	var nets *networks.Service
	var pips *primaryips.Service
	resumeIPs := func(ctx context.Context) error { return errors.Join(fips.ResumeStuck(ctx), pips.ResumeStuck(ctx)) }
	rec := reconcile.New(reconcile.Options{SQL: sqlDB, BootLocks: locks, Ent: client, Catalog: cat, Logger: log, Box: box,
		VolumeRescue: func(ctx context.Context) error {
			_, verr := volumes.RescueOrphaned(ctx, client, sqlDB, bus)
			_, serr := snapshots.RescueOrphaned(ctx, client, sqlDB, bus)
			return errors.Join(verr, serr)
		},
		FloatingIPResume: resumeIPs,
		NetworkPool: func(ctx context.Context, pc pve.Client, locationID int64) error {
			return nets.Reconcile(ctx, pc, locationID)
		}})
	reconcile.Register(workers, rec)
	enr := enroll.New(sqlDB, client, enroll.Options{SecretKey: cfg.SecretKey, BaseURL: cfg.BaseURL, Catalog: cat, Logger: log})
	enroll.Register(workers, enr)
	// The only auth.Service in main: one without EnableEmail would let accounts pending verification in.
	accounts := auth.New(client, exts.Registration)
	accounts.EnableEmail(mailSettings, cfg.BaseURL, log, mailSettings.Configured)
	passkeys, err := auth.NewPasskeys(client, accounts, cfg.PasskeyOrigin())
	if err != nil {
		return err
	}
	auth.RegisterPasskeyJobs(workers, passkeys)
	auth.RegisterResetJobs(workers, auth.ResetJobOptions{Auth: accounts, Mail: mailSettings, BaseURL: cfg.BaseURL})
	retention.Register(workers, client)
	webhooks.RegisterCleanup(workers, client)
	alerts.Register(workers, alerts.NewChecker(alerts.CheckerOptions{SQL: sqlDB, Ent: client, Logger: log, Proxmox: cat.ProxmoxFor,
		Jobs: func() alerts.Inserter { return runner }}))
	alerts.RegisterMail(workers, alerts.MailOptions{Ent: client, Mail: mailSettings, BaseURL: cfg.BaseURL, Logger: log})
	runner, err = jobs.New(pool, sqlDB, workers, jobs.WithLogger(log),
		jobs.WithPeriodicJobs(reconcile.PeriodicJob(), servers.UsagePeriodicJob(), volumes.UsagePeriodicJob(), snapshots.UsagePeriodicJob(), enroll.SweepPeriodicJob(),
			auth.ChallengeCleanupPeriodicJob(), auth.ResetCleanupPeriodicJob(), retention.PeriodicJob(), webhooks.CleanupPeriodicJob(), alerts.PeriodicJob(), alerts.CleanupPeriodicJob(), backups.SchedulePeriodicJob(), backups.UsagePeriodicJob(),
			servers.PasswordMailCleanupPeriodicJob(), osimages.CheckPeriodicJob()))
	if err != nil {
		return err
	}
	osi.SetJobs(runner)
	rec.SetJobs(runner)
	fips = floatingips.New(floatingips.Options{SQL: sqlDB, Ent: client, Catalog: cat, Jobs: runner, Logger: log, Bus: bus})
	netProjects := projects.New(client, projects.Options{Logger: log, Hooks: projectHooks, DefaultQuota: cfg.DefaultQuota})
	nets = networks.New(networks.Options{SQL: sqlDB, Ent: client, Catalog: cat, Projects: netProjects, Jobs: runner, Logger: log, Bus: bus})
	pips = primaryips.New(primaryips.Options{SQL: sqlDB, Ent: client, Catalog: cat, Jobs: runner, Bus: bus})
	// Server actions get the DB-only rescue so their rows are repaired; the sweep catches the rest.
	go rec.RunBootRecovery(ctx, reconcile.Interval)
	if err := rec.RescueAll(ctx); err != nil {
		return err
	}
	rescued, err := volumes.RescueOrphaned(ctx, client, sqlDB, bus)
	if err != nil {
		return err
	}
	if rescued > 0 {
		log.Warn("failed orphaned volume actions", "count", rescued)
	}
	// After the server rescue, so a lost backup's action is failed before its job is re-enqueued.
	if err := backups.RescueOrphaned(ctx, sqlDB, runner); err != nil {
		return err
	}
	// Before the orphan sweep, which would fail lost delete_snapshot actions outright.
	rescuedSnap, err := snapshots.RescueOrphaned(ctx, client, sqlDB, bus)
	if err != nil {
		return err
	}
	if rescuedSnap > 0 {
		log.Warn("requeued orphaned snapshot actions", "count", rescuedSnap)
	}
	if _, err := projects.BackfillCreatedBy(ctx, client); err != nil {
		return err
	}
	filled, err := projects.BackfillDefaultQuota(ctx, client, cfg.DefaultQuota)
	if err != nil {
		return err
	}
	if filled > 0 {
		log.Info("backfilled default project quota", "count", filled)
	}
	filledVol, err := projects.BackfillVolumeQuota(ctx, client, cfg.DefaultQuota)
	if err != nil {
		return err
	}
	if filledVol > 0 {
		log.Info("backfilled volume project quota", "count", filledVol)
	}
	filledBackup, err := projects.BackfillBackupQuota(ctx, client, cfg.DefaultQuota)
	if err != nil {
		return err
	}
	if filledBackup > 0 {
		log.Info("backfilled backup project quota", "count", filledBackup)
	}
	filledNet, err := projects.BackfillNetworkQuota(ctx, client, cfg.DefaultQuota)
	if err != nil {
		return err
	}
	if filledNet > 0 {
		log.Info("backfilled network project quota", "count", filledNet)
	}
	filledSlots, err := servers.BackfillBackupSlots(ctx, sqlDB)
	if err != nil {
		return err
	}
	if filledSlots > 0 {
		log.Info("backfilled server backup slots", "count", filledSlots)
	}
	filledSnap, err := projects.BackfillSnapshotQuota(ctx, client, cfg.DefaultQuota)
	if err != nil {
		return err
	}
	if filledSnap > 0 {
		log.Info("backfilled snapshot project quota", "count", filledSnap)
	}
	n, err := runner.FailOrphanedActions(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		log.Warn("failed orphaned actions", "count", n)
	}
	// After the orphan sweep, so IPs whose action was just failed resume too; the reconciler retries the rest.
	if err := resumeIPs(ctx); err != nil {
		log.Warn("resume IP changes", "err", err)
	}
	if err := alerts.ReleaseLost(ctx, sqlDB); err != nil {
		return err
	}
	// River gets its own context so a signal stops it via Stop, not by cancelling Start's context.
	if err := runner.Start(context.WithoutCancel(ctx)); err != nil {
		bus.Close()
		return err
	}
	// After migrations and before serving. What is left when it stops is sent after the next start.
	sctx, stopSender := context.WithCancel(ctx)
	defer stopSender()
	senderDone := make(chan struct{})
	sender := webhooks.NewSender(webhooks.SenderOptions{Ent: client, Box: box, Mail: mailSettings, BaseURL: cfg.BaseURL, Logger: log})
	go func() { sender.Run(sctx); close(senderDone) }()
	srv := &http.Server{
		Addr: cfg.Listen,
		Handler: httpapi.New(httpapi.Deps{Pool: pool, SQL: sqlDB, Ent: client, Config: cfg, Logger: log, MailSettings: mailSettings, Jobs: runner,
			Ext: exts, Bus: bus, Catalog: cat, OSImages: osi, Enroll: enr, Passkeys: passkeys, CatalogHooks: catalogHooks, ProjectHooks: projectHooks,
			Uploads: uploads}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: it would cut console websockets.
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Listen)
	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
		log.Info("shutting down")
	}
	stopSender()
	shutdown(log, srv, runner, bus, uploads)
	<-senderDone
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return serveErr
}

// shutdown ends the image uploads so their PUTs return, drains HTTP, then River, then pending event deliveries; the
// DB closes after via defers.
func shutdown(log *slog.Logger, srv *http.Server, runner *jobs.Jobs, bus *ext.Bus, uploads *snapshots.Uploads) {
	uploads.Close()
	hctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(hctx); err != nil {
		log.Error("stop http", "err", err)
	}
	jctx, jcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer jcancel()
	if err := runner.Stop(jctx); err != nil {
		log.Error("stop jobs", "err", err)
	}
	bus.Close()
}
