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

package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/imagetemplate"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/nodeempty"
	"github.com/nebla-cloud/nebla/internal/ent/servertype"
)

// record saves an admin's change to one catalog resource.
func record(ctx context.Context, tx *ent.Client, ev audit.Event, typ string, id int64, name string, changes ...[]audit.Change) error {
	return audit.RecordChange(ctx, tx, ev, 0, audit.Resource{Type: typ, ID: id, Name: name}, changes...)
}

// safeURL hides a password inside an address.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Redacted()
}

// locationChanges compares the fields that are safe to show. newSecret says the API token's secret was replaced.
func locationChanges(old, l *ent.Location, newSecret bool) []audit.Change {
	var out []audit.Change
	for _, d := range [][]audit.Change{
		audit.Diff("name", old.Name, l.Name),
		audit.Diff("description", old.Description, l.Description),
		audit.Diff("url", safeURL(old.PveURL), safeURL(l.PveURL)),
		audit.Diff("token_id", old.TokenID, l.TokenID),
		audit.Diff("ca_fingerprint", old.CaFingerprint, l.CaFingerprint),
		audit.Diff("insecure_tls", old.InsecureTLS, l.InsecureTLS),
		audit.Diff("disk_storage", old.DiskStorage, l.DiskStorage),
		audit.Diff("iso_storage", old.IsoStorage, l.IsoStorage),
		audit.Diff("import_storage", old.ImportStorage, l.ImportStorage),
		audit.Diff("volume_storage", old.VolumeStorage, l.VolumeStorage),
		audit.Diff("snapshot_storage", old.SnapshotStorage, l.SnapshotStorage),
		audit.Diff("backup_storage", old.BackupStorage, l.BackupStorage),
		audit.Diff("backup_window_start", old.BackupWindowStart, l.BackupWindowStart),
		audit.Diff("backup_window_end", old.BackupWindowEnd, l.BackupWindowEnd),
	} {
		out = append(out, d...)
	}
	if newSecret {
		out = append(out, audit.SecretChanged("token_secret"))
	}
	return out
}

// typeState is a server type as the log shows it, with its locations by name.
type typeState struct {
	*ent.ServerType
	locations []string
}

func loadType(ctx context.Context, tx *ent.Client, id int64) (typeState, error) {
	t, err := tx.ServerType.Query().Where(servertype.ID(id)).
		WithLocations(func(q *ent.LocationQuery) { q.Order(location.ByName()) }).Only(ctx)
	if err != nil {
		return typeState{}, notFound(err)
	}
	out := typeState{ServerType: t, locations: []string{}}
	for _, l := range t.Edges.Locations {
		out.locations = append(out.locations, l.Name)
	}
	return out, nil
}

func typeChanges(old, t typeState) [][]audit.Change {
	return [][]audit.Change{
		audit.Diff("description", old.Description, t.Description),
		audit.Diff("cores", old.Cores, t.Cores),
		audit.Diff("memory_mb", old.MemoryMB, t.MemoryMB),
		audit.Diff("disk_gb", old.DiskGB, t.DiskGB),
		audit.Diff("deprecated", old.Deprecated, t.Deprecated),
		audit.Diff("locations", old.locations, t.locations),
	}
}

// imageState is an image as the log shows it, with its templates as lines like "eu-1 pve1: 9000".
type imageState struct {
	*ent.Image
	templates []string
}

func loadImage(ctx context.Context, tx *ent.Client, id int64) (imageState, error) {
	img, err := tx.Image.Get(ctx, id)
	if err != nil {
		return imageState{}, notFound(err)
	}
	rows, err := tx.ImageTemplate.Query().Where(imagetemplate.ImageID(id)).WithLocation().
		Order(imagetemplate.ByLocationID(), imagetemplate.ByNode()).All(ctx)
	if err != nil {
		return imageState{}, err
	}
	out := imageState{Image: img, templates: []string{}}
	for _, r := range rows {
		where := r.Edges.Location.Name
		if r.Node != "" {
			where += " " + r.Node
		}
		out.templates = append(out.templates, fmt.Sprintf("%s: %d", where, r.Vmid))
	}
	return out, nil
}

func imageChanges(old, i imageState) [][]audit.Change {
	return [][]audit.Change{
		audit.Diff("description", old.Description, i.Description),
		audit.Diff("os_flavor", old.OsFlavor, i.OsFlavor),
		audit.Diff("os_version", old.OsVersion, i.OsVersion),
		audit.Diff("templates", old.templates, i.templates),
	}
}

// updateNode saves u's changes to a node and records them.
func (s *Service) updateNode(ctx context.Context, locationID, nodeID int64, set func(*ent.NodeUpdateOne)) (old, n *ent.Node, err error) {
	err = s.withTx(ctx, func(tx *ent.Client) error {
		if old, err = tx.Node.Query().Where(node.ID(nodeID), node.LocationID(locationID)).ForUpdate().Only(ctx); err != nil {
			return notFound(err)
		}
		u := tx.Node.UpdateOneID(nodeID)
		set(u)
		if on, ok := u.Mutation().Enabled(); ok && on {
			// New servers would come as fast as the others leave. A run that starts now waits for the node's lock and switches it off.
			emptying, err := tx.NodeEmpty.Query().Where(nodeempty.LocationID(locationID), nodeempty.Node(old.Name), nodeempty.FinishedAtIsNil()).Exist(ctx)
			if err != nil {
				return err
			}
			if emptying {
				return apierr.New(http.StatusConflict, "empty_running", "Nebla is emptying "+old.Name+". Stop that first.")
			}
		}
		if n, err = u.Save(ctx); err != nil {
			return notFound(err)
		}
		return audit.Record(ctx, tx, audit.Entry{Event: audit.NodeUpdate,
			Resources: []audit.Resource{{Type: "node", ID: n.ID, Name: n.Name}, {Type: "location", ID: locationID}},
			Changes: slices.Concat(audit.Diff("enabled", old.Enabled, n.Enabled),
				audit.Diff("disk_storage_override", old.DiskStorageOverride, n.DiskStorageOverride),
				audit.Diff("memory_limit_percent", old.MemoryLimitPercent, n.MemoryLimitPercent))})
	})
	return old, n, err
}
