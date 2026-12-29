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

package servers

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/image"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/protection"
	"github.com/riverqueue/river"
)

const (
	KindRebuildServer = "rebuild_server"
	rebuildTimeout    = 15 * time.Minute
)

// Rebuild steps after the shared build steps, persisted in servers.rebuild_step.
const (
	// stepSwap makes the new VM the server's; rebuild_* then holds the old one.
	stepSwap = stepFirewall + 1 + iota
	stepRetire
	stepRestart
	stepRebuilt
)

var rebuildProgress = map[int]int{stepVMID: 10, stepClone: 40, stepConfig: 50, stepResize: 55, stepISO: 60, stepFirewall: 65,
	stepSwap: 75, stepRetire: 85, stepRestart: 95}

// RebuildServerArgs is the rebuild_server job; the template was chosen at request time.
type RebuildServerArgs struct {
	ServerID int64 `json:"server_id"`
	ActionID int64 `json:"action_id"`
	// ImageID is 0 for a snapshot whose image is gone.
	ImageID      int64  `json:"image_id"`
	SnapshotID   int64  `json:"snapshot_id,omitempty"`
	OSFlavor     string `json:"os_flavor,omitempty"`
	OSVersion    string `json:"os_version,omitempty"`
	TemplateVMID int    `json:"template_vmid"`
	// StartAfter is whether the server was running when the rebuild was requested.
	StartAfter bool `json:"start_after"`
	// InstanceGeneration pins the cloud-init instance-id generation; 0 uses the new ISO generation.
	InstanceGeneration int `json:"instance_generation,omitempty"`
	// KeepFingerprint is the network fingerprint InstanceGeneration was chosen for; a change before the ISO is written drops the pin.
	KeepFingerprint string `json:"keep_fingerprint,omitempty"`
	// DiskUnbooted is whether the new disk has yet to boot under the pinned instance; jobs older than the field count as booted.
	DiskUnbooted bool `json:"disk_unbooted,omitempty"`
	// DropApp forgets the server's app: the new disk comes without it.
	DropApp bool `json:"drop_app,omitempty"`
	// App is installed on the new disk.
	App *apps.App `json:"app,omitempty"`
}

func (RebuildServerArgs) Kind() string                 { return KindRebuildServer }
func (RebuildServerArgs) InsertOpts() river.InsertOpts { return insertOpts() }

// RebuildSource is what a rebuild installs: exactly one of an image or a snapshot, by id or name.
type RebuildSource struct {
	Image, Snapshot string
	// EmailUserID is who gets a new root password by email; 0 returns it instead.
	EmailUserID int64
	// DropApp rebuilds without the server's app.
	DropApp bool
}

// Rebuilt is what a rebuild request made.
type Rebuilt struct {
	Action      actions.Action
	Password    RootPassword
	AppPassword AppPassword
}

func errAppImage(app, image string) error {
	return apierr.New(http.StatusUnprocessableEntity, "app_not_supported",
		app+" can't be installed on image "+image+". Pick another image, or rebuild without the app.")
}

// Rebuild is RebuildWithApp without the app password.
func (s *Service) Rebuild(ctx context.Context, projectID, id int64, src RebuildSource) (actions.Action, RootPassword, error) {
	r, err := s.RebuildWithApp(ctx, projectID, id, src)
	return r.Action, r.Password, err
}

