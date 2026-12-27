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
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/backup"
	"github.com/nebla-cloud/nebla/internal/ent/imagetemplate"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/ent/volume"
	"github.com/nebla-cloud/nebla/internal/firewalls"
	"github.com/nebla-cloud/nebla/internal/pve"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/nebla-cloud/nebla/internal/serverlock"
	"github.com/nebla-cloud/nebla/internal/volumes/vref"
)

// MoveHow is what a move means for the server.
type MoveHow string

const (
	MoveLive    MoveHow = "live"
	MoveOff     MoveHow = "off"
	MoveRestart MoveHow = "restart"
	MoveBlocked MoveHow = "blocked"
)

// MoveCheck is how one server can move, on Nebla's own choice of target.
type MoveCheck struct {
	How MoveHow
	// Reason is why it is blocked, or why Nebla chooses no node; for admins only.
	Reason string
	// RestartReason is why it has to restart; "" unless How is restart. For admins only.
	RestartReason string
	// Passes is set when Reason goes away by itself.
	Passes bool
	// Firewall is set when a live move is possible and a firewall blocks something, so the admin has to choose.
	Firewall bool
	// Pause is "short" with a shared disk and "seconds" with a local one; "" unless live.
	Pause string
	// Node is Nebla's choice; "" when blocked.
	Node    string
	Targets []MoveTarget
	// Notes say what won't follow the server; for admins only.
	Notes []string
}

// MoveTarget is one other node of the location.
type MoveTarget struct {
	Name string
	OK   bool
	// NeedsOverride is set when only an admin's own pick may use the node.
	NeedsOverride bool
	// How is blocked when the node can't be used at all.
	How MoveHow
	// Reason is why the node can't be used or needs override.
	Reason string
	// RestartReason is as MoveCheck's, for a move to this node.
	RestartReason string
	// Pause and Notes are as MoveCheck's, for a move to this node.
	Pause string
	Notes []string
}

const (
	moveNoRight    = "The location's token needs VM.Migrate"
	moveBusy       = "Another action is running"
	moveMissing    = "Its VM is missing"
	moveUnfinished = "It was never finished"
	moveRescue     = "It is in rescue mode"
	moveHA         = "Proxmox HA manages it"
	moveSnapshot   = "It has a Proxmox snapshot and a local disk"
	moveTPM        = "It has a TPM on this node's own storage"
	moveLocked     = "Proxmox has locked its VM: "
	moveNoRoom     = "No node has room"
	moveGroupFull  = "Every node with room already has a server from its placement group"
	moveNoOther    = "This location has no other node"

	targetUnchecked = "couldn't be checked"
	targetNoStorage = "no storage "
	targetNoBridge  = "no bridge "
	targetLacksCPU  = "its CPU lacks "
)

// movePasses reports whether a reason not to move a server goes away by itself.
func movePasses(why string) bool { return why == moveBusy || strings.HasPrefix(why, moveLocked) }

// targetReasons are the placement rejects as the move preview words them; the others are used as they are.
var targetReasons = map[string]string{
	"disabled":     "switched off for new servers",
	"offline":      "not online",
	"memory limit": "over its memory limit",
}

// moveSite is what moves need to know about a location's nodes. One read serves any number of its servers.
type moveSite struct {
	loc   catalog.Location
	pc    pve.Client
	disks diskRoom
	// nodes has every node that was online.
	nodes map[string]siteNode
	// planned are the nodes that a preview of several moves has given to each placement group.
	planned map[int64][]string
}

type siteNode struct {
	storages []pve.Storage
	bridges  []string
	// err is why the storages or bridges are unknown. An unknown CPU rules out a live move, and any move of a VM whose cpu
	// setting names features.
	err    error
	cpu    pve.CPU
	cpuErr error
}

// storage finds an active storage of the node.
func (n siteNode) storage(id string) (pve.Storage, bool) {
	i := slices.IndexFunc(n.storages, func(st pve.Storage) bool { return st.ID == id && st.Active })
	if i < 0 {
		return pve.Storage{}, false
	}
	return n.storages[i], true
}

