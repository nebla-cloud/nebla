// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// ServerStatus is the lifecycle state of a server.
type ServerStatus string

// Server statuses.
const (
	ServerStatusInitializing ServerStatus = "initializing"
	ServerStatusStarting     ServerStatus = "starting"
	ServerStatusRunning      ServerStatus = "running"
	ServerStatusStopping     ServerStatus = "stopping"
	ServerStatusOff          ServerStatus = "off"
	ServerStatusRebuilding   ServerStatus = "rebuilding"
	ServerStatusDeleting     ServerStatus = "deleting"
	ServerStatusMissing      ServerStatus = "missing"
	ServerStatusError        ServerStatus = "error"
)

// ServerIP is an address assigned to a server.
type ServerIP struct {
	ID int64  `json:"id"`
	IP string `json:"ip"`
}

// ServerFloatingIP is a floating IP assigned to a server.
type ServerFloatingIP struct {
	ID int64  `json:"id"`
	IP string `json:"ip"`
}

// ServerPublicNet is a server's public addressing.
type ServerPublicNet struct {
	FloatingIPs []ServerFloatingIP `json:"floating_ips"`
	IPv4        *ServerIP          `json:"ipv4"`
	IPv6        *ServerIP          `json:"ipv6"`
}

// NetworkGuestConfig holds commands to run inside a server so it uses a private network.
type NetworkGuestConfig struct {
	Apply   *string `json:"apply"`
	Note    *string `json:"note"`
	Persist *string `json:"persist"`
	Remove  *string `json:"remove"`
}

// ServerPrivateNet is a private network a server is on.
type ServerPrivateNet struct {
	GuestConfig *NetworkGuestConfig `json:"guest_config"`
	IP          string              `json:"ip"`
	Name        string              `json:"name"`
	Network     int64               `json:"network"`
}

// ServerSnapshot identifies the snapshot a server was built from.
type ServerSnapshot struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ServerFirewall is a firewall in effect on a server and why it applies.
type ServerFirewall struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Via is "direct", or the label selector that applies the firewall.
	Via string `json:"via"`
}

// ServerBackups is a server's backup state.
type ServerBackups struct {
	Count        int        `json:"count"`
	Enabled      bool       `json:"enabled"`
	Keep         int        `json:"keep"`
	LastBackupAt *time.Time `json:"last_backup_at"`
	NextBackupAt *time.Time `json:"next_backup_at"`
}

// BackupSettings turns backups on or off and sets how many to keep (1-14).
type BackupSettings struct {
	Enabled bool
	Keep    int
}

// ServerRescue describes the selected boot mode independently of power.
type ServerRescue struct {
	EnteredAt *time.Time `json:"entered_at"`
	ErrorCode *string    `json:"error_code"`
	State     string     `json:"state"`
}

// PlacementGroupRef identifies the placement group a server is in.
type PlacementGroupRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ServerApp is the app a server was created with. Nebla installs it at first boot and doesn't track it after that.
type ServerApp struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	// Port is the HTTPS port of its web page; nil when it has none.
	Port *int `json:"port"`
	// Username is its admin user; nil when it has no login.
	Username *string `json:"username"`
	Website  string  `json:"website"`
}

func serverAppFromWire(w *wire.ServerApp) *ServerApp {
	if w == nil {
		return nil
	}
	return &ServerApp{Key: w.Key, Name: w.Name, Website: w.Website, Port: w.Port, Username: w.Username}
}

// Server is a virtual machine.
type Server struct {
	App                     *ServerApp         `json:"app"`
	Backups                 ServerBackups      `json:"backups"`
	Created                 time.Time          `json:"created"`
	DiskGB                  int                `json:"disk_gb"`
	Firewalls               []ServerFirewall   `json:"firewalls"`
	ID                      int64              `json:"id"`
	Image                   *Image             `json:"image"`
	IPChangeRerunsCloudInit bool               `json:"ip_change_reruns_cloud_init"`
	Labels                  map[string]string  `json:"labels"`
	Location                LocationRef        `json:"location"`
	Name                    string             `json:"name"`
	OSFlavor                string             `json:"os_flavor"`
	OSVersion               string             `json:"os_version"`
	PlacementGroup          *PlacementGroupRef `json:"placement_group"`
	PrivateNet              []ServerPrivateNet `json:"private_net"`
	Protection              ServerProtection   `json:"protection"`
	PublicNet               ServerPublicNet    `json:"public_net"`
	// RebuildSetsRootPassword is true when a rebuild from an image makes a new root password.
	RebuildSetsRootPassword bool            `json:"rebuild_sets_root_password"`
	Rescue                  ServerRescue    `json:"rescue"`
	ServerType              ServerType      `json:"server_type"`
	Snapshot                *ServerSnapshot `json:"snapshot"`
	Status                  ServerStatus    `json:"status"`
	Volumes                 []int64         `json:"volumes"`
}