// RebuildWithApp queues a reinstall from an image or snapshot onto a new VM with the same name, MAC and IPs, any new root
// password, and the server's app with a new password.
func (s *Service) RebuildWithApp(ctx context.Context, projectID, id int64, src RebuildSource) (Rebuilt, error) {
	if (src.Image == "") == (src.Snapshot == "") {
		return Rebuilt{}, invalid("give either image or snapshot")
	}
	var img catalog.Image
	if src.Image != "" {
		var err error
		if img, err = s.o.Catalog.ImageByRef(ctx, src.Image); err != nil {
			return Rebuilt{}, err
		}
	}
	var pw madePassword
	var appPw AppPassword
	act, err := s.queueAfter(ctx, projectID, id, KindRebuildServer, protectedCheck(ctx, projectID, id, func(r *ent.Server) error {
		if r.RebuildProtected {
			return protection.ErrRebuild
		}
		return nil
	}), func(etx *ent.Client, row *ent.Server) (func(int64) river.JobArgs, error) {
		switch {
		case row.Status == StatusMissing:
			return nil, ErrMissing
		case row.Vmid == nil || (row.Status != StatusRunning && row.Status != StatusOff):
			return nil, errNotReady
		}
		args := RebuildServerArgs{ServerID: id, StartAfter: row.Status == StatusRunning, DiskUnbooted: true}
		upd := etx.Server.UpdateOneID(id).SetStatus(StatusRebuilding).SetRebuildStep(0)
		if src.Snapshot == "" {
			tmpls, err := s.o.Catalog.TemplatesFor(ctx, img.ID, row.LocationID)
			if err != nil {
				return nil, err
			}
			for _, t := range tmpls {
				if t.Node == row.Node || (t.Node == "" && args.TemplateVMID == 0) {
					args.TemplateVMID = t.VMID
				}
			}
			if args.TemplateVMID == 0 {
				return nil, invalid("image %s is not available on this server's node", img.Name)
			}
			args.ImageID, args.OSFlavor, args.OSVersion = img.ID, img.OSFlavor, img.OSVersion
			args.DropApp = src.DropApp
			if row.App != nil && !src.DropApp {
				if args.App, err = s.currentApp(ctx, row.App); err != nil {
					return nil, err
				}
				if !args.App.Supports(img.OSFlavor, img.OSVersion) {
					return nil, errAppImage(args.App.Name, img.Name)
				}
				var sealed []byte
				if appPw, sealed, err = s.makeAppPassword(args.App); err != nil {
					return nil, err
				}
				if sealed != nil {
					upd.SetRebuildAppSecret(sealed)
				}
			}
		} else {
			snap, err := lockSnapshot(ctx, etx, row.ProjectID, src.Snapshot)
			if err != nil {
				return nil, err
			}
			switch {
			case snap.LocationID != row.LocationID:
				loc, err := s.snapshotLocation(ctx, snap)
				if err != nil {
					return nil, err
				}
				return nil, invalid("This snapshot is in location %s", loc.Name)
			case snap.Node != "" && snap.Node != row.Node:
				return nil, errSnapshotMismatch
			case row.DiskGB < snap.SizeGB:
				return nil, errSnapshotTooLarge(snap.SizeGB)
			}
			args.TemplateVMID, args.OSFlavor, args.OSVersion, args.SnapshotID = *snap.Vmid, snap.OsFlavor, snap.OsVersion, snap.ID
			if snap.ImageID != nil {
				args.ImageID = *snap.ImageID
			}
			if snap.ServerID != nil && *snap.ServerID == id && snap.InstanceGeneration > 0 {
				fp, err := NetworkFingerprint(ctx, etx, row)
				if err != nil {
					return nil, err
				}
				if fp == snap.NetworkFingerprint {
					args.InstanceGeneration, args.KeepFingerprint, args.DiskUnbooted = snap.InstanceGeneration, fp, !snap.PasswordBooted
				}
			}
			// Only a snapshot of this server, taken after its first start, holds its app.
			args.DropApp = src.DropApp || snap.ServerID == nil || *snap.ServerID != id || !snap.PasswordBooted
			upd.SetRebuildSnapshotID(snap.ID)
		}
		// A disk already booted under the kept instance has its own password, and won't run cloud-init again.
		if RebuildSetsPassword(row) && args.DiskUnbooted {
			var err error
			if pw, err = s.makePassword(src.EmailUserID); err != nil {
				return nil, err
			}
		}
		hash := pw.hash
		if src.Snapshot != "" {
			hash = copiedHash(row, hash)
		}
		if err := upd.SetRebuildPasswordHash(hash).Exec(ctx); err != nil {
			return nil, err
		}
		if err := dropQueuedBackups(ctx, etx, id); err != nil {
			return nil, err
		}
		return func(actionID int64) river.JobArgs {
			args.ActionID = actionID
			return args
		}, nil
	}, func(etx *ent.Client, actionID int64) error { return pw.storeMail(ctx, etx, id, actionID) })
	if err != nil {
		return Rebuilt{}, err
	}
	return Rebuilt{Action: act, Password: pw.RootPassword, AppPassword: appPw}, nil
}

