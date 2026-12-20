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

package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"golang.org/x/crypto/ssh"
)

func TestMain(m *testing.M) {
	retryBaseDelay = time.Millisecond
	pollBase = time.Millisecond
	pollMax = 5 * time.Millisecond
	m.Run()
}

const locationsBody = `{"locations":[],"meta":{"pagination":{"page":1,"per_page":50,"total_entries":0}}}`

func stubAPI(t *testing.T, h http.HandlerFunc) (*API, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	a, err := newAPI(Env{HTTPClient: srv.Client()}, Target{Endpoint: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	return a, &n
}

func TestRetryGETOn429ThenOK(t *testing.T) {
	var calls atomic.Int32
	a, n := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || !strings.HasPrefix(r.Header.Get("User-Agent"), "nebla-cli/") {
			t.Errorf("headers=%v", r.Header)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"rate_limited","message":"slow down"}}`)
			return
		}
		fmt.Fprint(w, locationsBody)
	})
	if _, err := a.Locations(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestRetryGETOn503ThenOK(t *testing.T) {
	var calls atomic.Int32
	a, n := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, locationsBody)
	})
	if _, err := a.Locations(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestNoRetryOnPOST(t *testing.T) {
	for name, body := range map[string]string{
		"no body":   "",
		"html body": "<html><body>502 Bad Gateway</body></html>",
	} {
		t.Run(name, func(t *testing.T) {
			status := http.StatusServiceUnavailable
			if body != "" {
				status = http.StatusBadGateway
			}
			a, n := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if body != "" {
					w.Header().Set("Content-Type", "text/html")
				}
				w.WriteHeader(status)
				fmt.Fprint(w, body)
			})
			_, err := a.C.SSHKeys.Create(context.Background(), nebla.SSHKeyCreateOpts{Name: "k", PublicKey: "x"})
			var ne *nebla.Error
			if !errors.As(err, &ne) || ne.StatusCode != status || err.Error() != fmt.Sprintf("unexpected status %d", status) {
				t.Fatalf("err=%v", err)
			}
			if n.Load() != 1 {
				t.Fatalf("requests=%d", n.Load())
			}
		})
	}
}

func TestRetryGivesUpAfterFive(t *testing.T) {
	a, n := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	_, err := a.Locations(context.Background())
	if err == nil || err.Error() != "unexpected status 503" {
		t.Fatalf("err=%v", err)
	}
	if n.Load() != 5 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestAPIErrorDecode(t *testing.T) {
	a, _ := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/locations") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":{"code":"conflict","message":"busy"}}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, "oops")
	})
	_, err := a.C.Locations.Get(context.Background(), 1)
	var ne *nebla.Error
	if !errors.As(err, &ne) || ne.StatusCode != 409 || err.Error() != "busy (conflict)" {
		t.Fatalf("err=%v", err)
	}
	if _, err := a.C.Servers.Get(context.Background(), 1); err == nil || err.Error() != "unexpected status 500" {
		t.Fatalf("err=%v", err)
	}
}

func TestBaseURLNoDoubleSlash(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, locationsBody)
	}))
	defer srv.Close()
	a, err := newAPI(Env{}, Target{Endpoint: srv.URL + "/", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Locations(context.Background()); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/locations" {
		t.Fatalf("path=%q", path)
	}
}

func (h *harness) api() *API {
	h.t.Helper()
	a, err := newAPI(Env{HTTPClient: http.DefaultClient}, Target{Endpoint: h.URL, Token: h.Token})
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

func TestResolveServerNumericName(t *testing.T) {
	h := newHarnessQueueOnly(t)
	s := h.Env.CreateServer("123", nil)
	if s.ServerID == 123 {
		t.Fatal("server id collides with its name")
	}
	got, err := h.api().Server(context.Background(), "123")
	if err != nil || got.ID != s.ServerID {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	byID, err := h.api().Server(context.Background(), fmt.Sprint(s.ServerID))
	if err != nil || byID.Name != "123" {
		t.Fatalf("byID=%+v err=%v", byID, err)
	}
	if _, err := h.api().Server(context.Background(), "ghost"); err == nil || err.Error() != `server "ghost" not found` {
		t.Fatalf("err=%v", err)
	}
}

func TestResolveNotFound(t *testing.T) {
	h := newHarnessQueueOnly(t)
	a := h.api()
	ctx := context.Background()
	if _, err := a.Image(ctx, "nope"); err == nil || err.Error() != `image "nope" not found` {
		t.Fatalf("err=%v", err)
	}
	if _, err := a.SSHKey(ctx, "999"); err == nil || err.Error() != `SSH key "999" not found` {
		t.Fatalf("err=%v", err)
	}
	if img, err := a.Image(ctx, "ubuntu"); err != nil || img.ID != h.Env.Image {
		t.Fatalf("img=%+v err=%v", img, err)
	}
	if st, err := a.ServerType(ctx, fmt.Sprint(h.Env.Type)); err != nil || st.Name != "small" {
		t.Fatalf("st=%+v err=%v", st, err)
	}
	if l, err := a.Location(ctx, "eu-1"); err != nil || l.ID != h.Env.Location {
		t.Fatalf("l=%+v err=%v", l, err)
	}
	if _, err := a.ServerType(ctx, "huge"); err == nil || err.Error() != `server type "huge" not found` {
		t.Fatalf("err=%v", err)
	}
	if _, err := a.Location(ctx, "mars"); err == nil || err.Error() != `location "mars" not found` {
		t.Fatalf("err=%v", err)
	}
}

func TestListAllPages(t *testing.T) {
	h := newHarnessQueueOnly(t)
	for i := range 55 {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		pk, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
		res := h.Env.C.Send(http.MethodPost, "/v1/ssh_keys", map[string]string{"name": fmt.Sprintf("k%d", i), "public_key": key})
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("status=%d", res.StatusCode)
		}
		res.Body.Close()
	}
	keys, err := h.api().SSHKeys(context.Background())
	if err != nil || len(keys) != 55 {
		t.Fatalf("len=%d err=%v", len(keys), err)
	}
	k, err := h.api().SSHKey(context.Background(), "k54")
	if err != nil || k.Name != "k54" {
		t.Fatalf("k=%+v err=%v", k, err)
	}
}

func TestResolveNonJSON200(t *testing.T) {
	a, _ := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>panel</html>")
	})
	_, err := a.Server(context.Background(), "5")
	if err == nil || !strings.Contains(err.Error(), "/v1/servers/5; is the endpoint a Nebla panel?") {
		t.Fatalf("err=%v", err)
	}
	if _, err := a.Locations(context.Background()); err == nil || !strings.Contains(err.Error(), "is the endpoint a Nebla panel?") {
		t.Fatalf("err=%v", err)
	}
}

func TestRetryAfterClamped(t *testing.T) {
	res := &http.Response{Header: http.Header{"Retry-After": {"3600"}}}
	if d := backoff(0, res); d != time.Minute {
		t.Fatalf("d=%s", d)
	}
}

func TestCheckTokenTimeout(t *testing.T) {
	old := tokenCheckTimeout
	tokenCheckTimeout = 50 * time.Millisecond
	defer func() { tokenCheckTimeout = old }()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	err := checkToken(context.Background(), Env{}, Target{Endpoint: srv.URL, Token: "tok"})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

// runStub runs the CLI against a stub panel and returns the exit code, stderr and request count.
func runStub(t *testing.T, h http.HandlerFunc, args ...string) (int, string, int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"NEBLA_ENDPOINT": srv.URL, "NEBLA_TOKEN": "tok"}
	var stdout, stderr strings.Builder
	code := Run(context.Background(), args, Env{
		Stdin:      strings.NewReader(""),
		Stdout:     &stdout,
		Stderr:     &stderr,
		Getenv:     func(k string) string { return env[k] },
		HTTPClient: srv.Client(),
	})
	return code, stderr.String(), n.Load()
}

func TestNonJSON200TopLevelMessage(t *testing.T) {
	code, stderr, _ := runStub(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>panel</html>")
	}, "location", "list")
	want := "error: unexpected response (status 200); is the endpoint a Nebla panel?\n"
	if code != 1 || stderr != want {
		t.Fatalf("code=%d stderr=%q want %q", code, stderr, want)
	}
}

func TestEmpty200NoFollowUp(t *testing.T) {
	code, stderr, n := runStub(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, "server", "describe", "5")
	if code != 1 || !strings.Contains(stderr, "/v1/servers/5; is the endpoint a Nebla panel?") || !strings.HasPrefix(stderr, "error: unexpected response from http://") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if n != 1 {
		t.Fatalf("requests=%d", n)
	}
}

func TestUploadChunkHasNoRequestTimeout(t *testing.T) {
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	defer func() { requestTimeout = old }()
	a, _ := stubAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"snapshot":{"id":9},"action":{"id":1},"upload":{"offset":0,"size":4,"chunk_max":4}}`)
		case r.Method == http.MethodPut:
			// Slower than requestTimeout, as a big chunk on a slow link or the completing PUT is.
			time.Sleep(200 * time.Millisecond)
			fmt.Fprint(w, `{"offset":4,"size":4,"state":"processing"}`)
		default:
			time.Sleep(200 * time.Millisecond)
			fmt.Fprint(w, `{"offset":4,"size":4,"state":"processing"}`)
		}
	})
	_, err := a.C.Snapshots.Upload(context.Background(), nebla.SnapshotUploadOpts{FileName: "a.raw", Size: 4, Location: "lon1"}, strings.NewReader("abcd"))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	// Other requests keep the bound.
	if _, err := a.C.Snapshots.UploadStatus(context.Background(), 9); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("status err=%v", err)
	}
}
