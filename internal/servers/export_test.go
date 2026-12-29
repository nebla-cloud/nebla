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
	"context"
	"database/sql"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/servermove"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/riverqueue/river"
)

// TestISOKey is every server's iso_key in tests, so ISO names are predictable.
const TestISOKey = "testkey"

// NewISOKey is the real key generator.
var NewISOKey = newISOKey

func init() { newISOKey = func() string { return TestISOKey } }

// NewPasswordMailWorker is the worker RegisterPasswordMail adds, for calling Work by hand.
func NewPasswordMailWorker(o PasswordMailOptions) river.Worker[PasswordMailArgs] {
	return newPasswordMailWorker(o)
}

// SetAfterStep installs a hook called after each create step is persisted.
func SetAfterStep(w *CreateServerWorker, f func(step int)) { w.afterStep = f }

const CleanupPending = cleanupPending

// SetCleanupTxHook runs f before cleanup's transaction; an error fails that transaction.
func SetCleanupTxHook(w *CreateServerWorker, f func() error) { w.cleanupTxHook = f }

// SetAfterClonePost installs a hook between the clone request and saving its UPID.
func SetAfterClonePost(w *CreateServerWorker, f func()) { w.afterClonePost = f }

var CloneDescription = cloneDescription

const (
	StepVMID     = stepVMID
	StepResize   = stepResize
	StepClone    = stepClone
	StepISO      = stepISO
	StepSwap     = stepSwap
	StepFirewall = stepFirewall
)

// SetRebuildAfterStep installs a hook called after each rebuild step is persisted.
func SetRebuildAfterStep(w *RebuildServerWorker, f func(step int)) { w.afterStep = f }

var CloudinitDrives = cloudinitDrives

var Missing = missing

var TimedOut = timedOut

const StepDone = stepDone

// SetApplyBeforeLease runs f between loading the server and claiming its firewall lease.
func SetApplyBeforeLease(w *ApplyFirewallsWorker, f func()) { w.beforeLease = f }

// SetApplyBeforeApply runs f just before the firewall is rendered and written.
func SetApplyBeforeApply(w *ApplyFirewallsWorker, f func()) { w.beforeApply = f }

// SetSettleWait replaces the wait before a protected VM's first start until the test ends.
func SetSettleWait(t interface{ Cleanup(func()) }, f func(context.Context, time.Duration) error) {
	old := settleWait
	settleWait = f
	t.Cleanup(func() { settleWait = old })
}

// SetEmptyBeforeMove calls f right before a run starts a server's move, until the test ends.
func SetEmptyBeforeMove(t interface{ Cleanup(func()) }, f func()) {
	old := emptyBeforeMove
	emptyBeforeMove = f
	t.Cleanup(func() { emptyBeforeMove = old })
}

// ApplyFirewallsNow renders server id's firewalls and allow-set onto vmid, as an apply or build does.
func ApplyFirewallsNow(ctx context.Context, o WorkerOptions, pc pve.Client, id int64, node string, vmid int) error {
	_, _, err := o.applyFirewallsNow(ctx, pc, id, node, vmid)
	return err
}

// SetIPChangeBeforeOutcome runs f before the assign wait checks for an unfinished apply.
func SetIPChangeBeforeOutcome(w *IPChangeWorker, f func()) { w.beforeOutcome = f }

// SetRestoreAfterStep installs a hook called after each restore step is persisted.
func SetRestoreAfterStep(w *RestoreServerWorker, f func(step int)) { w.afterStep = f }

// SetMoveAfterStep installs a hook called after each move step is saved.
func SetMoveAfterStep(w *MoveServerWorker, f func(step int)) { w.afterStep = f }

// SetMoveAfterAsked installs a hook between saving that Proxmox will be asked and asking it.
func SetMoveAfterAsked(w *MoveServerWorker, f func()) { w.afterAsked = f }

// SetMoveAfterPost installs a hook between Proxmox's answer and saving its task.
func SetMoveAfterPost(w *MoveServerWorker, f func()) { w.afterPost = f }