// RebuildServerWorker builds the new VM beside the old one, swaps them, then retires the old one.
type RebuildServerWorker struct {
	river.WorkerDefaults[RebuildServerArgs]
	o         WorkerOptions
	afterStep func(step int)
}

func NewRebuildServerWorker(o WorkerOptions) *RebuildServerWorker {
	o.defaults()
	return &RebuildServerWorker{o: o}
}

func (*RebuildServerWorker) Timeout(*river.Job[RebuildServerArgs]) time.Duration {
	return rebuildTimeout
}

// rebuildRun builds a new VM beside the server's and swaps it in; rebuild and restore differ in source and bookkeeping.
type rebuildRun struct {
	o          *WorkerOptions
	afterStep  func(int)
	afterPost  func()
	afterUpid  func()
	name       string
	actionID   int64
	startAfter bool
	instGen    int
	// keepFP is the network fingerprint instGen was pinned for.
	keepFP string
	// booted is password_booted after the swap.
	booted bool
	// image is the rebuild's new image; nil keeps the server's.
	image *rebuildImage
	// archive, when set, restores this backup instead of cloning the image's template.
	archive string
	// finishTx runs in finish's transaction, afterFinish once it commits; onFail runs in cleanup before the action fails.
	finishTx    func(context.Context, *ent.Client) error
	afterFinish func(context.Context)
	onFail      func(context.Context) error
	row         *ent.Server
	b           *builder
}

type rebuildImage struct {
	id, snapshotID      int64
	tmpl                int
	osFlavor, osVersion string
	dropApp             bool
	app                 *apps.App
}

func (w *RebuildServerWorker) Work(ctx context.Context, job *river.Job[RebuildServerArgs]) error {
	act, row, ret, stop := w.o.begin(ctx, job.Args.ActionID, job.Args.ServerID)
	if stop {
		return ret
	}
	a := job.Args
	r := &rebuildRun{o: &w.o, afterStep: w.afterStep, name: "rebuild", actionID: a.ActionID, startAfter: a.StartAfter,
		instGen: a.InstanceGeneration, image: &rebuildImage{id: a.ImageID, snapshotID: a.SnapshotID, tmpl: a.TemplateVMID, osFlavor: a.OSFlavor, osVersion: a.OSVersion, dropApp: a.DropApp, app: a.App},
		keepFP: a.KeepFingerprint, booted: !a.DiskUnbooted, row: row}
	return contract{job: job.JobRow, name: "rebuild", finished: act.Finished != nil, log: actionLog(w.o.Logger, act, row.ID),
		run: r.run, fail: r.cleanup}.work(ctx)
}

func (r *rebuildRun) load(ctx context.Context) error {
	loc, pc, assign, err := r.o.loadTarget(ctx, r.row)
	if err != nil {
		return err
	}
	tmpl := r.row.TemplateVmid
	if r.image != nil {
		tmpl = r.image.tmpl
	}
	r.b = &builder{pc: pc, loc: loc, assign: assign, row: r.row, tmpl: tmpl, archive: r.archive, isoGen: r.row.IsoGeneration + 1, nextGen: true,
		instGen: cmp.Or(r.instGen, r.row.IsoGeneration+1), pinInst: r.instGen, keepFP: r.keepFP, booted: r.booted,
		st:   buildState{Vmid: r.row.RebuildVmid, Upid: r.row.RebuildCloneUpid, Nonce: r.row.RebuildCloneNonce, Step: r.row.RebuildStep},
		save: r.save, poll: r.o.PollInterval, o: r.o, afterClonePost: r.afterPost, afterUpidSave: r.afterUpid,
		staleNet: r.staleNet()}
	switch {
	case r.image != nil && r.image.snapshotID == 0 && !r.image.dropApp:
		r.b.app, r.b.appSecret = r.image.app, r.row.RebuildAppSecret
	case r.image == nil && !r.booted:
		r.b.app, r.b.appSecret = r.row.App, r.row.AppSecret
	}
	return nil
}