// readMoveSite asks every online node of loc, disabled ones too, for its storages, bridges and CPU.
func (s *Service) readMoveSite(ctx context.Context, loc catalog.Location) (*moveSite, error) {
	site := &moveSite{loc: loc, nodes: map[string]siteNode{}}
	var err error
	if site.disks, err = s.startDiskRoom(ctx, loc); err != nil {
		return nil, err
	}
	if site.pc, err = s.o.Catalog.ProxmoxFor(ctx, loc.ID); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, diskReadTimeout)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range loc.Nodes {
		if n.Status != "online" {
			continue
		}
		wg.Go(func() {
			var got siteNode
			var bridgeErr error
			var reads sync.WaitGroup
			reads.Go(func() { got.storages, got.err = site.pc.Storages(ctx, n.Name) })
			reads.Go(func() { got.bridges, bridgeErr = site.pc.Bridges(ctx, n.Name) })
			reads.Go(func() { got.cpu, got.cpuErr = site.pc.NodeCPU(ctx, n.Name) })
			reads.Wait()
			got.err = cmp.Or(got.err, bridgeErr)
			if got.cpuErr == nil && !cpuKnown(got.cpu) {
				got.cpuErr = errors.New("incomplete CPU details")
			}
			if got.err != nil || got.cpuErr != nil {
				s.o.Logger.WarnContext(ctx, "move: node not fully checked", "location_id", loc.ID, "node", n.Name, "err", got.err, "cpu_err", got.cpuErr)
			}
			mu.Lock()
			defer mu.Unlock()
			site.nodes[n.Name] = got
			site.disks.add(n.Name, got.storages)
		})
	}
	wg.Wait()
	return site, nil
}

// moveVM is what Proxmox says about one server's VM. When it is missing, off its node or not allowed, the rest is empty.
type moveVM struct {
	vmid int
	// node is where the VM really is.
	node                      string
	missing, offline, noRight bool
	running, ha, snapshots    bool
	lock, cpu                 string
	// nextCPU is the cpu setting of the next start, when a change is pending.
	nextCPU string
	bridges []string
	disks   []vmDisk
	// devices are the config keys that use hardware of the node.
	devices []string
}

type vmDisk struct {
	key, volid string
	// storage is "" for a physical disk.
	storage      string
	shared, boot bool
	// firmware is the VM's own EFI disk or TPM state.
	firmware bool
	size     int64 // bytes; 0 when unknown
}

// moveUnreadable is the API error for a failed readMoveVM. Only admins get it, so it names the cause.
func moveUnreadable(err error) error {
	return apierr.New(http.StatusServiceUnavailable, "pve_unreachable", "Proxmox couldn't be read: "+err.Error())
}

