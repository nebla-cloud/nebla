// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

func (s *ServersService) simple(ctx context.Context, id int64, name string) (*Action, error) {
	return actionReply(ctx, s.c, "POST", serverPath(id, "/actions/"+name), nil)
}

// PowerOn starts a server.
func (s *ServersService) PowerOn(ctx context.Context, id int64) (*Action, error) {
	return s.simple(ctx, id, "poweron")
}

// PowerOff stops a server immediately.
func (s *ServersService) PowerOff(ctx context.Context, id int64) (*Action, error) {
	return s.simple(ctx, id, "poweroff")
}

// Shutdown shuts a server down gracefully.
func (s *ServersService) Shutdown(ctx context.Context, id int64) (*Action, error) {
	return s.simple(ctx, id, "shutdown")
}

// Reboot reboots a server gracefully.
func (s *ServersService) Reboot(ctx context.Context, id int64) (*Action, error) {
	return s.simple(ctx, id, "reboot")
}

// Reset resets a server.
func (s *ServersService) Reset(ctx context.Context, id int64) (*Action, error) {
	return s.simple(ctx, id, "reset")
}

// ServerPasswordReset is a finished root password reset.
type ServerPasswordReset struct {
	Action Action `json:"action"`
	// RootPassword is the new root password. It is shown once; Nebla does not store it.
	RootPassword string `json:"root_password"`
}

// ResetPassword sets a new random root password through the guest agent and returns it.
func (s *ServersService) ResetPassword(ctx context.Context, id int64) (*ServerPasswordReset, error) {
	var w wire.ResetPasswordResponse
	if err := s.c.do(ctx, "POST", serverPath(id, "/actions/reset_password"), nil, nil, &w); err != nil {
		return nil, err
	}
	return &ServerPasswordReset{Action: actionFromWire(w.Action), RootPassword: w.RootPassword}, nil
}

// ServerRebuildOpts reinstalls a server; give Image or Snapshot.
type ServerRebuildOpts struct {
	Image, Snapshot string
	// DropApp rebuilds without the server's app, which is otherwise installed again.
	DropApp bool
}

type serverRebuildBody struct {
	Image    string `json:"image,omitempty"`
	Snapshot string `json:"snapshot,omitempty"`
	DropApp  bool   `json:"drop_app,omitempty"`
}

// ServerRebuildResult is a queued rebuild and any new root password.
type ServerRebuildResult struct {
	Action Action `json:"action"`
	// AppPassword is the app's new admin password, shown once; nil unless an app that has a login is installed again.
	AppPassword *string `json:"app_password"`
	// RootPassword is shown once and must be changed at first login; nil when none was made or it was emailed.
	RootPassword        *string `json:"root_password"`
	RootPasswordEmailed bool    `json:"root_password_emailed"`
}

// String redacts the root password; JSON still carries it.
func (r ServerRebuildResult) String() string {
	var server int64
	for _, res := range r.Action.Resources {
		if res.Type == "server" {
			server = res.ID
		}
	}
	return fmt.Sprintf("ServerRebuildResult{server %d, action %d, password redacted}", server, r.Action.ID)
}

// GoString redacts the root password.
func (r ServerRebuildResult) GoString() string { return r.String() }

func rebuildResultFromWire(w wire.RebuildResponse) ServerRebuildResult {
	return ServerRebuildResult{Action: actionFromWire(w.Action), RootPassword: w.RootPassword, RootPasswordEmailed: w.RootPasswordEmailed, AppPassword: w.AppPassword}
}

// RebuildWithPassword is Rebuild that also returns the new root password of a server without SSH keys.
func (s *ServersService) RebuildWithPassword(ctx context.Context, id int64, opts ServerRebuildOpts) (ServerRebuildResult, error) {
	var w wire.RebuildResponse
	body := serverRebuildBody{Image: opts.Image, Snapshot: opts.Snapshot, DropApp: opts.DropApp}
	if err := s.c.do(ctx, "POST", serverPath(id, "/actions/rebuild"), nil, body, &w); err != nil {
		return ServerRebuildResult{}, err
	}
	return rebuildResultFromWire(w), nil
}

