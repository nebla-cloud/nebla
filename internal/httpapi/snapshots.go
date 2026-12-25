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

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"io"
	"net/http"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/snapshots"
)

// snapshotMapper maps snapshots, looking each location up once.
type snapshotMapper struct {
	s    *server
	locs map[int64]apigen.LocationRef
}

func (s *server) snapshotMapper() *snapshotMapper {
	return &snapshotMapper{s: s, locs: map[int64]apigen.LocationRef{}}
}

func (m *snapshotMapper) apiSnapshot(ctx context.Context, v snapshots.Snapshot) (apigen.Snapshot, error) {
	ref, ok := m.locs[v.LocationID]
	if !ok {
		loc, err := m.s.catalog.GetLocation(ctx, v.LocationID)
		if err != nil {
			return apigen.Snapshot{}, err
		}
		ref = apigen.LocationRef{Id: loc.ID, Name: loc.Name, Description: loc.Description}
		m.locs[v.LocationID] = ref
	}
	out := apigen.Snapshot{Id: v.ID, Name: v.Name, Description: v.Description, Labels: v.Labels, Size: v.SizeGB,
		Location: ref,
		Server:   v.ServerID, ServerName: v.ServerName, OsFlavor: v.OSFlavor, OsVersion: v.OSVersion,
		Source: apigen.SnapshotSource(v.Source),
		Status: apigen.SnapshotStatus(v.Status), RestoreKeepsIdentity: v.RestoreKeepsIdentity, Created: v.CreatedAt,
		Protection: apigen.Protection{Delete: v.DeleteProtected}}
	if out.Labels == nil {
		out.Labels = map[string]string{}
	}
	if f := v.Import; f != nil {
		out.Import = &struct {
			Checksum string                      `json:"checksum"`
			File     string                      `json:"file"`
			Format   apigen.SnapshotImportFormat `json:"format"`
		}{Checksum: f.Checksum, File: f.File, Format: apigen.SnapshotImportFormat(f.Format)}
	}
	if v.ImageID != nil {
		out.Image = &struct {
			Id   int64  `json:"id"`
			Name string `json:"name"`
		}{Id: *v.ImageID, Name: v.ImageName}
	}
	return out, nil
}

