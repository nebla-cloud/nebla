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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/nebla-cloud/nebla/internal/cli/apiclient"
	"github.com/nebla-cloud/nebla/sdk/nebla"
)

var (
	retryBaseDelay = 500 * time.Millisecond
	retryMaxDelay  = 5 * time.Second
	retryAfterMax  = time.Minute
	requestTimeout = 30 * time.Second
)

const retryAttempts = 5

// API is the SDK client with the CLI's helpers.
type API struct {
	C *nebla.Client
	// Timeout bounds Wait; zero means no limit.
	Timeout time.Duration
	// endpoint is the normalized endpoint, used in resolver messages.
	endpoint string
	// old serves write calls not yet ported to the SDK.
	old *apiclient.ClientWithResponses
}

func newAPI(env Env, t Target) (*API, error) {
	ep, err := normalizeEndpoint(t.Endpoint)
	if err != nil {
		return nil, err
	}
	base := http.DefaultTransport
	if env.HTTPClient != nil && env.HTTPClient.Transport != nil {
		base = env.HTTPClient.Transport
	}
	hc := &http.Client{Transport: retryTransport{base: base}}
	token := t.Token
	old, err := apiclient.NewClientWithResponses(ep+"/v1",
		apiclient.WithHTTPClient(hc),
		apiclient.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("User-Agent", "nebla-cli/"+Version)
			return nil
		}))
	if err != nil {
		return nil, err
	}
	c := nebla.NewClient(
		nebla.WithEndpoint(ep),
		nebla.WithToken(token),
		nebla.WithUserAgent("nebla-cli/"+Version),
		nebla.WithHTTPClient(hc),
		nebla.WithRetry(nebla.RetryPolicy{MaxAttempts: 1}))
	return &API{C: c, endpoint: ep, old: old}, nil
}

// retryTransport retries GETs on 429, 502, 503, 504 and network errors.
type retryTransport struct{ base http.RoundTripper }

func (t retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(req.Context(), requestTimeout)
		res, err := t.base.RoundTrip(req.WithContext(ctx))
		if err != nil {
			cancel()
		} else {
			res.Body = cancelOnClose{res.Body, cancel}
		}
		if req.Method != http.MethodGet || attempt == retryAttempts-1 || req.Context().Err() != nil || !retryable(res, err) {
			return res, err
		}
		d := backoff(attempt, res)
		if res != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
			res.Body.Close()
		}
		timer := time.NewTimer(d)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
	}
}

func retryable(res *http.Response, err error) bool {
	if err != nil {
		return true
	}
	switch res.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func backoff(attempt int, res *http.Response) time.Duration {
	if res != nil {
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
			return min(time.Duration(s)*time.Second, retryAfterMax)
		}
	}
	d := retryBaseDelay << attempt
	if d > retryMaxDelay {
		d = retryMaxDelay
	}
	return d
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// APIError is an error response from the panel.
type APIError struct {
	Status        int
	Code, Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Code)
}

func apiErr(status int, body []byte) error {
	var e apiclient.Error
	if json.Unmarshal(body, &e) != nil || e.Error.Code == "" {
		return &APIError{Status: status, Message: fmt.Sprintf("unexpected status %d", status)}
	}
	return &APIError{Status: status, Code: e.Error.Code, Message: e.Error.Message}
}

// result returns v for a 2xx response and an APIError otherwise.
func result[T any](status int, body []byte, v *T) (*T, error) {
	if status < 200 || status > 299 {
		return nil, apiErr(status, body)
	}
	if v == nil {
		return nil, fmt.Errorf("unexpected response (status %d); is the endpoint a Nebla panel?", status)
	}
	return v, nil
}

// Servers lists every server matching opts.
func (a *API) Servers(ctx context.Context, opts nebla.ServerListOpts) ([]nebla.Server, error) {
	return a.C.Servers.All(ctx, opts)
}

// SSHKeys lists every SSH key.
func (a *API) SSHKeys(ctx context.Context) ([]nebla.SSHKey, error) {
	return a.C.SSHKeys.All(ctx)
}

// Images lists every image, only those in location when it is set.
func (a *API) Images(ctx context.Context, location string) ([]nebla.Image, error) {
	return a.C.Images.All(ctx, nebla.ImageListOpts{Location: location})
}

// ServerTypes lists every server type.
func (a *API) ServerTypes(ctx context.Context) ([]nebla.ServerType, error) {
	return a.C.ServerTypes.All(ctx)
}