func guestConfigFromWire(w *wire.NetworkGuestConfig) *NetworkGuestConfig {
	if w == nil {
		return nil
	}
	return &NetworkGuestConfig{Apply: w.Apply, Persist: w.Persist, Remove: w.Remove, Note: w.Note}
}

func serverIPFromWire(w *wire.ServerIP) *ServerIP {
	if w == nil {
		return nil
	}
	return &ServerIP{ID: w.ID, IP: w.IP}
}

func serverFromWire(w wire.Server) Server {
	s := Server{Rescue: ServerRescue{EnteredAt: w.Rescue.EnteredAt, ErrorCode: w.Rescue.ErrorCode, State: string(w.Rescue.State)},
		ID: w.ID, Name: w.Name, Status: ServerStatus(w.Status),
		Location:   locationRefFromWire(w.Location),
		ServerType: serverTypeFromWire(w.ServerType),
		OSFlavor:   w.OsFlavor, OSVersion: w.OsVersion,
		PublicNet: ServerPublicNet{IPv4: serverIPFromWire(w.PublicNet.Ipv4), IPv6: serverIPFromWire(w.PublicNet.Ipv6)},
		Labels:    map[string]string(w.Labels),
		DiskGB:    w.DiskGb, Volumes: w.Volumes,
		Backups:                 ServerBackups{Enabled: w.Backups.Enabled, Keep: w.Backups.Keep, Count: w.Backups.Count, LastBackupAt: w.Backups.LastBackupAt, NextBackupAt: w.Backups.NextBackupAt},
		Protection:              ServerProtection{Delete: w.Protection.Delete, Rebuild: w.Protection.Rebuild},
		Created:                 w.Created,
		IPChangeRerunsCloudInit: w.IPChangeRerunsCloudInit,
		RebuildSetsRootPassword: w.RebuildSetsRootPassword,
		App:                     serverAppFromWire(w.App),
	}
	if w.Image != nil {
		img := imageFromWire(*w.Image)
		s.Image = &img
	}
	if w.PlacementGroup != nil {
		s.PlacementGroup = &PlacementGroupRef{ID: w.PlacementGroup.ID, Name: w.PlacementGroup.Name}
	}
	if w.Snapshot != nil {
		s.Snapshot = &ServerSnapshot{ID: w.Snapshot.ID, Name: w.Snapshot.Name}
	}
	s.PublicNet.FloatingIPs = mapSlice(w.PublicNet.FloatingIps, func(f struct {
		ID int64  `json:"id"`
		IP string `json:"ip"`
	}) ServerFloatingIP {
		return ServerFloatingIP{ID: f.ID, IP: f.IP}
	})
	s.PrivateNet = mapSlice(w.PrivateNet, func(p struct {
		GuestConfig *wire.NetworkGuestConfig `json:"guest_config"`
		IP          string                   `json:"ip"`
		Name        string                   `json:"name"`
		Network     int64                    `json:"network"`
	}) ServerPrivateNet {
		return ServerPrivateNet{Network: p.Network, Name: p.Name, IP: p.IP, GuestConfig: guestConfigFromWire(p.GuestConfig)}
	})
	s.Firewalls = mapSlice(w.Firewalls, func(f wire.ServerFirewall) ServerFirewall {
		return ServerFirewall{ID: f.ID, Name: f.Name, Via: f.Via}
	})
	return s
}

// PublicIPChoice selects how a server gets a public address; nil leaves the API default.
type PublicIPChoice struct{ v any }

// NewPublicIP allocates a new address.
func NewPublicIP() *PublicIPChoice { return &PublicIPChoice{v: true} }

// NoPublicIP gives the server no address of this family.
func NoPublicIP() *PublicIPChoice { return &PublicIPChoice{v: false} }

// UsePrimaryIP uses an unassigned primary IP, by id or name.
func UsePrimaryIP(ref string) *PublicIPChoice { return &PublicIPChoice{v: ref} }

// MarshalJSON encodes the choice as a boolean or string.
func (p PublicIPChoice) MarshalJSON() ([]byte, error) { return json.Marshal(p.v) }

// ServerNetworkOpts joins a private network at creation; IP is optional.
type ServerNetworkOpts struct {
	Network, IP string
}

