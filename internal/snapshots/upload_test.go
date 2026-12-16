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

package snapshots_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/stretchr/testify/require"
)

// uploadImage is a small qcow2 image whose bytes after the header differ, so a misplaced byte shows.
func uploadImage(n int) []byte {
	b := qcow2(n)
	for i := 80; i < n; i++ {
		b[i] = byte(i * 7)
	}
	return b
}

type uploadEnv struct {
	*env
	u  *snapshots.Uploads
	id int64
}

// newUploadEnv queues an upload of size bytes whose job has picked pve1, and a manager with the idle timeout.
func newUploadEnv(t *testing.T, size int64, idle time.Duration, mod ...func(*snapshots.UploadInput)) *uploadEnv {
	t.Helper()
	e := importJobEnv(t)
	in := snapshots.UploadInput{FileName: "disk.qcow2", Size: size, Location: "eu-1"}
	for _, m := range mod {
		m(&in)
	}
	snap, _, err := e.svc.Upload(context.Background(), e.Project, in)
	require.NoError(t, err)
	e.App.Ent.Snapshot.UpdateOneID(snap.ID).SetImportNode("pve1").SetStorage("local-lvm").SetStep(1).ExecX(context.Background())
	u := snapshots.NewUploads(e.opts(nil), idle)
	t.Cleanup(u.Close)
	return &uploadEnv{env: e, u: u, id: snap.ID}
}

func (ue *uploadEnv) put(offset int64, b []byte) (snapshots.UploadStatus, error) {
	return ue.u.Put(context.Background(), ue.Project, ue.id, offset, bytes.NewReader(b))
}

// uploaded is the bytes the fake Proxmox stored for the upload.
func (ue *uploadEnv) uploaded(t *testing.T) []byte {
	t.Helper()
	row := ue.App.Ent.Snapshot.GetX(context.Background(), ue.id)
	require.NotNil(t, row.ImportVolid)
	b, ok := ue.App.PVE.Volume(*row.ImportVolid)
	require.True(t, ok, "volume %s uploaded", *row.ImportVolid)
	return b
}

func (ue *uploadEnv) requireOutcome(t *testing.T, code string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, f, _ := snapshots.UploadOutcome(ue.u, ue.id)
		return f != nil
	}, 5*time.Second, 5*time.Millisecond)
	done, f, alive := snapshots.UploadOutcome(ue.u, ue.id)
	require.False(t, done)
	require.False(t, alive)
	require.Equal(t, code, f.Code, f.Detail)
}

func sha256Of(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

func TestUploadChunksEndToEnd(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	for _, r := range [][2]int{{0, 1000}, {1000, 2000}} {
		st, err := ue.put(int64(r[0]), data[r[0]:r[1]])
		require.NoError(t, err)
		require.Equal(t, snapshots.UploadStatus{Offset: int64(r[1]), Size: 3000, State: "receiving"}, st)
	}
	st, err := ue.put(2000, data[2000:])
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 3000, Size: 3000, State: "processing"}, st)

	require.Equal(t, data, ue.uploaded(t))
	row := ue.App.Ent.Snapshot.GetX(context.Background(), ue.id)
	require.Equal(t, 2, row.Step, "transfer step saved")
	require.Equal(t, sha256Of(data), row.ImportChecksum)
	done, f, _ := snapshots.UploadOutcome(ue.u, ue.id)
	require.True(t, done)
	require.Nil(t, f)
}

func TestUploadOffsetMismatch(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	_, err := ue.put(0, data[:1000])
	require.NoError(t, err)
	_, err = ue.put(0, data[:1000])
	ae := requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
	require.Equal(t, "the upload is at byte 1000", ae.Msg)
	st, err := ue.put(1000, data[1000:])
	require.NoError(t, err)
	require.Equal(t, "processing", st.State)
	require.Equal(t, data, ue.uploaded(t), "the resent chunk wasn't streamed twice")
}

type failAfter struct {
	r   io.Reader
	err error
}

func (f *failAfter) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		return n, f.err
	}
	return n, err
}

func TestUploadPartialChunkResumes(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	broken := errors.New("connection reset")
	st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, &failAfter{bytes.NewReader(data[:1000]), broken})
	require.ErrorIs(t, err, broken)
	require.Equal(t, int64(1000), st.Offset)
	st, err = ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 1000, Size: 3000, State: "receiving"}, st)
	st, err = ue.put(1000, data[1000:])
	require.NoError(t, err)
	require.Equal(t, "processing", st.State)
	require.Equal(t, data, ue.uploaded(t))
}

func TestUploadConcurrentPut(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	pr, pw := io.Pipe()
	type res struct {
		st  snapshots.UploadStatus
		err error
	}
	first := make(chan res, 1)
	go func() {
		st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, pr)
		first <- res{st, err}
	}()
	_, err := pw.Write(data[:500])
	require.NoError(t, err)
	// The first Put has the first 500 bytes and waits for more.
	require.Eventually(t, func() bool {
		st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
		return err == nil && st.Offset == 500
	}, 5*time.Second, 5*time.Millisecond)
	_, err = ue.put(500, data[500:])
	ae := requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
	require.Equal(t, "the upload is at byte 500", ae.Msg)

	_, err = pw.Write(data[500:])
	require.NoError(t, err)
	require.NoError(t, pw.Close())
	r := <-first
	require.NoError(t, r.err)
	require.Equal(t, "processing", r.st.State)
	require.Equal(t, data, ue.uploaded(t))
}