// Locations lists every location.
func (a *API) Locations(ctx context.Context) ([]nebla.Location, error) {
	return a.C.Locations.All(ctx)
}

// Firewalls lists every firewall.
func (a *API) Firewalls(ctx context.Context) ([]nebla.Firewall, error) {
	return a.C.Firewalls.All(ctx, nebla.FirewallListOpts{})
}

// Volumes lists every volume matching opts.
func (a *API) Volumes(ctx context.Context, opts nebla.VolumeListOpts) ([]nebla.Volume, error) {
	return a.C.Volumes.All(ctx, opts)
}

// FloatingIPs lists every floating IP matching opts.
func (a *API) FloatingIPs(ctx context.Context, opts nebla.FloatingIPListOpts) ([]nebla.FloatingIP, error) {
	return a.C.FloatingIPs.All(ctx, opts)
}

// Networks lists every private network matching opts.
func (a *API) Networks(ctx context.Context, opts nebla.NetworkListOpts) ([]nebla.Network, error) {
	return a.C.Networks.All(ctx, opts)
}

// PrimaryIPs lists every primary IP matching opts.
func (a *API) PrimaryIPs(ctx context.Context, opts nebla.PrimaryIPListOpts) ([]nebla.PrimaryIP, error) {
	return a.C.PrimaryIPs.All(ctx, opts)
}

// Snapshots lists every snapshot matching opts.
func (a *API) Snapshots(ctx context.Context, opts nebla.SnapshotListOpts) ([]nebla.Snapshot, error) {
	return a.C.Snapshots.All(ctx, opts)
}

// resolve tries ref as an id when it is a positive integer, then as a name.
func resolve[T any](ref, kind, path string, a *API, byID func(int64) (*T, error), byName func(string) (*T, error)) (T, error) {
	var zero T
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		v, err := byID(id)
		var apiErr *nebla.Error
		var decErr *nebla.DecodeError
		switch {
		case err == nil:
			return *v, nil
		case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
		case errors.As(err, &decErr):
			return zero, fmt.Errorf("unexpected response from %s/v1/%s/%d; is the endpoint a Nebla panel?", a.endpoint, path, id)
		default:
			return zero, err
		}
	}
	v, err := byName(ref)
	if err != nil {
		return zero, err
	}
	if v == nil {
		return zero, fmt.Errorf("%s %q not found", kind, ref)
	}
	return *v, nil
}

func named[T any](items []T, name func(T) string, ref string) *T {
	for i := range items {
		if name(items[i]) == ref {
			return &items[i]
		}
	}
	return nil
}

