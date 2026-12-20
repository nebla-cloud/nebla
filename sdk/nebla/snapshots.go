// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// SnapshotStatus is the state of a snapshot.
type SnapshotStatus string

// Snapshot statuses.
const (
	SnapshotStatusCreating  SnapshotStatus = "creating"
	SnapshotStatusAvailable SnapshotStatus = "available"
	SnapshotStatusDeleting  SnapshotStatus = "deleting"
	SnapshotStatusMissing   SnapshotStatus = "missing"
	SnapshotStatusError     SnapshotStatus = "error"
)

// SnapshotImage identifies the image a snapshot's source server used.
type SnapshotImage struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Snapshot is a saved copy of a server's disk.
type Snapshot struct {
	Created     time.Time      `json:"created"`
	Description string         `json:"description"`
	ID          int64          `json:"id"`
	Image       *SnapshotImage `json:"image"`
	// Import is what was imported; nil unless Source is "import".
	Import     *SnapshotImport   `json:"import"`
	Labels     map[string]string `json:"labels"`
	Location   LocationRef       `json:"location"`
	Name       string            `json:"name"`
	OSFlavor   string            `json:"os_flavor"`
	OSVersion  string            `json:"os_version"`
	Protection Protection        `json:"protection"`
	// RestoreKeepsIdentity is nil when the source server is gone.
	RestoreKeepsIdentity *bool `json:"restore_keeps_identity"`
	// Server is the source server's id, nil once it is deleted.
	Server *int64 `json:"server"`
	// ServerName is the source server's name when the snapshot was taken.
	ServerName string `json:"server_name"`
	Size       int    `json:"size"`
	// Source is "server" or "import".
	Source string         `json:"source"`
	Status SnapshotStatus `json:"status"`
}

// SnapshotImport is what an imported snapshot came from.
type SnapshotImport struct {
	Checksum string `json:"checksum"`
	File     string `json:"file"`
	Format   string `json:"format"`
}

func snapshotFromWire(w wire.Snapshot) Snapshot {
	s := Snapshot{
		ID: w.ID, Name: w.Name, Description: w.Description, Labels: map[string]string(w.Labels), Size: w.Size,
		Location: locationRefFromWire(w.Location), Server: w.Server, ServerName: w.ServerName,
		OSFlavor: w.OsFlavor, OSVersion: w.OsVersion, Status: SnapshotStatus(w.Status),
		RestoreKeepsIdentity: w.RestoreKeepsIdentity, Protection: Protection{Delete: w.Protection.Delete}, Created: w.Created,
	}
	s.Source = string(w.Source)
	if w.Import != nil {
		s.Import = &SnapshotImport{Checksum: w.Import.Checksum, File: w.Import.File, Format: string(w.Import.Format)}
	}
	if w.Image != nil {
		s.Image = &SnapshotImage{ID: w.Image.ID, Name: w.Image.Name}
	}
	return s
}

// SnapshotCreateOpts snapshots a server; Name defaults to <server>-<YYYYMMDD-HHMM> in UTC.
type SnapshotCreateOpts struct {
	// Server is a server id or name.
	Server      string
	Name        string
	Description string
	Labels      map[string]string
	// ForceStop powers the server off if it does not shut down in time.
	ForceStop  bool
	Protection *ProtectionOpts
}

// SnapshotImportOpts imports a disk image from a URL as a snapshot.
type SnapshotImportOpts struct {
	// URL is the http(s) address of the image.
	URL string
	// Location is a location id or name.
	Location string
	// Name defaults to the URL's file name plus -<YYYYMMDD-HHMM> in UTC.
	Name string
	// Format is "qcow2", "raw" or "vmdk"; inferred from the URL's extension when empty.
	Format string
	// Checksum is sha256:<hex> or sha512:<hex>.
	Checksum    string
	OSFlavor    string
	OSVersion   string
	Description string
	Labels      map[string]string
	Protection  *ProtectionOpts
}

