// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnapshotsListGet(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("GET", "/v1/snapshots", 200, "getSnapshots")
	f.handle("GET", "/v1/snapshots/9", 200, "getSnapshot")
	ss, meta, err := c.Snapshots.List(ctx, SnapshotListOpts{ListOpts: ListOpts{PerPage: 5}, Name: "base", LabelSelector: "env=prod", Status: SnapshotStatusAvailable, Server: "web-1", Location: "lon1", Source: "import"})
	require.NoError(t, err)
	r, _ := f.last()
	q := r.URL.Query()
	assert.Equal(t, "5", q.Get("per_page"))
	assert.Equal(t, "base", q.Get("name"))
	assert.Equal(t, "env=prod", q.Get("label_selector"))
	assert.Equal(t, "available", q.Get("status"))
	assert.Equal(t, "web-1", q.Get("server"))
	assert.Equal(t, "lon1", q.Get("location"))
	assert.Equal(t, "import", q.Get("source"))
	assert.Equal(t, 1, meta.TotalEntries)
	require.Len(t, ss, 1)

	all, err := c.Snapshots.All(ctx, SnapshotListOpts{})
	require.NoError(t, err)
	assert.Len(t, all, 1)

	s, err := c.Snapshots.Get(ctx, 9)
	require.NoError(t, err)
	assert.Equal(t, int64(9), s.ID)
	assert.Equal(t, "golden", s.Description)
	assert.Equal(t, 40, s.Size)
	assert.Equal(t, SnapshotStatusAvailable, s.Status)
	assert.Equal(t, "lon1", s.Location.Name)
	require.NotNil(t, s.Server)
	assert.Equal(t, int64(7), *s.Server)
	assert.Equal(t, "web-1", s.ServerName)
	require.NotNil(t, s.Image)
	assert.Equal(t, "ubuntu-24.04", s.Image.Name)
	assert.Equal(t, "ubuntu", s.OSFlavor)
	assert.Equal(t, "24.04", s.OSVersion)
	require.NotNil(t, s.RestoreKeepsIdentity)
	assert.True(t, *s.RestoreKeepsIdentity)
	assert.Equal(t, map[string]string{"env": "prod"}, s.Labels)
	assert.Equal(t, "server", s.Source)
	assert.Nil(t, s.Import)

	s, err = c.Snapshots.GetByName(ctx, "base")
	require.NoError(t, err)
	assert.Equal(t, int64(9), s.ID)
	_, err = c.Snapshots.GetByName(ctx, "BASE")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestSnapshotCreate(t *testing.T) {
	c, f := newFake(t)
	f.handle("POST", "/v1/snapshots", 201, "postSnapshots")
	res, err := c.Snapshots.Create(context.Background(), SnapshotCreateOpts{Server: "web-1", Name: "base", Description: "golden", Labels: map[string]string{"a": "b"}, ForceStop: true})
	require.NoError(t, err)
	assert.Equal(t, int64(9), res.Snapshot.ID)
	assert.Equal(t, "create_snapshot", res.Action.Command)
	assert.JSONEq(t, `{"server":"web-1","name":"base","description":"golden","labels":{"a":"b"},"force_stop":true}`, bodyString(f))

	_, err = c.Snapshots.Create(context.Background(), SnapshotCreateOpts{Server: "web-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"server":"web-1"}`, bodyString(f))
}

func TestSnapshotImport(t *testing.T) {
	c, f := newFake(t)
	yes := true
	f.handle("POST", "/v1/snapshots", 201, "postSnapshots")
	res, err := c.Snapshots.Import(context.Background(), SnapshotImportOpts{
		URL: "https://example.com/debian-12.qcow2", Location: "lon1", Name: "debian", Format: "qcow2", Checksum: "sha256:abc",
		OSFlavor: "debian", OSVersion: "12", Description: "base", Labels: map[string]string{"a": "b"}, Protection: &ProtectionOpts{Delete: &yes},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(9), res.Snapshot.ID)
	assert.JSONEq(t, `{"url":"https://example.com/debian-12.qcow2","location":"lon1","name":"debian","format":"qcow2","checksum":"sha256:abc","os_flavor":"debian","os_version":"12","description":"base","labels":{"a":"b"},"protection":{"delete":true}}`, bodyString(f))

	_, err = c.Snapshots.Import(context.Background(), SnapshotImportOpts{URL: "https://example.com/a.raw", Location: "lon1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"url":"https://example.com/a.raw","location":"lon1"}`, bodyString(f))
}

func TestSnapshotImportDecode(t *testing.T) {
	c, f := newFake(t)
	f.handle("GET", "/v1/snapshots/10", 200, "getSnapshot_import")
	s, err := c.Snapshots.Get(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, "import", s.Source)
	assert.Equal(t, &SnapshotImport{File: "debian-12.qcow2", Format: "qcow2", Checksum: "sha256:abc123"}, s.Import)
	assert.Nil(t, s.Server)
	assert.Nil(t, s.Image)
}

func TestSnapshotUpdateDelete(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("PUT", "/v1/snapshots/9", 200, "putSnapshot")
	f.handle("DELETE", "/v1/snapshots/9", 200, "deleteSnapshot")
	s, err := c.Snapshots.Update(ctx, 9, SnapshotUpdateOpts{Name: Ptr("n"), Description: Ptr(""), Labels: Ptr(map[string]string{"x": "y"})})
	require.NoError(t, err)
	assert.Equal(t, int64(9), s.ID)
	assert.JSONEq(t, `{"name":"n","description":"","labels":{"x":"y"}}`, bodyString(f))

	a, err := c.Snapshots.Delete(ctx, 9)
	require.NoError(t, err)
	assert.Equal(t, "delete_snapshot", a.Command)
}

func TestSnapshotActions(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("GET", "/v1/snapshots/9/actions", 200, "getSnapshotActions")
	as, _, err := c.Snapshots.Actions(ctx, 9, ActionListOpts{})
	require.NoError(t, err)
	require.Len(t, as, 1)
	all, err := c.Snapshots.AllActions(ctx, 9, ActionListOpts{})
	require.NoError(t, err)
	assert.Len(t, all, 1)
}

// uploadFake serves POST /v1/snapshots and the upload endpoints for size bytes.
type uploadFake struct {
	mu      sync.Mutex
	data    []byte
	size    int64
	puts    []int64
	gets    int
	// getState overrides the state GET reports.
	getState string
	putFunc func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool
}

func (u *uploadFake) install(f *fake, chunkMax int64) {
	f.handleFunc("POST", "/v1/snapshots", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		fix, _ := os.ReadFile("testdata/postSnapshots.json")
		var m map[string]json.RawMessage
		_ = json.Unmarshal(fix, &m)
		m["upload"] = json.RawMessage(fmt.Sprintf(`{"offset":0,"size":%d,"chunk_max":%d}`, u.size, chunkMax))
		_ = json.NewEncoder(w).Encode(m)
	})
	f.handleFunc("GET", "/v1/snapshots/9/upload", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.gets++
		off := int64(len(u.data))
		u.mu.Unlock()
		state := "receiving"
		if off == u.size {
			state = "processing"
		}
		if u.getState != "" {
			state = u.getState
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"offset":%d,"size":%d,"state":%q}`, off, u.size, state)
	})
	f.handleFunc("PUT", "/v1/snapshots/9/upload", func(w http.ResponseWriter, r *http.Request) {
		off, _ := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.putFunc != nil && u.putFunc(w, r, off, body, u) {
			return
		}
		u.puts = append(u.puts, off)
		if off != int64(len(u.data)) {
			apiErr(w, 409, "upload_offset_mismatch")
			return
		}
		u.data = append(u.data, body...)
		state := "receiving"
		if int64(len(u.data)) == u.size {
			state = "processing"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"offset":%d,"size":%d,"state":%q}`, len(u.data), u.size, state)
	})
}

func apiErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":"m"}}`, code)
}

func uploadInput(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.New(rand.NewSource(1)).Read(b)
	return b
}

func TestSnapshotUploadChunks(t *testing.T) {
	c, f := newFake(t)
	in := uploadInput(5 << 20)
	u := &uploadFake{size: int64(len(in))}
	u.install(f, 32<<20)
	var last [2]int64
	res, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{
		FileName: "a.qcow2", Size: int64(len(in)), Location: "lon1", ChunkSize: 2 << 20,
		Progress: func(s, t int64) { last = [2]int64{s, t} },
	}, bytes.NewReader(in))
	require.NoError(t, err)
	assert.Equal(t, int64(9), res.Snapshot.ID)
	assert.Equal(t, []int64{0, 2097152, 4194304}, u.puts)
	assert.Equal(t, in, u.data)
	assert.Equal(t, [2]int64{5242880, 5242880}, last)
}

