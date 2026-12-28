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

package osimages

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/ent/image"
	"github.com/nebla-cloud/nebla/internal/ent/imagetemplate"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/pve"
)

// TagTemplate marks every catalog template VM; never the server tag "nebla".
const TagTemplate = "nebla-tpl"

// templateTag is the per-build proof tag a template VM carries next to TagTemplate.
func templateTag(buildID int64, nonce string) string {
	return TagTemplate + "-" + strconv.FormatInt(buildID, 10) + "-" + nonce
}

const (
	reasonNoImport    = "To build templates, enable the Import content type on a Proxmox directory storage, then select it as Import storage in the Nebla location settings."
	reasonUnreachable = "Proxmox is unreachable"
	reasonVersion     = "no online node runs Proxmox VE 8.4 or later"
	pveCallTimeout    = 10 * time.Second
)

var (
	errNoEntry  = apierr.New(http.StatusNotFound, "not_found", "not found")
	errRetired  = apierr.New(http.StatusConflict, "catalog_retired", "this catalog entry was removed; it can only be disabled")
	errBuilding = apierr.New(http.StatusConflict, "conflict", "a build is already running")
	errNoReady  = apierr.New(http.StatusConflict, "conflict", "no ready template to refresh")
	errNoJobs   = apierr.New(http.StatusServiceUnavailable, "service_unavailable", "the job runtime is not running")
)

func unavailable(reason string) error {
	return apierr.New(http.StatusUnprocessableEntity, "catalog_unavailable", reason)
}

type Options struct {
	SQL     *sql.DB
	Ent     *ent.Client
	Catalog *catalog.Service
	// Jobs may be nil until SetJobs; actions fail with 503 until then.
	Jobs *jobs.Jobs
	// Entries, when set, stands in for the built-in entries with serial 0.
	Entries []Entry
	HTTP    *http.Client
	Logger  *slog.Logger
	// Zero values mean ListURL, ListKeys and time.Now.
	ListURL string
	Keys    []ed25519.PublicKey
	Now     func() time.Time
}

type Service struct {
	o       Options
	builtin List
	jobs    atomic.Pointer[jobs.Jobs]
	// afterStep is a test hook run after each build step is saved.
	afterStep func(buildID int64, step int)
}