// Server finds a server by id or name.
func (a *API) Server(ctx context.Context, ref string) (nebla.Server, error) {
	return resolve(ref, "server", "servers", a, func(id int64) (*nebla.Server, error) {
		return a.C.Servers.Get(ctx, id)
	}, func(name string) (*nebla.Server, error) {
		list, err := a.Servers(ctx, nebla.ServerListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		return named(list, func(s nebla.Server) string { return s.Name }, name), nil
	})
}

// SSHKey finds an SSH key by id or name.
func (a *API) SSHKey(ctx context.Context, ref string) (nebla.SSHKey, error) {
	return resolve(ref, "SSH key", "ssh_keys", a, func(id int64) (*nebla.SSHKey, error) {
		return a.C.SSHKeys.Get(ctx, id)
	}, func(name string) (*nebla.SSHKey, error) {
		list, err := a.SSHKeys(ctx)
		if err != nil {
			return nil, err
		}
		return named(list, func(k nebla.SSHKey) string { return k.Name }, name), nil
	})
}

// Image finds an image by id or name.
func (a *API) Image(ctx context.Context, ref string) (nebla.Image, error) {
	return resolve(ref, "image", "images", a, func(id int64) (*nebla.Image, error) {
		return a.C.Images.Get(ctx, id)
	}, func(name string) (*nebla.Image, error) {
		list, err := a.Images(ctx, "")
		if err != nil {
			return nil, err
		}
		return named(list, func(i nebla.Image) string { return i.Name }, name), nil
	})
}

// ServerType finds a server type by id or name.
func (a *API) ServerType(ctx context.Context, ref string) (nebla.ServerType, error) {
	return resolve(ref, "server type", "server_types", a, func(id int64) (*nebla.ServerType, error) {
		return a.C.ServerTypes.Get(ctx, id)
	}, func(name string) (*nebla.ServerType, error) {
		list, err := a.ServerTypes(ctx)
		if err != nil {
			return nil, err
		}
		return named(list, func(s nebla.ServerType) string { return s.Name }, name), nil
	})
}

// Location finds a location by id or name.
func (a *API) Location(ctx context.Context, ref string) (nebla.Location, error) {
	return resolve(ref, "location", "locations", a, func(id int64) (*nebla.Location, error) {
		return a.C.Locations.Get(ctx, id)
	}, func(name string) (*nebla.Location, error) {
		list, err := a.Locations(ctx)
		if err != nil {
			return nil, err
		}
		return named(list, func(l nebla.Location) string { return l.Name }, name), nil
	})
}

// Firewall finds a firewall by id or name.
func (a *API) Firewall(ctx context.Context, ref string) (nebla.Firewall, error) {
	return resolve(ref, "firewall", "firewalls", a, func(id int64) (*nebla.Firewall, error) {
		return a.C.Firewalls.Get(ctx, id)
	}, func(name string) (*nebla.Firewall, error) {
		list, err := a.Firewalls(ctx)
		if err != nil {
			return nil, err
		}
		return named(list, func(f nebla.Firewall) string { return f.Name }, name), nil
	})
}

// Volume finds a volume by id or name.
func (a *API) Volume(ctx context.Context, ref string) (nebla.Volume, error) {
	return resolve(ref, "volume", "volumes", a, func(id int64) (*nebla.Volume, error) {
		return a.C.Volumes.Get(ctx, id)
	}, func(name string) (*nebla.Volume, error) {
		list, err := a.Volumes(ctx, nebla.VolumeListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		return named(list, func(v nebla.Volume) string { return v.Name }, name), nil
	})
}

// FloatingIP finds a floating IP by id, name or address.
func (a *API) FloatingIP(ctx context.Context, ref string) (nebla.FloatingIP, error) {
	return resolve(ref, "floating IP", "floating_ips", a, func(id int64) (*nebla.FloatingIP, error) {
		return a.C.FloatingIPs.Get(ctx, id)
	}, func(name string) (*nebla.FloatingIP, error) {
		list, err := a.FloatingIPs(ctx, nebla.FloatingIPListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		if f := named(list, func(f nebla.FloatingIP) string { return f.Name }, name); f != nil {
			return f, nil
		}
		all, err := a.FloatingIPs(ctx, nebla.FloatingIPListOpts{})
		if err != nil {
			return nil, err
		}
		return named(all, func(f nebla.FloatingIP) string { return f.IP }, name), nil
	})
}

// Network finds a private network by id or name.
func (a *API) Network(ctx context.Context, ref string) (nebla.Network, error) {
	return resolve(ref, "network", "networks", a, func(id int64) (*nebla.Network, error) {
		return a.C.Networks.Get(ctx, id)
	}, func(name string) (*nebla.Network, error) {
		list, err := a.Networks(ctx, nebla.NetworkListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		return named(list, func(n nebla.Network) string { return n.Name }, name), nil
	})
}

// PrimaryIP finds a primary IP by id, name or address.
func (a *API) PrimaryIP(ctx context.Context, ref string) (nebla.PrimaryIP, error) {
	return resolve(ref, "primary IP", "primary_ips", a, func(id int64) (*nebla.PrimaryIP, error) {
		return a.C.PrimaryIPs.Get(ctx, id)
	}, func(name string) (*nebla.PrimaryIP, error) {
		list, err := a.PrimaryIPs(ctx, nebla.PrimaryIPListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		if p := named(list, func(p nebla.PrimaryIP) string { return p.Name }, name); p != nil {
			return p, nil
		}
		all, err := a.PrimaryIPs(ctx, nebla.PrimaryIPListOpts{})
		if err != nil {
			return nil, err
		}
		return named(all, func(p nebla.PrimaryIP) string { return p.IP }, name), nil
	})
}

// Snapshot finds a snapshot by id or name.
func (a *API) Snapshot(ctx context.Context, ref string) (nebla.Snapshot, error) {
	return resolve(ref, "snapshot", "snapshots", a, func(id int64) (*nebla.Snapshot, error) {
		return a.C.Snapshots.Get(ctx, id)
	}, func(name string) (*nebla.Snapshot, error) {
		list, err := a.Snapshots(ctx, nebla.SnapshotListOpts{Name: name})
		if err != nil {
			return nil, err
		}
		return named(list, func(v nebla.Snapshot) string { return v.Name }, name), nil
	})
}
