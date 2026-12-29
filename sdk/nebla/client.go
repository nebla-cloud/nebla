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
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// Version is the SDK version.
const Version = "0.7.1"

// Client talks to a Nebla panel.
type Client struct {
	endpoint  string
	token     string
	userAgent string
	hc        *http.Client
	retry     RetryPolicy
	httpc     *http.Client
	// rawc is httpc without the retrying transport, for bodies that cannot be replayed.
	rawc *http.Client

	// Actions lists and waits for actions.
	Actions *ActionsService
	// Locations lists locations.
	Locations *LocationsService
	// Apps lists the apps a server can be created with.
	Apps *AppsService
	// ServerTypes lists server types.
	ServerTypes *ServerTypesService
	// Images lists images.
	Images *ImagesService
	// SSHKeys manages SSH keys.
	SSHKeys *SSHKeysService
	// Servers manages servers.
	Servers *ServersService
	// Backups manages server backups.
	Backups *BackupsService
	// Volumes manages volumes.
	Volumes *VolumesService
	// Snapshots manages snapshots.
	Snapshots *SnapshotsService
	// Networks manages private networks.
	Networks *NetworksService
	// PlacementGroups manages placement groups.
	PlacementGroups *PlacementGroupsService
	// Firewalls manages firewalls.
	Firewalls *FirewallsService
	// FloatingIPs manages floating IPs.
	FloatingIPs *FloatingIPsService
	// PrimaryIPs manages primary IPs.
	PrimaryIPs *PrimaryIPsService
}

// Option configures a Client.
type Option func(*Client)

// WithEndpoint sets the panel URL, e.g. https://panel.example.
func WithEndpoint(u string) Option { return func(c *Client) { c.endpoint = u } }

// WithToken sets the API token.
func WithToken(t string) Option { return func(c *Client) { c.token = t } }

// WithUserAgent prefixes the SDK user agent with p.
func WithUserAgent(p string) Option { return func(c *Client) { c.userAgent = p } }

// WithHTTPClient sets the HTTP client used for requests.
func WithHTTPClient(hc *http.Client) Option { return func(c *Client) { c.hc = hc } }

// WithRetry sets the retry policy.
func WithRetry(p RetryPolicy) Option { return func(c *Client) { c.retry = p } }

// NewClient returns a Client configured by opts.
func NewClient(opts ...Option) *Client {
	c := &Client{retry: DefaultRetryPolicy}
	for _, o := range opts {
		o(c)
	}
	base := http.DefaultClient
	if c.hc != nil {
		base = c.hc
	}
	hc := *base
	rt := hc.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	raw := hc
	raw.Transport = rt
	c.rawc = &raw
	hc.Transport = retryTransport{base: rt, policy: c.retry}
	c.httpc = &hc
	c.Actions = &ActionsService{c: c}
	c.Locations = &LocationsService{c: c}
	c.Apps = &AppsService{c: c}
	c.ServerTypes = &ServerTypesService{c: c}
	c.Images = &ImagesService{c: c}
	c.SSHKeys = &SSHKeysService{c: c}
	c.Servers = &ServersService{c: c}
	c.Backups = &BackupsService{c: c}
	c.Volumes = &VolumesService{c: c}
	c.Snapshots = &SnapshotsService{c: c}
	c.Networks = &NetworksService{c: c}
	c.PlacementGroups = &PlacementGroupsService{c: c}
	c.Firewalls = &FirewallsService{c: c}
	c.FloatingIPs = &FloatingIPsService{c: c}
	c.PrimaryIPs = &PrimaryIPsService{c: c}
	return c
}

func (c *Client) agent() string {
	ua := "nebla-go/" + Version
	if c.userAgent != "" {
		ua = c.userAgent + " " + ua
	}
	return ua
}

func (c *Client) url(path string, query url.Values) string {
	base := strings.TrimRight(c.endpoint, "/")
	base = strings.TrimSuffix(base, "/v1")
	u := base + "/v1" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	return u
}

// do sends a request to /v1<path>, JSON-encoding body and decoding a 2xx reply into out.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	if c.endpoint == "" {
		return errors.New("nebla: endpoint is not set (use WithEndpoint)")
	}
	if c.token == "" {
		return errors.New("nebla: token is not set (use WithToken)")
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("nebla: encode request: %w", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, query), rdr)
	if err != nil {
		return fmt.Errorf("nebla: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.agent())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.httpc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return decodeError(res)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return fmt.Errorf("nebla: read response: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &DecodeError{StatusCode: res.StatusCode, Err: io.ErrUnexpectedEOF}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &DecodeError{StatusCode: res.StatusCode, Err: err}
	}
	return nil
}

// doRaw sends an application/octet-stream body of length n with no transport retries and decodes a 2xx
// JSON reply into out. On an API error it also returns the reply's Retry-After, or zero.
func (c *Client) doRaw(ctx context.Context, method, path string, header http.Header, body io.Reader, n int64, out any) (time.Duration, error) {
	if c.endpoint == "" {
		return 0, errors.New("nebla: endpoint is not set (use WithEndpoint)")
	}
	if c.token == "" {
		return 0, errors.New("nebla: token is not set (use WithToken)")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, nil), body)
	if err != nil {
		return 0, fmt.Errorf("nebla: build request: %w", err)
	}
	req.ContentLength = n
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.agent())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.rawc.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		var wait time.Duration
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		return wait, decodeError(res)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, fmt.Errorf("nebla: read response: %w", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return 0, &DecodeError{StatusCode: res.StatusCode, Err: err}
	}
	return 0, nil
}

func decodeError(res *http.Response) *Error {
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var w wire.Error
	if json.Unmarshal(data, &w) != nil || w.Error.Code == "" {
		return &Error{StatusCode: res.StatusCode, Message: fmt.Sprintf("unexpected status %d", res.StatusCode)}
	}
	return &Error{StatusCode: res.StatusCode, Code: ErrorCode(w.Error.Code), Message: w.Error.Message}
}