// SnapshotCreateResult is the outcome of creating a snapshot.
type SnapshotCreateResult struct {
	Action   Action   `json:"action"`
	Snapshot Snapshot `json:"snapshot"`
}

// SnapshotUpdateOpts changes a snapshot; nil fields are not sent, and a non-nil empty Labels clears them.
type SnapshotUpdateOpts struct {
	Name        *string
	Description *string
	Labels      *map[string]string
	Protection  *ProtectionOpts
}

// SnapshotListOpts filters a list of snapshots.
type SnapshotListOpts struct {
	ListOpts
	Name          string
	LabelSelector string
	Status        SnapshotStatus
	// Server is a server id or name.
	Server string
	// Location is a location id or name.
	Location string
	// Source is "server" or "import".
	Source string
}

func (o SnapshotListOpts) values() url.Values {
	q := o.ListOpts.values()
	setIf(q, "name", o.Name)
	setIf(q, "label_selector", o.LabelSelector)
	setIf(q, "status", string(o.Status))
	setIf(q, "server", o.Server)
	setIf(q, "location", o.Location)
	setIf(q, "source", o.Source)
	return q
}

type snapshotCreateBody struct {
	Server      string            `json:"server"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	ForceStop   bool              `json:"force_stop,omitempty"`
	Protection  *ProtectionOpts   `json:"protection,omitempty"`
}

type snapshotImportBody struct {
	URL         string            `json:"url"`
	Location    string            `json:"location"`
	Name        string            `json:"name,omitempty"`
	Format      string            `json:"format,omitempty"`
	Checksum    string            `json:"checksum,omitempty"`
	OSFlavor    string            `json:"os_flavor,omitempty"`
	OSVersion   string            `json:"os_version,omitempty"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Protection  *ProtectionOpts   `json:"protection,omitempty"`
}

type snapshotUpdateBody struct {
	Name        *string            `json:"name,omitempty"`
	Description *string            `json:"description,omitempty"`
	Labels      *map[string]string `json:"labels,omitempty"`
	Protection  *ProtectionOpts    `json:"protection,omitempty"`
}

// SnapshotsService works with snapshots.
type SnapshotsService struct{ c *Client }

func snapshotPath(id int64, suffix string) string {
	return "/snapshots/" + strconv.FormatInt(id, 10) + suffix
}

// List returns one page of snapshots.
func (s *SnapshotsService) List(ctx context.Context, opts SnapshotListOpts) ([]Snapshot, Meta, error) {
	return listPage(ctx, s.c, "/snapshots", opts.values(), "snapshots", snapshotFromWire)
}

// All returns every snapshot matching opts.
func (s *SnapshotsService) All(ctx context.Context, opts SnapshotListOpts) ([]Snapshot, error) {
	return listAll(ctx, s.c, "/snapshots", opts.values(), "snapshots", snapshotFromWire)
}

// Get returns one snapshot.
func (s *SnapshotsService) Get(ctx context.Context, id int64) (*Snapshot, error) {
	var w wire.Snapshot
	if err := s.c.do(ctx, "GET", snapshotPath(id, ""), nil, nil, &w); err != nil {
		return nil, err
	}
	v := snapshotFromWire(w)
	return &v, nil
}

// GetByName returns the snapshot with exactly this name.
func (s *SnapshotsService) GetByName(ctx context.Context, name string) (*Snapshot, error) {
	all := func(ctx context.Context) ([]Snapshot, error) { return s.All(ctx, SnapshotListOpts{Name: name}) }
	return getByName(ctx, all, name, func(v Snapshot) string { return v.Name }, "snapshot")
}

// Create snapshots a server; the returned action runs in the background.
func (s *SnapshotsService) Create(ctx context.Context, opts SnapshotCreateOpts) (SnapshotCreateResult, error) {
	var w struct {
		Snapshot wire.Snapshot `json:"snapshot"`
		Action   wire.Action   `json:"action"`
	}
	if err := s.c.do(ctx, "POST", "/snapshots", nil, snapshotCreateBody(opts), &w); err != nil {
		return SnapshotCreateResult{}, err
	}
	return SnapshotCreateResult{Snapshot: snapshotFromWire(w.Snapshot), Action: actionFromWire(w.Action)}, nil
}

