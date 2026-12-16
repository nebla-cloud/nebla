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

package snapshots

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/riverqueue/river"
)

// KindImportSnapshot is the import_snapshot job.
const KindImportSnapshot = "import_snapshot"

// ImportSnapshotArgs is the import_snapshot job.
type ImportSnapshotArgs struct {
	SnapshotID int64 `json:"snapshot_id"`
	ActionID   int64 `json:"action_id"`
}

func (ImportSnapshotArgs) Kind() string                 { return KindImportSnapshot }
func (ImportSnapshotArgs) InsertOpts() river.InsertOpts { return servers.InsertOpts() }

// ImportFacts describes where an imported snapshot came from; File is the URL's last path segment, never the URL.
type ImportFacts struct {
	File, Format, Checksum string
}

// ImportInput is a request to import a disk image from a URL as a snapshot.
type ImportInput struct {
	URL string
	// Location is a location id or name.
	Location string
	// Name defaults to the URL's file name plus -<YYYYMMDD-HHMM> in UTC.
	Name string
	// Format is qcow2, raw or vmdk; empty means infer it from the URL's extension.
	Format string
	// Checksum is sha256:<hex> or sha512:<hex>, optional.
	Checksum                         string
	OSFlavor, OSVersion, Description string
	Labels                           map[string]string
	DeleteProtected                  bool
}

const (
	msgImportOff       = "Your admin has turned off image imports."
	msgNoImportStorage = "This location has no import storage."
	msgNoOnlineNode    = "No host in this location is online."

	// importSuffixLen is len("-20060102-1504").
	importSuffixLen = 14
	maxImportFile   = 255
)

var (
	osFactRE      = regexp.MustCompile(`^[a-z0-9.-]{0,32}$`)
	nonNameRE     = regexp.MustCompile(`[^a-z0-9]+`)
	importExtRE   = regexp.MustCompile(`(?i)\.(qcow2|img|raw|vmdk)$`)
	importFormats = map[string]string{".qcow2": "qcow2", ".img": "raw", ".raw": "raw", ".vmdk": "vmdk"}
	checksumLens  = map[string]int{"sha256": 64, "sha512": 128}
)

// importFile is the last segment of the URL's path.
func importFile(rawURL string) string { return cleanFile(urlFileName(rawURL)) }

// urlFileName is the last segment of the URL's decoded path, unsanitised; empty when the URL doesn't parse.
func urlFileName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return pathBase(u)
}

// pathBase is the last segment of u's decoded path, unsanitised.
func pathBase(u *url.URL) string {
	f := path.Base(u.Path)
	if f == "." || f == "/" {
		return ""
	}
	return f
}

// cleanFile makes f safe for a Postgres text column: valid UTF-8, no control characters, at most
// maxImportFile bytes cut on a rune boundary.
func cleanFile(f string) string {
	f = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(f, ""))
	if len(f) > maxImportFile {
		cut := maxImportFile
		for cut > 0 && !utf8.RuneStart(f[cut]) {
			cut--
		}
		f = f[:cut]
	}
	return f
}