// readMoveVM reads row's VM; an error is from Proxmox and means nothing can be said about it right now.
func (s *Service) readMoveVM(ctx context.Context, site *moveSite, row *ent.Server) (_ *moveVM, err error) {
	at := ""
	defer func() {
		if err != nil && at != "" {
			err = fmt.Errorf("read its VM on %s: %w", at, err)
		}
	}()
	if row.Vmid == nil {
		return &moveVM{}, nil
	}
	vm := &moveVM{vmid: *row.Vmid}
	v, err := OwnedVM(ctx, site.pc, row.ID, vm.vmid)
	if errors.Is(err, ErrMissing) {
		// An offline node's VMs may not be listed.
		here, ok := site.nodes[row.Node]
		if ok && here.err != nil {
			return nil, fmt.Errorf("read node %s: %w", row.Node, here.err)
		}
		vm.node, vm.offline, vm.missing = row.Node, !ok, ok
		return vm, nil
	}
	if err != nil {
		return nil, err
	}
	vm.node = v.Node
	here, ok := site.nodes[v.Node]
	if v.Status == "unknown" || !ok {
		vm.offline = true
		return vm, nil
	}
	if here.err != nil {
		return nil, fmt.Errorf("read node %s: %w", v.Node, here.err)
	}
	at = v.Node
	power, ha, err := site.pc.PowerAndHA(ctx, v.Node, vm.vmid)
	if err != nil {
		return nil, err
	}
	vm.running, vm.ha = power == "running", ha
	if vm.running {
		// It may only run for a backup.
		if power, err = site.pc.PowerState(ctx, v.Node, vm.vmid); err != nil {
			return nil, err
		}
		vm.running = power == "running"
	}
	cur, err := site.pc.CurrentConfig(ctx, v.Node, vm.vmid)
	if err != nil {
		return nil, err
	}
	// Pending changes move along and apply at the next start.
	next, err := site.pc.Config(ctx, v.Node, vm.vmid)
	if err != nil {
		return nil, err
	}
	vm.lock, vm.cpu, vm.nextCPU = cur["lock"], cur["cpu"], next["cpu"]
	vm.addConfig(cur, here)
	vm.addConfig(next, here)
	snaps, err := site.pc.VMSnapshots(ctx, v.Node, vm.vmid)
	if err != nil {
		return nil, err
	}
	vm.snapshots = len(snaps) > 0
	// The devices don't depend on the target. What it says about targets is not used: it refuses ones whose missing
	// storage a move replaces, and allows ones a local ISO or volume can't reach.
	for _, n := range site.loc.Nodes {
		if _, ok := site.nodes[n.Name]; !ok || n.Name == v.Node {
			continue
		}
		pre, err := site.pc.MigrateCheck(ctx, v.Node, vm.vmid, n.Name)
		var refused *pve.Error
		if errors.As(err, &refused) && refused.Status == http.StatusForbidden {
			vm.noRight = true
			return vm, nil
		}
		if err != nil {
			return nil, err
		}
		vm.devices = append(vm.devices, pre.LocalResources...)
		break
	}
	slices.Sort(vm.devices)
	vm.devices = slices.Compact(vm.devices)
	return vm, nil
}

var (
	diskKeyRE   = regexp.MustCompile(`^(scsi|virtio|sata|ide|efidisk|tpmstate|unused)\d+$`)
	netKeyRE    = regexp.MustCompile(`^net\d+$`)
	deviceKeyRE = regexp.MustCompile(`^(hostpci|usb|serial|parallel)\d+$`)
)

// addConfig collects the disks, bridges and devices of cfg.
func (vm *moveVM) addConfig(cfg map[string]string, here siteNode) {
	bootKey := catalog.BootDisk(cfg)
	for k, val := range cfg {
		switch {
		case netKeyRE.MatchString(k):
			if b := bridgeOf(val); b != "" && !slices.Contains(vm.bridges, b) {
				vm.bridges = append(vm.bridges, b)
			}
		case deviceKeyRE.MatchString(k):
			if usesDevice(k, val) {
				vm.devices = append(vm.devices, k)
			}
		case diskKeyRE.MatchString(k):
			volid := firstOption(val, "file")
			switch volid {
			case "", "none":
				continue
			case "cdrom":
				vm.devices = append(vm.devices, k)
				continue
			}
			d := vmDisk{key: k, volid: volid}
			if sid, _, ok := strings.Cut(volid, ":"); ok && !strings.HasPrefix(volid, "/") {
				d.storage, d.boot, d.firmware = sid, k == bootKey, (k == efiKey || k == tpmKey) && ownVolume(volid, vm.vmid)
				d.shared = slices.ContainsFunc(here.storages, func(st pve.Storage) bool { return st.ID == sid && st.Shared })
			}
			d.size, _ = DiskBytes(val)
			if i := slices.IndexFunc(vm.disks, func(o vmDisk) bool { return o.key == k && o.volid == volid }); i >= 0 {
				vm.disks[i].size = max(vm.disks[i].size, d.size)
				continue
			}
			vm.disks = append(vm.disks, d)
		}
	}
	slices.Sort(vm.bridges)
	slices.SortFunc(vm.disks, func(a, b vmDisk) int { return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.volid, b.volid)) })
}

const (
	efiKey = "efidisk0"
	tpmKey = "tpmstate0"
)

// ownVolume reports whether volid is named after vmid, on block or file storage.
func ownVolume(volid string, vmid int) bool {
	_, name, _ := strings.Cut(volid, ":")
	return strings.HasPrefix(path.Base(name), fmt.Sprintf("vm-%d-", vmid))
}

