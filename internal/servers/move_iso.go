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
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/cloudinit"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/pve"
)

const (
	isoDrive = "ide2"
	cdrom    = ",media=cdrom"
)

// sharedVolume reports whether volid is on storage that every node sees; storage the node doesn't have is not.
func sharedVolume(ctx context.Context, pc pve.Client, node, volid string) (bool, error) {
	all, err := pc.Storages(ctx, node)
	if err != nil {
		return false, &stepError{"list storages of " + node, err}
	}
	id, _, _ := strings.Cut(volid, ":")
	return slices.ContainsFunc(all, func(st pve.Storage) bool { return st.ID == id && st.Shared }), nil
}

// underISOLease is withISOLease that fails when fn couldn't run.
func (o *WorkerOptions) underISOLease(ctx context.Context, id int64, fn func(*isoLeaseHeld) error) error {
	ran := false
	err := o.withISOLease(ctx, id, func(l *isoLeaseHeld) error {
		ran = true
		return fn(l)
	})
	if err == nil && !ran {
		return transient("the seed iso of server %d can't be changed now", id)
	}
	return err
}

// isoOut empties the CD drive when its ISO is on the node's own storage, which Proxmox refuses to move. The file stays.
func (r *moveRun) isoOut(ctx context.Context) error {
	err := r.o.underISOLease(ctx, r.row.ID, func(*isoLeaseHeld) error {
		row, err := r.o.Ent.Server.Get(ctx, r.row.ID)
		if err != nil {
			return err
		}
		cfg, err := r.pc.CurrentConfig(ctx, r.vm.node, *r.row.Vmid)
		if err != nil {
			return &stepError{"read vm config", err}
		}
		volid := firstOption(cfg[isoDrive], "file")
		if r.mv.IsoVolid == nil {
			if volid == "" || volid == "none" {
				return nil
			}
			shared, err := sharedVolume(ctx, r.pc, r.vm.node, volid)
			if err != nil || shared {
				return err
			}
			if row.IsoVolid == nil || *row.IsoVolid != volid {
				return permanent("the CD drive holds %s, which isn't this server's ISO", volid)
			}
			// Saved first, so that it is put back whatever happens next.
			if err := r.save(ctx, r.mv.Update().SetIsoVolid(volid)); err != nil {
				return err
			}
		}
		if volid != "none" {
			// Not once another run has settled the move: it put the ISO back in.
			if err := r.save(ctx, r.mv.Update().SetIsoVolid(*r.mv.IsoVolid)); err != nil {
				return err
			}
			if err := r.pc.SetConfig(ctx, r.vm.node, *r.row.Vmid, map[string]string{isoDrive: "none" + cdrom}); err != nil {
				return &stepError{"empty the CD drive", err}
			}
		}
		items, err := r.pc.Pending(ctx, r.vm.node, *r.row.Vmid)
		if err != nil {
			return &stepError{"read pending changes", err}
		}
		if slices.ContainsFunc(items, func(i pve.PendingItem) bool { return i.Key == isoDrive && (i.Pending != "" || i.Delete != 0) }) {
			return permanent("Proxmox didn't empty the CD drive while the VM runs")
		}
		if r.w.afterISO != nil {
			r.w.afterISO()
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	return r.done(ctx, moveISOOut, r.mv.Update())
}

// isoBack attaches the ISO again on the source, writing it again if its file is gone.
func (r *moveRun) isoBack(ctx context.Context) error {
	err := r.o.underISOLease(ctx, r.row.ID, func(*isoLeaseHeld) error {
		return r.pc.SetConfig(ctx, r.vm.node, *r.row.Vmid, map[string]string{isoDrive: *r.mv.IsoVolid + cdrom})
	})
	if !refused(err) {
		return err
	}
	return r.tries(ctx, func() error { return r.o.placeISO(ctx, r.pc, r.row.ID, r.mv.Source) })
}

// placeISO writes server id's ISO on the node its VM is on and attaches it. The name and the instance-id stay, so
// cloud-init doesn't run again. The file on source, where the VM was, is deleted last.
func (o *WorkerOptions) placeISO(ctx context.Context, pc pve.Client, serverID int64, source string) error {
	return o.underISOLease(ctx, serverID, func(l *isoLeaseHeld) error { return o.writeISO(ctx, pc, l, serverID, source) })
}

// writeISO is placeISO for a caller that holds the lease.
func (o *WorkerOptions) writeISO(ctx context.Context, pc pve.Client, l *isoLeaseHeld, serverID int64, source string) error {
	cur, err := o.Ent.Server.Get(ctx, serverID)
	if err != nil {
		return err
	}
	if cur.Vmid == nil {
		return missing("server %d has no vm", serverID)
	}
	loc, err := o.Catalog.GetLocation(ctx, cur.LocationID)
	if err != nil {
		return err
	}
	v, err := OwnedVM(ctx, pc, serverID, *cur.Vmid)
	if errors.Is(err, ErrMissing) {
		return transient("vm %d isn't listed", *cur.Vmid)
	}
	if err != nil {
		return err
	}
	in, err := renderISO(ctx, o.Ent, cur, InstanceGeneration(cur), cur.NetRefresh)
	if err != nil {
		return err
	}
	iso, err := cloudinit.Build(in)
	if err != nil {
		return permanent("%s", err)
	}
	name, old := isoName(cur, cur.IsoGeneration), ""
	if cur.IsoVolid != nil {
		old = *cur.IsoVolid
		name = path.Base(old[strings.Index(old, ":")+1:])
	}
	volid := loc.ISOStorage + ":iso/" + name
	// An upload replaces a file of that name, so there is always one.
	if err := pc.UploadISO(ctx, v.Node, loc.ISOStorage, name, iso); err != nil {
		return &stepError{"write iso", err}
	}
	if err := l.renew(ctx); err != nil {
		return err
	}
	if err := pc.SetConfig(ctx, v.Node, *cur.Vmid, map[string]string{isoDrive: volid + cdrom}); err != nil {
		return &stepError{"attach iso", err}
	}
	n, err := o.Ent.Server.Update().Where(server.ID(cur.ID), server.IsoGeneration(cur.IsoGeneration), server.IsoLeaseUntil(l.until)).
		SetIsoVolid(volid).SetIsoNetHash(cloudinit.NetHash(in)).Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return transient("server %d changed while its iso was written", cur.ID)
	}
	if old == "" || source == "" || old == volid && source == v.Node {
		return nil
	}
	if err := o.dropOldISO(ctx, pc, source, old, volid); err != nil {
		o.Logger.Warn("move: delete old iso", "server_id", cur.ID, "node", source, "volid", old, "err", err)
	}
	return nil
}

// dropOldISO deletes the ISO left on source, unless it is the one just written, on shared storage.
func (o *WorkerOptions) dropOldISO(ctx context.Context, pc pve.Client, source, old, volid string) error {
	if old == volid {
		if shared, err := sharedVolume(ctx, pc, source, old); err != nil || shared {
			return err
		}
	}
	storage, _, _ := strings.Cut(old, ":")
	return deleteISO(ctx, pc, source, storage, old)
}
