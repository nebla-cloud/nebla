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
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/pve"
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
	return ue.u.Put(context.Background(), ue.Project, ue.id, offset, bytes.NewReader(b), nil)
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
	st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, &failAfter{bytes.NewReader(data[:1000]), broken}, nil)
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
		st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, pr, nil)
		first <- res{st, err}
	}()
	_, err := pw.Write(data[:500])
	require.NoError(t, err)
	// The first Put has the first 500 bytes and waits for more.
	require.Eventually(t, func() bool {
		st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
		return err == nil && st.Offset == 500
	}, 5*time.Second, 5*time.Millisecond)
	// Requests for other offsets are refused and leave the first alone.
	for _, off := range []int64{0, 1000} {
		_, err = ue.put(off, data[off:])
		ae := requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
		require.Equal(t, "the upload is at byte 500", ae.Msg)
	}

	_, err = pw.Write(data[500:])
	require.NoError(t, err)
	require.NoError(t, pw.Close())
	r := <-first
	require.NoError(t, r.err)
	require.Equal(t, "processing", r.st.State)
	require.Equal(t, data, ue.uploaded(t))
}

// stuckBody gives data and then blocks, as a dead connection does, until abort.
type stuckBody struct {
	data    io.Reader
	aborted chan struct{}
	once    sync.Once
}

func newStuckBody(data []byte) *stuckBody {
	return &stuckBody{data: bytes.NewReader(data), aborted: make(chan struct{})}
}

func (b *stuckBody) abort() { b.once.Do(func() { close(b.aborted) }) }

func (b *stuckBody) Read(p []byte) (int, error) {
	if n, _ := b.data.Read(p); n > 0 {
		return n, nil
	}
	<-b.aborted
	return 0, os.ErrDeadlineExceeded
}

type putResult struct {
	st  snapshots.UploadStatus
	err error
}

// putStuck starts a PUT at 0 that hands on b and then blocks reading its body.
func (ue *uploadEnv) putStuck(t *testing.T, b []byte) <-chan putResult {
	t.Helper()
	body := newStuckBody(b)
	t.Cleanup(body.abort)
	out := make(chan putResult, 1)
	go func() {
		st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, body, body.abort)
		out <- putResult{st, err}
	}()
	require.Eventually(t, func() bool {
		st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
		return err == nil && st.Offset == int64(len(b))
	}, 5*time.Second, 5*time.Millisecond)
	return out
}

func requireReturns(t *testing.T, c <-chan putResult) putResult {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked PUT didn't return")
		return putResult{}
	}
}

func TestUploadResendTakesOverDeadPut(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	first := ue.putStuck(t, data[:500])
	st, err := ue.put(500, data[500:])
	require.NoError(t, err)
	require.Equal(t, "processing", st.State)
	r := requireReturns(t, first)
	requireAPIErr(t, r.err, http.StatusConflict, "upload_offset_mismatch")
	require.Equal(t, data, ue.uploaded(t))
}

// Two resends race for a dead PUT's place: whichever wins, no byte is fed twice.
func TestUploadRacingResends(t *testing.T) {
	data := uploadImage(300000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	first := ue.putStuck(t, data[:500])
	out := make(chan putResult, 4)
	for range cap(out) {
		go func() {
			st, err := ue.put(500, data[500:])
			out <- putResult{st, err}
		}()
	}
	requireReturns(t, first)
	for range cap(out) {
		if r := requireReturns(t, out); r.err != nil {
			requireAPIErr(t, r.err, http.StatusConflict, "upload_offset_mismatch")
		}
	}
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	if st.State == "receiving" {
		_, err = ue.put(st.Offset, data[st.Offset:])
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		done, _, _ := snapshots.UploadOutcome(ue.u, ue.id)
		return done
	}, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, data, ue.uploaded(t))
}

func TestUploadEndUnblocksDeadPut(t *testing.T) {
	data := uploadImage(3000)
	for name, tc := range map[string]struct {
		idle time.Duration
		end  func(t *testing.T, ue *uploadEnv)
		code string
	}{
		"close": {time.Minute, func(_ *testing.T, ue *uploadEnv) { ue.u.Close() }, "upload_interrupted"},
		"idle":  {300 * time.Millisecond, func(*testing.T, *uploadEnv) {}, "upload_interrupted"},
		"cancel": {time.Minute, func(t *testing.T, ue *uploadEnv) {
			require.NoError(t, ue.u.Cancel(context.Background(), ue.Project, ue.id))
		}, "upload_cancelled"},
	} {
		t.Run(name, func(t *testing.T) {
			ue := newUploadEnv(t, int64(len(data)), tc.idle)
			first := ue.putStuck(t, data[:500])
			tc.end(t, ue)
			r := requireReturns(t, first)
			requireAPIErr(t, r.err, http.StatusGone, tc.code)
			require.Equal(t, int64(500), r.st.Offset)
		})
	}
}