func New(o Options) *Service {
	builtin := List{Entries: o.Entries}
	if o.Entries == nil {
		builtin = Builtin()
	}
	if o.ListURL == "" {
		o.ListURL = ListURL
	}
	if o.Keys == nil {
		o.Keys = ListKeys
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HTTP == nil {
		hc := *http.DefaultClient
		hc.Timeout = 30 * time.Second
		o.HTTP = &hc
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &Service{o: o, builtin: builtin}
	s.jobs.Store(o.Jobs)
	return s
}

// SetJobs wires the job runtime, which is built after the workers are registered.
func (s *Service) SetJobs(j *jobs.Jobs) { s.jobs.Store(j) }

type NodeState struct {
	Node, Status string
	VMID         *int
	File         string
	BuiltAt      *time.Time
	Error        string
}

// LocationState.State is one of unavailable, off, building, ready, failed, partial or retired.
type LocationState struct {
	LocationID int64
	Available  bool
	Reason     string
	State      string
	Nodes      []NodeState
	// UpdateAvailable is true when a ready template's image or CPU type has changed since it was built.
	UpdateAvailable bool
}

type EntryState struct {
	Key, System, Summary, Description, OSFlavor, OSVersion string
	EOL                                                    *time.Time // date only, UTC
	Retired                                                bool
	Locations                                              []LocationState
}

// target is one build row to have: Node "" for shared disk storage, built on BuildNode.
type target struct{ Node, BuildNode string }

type availability struct {
	reason  string
	targets []target
}

// availability checks import storage and per-node PVE 8.4+, and lists the build targets.
func (s *Service) availability(ctx context.Context, loc catalog.Location) availability {
	if loc.ImportStorage == "" {
		return availability{reason: reasonNoImport}
	}
	c, err := s.o.Catalog.ProxmoxFor(ctx, loc.ID)
	if err != nil {
		s.o.Logger.Warn("catalog availability", "location_id", loc.ID, "err", err)
		return availability{reason: reasonUnreachable}
	}
	var nodes []catalog.Node
	for _, n := range loc.Nodes {
		if n.Enabled && n.Status == "online" {
			nodes = append(nodes, n)
		}
	}
	type result struct {
		ok, shared bool
		err        error
	}
	res := make([]result, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Go(func() {
			ok, shared, err := nodeCheck(ctx, c, n.Name, n.DiskStorage(loc))
			res[i] = result{ok, shared, err}
		})
	}
	wg.Wait()
	var out availability
	failed, sharedSeen := false, false
	for i, n := range nodes {
		r := res[i]
		if r.err != nil {
			s.o.Logger.Warn("catalog availability", "location_id", loc.ID, "node", n.Name, "err", r.err)
			failed = true
			continue
		}
		switch {
		case !r.ok:
		case !r.shared:
			out.targets = append(out.targets, target{Node: n.Name, BuildNode: n.Name})
		case !sharedSeen:
			sharedSeen = true
			out.targets = append([]target{{BuildNode: n.Name}}, out.targets...)
		}
	}
	if len(out.targets) == 0 {
		out.reason = reasonVersion
		if failed {
			out.reason = reasonUnreachable
		}
	}
	return out
}

// nodeCheck reports whether node runs PVE 8.4+ and whether its disk storage is shared.
func nodeCheck(ctx context.Context, c pve.Client, node, disk string) (ok, shared bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, pveCallTimeout)
	defer cancel()
	v, err := c.NodeVersion(ctx, node)
	if err != nil {
		return false, false, err
	}
	if !pve.AtLeast(v, 8, 4) {
		return false, false, nil
	}
	sts, err := c.Storages(ctx, node)
	if err != nil {
		return false, false, err
	}
	for _, st := range sts {
		if st.ID == disk {
			return true, st.Shared, nil
		}
	}
	return true, false, nil
}

// known reports whether key still has build rows or a catalog image.
func (s *Service) known(ctx context.Context, key string) (bool, error) {
	if ok, err := s.o.Ent.CatalogBuild.Query().Where(catalogbuild.CatalogKey(key)).Exist(ctx); err != nil || ok {
		return ok, err
	}
	return s.o.Ent.Image.Query().Where(image.CatalogKey(key)).Exist(ctx)
}

// entry returns the catalog entry for an Enable or Refresh, or not_found / catalog_retired.
func (s *Service) entry(ctx context.Context, entries []Entry, key string) (Entry, error) {
	if e, ok := Lookup(entries, key); ok {
		if e.Retired {
			return Entry{}, errRetired
		}
		return e, nil
	}
	ok, err := s.known(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	if ok {
		return Entry{}, errRetired
	}
	return Entry{}, errNoEntry
}

// prepare loads the location and checks the job runtime and availability for a build action.
func (s *Service) prepare(ctx context.Context, locationID int64) (catalog.Location, availability, *jobs.Jobs, error) {
	loc, err := s.o.Catalog.GetLocation(ctx, locationID)
	if err != nil {
		return loc, availability{}, nil, err
	}
	j := s.jobs.Load()
	if j == nil {
		return loc, availability{}, nil, errNoJobs
	}
	av := s.availability(ctx, loc)
	if av.reason != "" {
		return loc, av, nil, unavailable(av.reason)
	}
	return loc, av, j, nil
}

// lockRows locks key's build rows in the location and fails if any is building.
func lockRows(ctx context.Context, etx *ent.Client, key string, locationID int64) ([]*ent.CatalogBuild, error) {
	rows, err := etx.CatalogBuild.Query().Where(catalogbuild.CatalogKey(key), catalogbuild.LocationID(locationID)).
		Order(catalogbuild.ByNode()).ForUpdate().All(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Status == catalogbuild.StatusBuilding {
			return nil, errBuilding
		}
	}
	return rows, nil
}

// restart puts a row back to building from step 0, dropping any in-flight build state.
func restart(u *ent.CatalogBuildUpdateOne) *ent.CatalogBuildUpdateOne {
	return u.SetStatus(catalogbuild.StatusBuilding).SetStep(0).ClearErrorCode().ClearErrorMessage().
		ClearNewVmid().ClearNewNonce().ClearNewFile().ClearNewChecksum().ClearUpid().ClearBuildNode()
}

// cleanupArgs is the cleanup for a row's leftover half-built VM or import volume, if it kept either.
func cleanupArgs(entries []Entry, loc catalog.Location, r *ent.CatalogBuild) []CleanupArgs {
	a := CleanupArgs{BuildID: r.ID, LocationID: loc.ID}
	if r.NewVmid != nil && r.NewNonce != nil {
		a.VMID, a.Tag = *r.NewVmid, templateTag(r.ID, *r.NewNonce)
	}
	if r.BuildNode != nil {
		a.Node = *r.BuildNode
	}
	var out []CleanupArgs
	if e, ok := Lookup(entries, r.CatalogKey); ok && r.NewChecksum != nil && r.BuildNode != nil && loc.ImportStorage != "" {
		for _, vol := range importVolumes(loc.ImportStorage, r.CatalogKey, *r.NewChecksum, r.ID, e.Format) {
			a.Volume = vol
			out = append(out, a)
			// The first job destroys the VM.
			a.VMID, a.Tag = 0, ""
		}
	}
	if len(out) == 0 && a.VMID != 0 {
		out = append(out, a)
	}
	return out
}

func enqueueBuilds(ctx context.Context, j *jobs.Jobs, tx *sql.Tx, etx *ent.Client, ids []int64) error {
	for _, id := range ids {
		res, err := j.InsertTx(ctx, tx, BuildArgs{BuildID: id}, nil)
		if err != nil {
			return err
		}
		if err := etx.CatalogBuild.UpdateOneID(id).SetRiverJobID(res.Job.ID).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// record saves an admin's change to a catalog template in one location.
func record(ctx context.Context, tx *ent.Client, ev audit.Event, key string, loc catalog.Location) error {
	return audit.Record(ctx, tx, audit.Entry{Event: ev,
		Resources: []audit.Resource{{Type: "os_template", Name: key}, {Type: "location", ID: loc.ID, Name: loc.Name}}})
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// Enable inserts building rows for targets without one and retries failed rows; ready rows are left alone.
func (s *Service) Enable(ctx context.Context, key string, locationID int64) (LocationState, error) {
	entries, err := s.entries(ctx)
	if err != nil {
		return LocationState{}, err
	}
	if _, err := s.entry(ctx, entries, key); err != nil {
		return LocationState{}, err
	}
	loc, av, j, err := s.prepare(ctx, locationID)
	if err != nil {
		return LocationState{}, err
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		rows, err := lockRows(ctx, etx, key, loc.ID)
		if err != nil {
			return err
		}
		taken, err := etx.Image.Query().Where(image.Name(key), image.CatalogKeyIsNil()).Exist(ctx)
		if err != nil {
			return err
		}
		if taken {
			return apierr.New(http.StatusConflict, "conflict", fmt.Sprintf("an image named %q already exists", key))
		}
		byNode := map[string]*ent.CatalogBuild{}
		for _, r := range rows {
			byNode[r.Node] = r
		}
		var changed []int64
		for _, t := range av.targets {
			r, ok := byNode[t.Node]
			switch {
			case !ok:
				r, err = etx.CatalogBuild.Create().SetCatalogKey(key).SetLocationID(loc.ID).SetNode(t.Node).Save(ctx)
				if isUniqueViolation(err) {
					return errBuilding
				}
			case r.Status == catalogbuild.StatusFailed:
				for _, a := range cleanupArgs(entries, loc, r) {
					if _, err := j.InsertTx(ctx, tx, a, nil); err != nil {
						return err
					}
				}
				err = restart(r.Update()).Exec(ctx)
			default:
				continue
			}
			if err != nil {
				return err
			}
			changed = append(changed, r.ID)
		}
		if len(changed) == 0 {
			return nil
		}
		if err := enqueueBuilds(ctx, j, tx, etx, changed); err != nil {
			return err
		}
		return record(ctx, etx, audit.OSTemplateEnable, key, loc)
	})
	if err != nil {
		return LocationState{}, err
	}
	return s.locationState(ctx, key, loc, av, false)
}

// Refresh rebuilds every ready row; the live template keeps serving until the build swaps it.
func (s *Service) Refresh(ctx context.Context, key string, locationID int64) (LocationState, error) {
	entries, err := s.entries(ctx)
	if err != nil {
		return LocationState{}, err
	}
	if _, err := s.entry(ctx, entries, key); err != nil {
		return LocationState{}, err
	}
	loc, av, j, err := s.prepare(ctx, locationID)
	if err != nil {
		return LocationState{}, err
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		rows, err := lockRows(ctx, etx, key, loc.ID)
		if err != nil {
			return err
		}
		var changed []int64
		for _, r := range rows {
			if r.Status != catalogbuild.StatusReady {
				continue
			}
			if err := restart(r.Update()).Exec(ctx); err != nil {
				return err
			}
			changed = append(changed, r.ID)
		}
		if len(changed) == 0 {
			return errNoReady
		}
		if err := enqueueBuilds(ctx, j, tx, etx, changed); err != nil {
			return err
		}
		return record(ctx, etx, audit.OSTemplateRefresh, key, loc)
	})
	if err != nil {
		return LocationState{}, err
	}
	return s.locationState(ctx, key, loc, av, false)
}

// Disable drops the entry from a location, retires its template VMs and deletes the image once unused.
func (s *Service) Disable(ctx context.Context, key string, locationID int64) (LocationState, error) {
	entries, err := s.entries(ctx)
	if err != nil {
		return LocationState{}, err
	}
	e, found := Lookup(entries, key)
	inCatalog := found && !e.Retired
	if !inCatalog {
		ok, err := s.known(ctx, key)
		if err != nil {
			return LocationState{}, err
		}
		if !ok {
			return LocationState{}, errNoEntry
		}
	}
	loc, err := s.o.Catalog.GetLocation(ctx, locationID)
	if err != nil {
		return LocationState{}, err
	}
	j := s.jobs.Load()
	if j == nil {
		return LocationState{}, errNoJobs
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		// Serialize with finalize, which takes the same lock.
		if _, err := tx.ExecContext(ctx, `select pg_advisory_xact_lock(hashtext('osimages:' || $1))`, key); err != nil {
			return err
		}
		rows, err := lockRows(ctx, etx, key, loc.ID)
		if err != nil {
			return err
		}
		img, err := etx.Image.Query().Where(image.CatalogKey(key)).ForUpdate().Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		offered := 0
		if img != nil {
			if offered, err = etx.ImageTemplate.Delete().
				Where(imagetemplate.ImageID(img.ID), imagetemplate.LocationID(loc.ID)).Exec(ctx); err != nil {
				return err
			}
		}
		if len(rows) > 0 || offered > 0 {
			if err := record(ctx, etx, audit.OSTemplateDisable, key, loc); err != nil {
				return err
			}
		}
		if _, err := etx.CatalogBuild.Delete().
			Where(catalogbuild.CatalogKey(key), catalogbuild.LocationID(loc.ID)).Exec(ctx); err != nil {
			return err
		}
		for _, r := range rows {
			for _, a := range cleanupArgs(entries, loc, r) {
				if _, err := j.InsertTx(ctx, tx, a, nil); err != nil {
					return err
				}
			}
			if r.Vmid == nil {
				continue
			}
			if r.Nonce == nil {
				s.o.Logger.Warn("catalog disable: template has no nonce; not retiring it", "build_id", r.ID, "vmid", *r.Vmid)
				continue
			}
			args := RetireArgs{LocationID: loc.ID, Node: r.Node, VMID: *r.Vmid, Tag: templateTag(r.ID, *r.Nonce)}
			if _, err := j.InsertTx(ctx, tx, args, retireOpts()); err != nil {
				return err
			}
		}
		if img == nil {
			return nil
		}
		used, err := etx.ImageTemplate.Query().Where(imagetemplate.ImageID(img.ID)).Exist(ctx)
		if err != nil || used {
			return err
		}
		if used, err = etx.Server.Query().Where(server.ImageID(img.ID)).Exist(ctx); err != nil || used {
			return err
		}
		return etx.Image.DeleteOneID(img.ID).Exec(ctx)
	})
	if err != nil {
		return LocationState{}, err
	}
	// No Proxmox probe here, so Disable answers while Proxmox is down.
	av := availability{}
	if loc.ImportStorage == "" {
		av.reason = reasonNoImport
	}
	return s.locationState(ctx, key, loc, av, !inCatalog)
}

func (s *Service) locationState(ctx context.Context, key string, loc catalog.Location, av availability, retired bool) (LocationState, error) {
	rows, err := s.o.Ent.CatalogBuild.Query().Where(catalogbuild.CatalogKey(key), catalogbuild.LocationID(loc.ID)).
		Order(catalogbuild.ByNode()).All(ctx)
	if err != nil {
		return LocationState{}, err
	}
	entries, err := s.entries(ctx)
	if err != nil {
		return LocationState{}, err
	}
	e, _ := Lookup(entries, key)
	return buildState(loc.ID, av, rows, retired, e.CPU), nil
}

func buildState(locationID int64, av availability, rows []*ent.CatalogBuild, retired bool, cpu string) LocationState {
	ls := LocationState{LocationID: locationID, Available: av.reason == "", Reason: av.reason, Nodes: []NodeState{}}
	counts := map[catalogbuild.Status]int{}
	have := map[string]bool{}
	for _, r := range rows {
		counts[r.Status]++
		have[r.Node] = true
		ns := NodeState{Node: r.Node, Status: r.Status.String(), VMID: r.Vmid, BuiltAt: r.BuiltAt}
		if r.File != nil {
			ns.File = *r.File
		}
		if r.ErrorMessage != nil {
			ns.Error = *r.ErrorMessage
		}
		ls.Nodes = append(ls.Nodes, ns)
		newImage := r.AvailableChecksum != nil && (r.Checksum == nil || *r.AvailableChecksum != *r.Checksum)
		if !retired && r.Status == catalogbuild.StatusReady && (newImage || r.CPU != cpu) {
			ls.UpdateAvailable = true
		}
	}
	gap := slices.ContainsFunc(av.targets, func(t target) bool { return !have[t.Node] })
	switch {
	case len(rows) == 0 && !ls.Available:
		ls.State = "unavailable"
	case len(rows) == 0:
		ls.State = "off"
	case retired:
		ls.State = "retired"
	case counts[catalogbuild.StatusBuilding] > 0:
		ls.State = "building"
	case gap:
		ls.State = "partial"
	case counts[catalogbuild.StatusReady] == len(rows):
		ls.State = "ready"
	case counts[catalogbuild.StatusFailed] == len(rows):
		ls.State = "failed"
	default:
		ls.State = "partial"
	}
	if retired && len(rows) == 0 {
		ls.State = "off"
	}
	return ls
}

// List gives every catalog entry, then retired keys that still have build rows, with each location's state.
func (s *Service) List(ctx context.Context) ([]EntryState, error) {
	entries, err := s.entries(ctx)
	if err != nil {
		return nil, err
	}
	return s.states(ctx, entries)
}

// states is List over entries already read.
func (s *Service) states(ctx context.Context, entries []Entry) ([]EntryState, error) {
	ids, err := s.o.Ent.Location.Query().Order(location.ByID()).IDs(ctx)
	if err != nil {
		return nil, err
	}
	locs := make([]catalog.Location, len(ids))
	avs := make([]availability, len(ids))
	for i, id := range ids {
		if locs[i], err = s.o.Catalog.GetLocation(ctx, id); err != nil {
			return nil, err
		}
	}
	var wg sync.WaitGroup
	for i := range locs {
		wg.Go(func() { avs[i] = s.availability(ctx, locs[i]) })
	}
	wg.Wait()
	all, err := s.o.Ent.CatalogBuild.Query().Order(catalogbuild.ByNode()).All(ctx)
	if err != nil {
		return nil, err
	}
	type cell struct {
		key string
		loc int64
	}
	byCell := map[cell][]*ent.CatalogBuild{}
	var retired []string
	for _, r := range all {
		byCell[cell{r.CatalogKey, r.LocationID}] = append(byCell[cell{r.CatalogKey, r.LocationID}], r)
		if e, ok := Lookup(entries, r.CatalogKey); (!ok || e.Retired) && !slices.Contains(retired, r.CatalogKey) {
			retired = append(retired, r.CatalogKey)
		}
	}
	slices.Sort(retired)

	out := make([]EntryState, 0, len(entries)+len(retired))
	for _, e := range entries {
		if e.Retired {
			continue
		}
		out = append(out, EntryState{Key: e.Key, System: e.System, Summary: e.Summary, Description: e.Description,
			OSFlavor: e.OSFlavor, OSVersion: e.OSVersion, EOL: e.EOL})
	}
	for _, key := range retired {
		es := EntryState{Key: key, Retired: true}
		if e, ok := Lookup(entries, key); ok {
			es.System, es.Summary, es.EOL = e.System, e.Summary, e.EOL
			es.Description, es.OSFlavor, es.OSVersion = e.Description, e.OSFlavor, e.OSVersion
		}
		img, err := s.o.Ent.Image.Query().Where(image.CatalogKey(key)).Only(ctx)
		switch {
		case err == nil:
			es.Description, es.OSFlavor, es.OSVersion = img.Description, img.OsFlavor, img.OsVersion
		case !ent.IsNotFound(err):
			return nil, err
		}
		if es.System == "" {
			es.System = es.Description
		}
		out = append(out, es)
	}
	for i := range out {
		out[i].Locations = make([]LocationState, len(locs))
		e, _ := Lookup(entries, out[i].Key)
		for k, loc := range locs {
			out[i].Locations[k] = buildState(loc.ID, avs[k], byCell[cell{out[i].Key, loc.ID}], out[i].Retired, e.CPU)
		}
	}
	return out, nil
}
