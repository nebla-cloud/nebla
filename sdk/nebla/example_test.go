// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
)

// newClient is the client the examples share.
func newClient() *nebla.Client {
	return nebla.NewClient(
		nebla.WithEndpoint("https://panel.example"),
		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
	)
}

func ExampleClient() {
	ctx := context.Background()
	c := nebla.NewClient(
		nebla.WithEndpoint("https://panel.example"),
		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
	)

	res, err := c.Servers.Create(ctx, nebla.ServerCreateOpts{
		Name:       "web-1",
		ServerType: "small",
		Image:      "ubuntu-24.04",
		Location:   "lon1",
		SSHKeys:    []string{"deploy"},
	})
	if err != nil {
		log.Fatal(err)
	}
	err = c.Actions.WaitFor(ctx, append([]nebla.Action{res.Action}, res.NextActions...), nebla.OnProgress(func(a nebla.Action) {
		fmt.Printf("%s: %d%%\n", a.Command, a.Progress)
	}))
	if err != nil {
		var ae *nebla.ActionError
		if errors.As(err, &ae) {
			log.Fatalf("action %d failed: %s", ae.Action.ID, ae.Message)
		}
		log.Fatal(err)
	}

	servers, err := c.Servers.All(ctx, nebla.ServerListOpts{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("servers:", len(servers))

	if _, err := c.Servers.GetByName(ctx, "missing"); errors.Is(err, nebla.ErrNotFound) {
		fmt.Println("no server named missing")
	}
}

// A client for one panel and project, with a custom HTTP client and user agent.
func ExampleNewClient() {
	c := nebla.NewClient(
		nebla.WithEndpoint("https://panel.example"),
		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
		nebla.WithUserAgent("deploy-bot/1.2"),
		nebla.WithHTTPClient(&http.Client{Timeout: 30 * time.Second}),
	)
	_ = c
}

// Turn retries off, for example in a tool that does its own.
func ExampleWithRetry() {
	c := nebla.NewClient(
		nebla.WithEndpoint("https://panel.example"),
		nebla.WithToken(os.Getenv("NEBLA_TOKEN")),
		nebla.WithRetry(nebla.RetryPolicy{MaxAttempts: 1}),
	)
	_ = c
}

// Point the client at a test server to unit test code that uses it.
func ExampleWithEndpoint_testing() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ssh_keys":[{"id":1,"name":"laptop"}],"meta":{"pagination":{"page":1,"per_page":50,"total_entries":1}}}`)
	}))
	defer srv.Close()

	c := nebla.NewClient(nebla.WithEndpoint(srv.URL), nebla.WithToken("test"))
	keys, err := c.SSHKeys.All(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(keys[0].Name)
	// Output: laptop
}