func TestSnapshotUploadResumes(t *testing.T) {
	noSleep(t)
	c, f := newFake(t)
	in := uploadInput(5 << 20)
	u := &uploadFake{size: int64(len(in))}
	dropped := false
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		if off == 2<<20 && !dropped {
			dropped = true
			u.data = append(u.data, body[:len(body)/2]...)
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return true
		}
		return false
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.qcow2", Size: int64(len(in)), Location: "lon1", ChunkSize: 2 << 20}, bytes.NewReader(in))
	require.NoError(t, err)
	assert.Equal(t, in, u.data)
	assert.GreaterOrEqual(t, u.gets, 1)
}

func TestSnapshotUploadNotReady(t *testing.T) {
	noSleep(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	first := true
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		if first {
			first = false
			w.Header().Set("Retry-After", "0")
			apiErr(w, 409, "upload_not_ready")
			return true
		}
		return false
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.NoError(t, err)
	assert.Equal(t, in, u.data)
}

func TestSnapshotUploadGivesUp(t *testing.T) {
	noSleep(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		apiErr(w, 500, "internal_error")
		return true
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.Error(t, err)
	assert.Equal(t, 5, n)
}

func TestSnapshotUploadAPIError(t *testing.T) {
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		apiErr(w, 422, "image_invalid")
		return true
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	var ae *Error
	require.True(t, errors.As(err, &ae))
	assert.Equal(t, CodeImageInvalid, ae.Code)
	assert.Equal(t, 1, n)
}

func TestSnapshotUploadStatusCancel(t *testing.T) {
	c, f := newFake(t)
	f.handleFunc("GET", "/v1/snapshots/9/upload", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"offset":4,"size":10,"state":"receiving"}`)
	})
	f.handle("DELETE", "/v1/snapshots/9/upload", 204, "")
	st, err := c.Snapshots.UploadStatus(context.Background(), 9)
	require.NoError(t, err)
	assert.Equal(t, UploadStatus{Offset: 4, Size: 10, State: "receiving"}, st)
	require.NoError(t, c.Snapshots.CancelUpload(context.Background(), 9))
}

// noSleep replaces retrySleep for the test and records the waits.
func noSleep(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	old := retrySleep
	retrySleep = func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return ctx.Err() }
	t.Cleanup(func() { retrySleep = old })
	return &waits
}

func TestSnapshotUploadBacksOff(t *testing.T) {
	waits := noSleep(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		if n <= 4 {
			apiErr(w, 500, "internal_error")
			return true
		}
		return false
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}, *waits)
}

func TestSnapshotUploadShortSource(t *testing.T) {
	waits := noSleep(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in)) + 100}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: u.size, Location: "lon1"}, bytes.NewReader(in))
	require.Error(t, err)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Contains(t, err.Error(), "offset 1048576")
	assert.Empty(t, *waits)
	assert.Empty(t, u.puts)
}

// lostLastReply takes the completing chunk and then answers 504, as a proxy that timed out while Proxmox settled.
func lostLastReply(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
	if off+int64(len(body)) == u.size && int64(len(u.data)) == off {
		u.data = append(u.data, body...)
		w.WriteHeader(http.StatusGatewayTimeout)
		return true
	}
	return false
}

func TestSnapshotUploadLostLastReply(t *testing.T) {
	for _, tc := range []struct {
		name     string
		getState string
		snapshot string
		wantErr  bool
	}{
		{"processing", "", "", false},
		{"closed and failed", "closed", "error", true},
		{"closed and finished", "closed", "available", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noSleep(t)
			c, f := newFake(t)
			in := uploadInput(3 << 20)
			u := &uploadFake{size: int64(len(in)), getState: tc.getState, putFunc: lostLastReply}
			u.install(f, 32<<20)
			if tc.snapshot != "" {
				f.handleFunc("GET", "/v1/snapshots/9", func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":9,"name":"a","status":%q,"location":{"id":1,"name":"lon1"},"created":"2026-01-01T00:00:00Z"}`, tc.snapshot)
				})
			}
			var last int64
			_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1", ChunkSize: 2 << 20,
				Progress: func(s, _ int64) { last = s }}, bytes.NewReader(in))
			assert.Equal(t, in, u.data)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrUploadClosed)
				assert.Contains(t, err.Error(), "see the snapshot's action")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, int64(len(in)), last)
		})
	}
}