// firstOption is a config value's default option, which may be spelled out as key=.
func firstOption(val, key string) string {
	for _, p := range strings.Split(val, ",") {
		if k, v, ok := strings.Cut(p, "="); !ok {
			return p
		} else if k == key {
			return v
		}
	}
	return ""
}

// usesDevice reports whether a hostpci, usb, serial or parallel key takes hardware of the node.
func usesDevice(key, val string) bool {
	switch {
	case strings.HasPrefix(key, "hostpci"):
		return true
	case strings.HasPrefix(key, "usb"):
		return firstOption(val, "host") != "spice"
	}
	return strings.HasPrefix(val, "/dev/")
}

// bootDisk is the VM's boot disk; ok is false when it has none.
func (vm *moveVM) bootDisk() (vmDisk, bool) {
	i := slices.IndexFunc(vm.disks, func(d vmDisk) bool { return d.boot })
	if i < 0 {
		return vmDisk{}, false
	}
	return vm.disks[i], true
}

// newStorage is where the local boot, EFI and TPM disks go on node; "" when there are none and nothing is copied.
func (site *moveSite) newStorage(vm *moveVM, node string) string {
	if !slices.ContainsFunc(vm.disks, func(d vmDisk) bool { return !d.shared && (d.boot || d.firmware) }) {
		return ""
	}
	return site.disks.storage[node]
}

// diskGB is the room the boot disk needs on a target; 0 when it stays. The EFI and TPM disks are too small to count.
func (vm *moveVM) diskGB(row *ent.Server) int {
	boot, ok := vm.bootDisk()
	if !ok || boot.shared {
		return 0
	}
	return max(row.DiskGB, int((boot.size+1<<30-1)>>30))
}

// request is what placing row on another node takes. The caller holds the node locks.
func (site *moveSite) request(ctx context.Context, tx *ent.Client, vm *moveVM, row *ent.Server) (PlaceRequest, error) {
	req := PlaceRequest{Strategy: site.loc.PlacementStrategy, MemoryMB: row.MemoryMB, DiskGB: vm.diskGB(row), Exclude: vm.node, NoClone: true}
	if row.PlacementGroupID == nil {
		return req, nil
	}
	var err error
	if req.Taken, err = takenNodes(ctx, tx, *row.PlacementGroupID, site.loc.ID); err != nil {
		return req, err
	}
	for _, n := range site.planned[*row.PlacementGroupID] {
		req.Taken[n] = true
	}
	return req, nil
}

// target judges one node.
func (site *moveSite) target(vm *moveVM, n NodeLoad, req PlaceRequest) (out MoveTarget) {
	out = MoveTarget{Name: n.Name, How: MoveBlocked}
	defer func() {
		if out.How != MoveLive {
			return
		}
		out.Pause = "short"
		if site.newStorage(vm, n.Name) != "" {
			out.Pause = "seconds"
		}
	}()
	wording := func(why string) string { return cmp.Or(targetReasons[why], why) }
	override := req
	override.AnyNode = true
	why := override.reject(n)
	if why == "" {
		why = site.unfit(vm, n, req.DiskGB > 0)
	}
	if why != "" {
		out.Reason = wording(why)
		return out
	}
	out.How = MoveOff
	if vm.running {
		out.How = MoveLive
		if out.RestartReason = site.noLive(vm, n.Name); out.RestartReason != "" {
			out.How = MoveRestart
		}
	}
	if why := req.reject(n); why != "" {
		out.NeedsOverride, out.Reason = true, wording(why)
		return out
	}
	out.OK = true
	return out
}