type impostorKey struct{}

// Another project's PUT is opening the snapshot's session when the owner's requests arrive: only the impostor gets 404.
func TestUploadForeignPutDoesNotRefuseOwner(t *testing.T) {
	data := uploadImage(3000)
	for name, own := range map[string]func(ue *uploadEnv) error{
		"put": func(ue *uploadEnv) error { _, err := ue.put(0, data); return err },
		"get": func(ue *uploadEnv) error {
			_, err := ue.u.Status(context.Background(), ue.Project, ue.id)
			return err
		},
		"cancel": func(ue *uploadEnv) error { return ue.u.Cancel(context.Background(), ue.Project, ue.id) },
	} {
		t.Run(name, func(t *testing.T) {
			ue := newUploadEnv(t, int64(len(data)), time.Minute)
			opening, resume := make(chan struct{}), make(chan struct{})
			ue.App.Ent.Snapshot.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
				return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
					if ctx.Value(impostorKey{}) != nil {
						close(opening)
						<-resume
					}
					return next.Query(ctx, q)
				})
			}))
			foreign := make(chan error, 1)
			go func() {
				ctx := context.WithValue(context.Background(), impostorKey{}, true)
				_, err := ue.u.Put(ctx, ue.Project+1000, ue.id, 0, bytes.NewReader(data), nil)
				foreign <- err
			}()
			<-opening
			owner := make(chan error, 1)
			go func() { owner <- own(ue) }()
			select {
			case err := <-owner:
				t.Fatalf("the owner didn't wait for the impostor: %v", err)
			case <-time.After(50 * time.Millisecond):
			}
			close(resume)
			requireAPIErr(t, <-foreign, http.StatusNotFound, "not_found")
			require.NoError(t, <-owner)
			// With the owner's session in place a foreign PUT is still refused.
			_, err := ue.u.Put(context.Background(), ue.Project+1000, ue.id, 0, bytes.NewReader(data), nil)
			requireAPIErr(t, err, http.StatusNotFound, "not_found")
		})
	}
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
	st, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, body, nil)
	requireAPIErr(t, err, http.StatusUnprocessableEntity, "invalid_input")
	require.Equal(t, int64(snapshots.MaxChunk), st.Offset, "nothing past the limit entered the stream")
}

func TestUploadNotReady(t *testing.T) {
	e := importJobEnv(t)
	snap, _, err := e.svc.Upload(context.Background(), e.Project, snapshots.UploadInput{FileName: "disk.qcow2", Size: 3000, Location: "eu-1"})
	require.NoError(t, err)
	u := snapshots.NewUploads(e.opts(nil), time.Minute)
	t.Cleanup(u.Close)
	_, err = u.Put(context.Background(), e.Project, snap.ID, 0, bytes.NewReader(uploadImage(3000)), nil)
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
	// A resend of the last chunk learns that every byte is in.
	_, err = ue.put(0, data)
	ae := requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
	require.Equal(t, "the upload is at byte 3000", ae.Msg)
	done, _, _ := snapshots.UploadOutcome(ue.u, ue.id)
	require.True(t, done)
	// Once the job has the outcome the session is gone; the row still says processing.
	_, err = ue.put(0, data)
	requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 3000, Size: 3000, State: "processing"}, st)
	// A failed snapshot's upload is closed.
	ue.App.Ent.Snapshot.UpdateOneID(ue.id).SetStatus(snapshot.StatusError).ExecX(context.Background())
	_, err = ue.put(3000, nil)
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
}

// gatedPVE stalls an upload: Proxmox takes only the first allow bytes until release closes, and the upload returns
// only once settle closes.
type gatedPVE struct {
	pve.Client
	allow   int64
	release chan struct{}
	settle  chan struct{}
}

func (g *gatedPVE) UploadImport(ctx context.Context, node, storage, filename string, r io.Reader, size int64) error {
	err := g.Client.UploadImport(ctx, node, storage, filename, &gatedReader{ctx: ctx, r: r, g: g}, size)
	select {
	case <-g.settle:
	case <-ctx.Done():
	}
	return err
}

type gatedReader struct {
	ctx context.Context
	r   io.Reader
	g   *gatedPVE
	n   int64
}