// staleNet reports a restore that keeps the backup's or snapshot's instance-id on a disk whose cloud-init may lack the network
// refresh opt-in; a fresh instance-id, or a clone, runs cloud-init anew with the opt-in. A kept instance-id relies
// on two things. First, the net_refresh invariant: net_refresh true means the current instance first booted with
// the opt-in, so only net_refresh on that same instance proves the disk's instance had it. Second, the backup's
// network fingerprint matching what the guest applied: a backup or snapshot taken with an instance bump pending
// records no fingerprint, so its restore never keeps the instance-id.
func (r *rebuildRun) staleNet() bool {
	if r.instGen == 0 {
		return false
	}
	return !r.row.NetRefresh || InstanceGeneration(r.row) != r.instGen
}

// save writes the build state to the rebuild columns.
func (r *rebuildRun) save(ctx context.Context, st buildState) error {
	u := r.o.Ent.Server.UpdateOneID(r.row.ID).SetRebuildStep(st.Step)
	setSlot(u.SetRebuildVmid, u.ClearRebuildVmid, st.Vmid)
	setSlot(u.SetRebuildCloneUpid, u.ClearRebuildCloneUpid, st.Upid)
	setSlot(u.SetRebuildCloneNonce, u.ClearRebuildCloneNonce, st.Nonce)
	row, err := u.Save(ctx)
	if err != nil {
		return err
	}
	r.row, r.b.row = row, row
	return nil
}

// zeroNil maps 0 to nil, so a nillable setter clears the column.
func zeroNil(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

// setSlot sets a nillable column from v, clearing it when v is nil.
func setSlot[T any](set func(T) *ent.ServerUpdateOne, clear func() *ent.ServerUpdateOne, v *T) {
	if v == nil {
		clear()
		return
	}
	set(*v)
}

func (r *rebuildRun) run(ctx context.Context) error {
	if err := r.load(ctx); err != nil {
		return err
	}
	if r.b.st.Step == 0 && r.b.st.Vmid != nil {
		// A VM left behind by an earlier failed rebuild.
		if err := destroyOrForget(ctx, r.b.pc, r.row.ID, *r.b.st.Vmid, r.b.st.proof()); err != nil {
			return &stepError{"remove leftover vm", err}
		}
		if err := r.b.update(ctx, func(s *buildState) { *s = buildState{} }); err != nil {
			return err
		}
	}
	if r.keepFP != "" && r.b.st.Step >= stepISO && r.b.st.Step < stepSwap {
		// The ISO's instance-id may have been decided differently by an earlier attempt; write it again.
		if err := r.b.update(ctx, func(s *buildState) { s.Step = stepResize }); err != nil {
			return err
		}
	}
	steps := append(r.b.steps(),
		step{stepSwap, "switch to new vm", r.swap},
		step{stepRetire, "remove old vm", r.retire},
		step{stepRestart, "start vm", r.restart},
		step{stepRebuilt, "finish", r.finish})
	progress := func(ctx context.Context, n int) error {
		if p, ok := rebuildProgress[n]; ok {
			return actions.Progress(ctx, r.o.Ent, r.actionID, p)
		}
		return nil
	}
	return runSteps(ctx, func() int { return r.b.st.Step }, steps, progress, r.afterStep)
}

// swap makes the new VM the server's in one UPDATE and keeps the old one in rebuild_* to retire.
func (r *rebuildRun) swap(ctx context.Context) error {
	if err := r.b.firewallCurrent(ctx, r.b.vmid()); err != nil {
		return err
	}
	// The new VM must stay stopped until retire has unplugged the old one.
	if err := r.plugNewVM(ctx); err != nil {
		return &stepError{"attach volumes to new vm", err}
	}
	old := buildState{Vmid: r.row.Vmid, Upid: r.row.CloneUpid, Nonce: r.row.CloneNonce, Step: stepSwap}
	nu := r.b.st
	// With a new instance-id, a disk whose login is cleared at first boot has that boot ahead of it.
	booted := r.booted && (r.b.pinInst != 0 || r.row.RebuildPasswordHash != clearLogin)
	var row *ent.Server
	err := db.WithTx(ctx, r.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		u := etx.Server.UpdateOneID(r.row.ID).ClearRebuildSnapshotID()
		if r.image != nil {
			imageID, err := liveImage(ctx, etx, r.image.id)
			if err != nil {
				return err
			}
			u.SetOsFlavor(r.image.osFlavor).SetOsVersion(r.image.osVersion).SetTemplateVmid(r.image.tmpl)
			setSlot(u.SetImageID, u.ClearImageID, zeroNil(imageID))
			setSlot(u.SetSnapshotID, u.ClearSnapshotID, zeroNil(r.image.snapshotID))
			if r.image.app != nil {
				u.SetApp(r.image.app)
			}
		}
		u.SetIsoGeneration(r.b.isoGen).SetInstanceGeneration(r.b.instGen).SetIsoVolid(r.b.volid()).SetCreateStep(stepDone).SetRebuildStep(stepSwap).
			SetNetRefresh(!r.b.staleNet).SetInstanceBumpPending(false).SetIsoNetHash(r.b.netHash).
			SetRootPasswordHash(r.row.RebuildPasswordHash).SetRebuildPasswordHash("").SetPasswordBooted(booted)
		switch {
		case r.image != nil && len(r.row.RebuildAppSecret) > 0:
			u.SetAppSecret(r.row.RebuildAppSecret)
		case r.image != nil || booted:
			u.ClearAppSecret()
		}
		u.ClearRebuildAppSecret()
		// A restored disk that never booted can't get an app whose password is gone.
		if r.image != nil && r.image.dropApp || r.image == nil && !r.booted && !appInstalls(r.row.App, r.row.AppSecret) {
			u.ClearApp()
		}
		setSlot(u.SetVmid, u.ClearVmid, nu.Vmid)
		setSlot(u.SetCloneUpid, u.ClearCloneUpid, nu.Upid)
		setSlot(u.SetCloneNonce, u.ClearCloneNonce, nu.Nonce)
		setSlot(u.SetRebuildVmid, u.ClearRebuildVmid, old.Vmid)
		setSlot(u.SetRebuildCloneUpid, u.ClearRebuildCloneUpid, old.Upid)
		setSlot(u.SetRebuildCloneNonce, u.ClearRebuildCloneNonce, old.Nonce)
		var err error
		if row, err = u.Save(ctx); err != nil {
			return err
		}
		// A restore of a disk that never booted keeps the password.
		if kept := r.row.RootPasswordHash; kept == "" || kept != row.RootPasswordHash {
			if err := dropStalePasswordMail(ctx, etx, row.ID, r.actionID); err != nil {
				return err
			}
		}
		return r.b.raiseApplied(ctx, tx)
	})
	if err != nil {
		return err
	}
	r.row, r.b.row, r.b.st = row, row, old
	return nil
}