// unfit is why the node lacks something the VM needs, or ""; needRoom is whether its free disk space matters.
func (site *moveSite) unfit(vm *moveVM, n NodeLoad, needRoom bool) string {
	there, ok := site.nodes[n.Name]
	if !ok || there.err != nil {
		return targetUnchecked
	}
	var need []string
	for _, d := range vm.disks {
		if d.shared {
			need = append(need, d.storage)
		}
	}
	if to := site.newStorage(vm, n.Name); to != "" {
		need = append(need, to)
	}
	// The seed ISO is written there again, now or at its next change.
	need = append(need, site.loc.ISOStorage)
	for _, id := range need {
		if _, ok := there.storage(id); !ok {
			return targetNoStorage + id
		}
	}
	if needRoom && n.DiskFree == nil {
		return targetUnchecked
	}
	for _, b := range vm.bridges {
		if !slices.Contains(there.bridges, b) {
			return targetNoBridge + b
		}
	}
	for _, setting := range []string{vm.cpu, vm.nextCPU} {
		if there.cpuErr != nil {
			if namesFeatures(setting) {
				return targetUnchecked
			}
			continue
		}
		if f := cpuMissing(setting, there.cpu); f != "" {
			return targetLacksCPU + f
		}
	}
	return ""
}

// noLive is why the running VM can't go to node without a restart, or "".
func (site *moveSite) noLive(vm *moveVM, node string) string {
	if slices.ContainsFunc(vm.disks, func(d vmDisk) bool { return d.key == tpmKey && !d.shared }) {
		return moveTPM
	}
	for _, n := range []string{vm.node, node} {
		if site.nodes[n].cpuErr != nil {
			return "the CPU of " + n + " couldn't be read"
		}
	}
	return cpuFits(vm.cpu, site.nodes[vm.node].cpu, site.nodes[node].cpu)
}

// CheckMove works out how a server can move to another node of its location. It changes nothing.
func (s *Service) CheckMove(ctx context.Context, serverID int64) (MoveCheck, error) {
	row, err := s.o.Ent.Server.Get(ctx, serverID)
	if err != nil {
		return MoveCheck{}, notFound(err)
	}
	loc, err := s.o.Catalog.GetLocation(ctx, row.LocationID)
	if err != nil {
		return MoveCheck{}, err
	}
	if why, err := moveRefused(ctx, s.o.Ent, loc, row); err != nil || why != "" {
		return MoveCheck{How: MoveBlocked, Reason: why, Passes: movePasses(why)}, err
	}
	site, err := s.readMoveSite(ctx, loc)
	if err != nil {
		return MoveCheck{}, err
	}
	vm, err := s.readMoveVM(ctx, site, row)
	if err != nil {
		return MoveCheck{}, moveUnreadable(err)
	}
	var out MoveCheck
	err = db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		loads, err := lockNodes(ctx, etx, loc.ID, site.disks)
		if err != nil {
			return err
		}
		row, err := etx.Server.Get(ctx, serverID)
		if err != nil {
			return notFound(err)
		}
		out, err = s.checkMove(ctx, etx, site, vm, row, loads)
		return err
	})
	return out, err
}

// moveRefused is why row can't move whatever Proxmox says, or "".
func moveRefused(ctx context.Context, c *ent.Client, loc catalog.Location, row *ent.Server) (string, error) {
	if !loc.MoveOK {
		return moveNoRight, nil
	}
	busy, err := serverlock.HasRunningAction(ctx, c, row.ProjectID, row.ID)
	switch {
	case err != nil:
		return "", err
	case busy:
		return moveBusy, nil
	case row.Status == StatusMissing:
		return moveMissing, nil
	}
	return "", nil
}

