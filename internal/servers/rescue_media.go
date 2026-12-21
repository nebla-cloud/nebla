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
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	m "github.com/nebla-cloud/nebla/internal/ent/rescuemedia"
	"github.com/nebla-cloud/nebla/internal/pve"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/riverqueue/river"
)

// The image is pinned at build time. There is no runtime URL override.
//
//go:embed rescue-image.json
var rescueManifest []byte

type imageManifest struct {
	URL, Digest      string
	Size             int64
	MinRAM, Protocol int
}

var rescueImage = func() imageManifest {
	var image imageManifest
	if err := json.Unmarshal(rescueManifest, &image); err != nil {
		panic(err)
	}
	return image
}()

var errMedia = errors.New("rescue media unavailable")

func listed(items []pve.StorageItem, vol string, size int64) bool {
	return size > 0 && slices.ContainsFunc(items, func(i pve.StorageItem) bool { return i.Volid == vol && i.Size == size })
}

func mediaReady(ctx context.Context, pc pve.Client, j *rm.Session) error {
	items, err := pc.StorageContent(ctx, j.Node, j.Storage, 0)
	if err != nil {
		return err
	}
	if !listed(items, j.Live, j.LiveSize) || !listed(items, j.Seed, j.SeedSize) {
		return errMedia
	}
	return nil
}

func (r *rescueRun) stage(ctx context.Context) error {
	j := r.j
	if j.SeedInput == nil {
		return mediaReady(ctx, r.pc, j)
	}
	release, ok, err := db.TryAdvisoryLock(ctx, r.o.BootLocks, "rescue-media", fmt.Sprintf("%d/%s", r.row.LocationID, j.Storage))
	if err != nil {
		return err
	}
	if !ok {
		return river.JobSnooze(5 * time.Second)
	}
	defer release()
	stores, err := r.pc.Storages(ctx, j.Node)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(stores, func(s pve.Storage) bool { return s.ID == j.Storage && slices.Contains(s.Content, "iso") })
	if i < 0 || stores[i].Avail < 1<<20 {
		return errMedia
	}
	items, err := r.pc.StorageContent(ctx, j.Node, j.Storage, 0)
	if err != nil {
		return err
	}
	if j.SeedInput.Version != rescueImage.Protocol {
		return errMedia
	}
	if j.Live == "" {
		if err = r.live(ctx, stores[i], items); err != nil {
			return err
		}
		if err = r.save(ctx); err != nil {
			return err
		}
	}
	if j.Seed != "" && listed(items, j.Seed, j.SeedSize) {
		// A previous worker may have lost the upload reply. Never adopt an
		// unconfirmed seed. Its random name remains quarantined.
		ready, err := r.o.Ent.RescueMedia.Query().Where(m.Volid(j.Seed), m.LocationID(r.row.LocationID), m.State("seed")).Exist(ctx)
		if err != nil {
			return err
		}
		if ready {
			j.SeedInput = nil
			return r.save(ctx)
		}
		r.warnSeed()
	}
	buf, err := seedCD(j.SeedInput)
	if err != nil {
		return errMedia
	}
	name := "nebla-rescue-seed-" + rand.Text() + ".iso"
	j.Seed = j.Storage + ":iso/" + name
	j.SeedSize = int64(buf.Len())
	if err = r.save(ctx); err != nil {
		return err
	}
	receipt, err := r.receipt(ctx, j.Seed, j.SeedSize, "")
	if err != nil {
		return err
	}
	if err = r.pc.UploadISO(ctx, j.Node, j.Storage, name, buf); err != nil {
		r.warnSeed()
		return errMedia
	}
	if err = receipt.Update().SetState("seed").Exec(ctx); err != nil {
		r.warnSeed()
		return err
	}
	if err = mediaReady(ctx, r.pc, j); err != nil {
		return err
	}
	j.SeedInput = nil
	return r.save(ctx)
}

func (r *rescueRun) receipt(ctx context.Context, vol string, size int64, digest string) (*ent.RescueMedia, error) {
	return r.o.Ent.RescueMedia.Create().SetLocationID(r.row.LocationID).SetNode(r.j.Node).SetStorage(r.j.Storage).SetVolid(vol).SetSize(size).SetDigest(digest).SetState("staging").Save(ctx)
}