// Import downloads a disk image from a URL as a snapshot; the returned action runs in the background.
func (s *SnapshotsService) Import(ctx context.Context, opts SnapshotImportOpts) (SnapshotCreateResult, error) {
	var w struct {
		Snapshot wire.Snapshot `json:"snapshot"`
		Action   wire.Action   `json:"action"`
	}
	if err := s.c.do(ctx, "POST", "/snapshots", nil, snapshotImportBody(opts), &w); err != nil {
		return SnapshotCreateResult{}, err
	}
	return SnapshotCreateResult{Snapshot: snapshotFromWire(w.Snapshot), Action: actionFromWire(w.Action)}, nil
}

// Update renames a snapshot, changes its description or protection, or replaces its labels.
func (s *SnapshotsService) Update(ctx context.Context, id int64, opts SnapshotUpdateOpts) (*Snapshot, error) {
	opts.Labels = clearable(opts.Labels)
	var w wire.Snapshot
	if err := s.c.do(ctx, "PUT", snapshotPath(id, ""), nil, snapshotUpdateBody(opts), &w); err != nil {
		return nil, err
	}
	v := snapshotFromWire(w)
	return &v, nil
}

// Delete deletes a snapshot and returns the delete action.
func (s *SnapshotsService) Delete(ctx context.Context, id int64) (*Action, error) {
	return actionReply(ctx, s.c, "DELETE", snapshotPath(id, ""), nil)
}

// Actions returns one page of a snapshot's actions.
func (s *SnapshotsService) Actions(ctx context.Context, id int64, opts ActionListOpts) ([]Action, Meta, error) {
	return listPage(ctx, s.c, snapshotPath(id, "/actions"), opts.values(), "actions", actionFromWire)
}

// AllActions returns every action of a snapshot matching opts.
func (s *SnapshotsService) AllActions(ctx context.Context, id int64, opts ActionListOpts) ([]Action, error) {
	return listAll(ctx, s.c, snapshotPath(id, "/actions"), opts.values(), "actions", actionFromWire)
}

// SnapshotUploadOpts uploads a local disk image as a snapshot.
type SnapshotUploadOpts struct {
	// FileName names the image; it gives the default name and, when Format is empty, the format.
	FileName string
	// Size is the file's size in bytes.
	Size int64
	// Location is a location id or name.
	Location    string
	Name        string
	Format      string
	Checksum    string
	OSFlavor    string
	OSVersion   string
	Description string
	Labels      map[string]string
	Protection  *ProtectionOpts
	// ChunkSize is the bytes per request; 0 means 32 MiB. It is capped at the server's limit.
	ChunkSize int64
	// Progress is called after each accepted chunk; it may be nil.
	Progress func(sent, total int64)
}

// UploadStatus is how much of an upload Nebla has taken.
type UploadStatus struct {
	Offset int64 `json:"offset"`
	Size   int64 `json:"size"`
	// State is waiting, receiving, processing or closed.
	State string `json:"state"`
}

type snapshotUploadBody struct {
	Upload      snapshotUploadFile `json:"upload"`
	Location    string             `json:"location"`
	Name        string             `json:"name,omitempty"`
	Format      string             `json:"format,omitempty"`
	Checksum    string             `json:"checksum,omitempty"`
	OSFlavor    string             `json:"os_flavor,omitempty"`
	OSVersion   string             `json:"os_version,omitempty"`
	Description string             `json:"description,omitempty"`
	Labels      map[string]string  `json:"labels,omitempty"`
	Protection  *ProtectionOpts    `json:"protection,omitempty"`
}

type snapshotUploadFile struct {
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
}