// importName is <file name without extension, made name-safe>-<YYYYMMDD-HHMM> in UTC.
func importName(file string, now time.Time) string {
	base := importExtRE.ReplaceAllString(cleanFile(file), "")
	base = strings.Trim(nonNameRE.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if base == "" {
		base = "image"
	}
	base = strings.TrimRight(base[:min(len(base), 63-importSuffixLen)], "-")
	return base + now.UTC().Format("-20060102-1504")
}

// inferFormat returns the given format, else the one the file name's extension names.
// subject names what has the extension in the error: "URL" or "file name".
func inferFormat(file, given, subject string) (string, error) {
	if given != "" {
		switch given {
		case "qcow2", "raw", "vmdk":
			return given, nil
		}
		return "", invalid("format must be qcow2, raw or vmdk")
	}
	// The extension comes from the unsanitised name: truncating a long name must not drop it.
	if format, ok := importFormats[strings.ToLower(path.Ext(file))]; ok {
		return format, nil
	}
	return "", invalid("format is required when the %s doesn't end in .qcow2, .img, .raw or .vmdk", subject)
}

// parseChecksum splits sha256:<hex> or sha512:<hex> and lower-cases the digest; empty is allowed.
func parseChecksum(s string) (alg, digest string, err error) {
	if s == "" {
		return "", "", nil
	}
	alg, digest, _ = strings.Cut(strings.ToLower(s), ":")
	if n, ok := checksumLens[alg]; ok && len(digest) == n {
		if _, err := hex.DecodeString(digest); err == nil {
			return alg, digest, nil
		}
	}
	return "", "", invalid("checksum must be sha256:<hex> or sha512:<hex>")
}

func (s *Service) importMode(ctx context.Context) fetch.Mode { return importModeOf(ctx, s.o.Settings) }

// importModeOf is the admin's image_imports setting; public when there is no store.
func importModeOf(ctx context.Context, st *settings.Store) fetch.Mode {
	if st == nil {
		return fetch.ModePublic
	}
	return settings.ImageImports(ctx, st)
}

// ImportAvailability reports whether the location can import, and when it can't, why in words for the member.
func (s *Service) ImportAvailability(ctx context.Context, locationID int64) (bool, string, error) {
	if s.importMode(ctx) == fetch.ModeOff {
		return false, msgImportOff, nil
	}
	loc, err := s.o.Catalog.GetLocation(ctx, locationID)
	if err != nil {
		return false, "", err
	}
	if loc.ImportStorage == "" {
		return false, msgNoImportStorage, nil
	}
	online, err := s.Available(ctx, locationID)
	if err != nil {
		return false, "", err
	}
	if !online {
		return false, msgNoOnlineNode, nil
	}
	return true, "", nil
}

// importRequest is what Import and Upload both queue: the snapshot's fields and the extras each adds.
type importRequest struct {
	location                         string
	name, file                       string
	format, checksum                 string
	osFlavor, osVersion, description string
	labels                           map[string]string
	deleteProtected                  bool
	// set adds the fields only this kind of import has; check runs under the project lock after quota is reserved.
	set   func(*ent.SnapshotCreate)
	check func(ctx context.Context, etx *ent.Client) error
}

// Import reserves quota and queues import_snapshot, which downloads the image and turns it into a snapshot.
func (s *Service) Import(ctx context.Context, projectID int64, in ImportInput) (Snapshot, actions.Action, error) {
	if s.o.Jobs == nil {
		return Snapshot{}, actions.Action{}, errNoJobs
	}
	mode := s.importMode(ctx)
	if mode == fetch.ModeOff {
		return Snapshot{}, actions.Action{}, errImportDisabled
	}
	if s.o.Box == nil {
		return Snapshot{}, actions.Action{}, errNoBox
	}
	if err := validImportFields(in.Location, in.Name, in.OSFlavor, in.OSVersion, in.Labels); err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	format, err := inferFormat(urlFileName(in.URL), in.Format, "URL")
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	checksum, err := normChecksum(in.Checksum)
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	if err := fetch.CheckURL(ctx, mode, in.URL, s.o.Resolver); err != nil {
		var ue *fetch.URLError
		if errors.As(err, &ue) {
			return Snapshot{}, actions.Action{}, errURLForbidden(ue.Reason)
		}
		return Snapshot{}, actions.Action{}, err
	}
	return s.queueImport(ctx, projectID, importRequest{
		location: in.Location, name: in.Name, file: urlFileName(in.URL), format: format, checksum: checksum,
		osFlavor: in.OSFlavor, osVersion: in.OSVersion, description: in.Description, labels: in.Labels, deleteProtected: in.DeleteProtected,
		set: func(c *ent.SnapshotCreate) {
			c.SetImportURL(s.o.Box.Seal([]byte(in.URL))).SetImportFile(importFile(in.URL))
		},
	})
}

// UploadInput is a request to import a disk image the member uploads to Nebla as a snapshot.
type UploadInput struct {
	// FileName is the uploaded file's name; the default name and format come from it.
	FileName string
	// Size is the file's size in bytes.
	Size int64
	// Location is a location id or name.
	Location string
	// Name defaults to the file name plus -<YYYYMMDD-HHMM> in UTC.
	Name string
	// Format is qcow2, raw or vmdk; empty means infer it from the file name's extension.
	Format string
	// Checksum is sha256:<hex> or sha512:<hex>, optional.
	Checksum                         string
	OSFlavor, OSVersion, Description string
	Labels                           map[string]string
	DeleteProtected                  bool
}

// Upload reserves quota and queues import_snapshot for an image the member sends to Nebla afterwards.
func (s *Service) Upload(ctx context.Context, projectID int64, in UploadInput) (Snapshot, actions.Action, error) {
	if s.o.Jobs == nil {
		return Snapshot{}, actions.Action{}, errNoJobs
	}
	if s.importMode(ctx) == fetch.ModeOff {
		return Snapshot{}, actions.Action{}, errImportDisabled
	}
	if err := validImportFields(in.Location, in.Name, in.OSFlavor, in.OSVersion, in.Labels); err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	file := cleanFile(in.FileName)
	if file == "" {
		return Snapshot{}, actions.Action{}, invalid("file_name is required")
	}
	if in.Size <= 0 {
		return Snapshot{}, actions.Action{}, invalid("size must be greater than 0")
	}
	format, err := inferFormat(in.FileName, in.Format, "file name")
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	checksum, err := normChecksum(in.Checksum)
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	return s.queueImport(ctx, projectID, importRequest{
		location: in.Location, name: in.Name, file: in.FileName, format: format, checksum: checksum,
		osFlavor: in.OSFlavor, osVersion: in.OSVersion, description: in.Description, labels: in.Labels, deleteProtected: in.DeleteProtected,
		set: func(c *ent.SnapshotCreate) {
			c.SetImportUploadSize(in.Size).SetImportUploadSeenAt(s.o.Now()).SetImportFile(file)
		},
		check: func(ctx context.Context, etx *ent.Client) error {
			limit, err := uploadCap(ctx, etx, projectID)
			if err != nil {
				return err
			}
			if in.Size > limit {
				return errImageTooLarge(limit)
			}
			return nil
		},
	})
}

// validImportFields checks the request fields an import and an upload share.
func validImportFields(location, name, osFlavor, osVersion string, labels map[string]string) error {
	if location == "" {
		return invalid("location is required")
	}
	if name != "" {
		if err := validName(name); err != nil {
			return err
		}
	}
	if err := validLabels(labels); err != nil {
		return err
	}
	if !osFactRE.MatchString(osFlavor) {
		return invalid("os_flavor must be at most 32 characters of a-z, 0-9, . and -")
	}
	if !osFactRE.MatchString(osVersion) {
		return invalid("os_version must be at most 32 characters of a-z, 0-9, . and -")
	}
	return nil
}

// normChecksum parses a member's checksum into its stored form; empty stays empty.
func normChecksum(s string) (string, error) {
	alg, digest, err := parseChecksum(s)
	if err != nil || alg == "" {
		return "", err
	}
	return alg + ":" + digest, nil
}

// uploadCap is the most an image may be: the project's remaining snapshot GB, and never more than maxImportBytes.
func uploadCap(ctx context.Context, etx *ent.Client, projectID int64) (int64, error) {
	p, err := etx.Project.Get(ctx, projectID)
	if err != nil {
		return 0, err
	}
	limit := maxImportBytes
	if p.MaxSnapshotGB > 0 {
		u, err := UsageWith(servers.Usage)(ctx, etx, projectID)
		if err != nil {
			return 0, err
		}
		limit = min(limit, int64(max(0, p.MaxSnapshotGB-u.SnapshotGB))*gib)
	}
	return limit, nil
}

// queueImport resolves the location, reserves quota, creates the snapshot and starts import_snapshot.
func (s *Service) queueImport(ctx context.Context, projectID int64, r importRequest) (Snapshot, actions.Action, error) {
	loc, err := s.o.Catalog.LocationByRef(ctx, r.location)
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	ok, reason, err := s.ImportAvailability(ctx, loc.ID)
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	if !ok {
		return Snapshot{}, actions.Action{}, errImportUnavailable(reason)
	}
	name := r.name
	if name == "" {
		name = importName(r.file, s.o.Now())
	}
	labels := r.labels
	if labels == nil {
		labels = map[string]string{}
	}

	var id int64
	var act actions.Action
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		if err := projects.LockProject(ctx, etx, projectID); err != nil {
			return err
		}
		if err := s.o.Projects.ReserveQuota(ctx, etx, projectID, projects.Usage{Snapshots: 1}); err != nil {
			return err
		}
		if r.check != nil {
			if err := r.check(ctx, etx); err != nil {
				return err
			}
		}
		create := etx.Snapshot.Create().SetProjectID(projectID).SetLocationID(loc.ID).SetName(name).
			SetDescription(r.description).SetLabels(labels).SetOsFlavor(r.osFlavor).SetOsVersion(r.osVersion).
			SetSizeGB(0).SetDeleteProtected(r.deleteProtected).SetStatus(snapshot.StatusCreating).
			SetSource(snapshot.SourceImport).SetImportFormat(r.format).SetImportChecksum(r.checksum)
		r.set(create)
		snap, err := create.Save(ctx)
		if err != nil {
			return writeErr(err)
		}
		id = snap.ID
		res := []actions.Resource{{ID: snap.ID, Type: ResourceType}}
		act, err = s.o.Jobs.StartAction(ctx, tx, etx, projectID, KindImportSnapshot, res, func(actionID int64) river.JobArgs {
			return ImportSnapshotArgs{SnapshotID: snap.ID, ActionID: actionID}
		}, nil)
		return err
	})
	if err != nil {
		return Snapshot{}, actions.Action{}, err
	}
	out, err := s.Get(ctx, projectID, id)
	return out, act, err
}