func TestUploadPastSize(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	_, err := ue.put(0, data[:1000])
	require.NoError(t, err)
	_, err = ue.put(1000, append(data[1000:], "extra"...))
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	// The chunk that went past the end never completed the file; the client resends the tail from the offset.
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, "receiving", st.State)
	require.Less(t, st.Offset, int64(3000))
	st, err = ue.put(st.Offset, data[st.Offset:])
	require.NoError(t, err)
	require.Equal(t, "processing", st.State)
	require.Equal(t, data, ue.uploaded(t))
}

// zeros reads n zero bytes.
func zeros(n int64) io.Reader { return io.LimitReader(zeroReader{}, n) }

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestUploadOversizeChunk(t *testing.T) {
	ue := newUploadEnv(t, 2*snapshots.MaxChunk, time.Minute)
	body := io.MultiReader(bytes.NewReader(qcow2(512)), zeros(snapshots.MaxChunk+1-512))
	st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, body)
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	require.Equal(t, int64(snapshots.MaxChunk), st.Offset, "nothing past the limit entered the stream")
}

func TestUploadNotReady(t *testing.T) {
	e := importJobEnv(t)
	snap, _, err := e.svc.Upload(context.Background(), e.Project, snapshots.UploadInput{FileName: "disk.qcow2", Size: 3000, Location: "eu-1"})
	require.NoError(t, err)
	u := snapshots.NewUploads(e.opts(nil), time.Minute)
	t.Cleanup(u.Close)
	_, err = u.Put(context.Background(), e.Project, snap.ID, 0, bytes.NewReader(uploadImage(3000)))
	requireAPIErr(t, err, http.StatusConflict, "upload_not_ready")
	st, err := u.Status(context.Background(), e.Project, snap.ID)
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 0, Size: 3000, State: "waiting"}, st)
}

func TestUploadBadHeader(t *testing.T) {
	iso := make([]byte, 40000)
	copy(iso[32769:], "CD001")
	ue := newUploadEnv(t, 1<<20, time.Minute)
	_, err := ue.put(0, iso)
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "image_invalid")
	ue.requireOutcome(t, "image_invalid")
	_, err = ue.put(0, iso)
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
}

func TestUploadChecksumMismatch(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute, func(in *snapshots.UploadInput) {
		in.Checksum = "sha256:" + strings.Repeat("0", 64)
	})
	_, err := ue.put(0, data[:1500])
	require.NoError(t, err)
	_, err = ue.put(1500, data[1500:])
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "checksum_mismatch")
	ue.requireOutcome(t, "checksum_mismatch")
	require.Equal(t, 1, ue.App.Ent.Snapshot.GetX(context.Background(), ue.id).Step, "transfer not saved")
}

func TestUploadIdle(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), 50*time.Millisecond)
	_, err := ue.put(0, data[:1000])
	require.NoError(t, err)
	ue.requireOutcome(t, "upload_interrupted")
	_, err = ue.put(1000, data[1000:])
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, "closed", st.State)
}

func TestUploadCancel(t *testing.T) {
	t.Run("mid upload", func(t *testing.T) {
		data := uploadImage(3000)
		ue := newUploadEnv(t, int64(len(data)), time.Minute)
		_, err := ue.put(0, data[:1000])
		require.NoError(t, err)
		require.NoError(t, ue.u.Cancel(context.Background(), ue.Project, ue.id))
		ue.requireOutcome(t, "upload_cancelled")
		_, err = ue.put(1000, data[1000:])
		requireAPIErr(t, err, http.StatusGone, "upload_closed")
	})
	t.Run("before the first chunk", func(t *testing.T) {
		ue := newUploadEnv(t, 3000, time.Minute)
		require.NoError(t, ue.u.Cancel(context.Background(), ue.Project, ue.id))
		ue.requireOutcome(t, "upload_cancelled")
		_, err := ue.put(0, uploadImage(3000))
		requireAPIErr(t, err, http.StatusGone, "upload_closed")
	})
	t.Run("another project's snapshot", func(t *testing.T) {
		ue := newUploadEnv(t, 3000, time.Minute)
		err := ue.u.Cancel(context.Background(), ue.Project+1000, ue.id)
		requireAPIErr(t, err, http.StatusNotFound, "not_found")
	})
}

func TestUploadClosed(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	_, err := ue.put(0, data)
	require.NoError(t, err)
	_, err = ue.put(3000, nil)
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
	done, _, _ := snapshots.UploadOutcome(ue.u, ue.id)
	require.True(t, done)
	// Once the job has the outcome the session is gone; the row still says processing.
	_, err = ue.put(0, data)
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 3000, Size: 3000, State: "processing"}, st)
}

func TestUploadStatusNotFound(t *testing.T) {
	ue := newUploadEnv(t, 3000, time.Minute)
	_, err := ue.u.Status(context.Background(), ue.Project+1000, ue.id)
	requireAPIErr(t, err, http.StatusNotFound, "not_found")
	_, err = ue.u.Put(context.Background(), ue.Project+1000, ue.id, 0, bytes.NewReader(uploadImage(3000)))
	requireAPIErr(t, err, http.StatusNotFound, "not_found")
}

func TestUploadCloseEndsSessions(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	pr, pw := io.Pipe()
	defer pw.Close()
	errc := make(chan error, 1)
	go func() {
		_, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, pr)
		errc <- err
	}()
	_, err := pw.Write(data[:500])
	require.NoError(t, err)
	ue.u.Close()
	ue.requireOutcome(t, "upload_interrupted")
	_ = pw.CloseWithError(errors.New("client gone"))
	require.Error(t, <-errc)
}