// Show what the project can create servers from.
func ExampleLocationsService_All() {
	ctx := context.Background()
	c := newClient()

	locations, err := c.Locations.All(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, l := range locations {
		fmt.Printf("%s ipv4=%t volumes=%t\n", l.Name, l.Networks.IPv4, l.VolumesAvailable)
	}

	types, err := c.ServerTypes.All(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, t := range types {
		fmt.Printf("%s: %d cores, %d MB, %d GB\n", t.Name, t.Cores, t.MemoryMB, t.DiskGB)
	}

	images, err := c.Images.All(ctx, nebla.ImageListOpts{Location: "lon1"})
	if err != nil {
		log.Fatal(err)
	}
	for _, i := range images {
		fmt.Println(i.Name, i.OSFlavor, i.OSVersion)
	}
}

// Upload an SSH key unless one with that name exists.
func ExampleSSHKeysService_Create() {
	ctx := context.Background()
	c := newClient()

	pub, err := os.ReadFile(os.ExpandEnv("$HOME/.ssh/id_ed25519.pub"))
	if err != nil {
		log.Fatal(err)
	}
	key, err := c.SSHKeys.GetByName(ctx, "laptop")
	if errors.Is(err, nebla.ErrNotFound) {
		key, err = c.SSHKeys.Create(ctx, nebla.SSHKeyCreateOpts{Name: "laptop", PublicKey: string(pub)})
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(key.Fingerprint)
}

// Create a server with cloud-init, labels, a firewall, a private network,
// backups and delete protection, then wait until it runs.
func ExampleServersService_Create() {
	ctx := context.Background()
	c := newClient()

	fw, err := c.Firewalls.GetByName(ctx, "web")
	if err != nil {
		log.Fatal(err)
	}
	res, err := c.Servers.Create(ctx, nebla.ServerCreateOpts{
		Name:       "web-2",
		ServerType: "small",
		Image:      "debian-13",
		Location:   "lon1",
		SSHKeys:    []string{"laptop"},
		UserData:   "#cloud-config\npackages: [nginx]\n",
		Labels:     map[string]string{"role": "web", "env": "prod"},
		PublicIPv4: nebla.NewPublicIP(),
		PublicIPv6: nebla.NoPublicIP(),
		Firewalls:  []int64{fw.ID},
		Networks:   []nebla.ServerNetworkOpts{{Network: "backend", IP: "10.0.0.20"}},
		Backups:    &nebla.BackupSettings{Enabled: true, Keep: 7},
		Protection: &nebla.ServerProtectionOpts{Delete: nebla.Ptr(true)},
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Actions.WaitFor(ctx, append([]nebla.Action{res.Action}, res.NextActions...)); err != nil {
		log.Fatal(err)
	}
	srv, err := c.Servers.Get(ctx, res.Server.ID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(srv.Name, srv.Status, srv.PublicNet.IPv4.IP)
}

// List servers by label and status, one page at a time.
func ExampleServersService_List() {
	ctx := context.Background()
	c := newClient()

	opts := nebla.ServerListOpts{
		LabelSelector: "role=web,env!=staging",
		Status:        []nebla.ServerStatus{nebla.ServerStatusRunning, nebla.ServerStatusOff},
		ListOpts:      nebla.ListOpts{PerPage: 25},
	}
	for page := 1; ; page++ {
		opts.Page = page
		servers, meta, err := c.Servers.List(ctx, opts)
		if err != nil {
			log.Fatal(err)
		}
		for _, s := range servers {
			fmt.Println(s.ID, s.Name, s.Status)
		}
		if len(servers) == 0 || page*meta.PerPage >= meta.TotalEntries {
			break
		}
	}
}

// Rename a server, replace its labels and turn on rebuild protection.
// Fields left nil are not changed.
func ExampleServersService_Update() {
	ctx := context.Background()
	c := newClient()

	srv, err := c.Servers.Update(ctx, 42, nebla.ServerUpdateOpts{
		Name:       nebla.Ptr("web-1-old"),
		Labels:     &map[string]string{"role": "web"},
		Protection: &nebla.ServerProtectionOpts{Rebuild: nebla.Ptr(true)},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(srv.Name, srv.Labels)

	// A non-nil empty map clears every label.
	if _, err := c.Servers.Update(ctx, 42, nebla.ServerUpdateOpts{Labels: &map[string]string{}}); err != nil {
		log.Fatal(err)
	}
}

// Move a server to a bigger type: shut it down, change the type and grow the disk, start it.
func ExampleServersService_ChangeType() {
	ctx := context.Background()
	c := newClient()
	const id = 42

	steps := []func() (*nebla.Action, error){
		func() (*nebla.Action, error) { return c.Servers.Shutdown(ctx, id) },
		func() (*nebla.Action, error) {
			return c.Servers.ChangeType(ctx, id, nebla.ServerChangeTypeOpts{ServerType: "medium", UpgradeDisk: true})
		},
		func() (*nebla.Action, error) { return c.Servers.PowerOn(ctx, id) },
	}
	for _, step := range steps {
		a, err := step()
		if err != nil {
			log.Fatal(err)
		}
		if _, err := c.Actions.Wait(ctx, *a); err != nil {
			log.Fatal(err)
		}
	}
}

// Reinstall a server from an image. It keeps its IPs and MAC addresses.
func ExampleServersService_Rebuild() {
	ctx := context.Background()
	c := newClient()

	a, err := c.Servers.Rebuild(ctx, 42, nebla.ServerRebuildOpts{Image: "ubuntu-24.04"})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, *a); err != nil {
		log.Fatal(err)
	}
}

// Set a new root password through the guest agent.
func ExampleServersService_ResetPassword() {
	ctx := context.Background()
	c := newClient()

	res, err := c.Servers.ResetPassword(ctx, 42)
	switch {
	case errors.Is(err, nebla.ErrAgentDisabled):
		log.Fatal("the guest agent was off and is now on: power the server off and on, then retry")
	case nebla.IsCode(err, nebla.CodeAgentUnavailable, nebla.CodeUnsupportedOS):
		log.Fatal("the QEMU guest agent is not answering in this server")
	case err != nil:
		log.Fatal(err)
	}
	// Nebla does not store the password; this is the only copy.
	fmt.Println(res.RootPassword)
}

// Get a single-use console URL for a running server.
func ExampleServersService_RequestConsole() {
	ctx := context.Background()
	c := newClient()

	g, err := c.Servers.RequestConsole(ctx, 42)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(g.WSSURL, g.Password)
}

// Print a server's average CPU use over the last day.
func ExampleServersService_Metrics() {
	ctx := context.Background()
	c := newClient()

	m, err := c.Servers.Metrics(ctx, 42, nebla.ServerMetricsOpts{Types: []string{"cpu"}, Timeframe: "day"})
	if err != nil {
		log.Fatal(err)
	}
	var sum float64
	var n int
	for _, p := range m.TimeSeries["cpu"] {
		if p.Value != nil {
			sum += *p.Value
			n++
		}
	}
	if n > 0 {
		fmt.Printf("average cpu: %.1f%%\n", sum/float64(n))
	}
}

// Delete a server, turning off delete protection first if it is on.
func ExampleServersService_Delete() {
	ctx := context.Background()
	c := newClient()
	const id = 42

	a, err := c.Servers.Delete(ctx, id)
	if errors.Is(err, nebla.ErrProtected) {
		if _, err := c.Servers.Update(ctx, id, nebla.ServerUpdateOpts{Protection: &nebla.ServerProtectionOpts{Delete: nebla.Ptr(false)}}); err != nil {
			log.Fatal(err)
		}
		a, err = c.Servers.Delete(ctx, id)
	}
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, *a); err != nil {
		log.Fatal(err)
	}
}

// Join a server to a private network and print the commands that configure it inside the guest.
func ExampleServersService_AttachToNetwork() {
	ctx := context.Background()
	c := newClient()

	a, gc, err := c.Servers.AttachToNetwork(ctx, 42, nebla.ServerAttachNetworkOpts{Network: "backend"})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, *a); err != nil {
		log.Fatal(err)
	}
	if gc != nil && gc.Apply != nil {
		fmt.Println(*gc.Apply)
	}
}

// Wait for one action with a fixed poll interval and a timeout.
func ExampleActionsService_Wait() {
	c := newClient()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	a, err := c.Servers.Reboot(ctx, 42)
	if err != nil {
		log.Fatal(err)
	}
	final, err := c.Actions.Wait(ctx, *a, nebla.PollInterval(2*time.Second))
	var ae *nebla.ActionError
	switch {
	case errors.As(err, &ae):
		log.Fatalf("reboot failed: %s (%s)", ae.Message, ae.Code)
	case errors.Is(err, context.DeadlineExceeded):
		log.Fatal("still rebooting after 10 minutes")
	case err != nil:
		log.Fatal(err)
	}
	fmt.Println(final.Status, final.Finished)
}

// List the project's running actions.
func ExampleActionsService_All() {
	ctx := context.Background()
	c := newClient()

	running, err := c.Actions.All(ctx, nebla.ActionListOpts{Status: []nebla.ActionStatus{nebla.ActionStatusRunning}})
	if err != nil {
		log.Fatal(err)
	}
	for _, a := range running {
		fmt.Printf("%d %s %d%%\n", a.ID, a.Command, a.Progress)
	}
}

// Create a volume attached to a server and print its device path.
func ExampleVolumesService_Create() {
	ctx := context.Background()
	c := newClient()

	res, err := c.Volumes.Create(ctx, nebla.VolumeCreateOpts{
		Name:   "data",
		Size:   50,
		Server: "web-1",
		Labels: map[string]string{"role": "db"},
	})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, res.Action); err != nil {
		log.Fatal(err)
	}
	vol, err := c.Volumes.Get(ctx, res.Volume.ID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(vol.LinuxDevice)
}

// Move a volume to another server and grow it.
func ExampleVolumesService_Attach() {
	ctx := context.Background()
	c := newClient()

	vol, err := c.Volumes.GetByName(ctx, "data")
	if err != nil {
		log.Fatal(err)
	}
	wait := func(a *nebla.Action, err error) {
		if err != nil {
			log.Fatal(err)
		}
		if _, err := c.Actions.Wait(ctx, *a); err != nil {
			log.Fatal(err)
		}
	}
	if vol.Server != nil {
		wait(c.Volumes.Detach(ctx, vol.ID))
	}
	wait(c.Volumes.Attach(ctx, vol.ID, nebla.VolumeAttachOpts{Server: "web-2"}))
	wait(c.Volumes.Resize(ctx, vol.ID, nebla.VolumeResizeOpts{Size: 100}))
}

// Create a firewall that allows SSH and HTTPS in, and apply it to every server labelled role=web.
func ExampleFirewallsService_Create() {
	ctx := context.Background()
	c := newClient()

	anywhere := []string{"0.0.0.0/0", "::/0"}
	res, err := c.Firewalls.Create(ctx, nebla.FirewallCreateOpts{
		Name: "web",
		Rules: []nebla.FirewallRule{
			{Direction: nebla.FirewallDirectionIn, Protocol: nebla.FirewallProtocolTCP, Port: "22", SourceIPs: []string{"198.51.100.0/24"}, Description: "SSH from the office"},
			{Direction: nebla.FirewallDirectionIn, Protocol: nebla.FirewallProtocolTCP, Port: "443", SourceIPs: anywhere},
			{Direction: nebla.FirewallDirectionIn, Protocol: nebla.FirewallProtocolICMP, SourceIPs: anywhere},
		},
		ApplyTo: []nebla.FirewallResource{nebla.FirewallLabels("role=web")},
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Actions.WaitFor(ctx, res.Actions); err != nil {
		log.Fatal(err)
	}
}

// Replace a firewall's rules and apply it to one more server.
func ExampleFirewallsService_SetRules() {
	ctx := context.Background()
	c := newClient()

	fw, err := c.Firewalls.GetByName(ctx, "web")
	if err != nil {
		log.Fatal(err)
	}
	rules := append(fw.Rules, nebla.FirewallRule{
		Direction: nebla.FirewallDirectionIn, Protocol: nebla.FirewallProtocolTCP, Port: "8000-8100", SourceIPs: []string{"10.0.0.0/8"},
	})
	actions, err := c.Firewalls.SetRules(ctx, fw.ID, rules)
	if err != nil {
		log.Fatal(err)
	}
	more, err := c.Firewalls.ApplyToResources(ctx, fw.ID, []nebla.FirewallResource{nebla.FirewallServer(42)})
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Actions.WaitFor(ctx, append(actions, more...)); err != nil {
		log.Fatal(err)
	}
}

// Snapshot a server, then create a new server from the snapshot.
// A running server is shut down for the copy and started again.
func ExampleSnapshotsService_Create() {
	ctx := context.Background()
	c := newClient()

	snap, err := c.Snapshots.Create(ctx, nebla.SnapshotCreateOpts{
		Server:      "web-1",
		Name:        "web-golden",
		Description: "nginx and app, before upgrade",
	})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, snap.Action); err != nil {
		log.Fatal(err)
	}

	res, err := c.Servers.Create(ctx, nebla.ServerCreateOpts{
		Name:       "web-3",
		ServerType: "small",
		Snapshot:   "web-golden",
		Location:   "lon1",
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Actions.WaitFor(ctx, append([]nebla.Action{res.Action}, res.NextActions...)); err != nil {
		log.Fatal(err)
	}
}

// Import a disk image from a URL as a snapshot, then wait for the download to finish.
func ExampleSnapshotsService_Import() {
	ctx := context.Background()
	c := newClient()

	res, err := c.Snapshots.Import(ctx, nebla.SnapshotImportOpts{
		URL:      "https://cloud.debian.org/images/cloud/bookworm/latest/debian-12-genericcloud-amd64.qcow2",
		Location: "lon1",
		Name:     "debian-12",
		OSFlavor: "debian",
	})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, res.Action); err != nil {
		log.Fatal(err)
	}
}

// Take a backup now, wait until it is stored, then restore the server from it.
func ExampleBackupsService_Create() {
	ctx := context.Background()
	c := newClient()
	const serverID = 42

	b, err := c.Backups.Create(ctx, serverID)
	if err != nil {
		log.Fatal(err)
	}
	for b.Status == nebla.BackupStatusQueued || b.Status == nebla.BackupStatusCreating {
		time.Sleep(5 * time.Second)
		if b, err = c.Backups.Get(ctx, serverID, b.ID); err != nil {
			log.Fatal(err)
		}
	}
	if b.Status != nebla.BackupStatusAvailable {
		log.Fatalf("backup %d ended %s", b.ID, b.Status)
	}

	a, err := c.Servers.RestoreBackup(ctx, serverID, nebla.ServerRestoreBackupOpts{Backup: b.ID})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, *a); err != nil {
		log.Fatal(err)
	}
}

// List a server's manual backups.
func ExampleBackupsService_List() {
	ctx := context.Background()
	c := newClient()

	backups, err := c.Backups.List(ctx, 42, nebla.BackupListOpts{Kind: nebla.BackupKindManual})
	if err != nil {
		log.Fatal(err)
	}
	for _, b := range backups {
		fmt.Println(b.ID, b.Status, b.Created.Format(time.DateTime), b.Size)
	}
}

// Create a private network and print the servers on it.
func ExampleNetworksService_Create() {
	ctx := context.Background()
	c := newClient()

	n, err := c.Networks.Create(ctx, nebla.NetworkCreateOpts{
		Name:     "backend",
		Location: "lon1",
		IPRange:  "10.0.0.0/24",
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(n.ID, n.IPRange)
	for _, s := range n.Servers {
		fmt.Println(s.Name, s.IP)
	}
}

// Create a floating IP on a server, then move it to another one.
func ExampleFloatingIPsService_Assign() {
	ctx := context.Background()
	c := newClient()

	res, err := c.FloatingIPs.Create(ctx, nebla.FloatingIPCreateOpts{
		Name:   "www",
		Type:   nebla.IPTypeIPv4,
		Server: "web-1",
	})
	if err != nil {
		log.Fatal(err)
	}
	if res.Action != nil {
		if _, err := c.Actions.Wait(ctx, *res.Action); err != nil {
			log.Fatal(err)
		}
	}

	a, err := c.FloatingIPs.Assign(ctx, res.FloatingIP.ID, nebla.FloatingIPAssignOpts{Server: "web-2"})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := c.Actions.Wait(ctx, *a); err != nil {
		log.Fatal(err)
	}
	ip, err := c.FloatingIPs.Get(ctx, res.FloatingIP.ID)
	if err != nil {
		log.Fatal(err)
	}
	if g := ip.GuestConfig; g != nil && g.Apply != nil {
		fmt.Println(*g.Apply)
	}
}

// Reserve a primary IP that outlives its server, and create a server with it.
func ExamplePrimaryIPsService_Create() {
	ctx := context.Background()
	c := newClient()

	ip, err := c.PrimaryIPs.Create(ctx, nebla.PrimaryIPCreateOpts{
		Name:       "mail",
		Type:       nebla.IPTypeIPv4,
		Location:   "lon1",
		AutoDelete: nebla.Ptr(false),
	})
	if err != nil {
		log.Fatal(err)
	}
	res, err := c.Servers.Create(ctx, nebla.ServerCreateOpts{
		Name:       "mail-1",
		ServerType: "small",
		Image:      "debian-13",
		Location:   "lon1",
		PublicIPv4: nebla.UsePrimaryIP(ip.Name),
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := c.Actions.WaitFor(ctx, append([]nebla.Action{res.Action}, res.NextActions...)); err != nil {
		log.Fatal(err)
	}
}

// Match API errors by code.
func ExampleIsCode() {
	ctx := context.Background()
	c := newClient()

	_, err := c.SSHKeys.Create(ctx, nebla.SSHKeyCreateOpts{Name: "laptop", PublicKey: "ssh-ed25519 AAAA..."})
	switch {
	case nebla.IsCode(err, nebla.CodeUniquenessError, nebla.CodeNameTaken):
		fmt.Println("a key with that name or fingerprint exists")
	case errors.Is(err, nebla.ErrForbidden):
		fmt.Println("the token is read-only")
	case err != nil:
		var apiErr *nebla.Error
		if errors.As(err, &apiErr) {
			log.Fatalf("HTTP %d: %s (%s)", apiErr.StatusCode, apiErr.Message, apiErr.Code)
		}
		log.Fatal(err)
	}
}