func (s *server) GetSnapshots(ctx context.Context, req apigen.GetSnapshotsRequestObject) (apigen.GetSnapshotsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	p := req.Params
	page, perPage := pageParams(p.Page, p.PerPage)
	f := snapshots.ListFilter{Name: deref(p.Name), LabelSelector: deref(p.LabelSelector), Status: deref(p.Status),
		Server: deref(p.Server), Location: deref(p.Location)}
	if p.Source != nil {
		f.Source = string(*p.Source)
	}
	vs, total, err := s.snapshots.List(ctx, sc.ProjectID, f, page, perPage)
	if err != nil {
		return nil, err
	}
	out := apigen.GetSnapshots200JSONResponse{Snapshots: make([]apigen.Snapshot, len(vs)), Meta: meta(page, perPage, total)}
	m := s.snapshotMapper()
	for i, v := range vs {
		if out.Snapshots[i], err = m.apiSnapshot(ctx, v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *server) PostSnapshots(ctx context.Context, req apigen.PostSnapshotsRequestObject) (apigen.PostSnapshotsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	b := req.Body
	given := 0
	for _, g := range []bool{b.Server != nil, b.Url != nil, b.Upload != nil} {
		if g {
			given++
		}
	}
	if given != 1 {
		return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", "give exactly one of server, url and upload")
	}
	var labels map[string]string
	if b.Labels != nil {
		labels = *b.Labels
	}
	protected := b.Protection != nil && deref(b.Protection.Delete)
	if b.Server != nil {
		for _, f := range []struct {
			name  string
			given bool
		}{{"location", b.Location != nil}, {"format", b.Format != nil}, {"checksum", b.Checksum != nil},
			{"os_flavor", b.OsFlavor != nil}, {"os_version", b.OsVersion != nil}} {
			if f.given {
				return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", f.name+" is only for imports")
			}
		}
	}
	var v snapshots.Snapshot
	var a actions.Action
	var upload *apigen.SnapshotUpload
	switch {
	case b.Upload != nil:
		if deref(b.ForceStop) {
			return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", "force_stop doesn't apply to an import")
		}
		v, a, err = s.snapshots.Upload(ctx, sc.ProjectID, snapshots.UploadInput{FileName: b.Upload.FileName, Size: b.Upload.Size,
			Location: deref(b.Location), Name: deref(b.Name), Format: string(deref(b.Format)), Checksum: deref(b.Checksum),
			OSFlavor: deref(b.OsFlavor), OSVersion: deref(b.OsVersion), Description: deref(b.Description), Labels: labels, DeleteProtected: protected})
		upload = &apigen.SnapshotUpload{Offset: 0, Size: b.Upload.Size, ChunkMax: snapshots.MaxChunk}
	case b.Url != nil:
		if deref(b.ForceStop) {
			return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", "force_stop doesn't apply to an import")
		}
		v, a, err = s.snapshots.Import(ctx, sc.ProjectID, snapshots.ImportInput{URL: *b.Url, Location: deref(b.Location), Name: deref(b.Name),
			Format: string(deref(b.Format)), Checksum: deref(b.Checksum), OSFlavor: deref(b.OsFlavor), OSVersion: deref(b.OsVersion),
			Description: deref(b.Description), Labels: labels, DeleteProtected: protected})
	default:
		v, a, err = s.snapshots.Create(ctx, sc.ProjectID, snapshots.CreateInput{Server: *b.Server, Name: deref(b.Name),
			Description: deref(b.Description), Labels: labels, ForceStop: deref(b.ForceStop), DeleteProtected: protected})
	}
	if err != nil {
		return nil, err
	}
	snap, err := s.snapshotMapper().apiSnapshot(ctx, v)
	if err != nil {
		return nil, err
	}
	return apigen.PostSnapshots201JSONResponse{Snapshot: snap, Action: apiAction(a), Upload: upload}, nil
}

func (s *server) GetSnapshot(ctx context.Context, req apigen.GetSnapshotRequestObject) (apigen.GetSnapshotResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	v, err := s.snapshots.Get(ctx, sc.ProjectID, req.Id)
	if err != nil {
		return nil, err
	}
	out, err := s.snapshotMapper().apiSnapshot(ctx, v)
	return apigen.GetSnapshot200JSONResponse(out), err
}

func (s *server) PutSnapshot(ctx context.Context, req apigen.PutSnapshotRequestObject) (apigen.PutSnapshotResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	in := snapshots.UpdateInput{Name: req.Body.Name, Description: req.Body.Description}
	if req.Body.Labels != nil {
		l := map[string]string(*req.Body.Labels)
		in.Labels = &l
	}
	if p := req.Body.Protection; p != nil {
		in.DeleteProtected = p.Delete
	}
	v, err := s.snapshots.Update(ctx, sc.ProjectID, req.Id, in)
	if err != nil {
		return nil, err
	}
	out, err := s.snapshotMapper().apiSnapshot(ctx, v)
	return apigen.PutSnapshot200JSONResponse(out), err
}

func (s *server) DeleteSnapshot(ctx context.Context, req apigen.DeleteSnapshotRequestObject) (apigen.DeleteSnapshotResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.snapshots.Delete(ctx, sc.ProjectID, req.Id)
	if err != nil {
		return nil, err
	}
	return apigen.DeleteSnapshot200JSONResponse{Action: apiAction(a)}, nil
}

func (s *server) GetSnapshotActions(ctx context.Context, req apigen.GetSnapshotActionsRequestObject) (apigen.GetSnapshotActionsResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	f, err := actionFilter(req.Params.Status, req.Params.Sort)
	if err != nil {
		return nil, err
	}
	page, perPage := pageParams(req.Params.Page, req.Params.PerPage)
	as, total, err := s.snapshots.Actions(ctx, sc.ProjectID, req.Id, f, page, perPage)
	if err != nil {
		return nil, err
	}
	out := apigen.GetSnapshotActions200JSONResponse{Actions: make([]apigen.Action, len(as)), Meta: meta(page, perPage, total)}
	for i, a := range as {
		out.Actions[i] = apiAction(a)
	}
	return out, nil
}

// uploads is the upload manager, or 503 when the panel runs without one.
func (s *server) uploads() (*snapshots.Uploads, error) {
	if s.deps.Uploads == nil {
		return nil, apierr.New(http.StatusServiceUnavailable, "service_unavailable", "image uploads are not running")
	}
	return s.deps.Uploads, nil
}

func apiUploadStatus(st snapshots.UploadStatus) apigen.SnapshotUploadStatus {
	return apigen.SnapshotUploadStatus{Offset: st.Offset, Size: st.Size, State: apigen.SnapshotUploadStatusState(st.State)}
}

func (s *server) GetSnapshotUpload(ctx context.Context, req apigen.GetSnapshotUploadRequestObject) (apigen.GetSnapshotUploadResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	up, err := s.uploads()
	if err != nil {
		return nil, err
	}
	st, err := up.Status(ctx, sc.ProjectID, req.Id)
	if err != nil {
		return nil, clientGoneIf(ctx, err)
	}
	return apigen.GetSnapshotUpload200JSONResponse(apiUploadStatus(st)), nil
}

func (s *server) PutSnapshotUpload(ctx context.Context, req apigen.PutSnapshotUploadRequestObject) (apigen.PutSnapshotUploadResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	if req.Params.UploadOffset < 0 {
		return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", "Upload-Offset can't be negative")
	}
	if r, ok := ctx.Value(requestKey).(*http.Request); ok && r.ContentLength > snapshots.MaxChunk {
		return nil, apierr.New(http.StatusUnprocessableEntity, "invalid_input", fmt.Sprintf("a chunk can be at most %d bytes", snapshots.MaxChunk))
	}
	up, err := s.uploads()
	if err != nil {
		return nil, err
	}
	body := &errReader{r: req.Body}
	abort, _ := ctx.Value(abortReadKey).(func())
	st, err := up.Put(ctx, sc.ProjectID, req.Id, req.Params.UploadOffset, body, abort)
	if err != nil {
		// The body couldn't be read to the end: the client went away or the connection broke. The offset still
		// moved by what got through, and the client asks for it. Anything else is the panel's fault.
		if body.err != nil && !isAPIError(err) {
			return nil, clientGone(err)
		}
		return nil, clientGoneIf(ctx, err)
	}
	return apigen.PutSnapshotUpload200JSONResponse(apiUploadStatus(st)), nil
}

func (s *server) DeleteSnapshotUpload(ctx context.Context, req apigen.DeleteSnapshotUploadRequestObject) (apigen.DeleteSnapshotUploadResponseObject, error) {
	sc, err := mustScope(ctx)
	if err != nil {
		return nil, err
	}
	up, err := s.uploads()
	if err != nil {
		return nil, err
	}
	// The import's own entry names whoever started it, so this one says who stopped it.
	err = db.InTx(ctx, s.deps.Ent, func(tx *ent.Client) error {
		err := audit.RecordChange(ctx, tx, audit.SnapshotCancelUpload, sc.ProjectID, audit.Resource{Type: snapshots.ResourceType, ID: req.Id})
		if err != nil {
			return err
		}
		return up.Cancel(ctx, sc.ProjectID, req.Id)
	})
	if err != nil {
		return nil, clientGoneIf(ctx, err)
	}
	return apigen.DeleteSnapshotUpload204Response{}, nil
}

// errReader remembers the error that ended a read of the request body.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.err = err
	}
	return n, err
}

func isAPIError(err error) bool {
	var e apierr.E
	var pe *apierr.E
	return errors.As(err, &e) || errors.As(err, &pe)
}

// clientGone is the answer to a request whose client stopped reading or sending; nobody reads it, and it isn't a server fault.
func clientGone(error) error {
	return apierr.New(http.StatusBadRequest, "invalid_input", "the request was interrupted")
}

// clientGoneIf maps a failure caused by the request's own cancelled context to clientGone and passes the rest on.
func clientGoneIf(ctx context.Context, err error) error {
	if !isAPIError(err) && ctx.Err() != nil {
		return clientGone(err)
	}
	return err
}