// moveBlocked is why row can't move to any node, or "".
func moveBlocked(ctx context.Context, tx *ent.Client, site *moveSite, vm *moveVM, row *ent.Server) (string, error) {
	why, err := moveRefused(ctx, tx, site.loc, row)
	switch {
	case err != nil || why != "":
		return why, err
	case vm.noRight:
		return moveNoRight, nil
	case row.Vmid != nil && *row.Vmid != vm.vmid:
		// A rebuild or restore ran since the VM was read.
		return moveBusy, nil
	case vm.missing:
		return moveMissing, nil
	case row.Vmid == nil || Building(row) || failedCreate(row) || row.RebuildStep > 0:
		return moveUnfinished, nil
	case row.RescueState != "" && row.RescueState != rm.Inactive:
		return moveRescue, nil
	case vm.offline:
		return vm.node + " is not online", nil
	case vm.ha:
		return moveHA, nil
	case vm.lock != "":
		return moveLocked + vm.lock, nil
	}
	vols, err := tx.Volume.Query().Where(volume.ServerID(row.ID)).Order(volume.ByID()).All(ctx)
	if err != nil {
		return "", err
	}
	unknown, local := "", false
	for _, d := range vm.disks {
		if d.shared {
			continue
		}
		local = true
		if i := slices.IndexFunc(vols, func(v *ent.Volume) bool { return vref.Matches(d.volid, v.Volid) }); i >= 0 {
			return moveLocalVolume(vols[i]), nil
		}
		if !d.boot && !d.firmware && (row.IsoVolid == nil || d.volid != *row.IsoVolid) {
			unknown = cmp.Or(unknown, d.key)
		}
	}
	if i := slices.IndexFunc(vols, func(v *ent.Volume) bool { return v.Node != "" }); i >= 0 {
		return moveLocalVolume(vols[i]), nil
	}
	switch {
	case len(vm.devices) > 0:
		return "It uses a device of this node: " + vm.devices[0], nil
	case unknown != "":
		return "It has a disk Nebla doesn't manage: " + unknown, nil
	// A snapshot keeps the seed ISO even when the job empties the drive.
	case vm.snapshots && local:
		return moveSnapshot, nil
	}
	return "", nil
}

func moveLocalVolume(v *ent.Volume) string {
	return "It has a volume on this node's own storage: " + v.Name
}

// checkMove decides from what was read before, without asking Proxmox and only through tx. The caller holds the locks lockNodes takes; row and
// loads were read under them.
func (s *Service) checkMove(ctx context.Context, tx *ent.Client, site *moveSite, vm *moveVM, row *ent.Server, loads []NodeLoad) (MoveCheck, error) {
	out := MoveCheck{How: MoveBlocked}
	var err error
	if out.Reason, err = moveBlocked(ctx, tx, site, vm, row); err != nil || out.Reason != "" {
		out.Passes = movePasses(out.Reason)
		return out, err
	}
	req, err := site.request(ctx, tx, vm, row)
	if err != nil {
		return MoveCheck{}, err
	}
	var fits, live []NodeLoad
	canLive := false
	for _, n := range loads {
		if n.Name == vm.node {
			continue
		}
		if req.DiskGB == 0 {
			// Its free space can be below zero.
			n.DiskFree = nil
		}
		t := site.target(vm, n, req)
		out.Targets = append(out.Targets, t)
		canLive = canLive || t.How == MoveLive
		if t.OK {
			fits = append(fits, n)
			if t.How == MoveLive {
				live = append(live, n)
			}
		}
	}
	if canLive {
		fws, err := firewalls.Effective(ctx, tx, row.ID)
		if err != nil {
			return MoveCheck{}, err
		}
		out.Firewall = len(fws) > 0
	}
	if len(live) > 0 {
		fits = live
	}
	if len(fits) == 0 {
		out.Reason, out.Passes = noTarget(out.Targets), targetsPass(out.Targets)
	} else {
		place, _, err := Place(fits, req)
		if err != nil {
			return MoveCheck{}, err
		}
		pick := out.Targets[slices.IndexFunc(out.Targets, func(t MoveTarget) bool { return t.Name == place.Node })]
		out.Node, out.How, out.RestartReason, out.Pause = pick.Name, pick.How, pick.RestartReason, pick.Pause
	}
	notes, err := moveNotes(ctx, tx, site, row)
	if err != nil {
		return MoveCheck{}, err
	}
	for i := range out.Targets {
		out.Targets[i].Notes = notes(out.Targets[i].Name)
	}
	out.Notes = notes(out.Node)
	return out, nil
}

// noTarget sums up why none of the targets is OK.
func noTarget(targets []MoveTarget) string {
	if len(targets) == 0 {
		return moveNoOther
	}
	full, group, same := 0, 0, true
	each := make([]string, len(targets))
	var override []string
	for i, t := range targets {
		if t.NeedsOverride {
			override = append(override, t.Name)
		}
		switch t.Reason {
		case "not enough memory", "not enough disk":
			full++
		case rejectGroup:
			group++
		}
		same = same && t.Reason == targets[0].Reason
		each[i] = t.Name + " " + t.Reason
	}
	switch {
	case len(override) > 0:
		why := "Nebla chooses none of the nodes: " + strings.Join(each, ", ")
		if same {
			why = everyTarget(targets[0].Reason)
		}
		return why + ". An admin can still choose " + strings.Join(override, " or ")
	case full == len(targets):
		return moveNoRoom
	case full+group == len(targets):
		return moveGroupFull
	case same:
		return everyTarget(targets[0].Reason)
	}
	return "No node can take it: " + strings.Join(each, ", ")
}