// liveImage is id while that image exists, share-locked until tx ends, else 0.
func liveImage(ctx context.Context, etx *ent.Client, id int64) (int64, error) {
	if id == 0 {
		return 0, nil
	}
	ids, err := etx.Image.Query().Where(image.ID(id)).ForShare().IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	return id, nil
}

func (r *rebuildRun) retire(ctx context.Context) error {
	if err := r.unplugOldVM(ctx); err != nil {
		return &stepError{"detach volumes from old vm", err}
	}
	if r.b.st.Vmid != nil {
		if err := destroyOrForget(ctx, r.b.pc, r.row.ID, *r.b.st.Vmid, CloneProof{}); err != nil {
			return err
		}
	}
	if gen := r.row.IsoGeneration - 1; gen >= 1 {
		if err := deleteISO(ctx, r.b.pc, r.row.Node, r.b.loc.ISOStorage, isoVolid(r.b.loc.ISOStorage, r.row, gen)); err != nil {
			return err
		}
	}
	return r.b.update(ctx, func(s *buildState) { *s = buildState{Step: stepRetire} })
}

func (r *rebuildRun) restart(ctx context.Context) error {
	if err := r.b.protect(ctx, *r.row.Vmid); err != nil {
		return err
	}
	if r.startAfter {
		if err := r.o.startVM(ctx, r.b.pc, r.row.ID, *r.row.Vmid); err != nil {
			return err
		}
	}
	return r.b.done(ctx, stepRestart)
}