// SetMoveAfterISO installs a hook between emptying the CD drive and saving the step.
func SetMoveAfterISO(w *MoveServerWorker, f func()) { w.afterISO = f }

const (
	MoveReserved = moveReserved
	MoveShutdown = moveShutdown
	MoveISOOut   = moveISOOut
	MoveAsked    = moveAsked
	MoveMoved    = moveMoved
	MoveISOIn    = moveISOIn
	MoveStarted  = moveStarted
)

// PlaceISO writes and attaches server id's ISO where its VM is, as the reconciler's repair does.
func PlaceISO(ctx context.Context, o WorkerOptions, pc pve.Client, id int64, source string) error {
	o.defaults()
	m, err := o.Ent.ServerMove.Query().Where(servermove.ServerID(id), servermove.Source(source)).Only(ctx)
	if err != nil {
		return err
	}
	return o.placeISO(ctx, pc, m)
}

// SetRestoreAfterPost installs a hook between the restore request and saving its UPID.
func SetRestoreAfterPost(w *RestoreServerWorker, f func()) { w.afterPost = f }

// SetRestoreAfterUpid installs a hook between saving the restore's UPID and awaiting it.
func SetRestoreAfterUpid(w *RestoreServerWorker, f func()) { w.afterUpid = f }

// RestoreSteps are the restore job's steps in order.
var RestoreSteps = []int{stepVMID, stepClone, stepConfig, stepResize, stepISO, stepFirewall, stepSwap, stepRetire, stepRestart}

// SyncISO runs one seed ISO sync for server id, as the sync_iso job does.
func SyncISO(ctx context.Context, o WorkerOptions, id int64, bump bool) (bool, error) {
	o.defaults()
	row, err := o.Ent.Server.Get(ctx, id)
	if err != nil {
		return false, err
	}
	pc, err := o.Catalog.ProxmoxFor(ctx, row.LocationID)
	if err != nil {
		return false, err
	}
	return o.syncISO(ctx, pc, row, bump)
}

var WithSegment = withSegment

// SetISOBeforeUpdate runs f between a seed ISO upload and its server update until the test ends.
func SetISOBeforeUpdate(t interface{ Cleanup(func()) }, f func(serverID int64)) {
	isoBeforeUpdate = f
	t.Cleanup(func() { isoBeforeUpdate = nil })
}

// GeneratePassword exposes generatePassword to the external tests.
var GeneratePassword = generatePassword

var (
	EnableAgent = enableAgent
)

// SettleSuccess finishes act as a successful reset.
func (s *Service) SettleSuccess(ctx context.Context, projectID int64, act actions.Action) actions.Action {
	return s.settleSuccess(ctx, projectID, act)
}

func SaveRescue(ctx context.Context, o WorkerOptions, row *ent.Server) error {
	return (&rescueRun{o: o, row: row, j: row.RescueSession}).save(ctx)
}
func RenewISO(ctx context.Context, conn *sql.DB, id int64, until time.Time) error {
	return (&isoLeaseHeld{db: conn, id: id, until: until}).renew(ctx)
}

var (
	OpenMoves  = openMoves
	TakenNodes = takenNodes
	CPUFits    = cpuFits
	CPUMissing = cpuMissing
)

// NodeLoads is what a placement in the location sees, by node; during runs between reading the disks and locking the nodes.
func (s *Service) NodeLoads(ctx context.Context, locationID int64, during func()) (map[string]NodeLoad, error) {
	loc, err := s.o.Catalog.GetLocation(ctx, locationID)
	if err != nil {
		return nil, err
	}
	disks, err := s.readDisks(ctx, loc)
	if err != nil {
		return nil, err
	}
	if during != nil {
		during()
	}
	out := map[string]NodeLoad{}
	err = db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		loads, err := lockNodes(ctx, etx, locationID, disks)
		for _, l := range loads {
			out[l.Name] = l
		}
		return err
	})
	return out, err
}