func (r *gatedReader) Read(p []byte) (int, error) {
	if r.n >= r.g.allow {
		select {
		case <-r.g.release:
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	} else {
		p = p[:min(int64(len(p)), r.g.allow-r.n)]
	}
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err
}

// newGatedUploadEnv is newUploadEnv whose Proxmox goes through g.
func newGatedUploadEnv(t *testing.T, size int64, g *gatedPVE) *uploadEnv {
	t.Helper()
	ue := newUploadEnv(t, size, time.Minute)
	o := snapshots.SetPVEFor(ue.opts(nil), func(ctx context.Context, locationID int64) (pve.Client, error) {
		pc, err := ue.App.Catalog.ProxmoxFor(ctx, locationID)
		if err != nil {
			return nil, err
		}
		g.Client = pc
		return g, nil
	})
	ue.u = snapshots.NewUploads(o, time.Minute)
	t.Cleanup(ue.u.Close)
	return ue
}

func TestUploadResendWhileSettling(t *testing.T) {
	data := uploadImage(3000)
	g := &gatedPVE{allow: 1 << 30, release: make(chan struct{}), settle: make(chan struct{})}
	ue := newGatedUploadEnv(t, int64(len(data)), g)
	_, err := ue.put(0, data[:2000])
	require.NoError(t, err)
	type res struct {
		st  snapshots.UploadStatus
		err error
	}
	last := make(chan res, 1)
	go func() {
		st, err := ue.put(2000, data[2000:])
		last <- res{st, err}
	}()
	require.Eventually(t, func() bool {
		st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
		return err == nil && st.State == "processing"
	}, 5*time.Second, 5*time.Millisecond)
	// The client gave up waiting and resends the last chunk while Proxmox settles.
	_, err = ue.put(2000, data[2000:])
	ae := requireAPIErr(t, err, http.StatusConflict, "upload_offset_mismatch")
	require.Equal(t, "the upload is at byte 3000", ae.Msg)
	_, _, alive := snapshots.UploadOutcome(ue.u, ue.id)
	require.True(t, alive, "no outcome yet")

	close(g.settle)
	r := <-last
	require.NoError(t, r.err)
	require.Equal(t, "processing", r.st.State)
	require.Equal(t, data, ue.uploaded(t))
}

func TestUploadPutContextCancelledMidWrite(t *testing.T) {
	data := uploadImage(3000)
	g := &gatedPVE{allow: 1000, release: make(chan struct{}), settle: make(chan struct{})}
	close(g.settle)
	ue := newGatedUploadEnv(t, int64(len(data)), g)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := ue.u.Put(ctx, ue.Project, ue.id, 0, bytes.NewReader(data), nil)
		errc <- err
	}()
	// Proxmox took 1000 bytes and reads no more; the PUT is blocked handing on the rest.
	require.Eventually(t, func() bool {
		st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
		return err == nil && st.Offset == 1000
	}, 5*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("Put didn't return after its context ended")
	}
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, snapshots.UploadStatus{Offset: 1000, Size: 3000, State: "receiving"}, st)

	close(g.release)
	st, err = ue.put(1000, data[1000:])
	require.NoError(t, err)
	require.Equal(t, "processing", st.State)
	require.Equal(t, data, ue.uploaded(t))
}

func TestUploadLostSessionAfterRestart(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	_, err := ue.put(0, data[:1000])
	require.NoError(t, err)
	volid := *ue.App.Ent.Snapshot.GetX(context.Background(), ue.id).ImportVolid
	// The panel restarts: a new manager has no session for the upload.
	ue.u.Close()
	ue.u = snapshots.NewUploads(ue.opts(nil), time.Minute)
	t.Cleanup(ue.u.Close)
	vols := ue.importVolumes(t)

	_, err = ue.put(0, data)
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
	_, err = ue.put(1000, data[1000:])
	requireAPIErr(t, err, http.StatusGone, "upload_closed")
	st, err := ue.u.Status(context.Background(), ue.Project, ue.id)
	require.NoError(t, err)
	require.Equal(t, "closed", st.State)
	row := ue.App.Ent.Snapshot.GetX(context.Background(), ue.id)
	require.Equal(t, volid, *row.ImportVolid, "left for the job to clean up")
	require.Equal(t, vols, ue.importVolumes(t), "volumes untouched")
}

func TestUploadStatusNotFound(t *testing.T) {
	ue := newUploadEnv(t, 3000, time.Minute)
	_, err := ue.u.Status(context.Background(), ue.Project+1000, ue.id)
	requireAPIErr(t, err, http.StatusNotFound, "not_found")
	_, err = ue.u.Put(context.Background(), ue.Project+1000, ue.id, 0, bytes.NewReader(uploadImage(3000)), nil)
	requireAPIErr(t, err, http.StatusNotFound, "not_found")
}

func TestUploadCloseEndsSessions(t *testing.T) {
	data := uploadImage(3000)
	ue := newUploadEnv(t, int64(len(data)), time.Minute)
	pr, pw := io.Pipe()
	defer pw.Close()
	errc := make(chan error, 1)
	go func() {
		_, err := ue.u.Put(context.Background(), ue.Project, ue.id, 0, pr, nil)
		errc <- err
	}()
	_, err := pw.Write(data[:500])
	require.NoError(t, err)
	ue.u.Close()
	ue.requireOutcome(t, "upload_interrupted")
	_ = pw.CloseWithError(errors.New("client gone"))
	require.Error(t, <-errc)
}