// ServerCreateOpts creates a server; give Image or Snapshot.
type ServerCreateOpts struct {
	Name, ServerType, Image, Snapshot, Location string
	SSHKeys                                     []string
	UserData                                    string
	PublicIPv4, PublicIPv6                      *PublicIPChoice
	Labels                                      map[string]string
	StartAfterCreate                            *bool
	Firewalls                                   []int64
	Backups                                     *BackupSettings
	Networks                                    []ServerNetworkOpts
	Protection                                  *ServerProtectionOpts
	// PlacementGroup is a placement group id or name.
	PlacementGroup string
	// App is the key of an app to install at first boot; it needs an Image it supports.
	App string
}

// ServerCreateResult is the outcome of creating a server.
type ServerCreateResult struct {
	Action Action `json:"action"`
	// AppPassword is the app's admin password, shown once; nil without an app that has a login.
	AppPassword *string  `json:"app_password"`
	NextActions []Action `json:"next_actions"`
	// RootPassword is shown once and must be changed at first login; nil when none was made or it was emailed.
	RootPassword        *string `json:"root_password"`
	RootPasswordEmailed bool    `json:"root_password_emailed"`
	Server              Server  `json:"server"`
}

// String redacts the passwords; JSON still carries it.
func (r ServerCreateResult) String() string {
	return fmt.Sprintf("ServerCreateResult{server %d, action %d, password redacted}", r.Server.ID, r.Action.ID)
}

// GoString redacts the passwords.
func (r ServerCreateResult) GoString() string { return r.String() }

// ServerUpdateOpts changes a server; nil fields are not sent, and a non-nil empty Labels clears them.
type ServerUpdateOpts struct {
	Name       *string
	Labels     *map[string]string
	Backups    *BackupSettings
	Protection *ServerProtectionOpts
	// PlacementGroup is a placement group id or name to join; "" leaves the group.
	PlacementGroup *string
}

// ServerListOpts filters a list of servers.
type ServerListOpts struct {
	ListOpts
	Name          string
	LabelSelector string
	Status        []ServerStatus
}

func (o ServerListOpts) values() url.Values {
	q := o.ListOpts.values()
	setIf(q, "name", o.Name)
	setIf(q, "label_selector", o.LabelSelector)
	for _, st := range o.Status {
		q.Add("status", string(st))
	}
	return q
}

type backupSettingsBody struct {
	Enabled bool `json:"enabled"`
	Keep    int  `json:"keep"`
}

func backupSettingsBodyOf(b *BackupSettings) *backupSettingsBody {
	if b == nil {
		return nil
	}
	return &backupSettingsBody{Enabled: b.Enabled, Keep: b.Keep}
}

type serverCreateBody struct {
	Name             string                `json:"name"`
	ServerType       string                `json:"server_type"`
	Image            string                `json:"image,omitempty"`
	Snapshot         string                `json:"snapshot,omitempty"`
	Location         string                `json:"location,omitempty"`
	SSHKeys          []string              `json:"ssh_keys,omitempty"`
	UserData         string                `json:"user_data,omitempty"`
	PublicNet        *serverPublicNetReq   `json:"public_net,omitempty"`
	Labels           map[string]string     `json:"labels,omitempty"`
	StartAfterCreate *bool                 `json:"start_after_create,omitempty"`
	Firewalls        []serverFirewallReq   `json:"firewalls,omitempty"`
	Backups          *backupSettingsBody   `json:"backups,omitempty"`
	Networks         []serverNetworkBody   `json:"networks,omitempty"`
	Protection       *ServerProtectionOpts `json:"protection,omitempty"`
	PlacementGroup   string                `json:"placement_group,omitempty"`
	App              string                `json:"app,omitempty"`
}

type serverPublicNetReq struct {
	IPv4 *PublicIPChoice `json:"ipv4,omitempty"`
	IPv6 *PublicIPChoice `json:"ipv6,omitempty"`
}

type serverFirewallReq struct {
	Firewall int64 `json:"firewall"`
}

type serverNetworkBody struct {
	Network string `json:"network"`
	IP      string `json:"ip,omitempty"`
}

func (o ServerCreateOpts) body() serverCreateBody {
	b := serverCreateBody{
		Name: o.Name, ServerType: o.ServerType, Image: o.Image, Snapshot: o.Snapshot, Location: o.Location,
		SSHKeys: o.SSHKeys, UserData: o.UserData, Labels: o.Labels, StartAfterCreate: o.StartAfterCreate,
		Backups: backupSettingsBodyOf(o.Backups), Protection: o.Protection, PlacementGroup: o.PlacementGroup, App: o.App,
	}
	if o.PublicIPv4 != nil || o.PublicIPv6 != nil {
		b.PublicNet = &serverPublicNetReq{IPv4: o.PublicIPv4, IPv6: o.PublicIPv6}
	}
	for _, id := range o.Firewalls {
		b.Firewalls = append(b.Firewalls, serverFirewallReq{Firewall: id})
	}
	for _, n := range o.Networks {
		b.Networks = append(b.Networks, serverNetworkBody{Network: n.Network, IP: n.IP})
	}
	return b
}