// Rebuild reinstalls a server from an image or snapshot, keeping its IPs and MAC.
// It drops any new root password; use RebuildWithPassword to receive it.
func (s *ServersService) Rebuild(ctx context.Context, id int64, opts ServerRebuildOpts) (*Action, error) {
	return actionReply(ctx, s.c, "POST", serverPath(id, "/actions/rebuild"), serverRebuildBody{Image: opts.Image, Snapshot: opts.Snapshot, DropApp: opts.DropApp})
}

// ServerChangeTypeOpts changes a stopped server's type.
type ServerChangeTypeOpts struct {
	ServerType  string
	UpgradeDisk bool
}

type serverChangeTypeBody struct {
	ServerType  string `json:"server_type"`
	UpgradeDisk bool   `json:"upgrade_disk"`
}

// ChangeType changes a stopped server's type.
func (s *ServersService) ChangeType(ctx context.Context, id int64, opts ServerChangeTypeOpts) (*Action, error) {
	return actionReply(ctx, s.c, "POST", serverPath(id, "/actions/change_type"), serverChangeTypeBody{ServerType: opts.ServerType, UpgradeDisk: opts.UpgradeDisk})
}

// ServerRestoreBackupOpts names the backup to restore.
type ServerRestoreBackupOpts struct {
	Backup int64
}

// RestoreBackup restores a server in place from one of its backups.
func (s *ServersService) RestoreBackup(ctx context.Context, id int64, opts ServerRestoreBackupOpts) (*Action, error) {
	body := struct {
		Backup int64 `json:"backup"`
	}{opts.Backup}
	return actionReply(ctx, s.c, "POST", serverPath(id, "/actions/restore_backup"), body)
}

func (s *ServersService) networkCall(ctx context.Context, id int64, name string, body any) (*Action, *NetworkGuestConfig, error) {
	var w wire.NetworkActionCreated
	if err := s.c.do(ctx, "POST", serverPath(id, "/actions/"+name), nil, body, &w); err != nil {
		return nil, nil, err
	}
	a := actionFromWire(w.Action)
	return &a, guestConfigFromWire(w.GuestConfig), nil
}

// ServerAttachNetworkOpts attaches a server to a private network; IP is optional.
type ServerAttachNetworkOpts struct {
	Network, IP string
}

// AttachToNetwork attaches a server to a private network in its location.
func (s *ServersService) AttachToNetwork(ctx context.Context, id int64, opts ServerAttachNetworkOpts) (*Action, *NetworkGuestConfig, error) {
	return s.networkCall(ctx, id, "attach_to_network", serverNetworkBody{Network: opts.Network, IP: opts.IP})
}

// ServerDetachNetworkOpts names the private network to detach (id or name).
type ServerDetachNetworkOpts struct {
	Network string
}

// DetachFromNetwork detaches a server from a private network.
func (s *ServersService) DetachFromNetwork(ctx context.Context, id int64, opts ServerDetachNetworkOpts) (*Action, *NetworkGuestConfig, error) {
	return s.networkCall(ctx, id, "detach_from_network", serverNetworkBody{Network: opts.Network})
}

// ConsoleGrant is a one-time console URL and its VNC password.
type ConsoleGrant struct {
	Password string `json:"password"`
	WSSURL   string `json:"wss_url"`
}

// RequestConsole returns a single-use console URL for a running server.
func (s *ServersService) RequestConsole(ctx context.Context, id int64) (*ConsoleGrant, error) {
	var w wire.ConsoleGrant
	if err := s.c.do(ctx, "POST", serverPath(id, "/actions/request_console"), nil, nil, &w); err != nil {
		return nil, err
	}
	return &ConsoleGrant{WSSURL: w.WssURL, Password: w.Password}, nil
}