// targetsPass reports whether a target may be fine again soon: one couldn't be checked, or every node in use is offline.
func targetsPass(targets []MoveTarget) bool {
	offline := false
	for _, t := range targets {
		switch t.Reason {
		case targetUnchecked:
			return true
		case targetReasons["offline"]:
			offline = true
		}
	}
	return offline && !slices.ContainsFunc(targets, func(t MoveTarget) bool {
		return t.Reason != targetReasons["offline"] && t.Reason != targetReasons["disabled"]
	})
}

// everyTarget is a reason all targets share, as a sentence.
func everyTarget(reason string) string {
	switch reason {
	case targetReasons["offline"]:
		return "No other node is online"
	case targetReasons["disabled"], targetReasons["memory limit"]:
		return "Every other node is " + reason
	case targetUnchecked:
		return "No other node could be checked"
	}
	if id, ok := strings.CutPrefix(reason, targetNoStorage); ok {
		return "No other node has storage " + id
	}
	if b, ok := strings.CutPrefix(reason, targetNoBridge); ok {
		return "No other node has bridge " + b
	}
	if f, ok := strings.CutPrefix(reason, targetLacksCPU); ok {
		return "No other node's CPU has " + f
	}
	return "No node can take it: " + reason
}

// moveNotes returns what won't follow the server to a node; "" is for when none is picked. What lies on that node itself
// can be restored there again, so it isn't named.
func moveNotes(ctx context.Context, c *ent.Client, site *moveSite, row *ent.Server) (func(node string) []string, error) {
	snaps, err := c.Snapshot.Query().Where(snapshot.ServerID(row.ID), snapshot.NodeNEQ(""), snapshot.StatusEQ(snapshot.StatusAvailable)).
		Select(snapshot.FieldNode).Strings(ctx)
	if err != nil {
		return nil, err
	}
	snapsOn := map[string]int{}
	for _, n := range snaps {
		snapsOn[n]++
	}
	backups, err := c.Backup.Query().Where(backup.ServerID(row.ID), backup.StatusEQ(backup.StatusAvailable)).All(ctx)
	if err != nil {
		return nil, err
	}
	backupsOn := map[string]int{}
	for _, b := range backups {
		if st, ok := site.nodes[b.Node].storage(b.Storage); ok && !st.Shared {
			backupsOn[b.Node]++
		}
	}
	var templates []string
	if row.ImageID != nil {
		templates, err = c.ImageTemplate.Query().Where(imagetemplate.ImageID(*row.ImageID), imagetemplate.LocationID(row.LocationID)).
			Select(imagetemplate.FieldNode).Strings(ctx)
		if err != nil {
			return nil, err
		}
	}
	return func(node string) []string {
		var out []string
		add := func(kind string, on map[string]int) {
			for _, n := range site.loc.Nodes {
				switch {
				case n.Name == node || on[n.Name] == 0:
				case on[n.Name] == 1:
					out = append(out, fmt.Sprintf("Its %s stays on %s. It can't be restored to it while it is on another node.", kind, n.Name))
				default:
					out = append(out, fmt.Sprintf("Its %d %ss stay on %s. They can't be restored to it while it is on another node.", on[n.Name], kind, n.Name))
				}
			}
		}
		add("snapshot", snapsOn)
		add("backup", backupsOn)
		// A template on shared storage has no node.
		if node != "" && row.ImageID != nil && !slices.Contains(templates, "") && !slices.Contains(templates, node) {
			out = append(out, fmt.Sprintf("Its image has no template on %s, so it can't be rebuilt there.", node))
		}
		return out
	}, nil
}