func (r *rebuildRun) finish(ctx context.Context) error {
	status := StatusOff
	if r.startAfter {
		status = StatusRunning
	}
	err := db.WithTx(ctx, r.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		if err := etx.Server.UpdateOneID(r.row.ID).SetStatus(server.Status(status)).SetRebuildStep(0).Exec(ctx); err != nil {
			return err
		}
		if err := markAttached(ctx, etx, r.row.ID); err != nil {
			return err
		}
		if err := r.b.raiseApplied(ctx, tx); err != nil {
			return err
		}
		// Network changes made after the ISO step reach the ISO through this sync.
		if err := queueISOSyncTx(ctx, tx, r.o.jobs(), r.row.ID); err != nil {
			return err
		}
		if err := queuePasswordMailTx(ctx, tx, etx, r.o.jobs(), r.actionID); err != nil {
			return err
		}
		if r.finishTx != nil {
			if err := r.finishTx(ctx, etx); err != nil {
				return err
			}
		}
		return actions.Succeed(ctx, etx, r.actionID)
	})
	if err == nil && r.afterFinish != nil {
		r.afterFinish(ctx)
	}
	return err
}

// cleanup removes whichever VM rebuild_* holds: the new one before the swap, the old one after.
func (r *rebuildRun) cleanup(ctx context.Context, f failure) error {
	log := r.o.Logger.With("server_id", r.row.ID, "action_id", r.actionID)
	log.Warn(r.name+" server failed", "err", f.detail, "code", f.code)
	cur, err := r.o.Ent.Server.Get(ctx, r.row.ID)
	if err != nil {
		return err
	}
	r.row = cur
	if r.b == nil {
		if err := r.load(ctx); err != nil && retryable(err) {
			return err
		}
	}
	gone := cur.RebuildVmid == nil
	if !gone && r.b != nil {
		err := destroyOrForget(ctx, r.b.pc, cur.ID, *cur.RebuildVmid, CloneProof{UPID: cur.RebuildCloneUpid, Nonce: cur.RebuildCloneNonce})
		if gone = err == nil; !gone {
			log.Error(r.name+" cleanup: destroy vm", "vmid", *cur.RebuildVmid, "err", err)
		}
	}
	swapped := cur.RebuildStep >= stepSwap
	if !swapped && r.b != nil {
		gen := cur.IsoGeneration + 1
		if err := deleteISO(ctx, r.b.pc, cur.Node, r.b.loc.ISOStorage, isoVolid(r.b.loc.ISOStorage, cur, gen)); err != nil {
			log.Error(r.name+" cleanup: delete iso", "err", err)
		}
	}
	switch {
	case !gone && swapped:
		f.detail += fmt.Sprintf("; old VM %d could not be removed", *cur.RebuildVmid)
	case !gone:
		f.detail += fmt.Sprintf("; cleanup incomplete: VM %d could not be removed", *cur.RebuildVmid)
	}
	fallback := StatusOff
	if r.startAfter {
		fallback = StatusRunning
	}
	st, seen := fallback, false
	if r.b != nil {
		st, seen = realStatus(ctx, r.b.pc, cur.ID, cur.Vmid, fallback)
	}
	u := r.o.Ent.Server.UpdateOneID(cur.ID).SetStatus(server.Status(st)).SetRebuildStep(0).ClearRebuildSnapshotID().SetRebuildPasswordHash("").ClearRebuildAppSecret()
	if seen && st == StatusRunning {
		// A start can fail after the VM came up.
		MarkBooted(u)
	}
	if gone {
		u.ClearRebuildVmid().ClearRebuildCloneUpid().ClearRebuildCloneNonce()
	}
	if err := u.Exec(ctx); err != nil {
		return err
	}
	// Syncs waited for the rebuild or restore; the kept VM's ISO may be behind.
	if err := QueueISOSync(ctx, r.o.SQL, r.o.jobs(), cur.ID); err != nil {
		log.Warn(r.name+" cleanup: queue iso sync", "err", err)
	}
	if r.onFail != nil {
		if err := r.onFail(ctx); err != nil {
			return err
		}
	}
	if err := DropPasswordMail(ctx, r.o.Ent, r.actionID); err != nil {
		return err
	}
	return failAction(ctx, r.o.Ent, r.actionID, f)
}