const (
	defaultUploadChunk  = 32 << 20
	maxUploadFailures   = 5
	maxUploadRetryAfter = time.Minute
	uploadBackoffBase   = time.Second
	uploadBackoffMax    = 8 * time.Second
	// maxUploadNotReady bounds the wait for upload_not_ready, under the import job's 5-minute window for the
	// first byte.
	maxUploadNotReady = 4 * time.Minute
)

// shortReadError reports that the source held fewer bytes than the declared size; retrying cannot help.
type shortReadError struct{ offset int64 }

func (e *shortReadError) Error() string {
	return fmt.Sprintf("nebla: upload source ended early at offset %d: %v", e.offset, io.ErrUnexpectedEOF)
}

func (e *shortReadError) Unwrap() error { return io.ErrUnexpectedEOF }

// chunkReader turns a premature EOF from the source into a shortReadError.
type chunkReader struct {
	r      io.Reader
	offset int64
	left   int64
}

func (c *chunkReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.left -= int64(n)
	c.offset += int64(n)
	if err == io.EOF && c.left > 0 {
		err = &shortReadError{offset: c.offset}
	}
	return n, err
}

func uploadStatusFromWire(w wire.SnapshotUploadStatus) UploadStatus {
	return UploadStatus{Offset: w.Offset, Size: w.Size, State: string(w.State)}
}

// UploadStatus returns how much of a snapshot's upload Nebla has taken.
func (s *SnapshotsService) UploadStatus(ctx context.Context, id int64) (UploadStatus, error) {
	var w wire.SnapshotUploadStatus
	if err := s.c.do(ctx, "GET", snapshotPath(id, "/upload"), nil, nil, &w); err != nil {
		return UploadStatus{}, err
	}
	return uploadStatusFromWire(w), nil
}

// CancelUpload abandons a snapshot's upload.
func (s *SnapshotsService) CancelUpload(ctx context.Context, id int64) error {
	return s.c.do(ctx, "DELETE", snapshotPath(id, "/upload"), nil, nil, nil)
}