func (r *rescueRun) live(ctx context.Context, store pve.Storage, items []pve.StorageItem) error {
	j := r.j
	q := r.o.Ent.RescueMedia.Query().Where(m.LocationID(r.row.LocationID), m.Storage(j.Storage), m.Digest(rescueImage.Digest), m.StateIn("ready", "staging"))
	if !store.Shared {
		q.Where(m.Node(j.Node))
	}
	rows, err := q.All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.State == "ready" && listed(items, row.Volid, rescueImage.Size) {
			j.Live, j.LiveSize = row.Volid, row.Size
			return nil
		}
	}
	for _, row := range rows {
		if row.State != "staging" || row.Upid == "" {
			continue
		}
		if err := r.finishDownload(ctx, row); err == nil {
			return nil
		} else if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if store.Avail < rescueImage.Size+1<<20 {
		return errMedia
	}
	path := "/storage/" + j.Storage
	a, err := r.pc.Permissions(ctx, path)
	if err != nil || a[path]["Datastore.AllocateTemplate"] != 1 {
		return errMedia
	}
	path = "/nodes/" + j.Node
	a, err = r.pc.Permissions(ctx, path)
	if err != nil {
		return err
	}
	if a[path]["Sys.AccessNetwork"] != 1 {
		a, err = r.pc.Permissions(ctx, "/")
		if err != nil || a["/"]["Sys.Modify"] != 1 || a["/"]["Sys.Audit"] != 1 {
			return errMedia
		}
	}
	name := "nebla-rescue-" + rescueImage.Digest[:12] + "-" + rand.Text() + ".iso"
	row, err := r.receipt(ctx, j.Storage+":iso/"+name, rescueImage.Size, rescueImage.Digest)
	if err != nil {
		return err
	}
	up, err := r.pc.DownloadURL(ctx, j.Node, j.Storage, pve.DownloadParams{URL: rescueImage.URL, Filename: name, Content: "iso", Algorithm: "sha256", Checksum: rescueImage.Digest})
	if err != nil {
		return errMedia
	}
	row, err = row.Update().SetUpid(string(up)).Save(ctx)
	if err != nil {
		return err
	}
	return r.finishDownload(ctx, row)
}

func (r *rescueRun) finishDownload(ctx context.Context, row *ent.RescueMedia) error {
	if err := r.pc.WaitTask(ctx, row.Node, pve.UPID(row.Upid)); err != nil {
		var failure *pve.TaskError
		if errors.As(err, &failure) {
			_ = row.Update().SetState("failed").Exec(ctx)
		}
		return errMedia
	}
	items, err := r.pc.StorageContent(ctx, r.j.Node, row.Storage, 0)
	if err != nil || !listed(items, row.Volid, rescueImage.Size) {
		return errMedia
	}
	if err = row.Update().SetState("ready").Exec(ctx); err != nil {
		return err
	}
	r.j.Live, r.j.LiveSize = row.Volid, row.Size
	return nil
}

var seedName = regexp.MustCompile(`^nebla-rescue-seed-[A-Z2-7]{26}\.iso$`)

// CleanupRescueSeeds only considers confirmed session uploads committed for
// cleanup after restoration. Check even untagged VMs and pending references.
func CleanupRescueSeeds(ctx context.Context, c *ent.Client, pc pve.Client, locationID int64) error {
	rows, err := c.RescueMedia.Query().Where(m.LocationID(locationID), m.State("cleanup")).All(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	all, err := pc.VMs(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		prefix := row.Storage + ":iso/"
		if !strings.HasPrefix(row.Volid, prefix) || !seedName.MatchString(strings.TrimPrefix(row.Volid, prefix)) || row.Digest != "" {
			return errMedia
		}
		for _, vm := range all {
			for _, get := range []func(context.Context, string, int) (map[string]string, error){pc.Config, pc.CurrentConfig} {
				cfg, err := get(ctx, vm.Node, vm.VMID)
				if err != nil {
					return err
				}
				for _, v := range cfg {
					if strings.Contains(v, row.Volid) {
						return errMedia
					}
				}
			}
		}
		items, err := pc.StorageContent(ctx, row.Node, row.Storage, 0)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Volid != row.Volid {
				continue
			}
			if item.Size != row.Size {
				return errMedia
			}
			if err = pc.DeleteVolume(ctx, row.Node, row.Storage, row.Volid); err != nil {
				return err
			}
		}
		if err = c.RescueMedia.DeleteOne(row).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (r *rescueRun) warnSeed() {
	r.o.Logger.Warn("unconfirmed rescue seed may contain a password verifier; verify ownership and remove manually when detached", "server_id", r.row.ID, "node", r.j.Node, "volume", r.j.Seed)
}