type serverUpdateBody struct {
	Name           *string               `json:"name,omitempty"`
	Labels         *map[string]string    `json:"labels,omitempty"`
	Backups        *backupSettingsBody   `json:"backups,omitempty"`
	Protection     *ServerProtectionOpts `json:"protection,omitempty"`
	PlacementGroup *string               `json:"placement_group,omitempty"`
}

// ServersService works with servers.
type ServersService struct{ c *Client }

func serverPath(id int64, suffix string) string {
	return "/servers/" + strconv.FormatInt(id, 10) + suffix
}

// List returns one page of servers.
func (s *ServersService) List(ctx context.Context, opts ServerListOpts) ([]Server, Meta, error) {
	return listPage(ctx, s.c, "/servers", opts.values(), "servers", serverFromWire)
}

// All returns every server matching opts.
func (s *ServersService) All(ctx context.Context, opts ServerListOpts) ([]Server, error) {
	return listAll(ctx, s.c, "/servers", opts.values(), "servers", serverFromWire)
}

// Get returns one server.
func (s *ServersService) Get(ctx context.Context, id int64) (*Server, error) {
	var w wire.Server
	if err := s.c.do(ctx, "GET", serverPath(id, ""), nil, nil, &w); err != nil {
		return nil, err
	}
	v := serverFromWire(w)
	return &v, nil
}

// GetByName returns the server with exactly this name.
func (s *ServersService) GetByName(ctx context.Context, name string) (*Server, error) {
	all := func(ctx context.Context) ([]Server, error) { return s.All(ctx, ServerListOpts{Name: name}) }
	return getByName(ctx, all, name, func(v Server) string { return v.Name }, "server")
}

// Create creates a server; the returned actions run in the background.
func (s *ServersService) Create(ctx context.Context, opts ServerCreateOpts) (ServerCreateResult, error) {
	var w struct {
		Server              wire.Server   `json:"server"`
		Action              wire.Action   `json:"action"`
		NextActions         []wire.Action `json:"next_actions"`
		RootPassword        *string       `json:"root_password"`
		RootPasswordEmailed bool          `json:"root_password_emailed"`
		AppPassword         *string       `json:"app_password"`
	}
	if err := s.c.do(ctx, "POST", "/servers", nil, opts.body(), &w); err != nil {
		return ServerCreateResult{}, err
	}
	return ServerCreateResult{Server: serverFromWire(w.Server), Action: actionFromWire(w.Action), NextActions: mapSlice(w.NextActions, actionFromWire),
		RootPassword: w.RootPassword, RootPasswordEmailed: w.RootPasswordEmailed, AppPassword: w.AppPassword}, nil
}

// Update renames a server, replaces its labels, or changes its backup settings or protection.
func (s *ServersService) Update(ctx context.Context, id int64, opts ServerUpdateOpts) (*Server, error) {
	opts.Labels = clearable(opts.Labels)
	var w wire.Server
	body := serverUpdateBody{Name: opts.Name, Labels: opts.Labels, Backups: backupSettingsBodyOf(opts.Backups), Protection: opts.Protection, PlacementGroup: opts.PlacementGroup}
	if err := s.c.do(ctx, "PUT", serverPath(id, ""), nil, body, &w); err != nil {
		return nil, err
	}
	v := serverFromWire(w)
	return &v, nil
}

// Delete deletes a server and returns the delete action.
func (s *ServersService) Delete(ctx context.Context, id int64) (*Action, error) {
	return actionReply(ctx, s.c, "DELETE", serverPath(id, ""), nil)
}

// Actions returns one page of a server's actions.
func (s *ServersService) Actions(ctx context.Context, id int64, opts ActionListOpts) ([]Action, Meta, error) {
	return listPage(ctx, s.c, serverPath(id, "/actions"), opts.values(), "actions", actionFromWire)
}

// AllActions returns every action of a server matching opts.
func (s *ServersService) AllActions(ctx context.Context, id int64, opts ActionListOpts) ([]Action, error) {
	return listAll(ctx, s.c, serverPath(id, "/actions"), opts.values(), "actions", actionFromWire)
}