func TestSnapshotUploadFailedIsFinal(t *testing.T) {
	waits := noSleep(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		apiErr(w, 502, "upload_failed")
		return true
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.ErrorIs(t, err, ErrUploadFailed)
	assert.Equal(t, 1, n)
	assert.Empty(t, *waits)
}

// fakeClock makes retrySleep advance uploadNow instead of waiting.
func fakeClock(t *testing.T) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oldSleep, oldNow := retrySleep, uploadNow
	retrySleep = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
	uploadNow = func() time.Time { return now }
	t.Cleanup(func() { retrySleep, uploadNow = oldSleep, oldNow })
}

func TestSnapshotUploadNotReadyWaitsMinutes(t *testing.T) {
	fakeClock(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		// Ready after 3 minutes of 2-second Retry-Afters: far past the 5-failure budget.
		if n <= 90 {
			w.Header().Set("Retry-After", "2")
			apiErr(w, 409, "upload_not_ready")
			return true
		}
		return false
	}
	u.install(f, 32<<20)
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.NoError(t, err)
	assert.Equal(t, in, u.data)
	assert.Equal(t, 91, n)
}

func TestSnapshotUploadNotReadyGivesUpAfterFourMinutes(t *testing.T) {
	fakeClock(t)
	c, f := newFake(t)
	in := uploadInput(1 << 20)
	u := &uploadFake{size: int64(len(in))}
	n := 0
	u.putFunc = func(w http.ResponseWriter, r *http.Request, off int64, body []byte, u *uploadFake) bool {
		n++
		w.Header().Set("Retry-After", "2")
		apiErr(w, 409, "upload_not_ready")
		return true
	}
	u.install(f, 32<<20)
	start := uploadNow()
	_, err := c.Snapshots.Upload(context.Background(), SnapshotUploadOpts{FileName: "a.raw", Size: int64(len(in)), Location: "lon1"}, bytes.NewReader(in))
	require.ErrorIs(t, err, ErrUploadNotReady)
	assert.Equal(t, 4*time.Minute, uploadNow().Sub(start))
	assert.Equal(t, 121, n)
}