// MetricPoint is one sample; Value is nil where there is no sample.
type MetricPoint struct {
	Time  time.Time
	Value *float64
}

// MetricSeries is the samples of one metric in time order.
type MetricSeries []MetricPoint

// Metrics is a server's resource usage over a timeframe.
type Metrics struct {
	Start time.Time
	End   time.Time
	// Step is the seconds between points.
	Step int
	// TimeSeries is keyed cpu, disk.read, disk.write, network.in, network.out, memory.used and memory.total.
	TimeSeries map[string]MetricSeries
}

// ServerMetricsOpts selects metrics; both fields are required: Types are cpu, disk, network and/or memory, Timeframe is hour, day, week or month.
type ServerMetricsOpts struct {
	Types     []string
	Timeframe string
}

func (o ServerMetricsOpts) values() url.Values {
	q := url.Values{}
	for _, t := range o.Types {
		q.Add("type", t)
	}
	if o.Timeframe != "" {
		q.Set("timeframe", o.Timeframe)
	}
	return q
}

func metricsFromWire(w wire.Metrics) Metrics {
	m := Metrics{Start: w.Start, End: w.End, Step: w.Step, TimeSeries: make(map[string]MetricSeries, len(w.TimeSeries))}
	for k, pts := range w.TimeSeries {
		series := make(MetricSeries, 0, len(pts))
		for _, p := range pts {
			if len(p) < 2 || p[0] == nil {
				continue
			}
			series = append(series, MetricPoint{Time: time.Unix(int64(*p[0]), 0).UTC(), Value: p[1]})
		}
		m.TimeSeries[k] = series
	}
	return m
}

// Metrics returns a server's CPU, disk, network and memory metrics.
func (s *ServersService) Metrics(ctx context.Context, id int64, opts ServerMetricsOpts) (*Metrics, error) {
	var w struct {
		Metrics wire.Metrics `json:"metrics"`
	}
	if err := s.c.do(ctx, "GET", serverPath(id, "/metrics"), opts.values(), nil, &w); err != nil {
		return nil, err
	}
	m := metricsFromWire(w.Metrics)
	return &m, nil
}

// ServerEnterRescueOpts selects project keys for the temporary root account.
type ServerEnterRescueOpts struct {
	SSHKeys   []int64 `json:"ssh_keys,omitempty"`
	ForceStop bool    `json:"force_stop,omitempty"`
}

// ServerExitRescueOpts restores the original boot configuration. Nil Start boots normally.
type ServerExitRescueOpts struct {
	Start     *bool `json:"start,omitempty"`
	ForceStop bool  `json:"force_stop,omitempty"`
}

// ServerRescueResult contains the only copy returned of the console password.
type ServerRescueResult struct {
	Action         Action `json:"action"`
	RescuePassword string `json:"rescue_password"`
}

func (ServerRescueResult) String() string     { return "ServerRescueResult{password redacted}" }
func (r ServerRescueResult) GoString() string { return r.String() }

// EnterRescue queues a boot into the recovery image.
func (s *ServersService) EnterRescue(ctx context.Context, id int64, opts ServerEnterRescueOpts) (*ServerRescueResult, error) {
	var w wire.RescueResponse
	if err := s.c.do(ctx, "POST", serverPath(id, "/actions/enter_rescue"), nil, opts, &w); err != nil {
		return nil, err
	}
	return &ServerRescueResult{Action: actionFromWire(w.Action), RescuePassword: w.RescuePassword}, nil
}

// ExitRescue returns the server to its installed OS.
func (s *ServersService) ExitRescue(ctx context.Context, id int64, opts ServerExitRescueOpts) (*Action, error) {
	return actionReply(ctx, s.c, "POST", serverPath(id, "/actions/exit_rescue"), opts)
}