// Upload creates a snapshot from a local image and sends r in sequential chunks, resuming from the
// server's offset after a network error, a 5xx or upload_offset_mismatch. It gives up after 5
// consecutive failures at one offset. It waits out upload_not_ready for up to 4 minutes while the
// import job readies the upload. Other API errors, upload_failed included, are returned as *Error,
// and an upload the server closed after a lost reply is returned as upload_closed. The returned action
// runs in the background once every byte is in.
func (s *SnapshotsService) Upload(ctx context.Context, opts SnapshotUploadOpts, r io.ReaderAt) (SnapshotCreateResult, error) {
	var w struct {
		Snapshot wire.Snapshot `json:"snapshot"`
		Action   wire.Action   `json:"action"`
		Upload   struct {
			Offset   int64 `json:"offset"`
			Size     int64 `json:"size"`
			ChunkMax int64 `json:"chunk_max"`
		} `json:"upload"`
	}
	body := snapshotUploadBody{
		Upload:   snapshotUploadFile{FileName: opts.FileName, Size: opts.Size},
		Location: opts.Location, Name: opts.Name, Format: opts.Format, Checksum: opts.Checksum,
		OSFlavor: opts.OSFlavor, OSVersion: opts.OSVersion, Description: opts.Description,
		Labels: opts.Labels, Protection: opts.Protection,
	}
	if err := s.c.do(ctx, "POST", "/snapshots", nil, body, &w); err != nil {
		return SnapshotCreateResult{}, err
	}
	res := SnapshotCreateResult{Snapshot: snapshotFromWire(w.Snapshot), Action: actionFromWire(w.Action)}
	id := w.Snapshot.ID
	size := w.Upload.Size
	if size == 0 {
		size = opts.Size
	}
	chunk := opts.ChunkSize
	if chunk <= 0 {
		chunk = defaultUploadChunk
	}
	if w.Upload.ChunkMax > 0 && chunk > w.Upload.ChunkMax {
		chunk = w.Upload.ChunkMax
	}
	offset := w.Upload.Offset
	failures := 0
	var notReadySince time.Time
	for offset < size {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		n := min(chunk, size-offset)
		var st wire.SnapshotUploadStatus
		hdr := http.Header{"Upload-Offset": {strconv.FormatInt(offset, 10)}}
		wait, err := s.c.doRaw(ctx, "PUT", snapshotPath(id, "/upload"), hdr, &chunkReader{r: io.NewSectionReader(r, offset, n), offset: offset, left: n}, n, &st)
		if err == nil {
			if st.Offset <= offset || st.Offset > size {
				return res, fmt.Errorf("nebla: upload: server reported offset %d at %d of %d", st.Offset, offset, size)
			}
			failures = 0
			notReadySince = time.Time{}
			offset = st.Offset
			if opts.Progress != nil {
				opts.Progress(offset, size)
			}
			continue
		}
		if cerr := ctx.Err(); cerr != nil {
			return res, cerr
		}
		if !uploadRetryable(err) {
			return res, err
		}
		if errors.Is(err, ErrUploadNotReady) {
			// The import job readies the upload once River runs it, which a busy queue delays: bound the wait by
			// time, not by tries.
			now := uploadNow()
			if notReadySince.IsZero() {
				notReadySince = now
			}
			if now.Sub(notReadySince) >= maxUploadNotReady {
				return res, err
			}
			if wait <= 0 {
				wait = uploadBackoffBase
			}
			if err := retrySleep(ctx, min(wait, maxUploadRetryAfter)); err != nil {
				return res, err
			}
			continue
		}
		failures++
		if failures >= maxUploadFailures {
			return res, err
		}
		if wait <= 0 {
			wait = min(uploadBackoffBase<<(failures-1), uploadBackoffMax)
		}
		if err := retrySleep(ctx, min(wait, maxUploadRetryAfter)); err != nil {
			return res, err
		}
		status, serr := s.UploadStatus(ctx, id)
		if serr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return res, cerr
			}
			var ae *Error
			if errors.As(serr, &ae) && ae.StatusCode < 500 {
				return res, serr
			}
			continue
		}
		switch {
		case status.State == string(wire.SnapshotUploadStatusStateClosed):
			// The PUT's reply was lost, often the completing PUT that waited for Proxmox, and the upload is over:
			// either the import finished meanwhile or the upload failed, and the snapshot's action says why.
			if snap, gerr := s.Get(ctx, id); gerr == nil && snap.Status == SnapshotStatusAvailable {
				if opts.Progress != nil {
					opts.Progress(size, size)
				}
				return res, nil
			}
			return res, errUploadFailedClosed
		case status.State == string(wire.SnapshotUploadStatusStateProcessing) && status.Offset >= size:
			if opts.Progress != nil {
				opts.Progress(size, size)
			}
			return res, nil
		}
		if status.Offset != offset {
			failures = 0
			offset = status.Offset
			if opts.Progress != nil && offset > 0 {
				opts.Progress(offset, size)
			}
		}
	}
	return res, nil
}

// errUploadFailedClosed is what Upload returns when the server closed the upload after a reply was lost.
var errUploadFailedClosed = &Error{StatusCode: http.StatusGone, Code: CodeUploadClosed,
	Message: "the upload failed; see the snapshot's action for why"}

// uploadNow is the clock Upload bounds upload_not_ready by; tests replace it.
var uploadNow = time.Now

// uploadRetryable reports whether a failed chunk is worth resuming from the server's offset.
func uploadRetryable(err error) bool {
	var sr *shortReadError
	if errors.As(err, &sr) {
		return false
	}
	var ae *Error
	if !errors.As(err, &ae) {
		var de *DecodeError
		return !errors.As(err, &de)
	}
	if ae.Code == CodeUploadFailed {
		// Proxmox failed to store the file: the upload is over, though the status is a 502.
		return false
	}
	return ae.StatusCode >= 500 || ae.Code == CodeUploadNotReady || ae.Code == CodeUploadOffsetMismatch
}
