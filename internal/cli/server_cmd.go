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
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

// ipString returns the address or "-" when the server has none.
func ipString(ip *nebla.ServerIP) string {
	if ip == nil || ip.IP == "" {
		return "-"
	}
	return ip.IP
}

// ipWithName adds the primary IP's name to its address when it is known.
func ipWithName(ip *nebla.ServerIP, names map[int64]string) string {
	if n, ok := names[idOf(ip)]; ok && ip != nil {
		return ip.IP + " (" + n + ")"
	}
	return ipString(ip)
}

func idOf(ip *nebla.ServerIP) int64 {
	if ip == nil {
		return 0
	}
	return ip.ID
}

func labelString(l map[string]string) string {
	if len(l) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(l))
	for k, v := range l {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

func serverFirewalls(fws []nebla.ServerFirewall) string {
	if len(fws) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(fws))
	for _, f := range fws {
		via := f.Via
		if via != "direct" {
			via = "via " + via
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", f.Name, via))
	}
	return strings.Join(parts, ", ")
}

func serverPrivateNets(s nebla.Server) string {
	if len(s.PrivateNet) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(s.PrivateNet))
	for _, n := range s.PrivateNet {
		parts = append(parts, fmt.Sprintf("%s (%s)", n.Name, n.IP))
	}
	return strings.Join(parts, ", ")
}

func parseLabels(in []string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := map[string]string{}
	for _, s := range in {
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return nil, fmt.Errorf("invalid label %q: want key=value", s)
		}
		out[k] = v
	}
	return out, nil
}

func newServerCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "server", Short: "Manage servers"}
	cmd.AddCommand(serverCreateCmd(a), serverListCmd(a), serverDescribeCmd(a), serverDeleteCmd(a), serverRenameCmd(a), serverUpdateCmd(a))
	cmd.AddCommand(serverSSHCmd(a), newBackupCmd(a))
	cmd.AddCommand(serverActionCmds(a)...)
	return cmd
}

// ipFlagValue sets a public_net union from an --ipv4/--ipv6 value: a bool, or else a primary IP ref.
func ipFlagValue(v string, fromBool func(bool) error, fromRef func(string) error) error {
	switch v {
	case "true", "false":
		return fromBool(v == "true")
	case "":
		return errors.New("an empty IP value: use true, false or a primary IP id or name")
	}
	return fromRef(v)
}

func serverCreateCmd(a *app) *cobra.Command {
	var (
		name, typ, image, snapshot, location, userDataFile string
		placementGroup, appKey                             string
		sshKeys, labels, firewalls, networks               []string
		withoutIPv4, withIPv6, start                       bool
		backups                                            bool
		backupKeep                                         int
		ipv4, ipv6                                         string
		protectDelete, protectRebuild                      bool
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a server",
		Args:  cobra.NoArgs,
	}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("backup-keep") && !backups {
			return errors.New("--backup-keep needs --backups")
		}
		if image != "" && location == "" {
			return errors.New("--location is required with --image")
		}
		opts := nebla.ServerCreateOpts{
			Name: name, ServerType: typ, Location: location, Image: image, Snapshot: snapshot,
			StartAfterCreate: &start, Labels: lbl, SSHKeys: sshKeys, PlacementGroup: placementGroup, App: appKey,
		}
		fl := cmd.Flags()
		if fl.Changed("ipv4") && fl.Changed("without-ipv4") {
			return errors.New("use either --ipv4 or --without-ipv4, not both")
		}
		if fl.Changed("ipv6") && fl.Changed("with-ipv6") {
			return errors.New("use either --ipv6 or --with-ipv6, not both")
		}
		if !fl.Changed("ipv4") && withoutIPv4 {
			ipv4 = "false"
		}
		if !fl.Changed("ipv6") && withIPv6 {
			ipv6 = "true"
		}
		setIPChoice := func(dst **nebla.PublicIPChoice) (func(bool) error, func(string) error) {
			return func(on bool) error {
					if on {
						*dst = nebla.NewPublicIP()
					} else {
						*dst = nebla.NoPublicIP()
					}
					return nil
				}, func(ref string) error {
					*dst = nebla.UsePrimaryIP(ref)
					return nil
				}
		}
		fromBool4, fromRef4 := setIPChoice(&opts.PublicIPv4)
		if err := ipFlagValue(ipv4, fromBool4, fromRef4); err != nil {
			return err
		}
		fromBool6, fromRef6 := setIPChoice(&opts.PublicIPv6)
		if err := ipFlagValue(ipv6, fromBool6, fromRef6); err != nil {
			return err
		}
		opts.Protection = serverProtectionInput(fl, protectDelete, protectRebuild)
		if backups {
			opts.Backups = &nebla.BackupSettings{Enabled: true, Keep: backupKeep}
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		for _, ref := range firewalls {
			f, err := api.Firewall(cmd.Context(), ref)
			if err != nil {
				return err
			}
			opts.Firewalls = append(opts.Firewalls, f.ID)
		}
		for _, v := range networks {
			ref, ip, _ := strings.Cut(v, "=")
			opts.Networks = append(opts.Networks, nebla.ServerNetworkOpts{Network: ref, IP: ip})
		}
		if userDataFile != "" {
			b, err := os.ReadFile(userDataFile)
			if err != nil {
				return err
			}
			opts.UserData = string(b)
		}
		created, err := api.C.Servers.Create(cmd.Context(), opts)
		if err != nil {
			return err
		}
		// Shown before any waiting, so a failure can't lose it.
		a.printRootPassword(created.RootPassword)
		a.printAppPassword(created.AppPassword)
		out := a.env.Stdout
		if wo.NoWait {
			if a.flags.output != "table" {
				return a.printer().Object(created)
			}
			fmt.Fprintf(out, "Server %s is being created (action %s)\n", id64(created.Server.ID), id64(created.Action.ID))
			return nil
		}
		ids := []int64{created.Action.ID}
		for _, n := range created.NextActions {
			ids = append(ids, n.ID)
		}
		after := func(err error) error {
			// JSON and YAML have printed nothing yet, so print what holds the password.
			if a.flags.output != "table" && (created.RootPassword != nil || created.AppPassword != nil) {
				_ = a.printer().Object(created)
			}
			return fmt.Errorf("server %s was created, but: %w", id64(created.Server.ID), err)
		}
		api.Timeout = wo.Timeout
		done, err := api.Wait(cmd.Context(), a.env.Stderr, a.stderrTTY(), ids...)
		if err != nil {
			return after(err)
		}
		srv, err := api.C.Servers.Get(cmd.Context(), created.Server.ID)
		if err != nil {
			return after(err)
		}
		if a.flags.output != "table" {
			return a.printer().Object(map[string]any{"server": srv, "action": done[0], "next_actions": done[1:],
				"root_password": created.RootPassword, "root_password_emailed": created.RootPasswordEmailed, "app_password": created.AppPassword})
		}
		fmt.Fprintf(out, "Server %s created\n", id64(srv.ID))
		if srv.PublicNet.IPv4 != nil {
			fmt.Fprintf(out, "IPv4: %s\n", ipString(srv.PublicNet.IPv4))
		}
		if srv.PublicNet.IPv6 != nil {
			fmt.Fprintf(out, "IPv6: %s\n", ipString(srv.PublicNet.IPv6))
		}
		return nil
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "server name")
	f.StringVar(&typ, "type", "", "server type id or name")
	f.StringVar(&image, "image", "", "image id or name")
	f.StringVar(&snapshot, "snapshot", "", "snapshot id or name to build from instead of an image")
	f.StringVar(&appKey, "app", "", "app to install at first boot, such as docker; needs --image")
	f.StringVar(&location, "location", "", "location id or name (defaults to the snapshot's with --snapshot)")
	f.StringArrayVar(&sshKeys, "ssh-key", nil, "SSH key id or name (repeatable)")
	f.StringArrayVar(&firewalls, "firewall", nil, "firewall id or name to apply (repeatable)")
	f.StringArrayVar(&networks, "network", nil, "private network id or name, optionally name=ip (repeatable)")
	f.StringVar(&placementGroup, "placement-group", "", "placement group id or name; its servers never share a host")
	f.StringVar(&userDataFile, "user-data-from-file", "", "read cloud-init user data from a file")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable)")
	f.StringVar(&ipv4, "ipv4", "true", "IPv4 address: true for a new one, false for none, or a primary IP id or name")
	f.StringVar(&ipv6, "ipv6", "false", "IPv6 address: true for a new one, false for none, or a primary IP id or name")
	f.BoolVar(&withoutIPv4, "without-ipv4", false, "same as --ipv4=false")
	f.BoolVar(&withIPv6, "with-ipv6", false, "same as --ipv6=true")
	f.BoolVar(&start, "start-after-create", true, "start the server once it is created")
	f.BoolVar(&backups, "backups", false, "turn on scheduled backups")
	f.IntVar(&backupKeep, "backup-keep", defaultBackupKeep, "backups to keep, 1-14 (with --backups)")
	addServerProtectFlags(f, &protectDelete, &protectRebuild)
	for _, n := range []string{"name", "type"} {
		_ = cmd.MarkFlagRequired(n)
	}
	cmd.MarkFlagsMutuallyExclusive("image", "snapshot")
	cmd.MarkFlagsOneRequired("image", "snapshot")
	return cmd
}

func serverListCmd(a *app) *cobra.Command {
	var selector string
	var statuses []string
	return listCmd(a, "list", "List servers",
		[]string{"ID", "NAME", "STATUS", "RESCUE", "IPV4", "IPV6", "TYPE", "IMAGE", "LOCATION", "AGE"},
		func(c *cobra.Command) {
			c.Flags().StringVar(&selector, "selector", "", "label selector, e.g. env=prod")
			c.Flags().StringArrayVar(&statuses, "status", nil, "only servers in this status (repeatable)")
		},
		func(c *cobra.Command, api *API) ([]nebla.Server, error) {
			var p nebla.ServerListOpts
			if selector != "" {
				p.LabelSelector = selector
			}
			if len(statuses) > 0 {
				for _, st := range statuses {
					p.Status = append(p.Status, nebla.ServerStatus(st))
				}
			}
			return api.Servers(c.Context(), p)
		},
		func(s nebla.Server) []string {
			return []string{id64(s.ID), s.Name, string(s.Status), s.Rescue.State, ipString(s.PublicNet.IPv4), ipString(s.PublicNet.IPv6),
				s.ServerType.Name, serverImageName(s), s.Location.Name, age(s.Created, time.Now())}
		})
}

func serverDescribeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "describe <ref>",
		Short: "Show a server by id or name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			s, err := api.Server(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			p := a.printer()
			if a.flags.output != "table" {
				return p.Object(s)
			}
			t := s.ServerType
			names := serverIPNames(cmd.Context(), api, s.ID)
			p.KV([][2]string{
				{"ID", id64(s.ID)},
				{"Name", s.Name},
				{"Status", string(s.Status)}, {"Rescue", s.Rescue.State},
				{"Created", s.Created.Format(time.RFC3339)},
				{"IPv4", ipWithName(s.PublicNet.IPv4, names)},
				{"IPv6", ipWithName(s.PublicNet.IPv6, names)},
				{"Type", fmt.Sprintf("%s (%d cores, %s, %d GB)", t.Name, t.Cores, memoryString(t.MemoryMB), t.DiskGB)},
				{"Image", serverImageName(s)},
				{"Location", s.Location.Name},
				{"Disk", fmt.Sprintf("%d GB", s.DiskGB)},
				{"Labels", labelString(s.Labels)},
				{"Firewalls", serverFirewalls(s.Firewalls)},
				{"Private networks", serverPrivateNets(s)},
				{"Placement group", serverPlacementGroup(s)},
				{"Protection", protectionLine(s.Protection.Delete, &s.Protection.Rebuild)},
			})
			return nil
		},
	}
}

func serverDeleteCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <ref>",
		Short: "Delete a server by id or name",
		Args:  cobra.ExactArgs(1),
	}
	var keepAll bool
	var keep []string
	cmd.Flags().BoolVar(&keepAll, "keep-ips", false, "keep all of the server's primary IPs in the project")
	cmd.Flags().StringArrayVar(&keep, "keep-ip", nil, "keep this primary IP id or name (repeatable)")
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Server(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		var plan keepPlan
		// A delete-protected server gets a 409, so leave its IPs untouched.
		if !s.Protection.Delete {
			if plan, err = keepPrimaryIPs(cmd.Context(), api, s, keepAll, keep); err != nil {
				return err
			}
		}
		kept := plan.kept
		if a.flags.output == "table" && len(plan.survivors) > 0 {
			fmt.Fprintf(a.env.Stderr, "These primary IPs stay in the project after the delete: %s\n", pipNames(plan.survivors))
		}
		del, err := api.C.Servers.Delete(cmd.Context(), s.ID)
		if err != nil {
			if len(plan.changed) > 0 {
				fmt.Fprintf(a.env.Stderr, "The server was not deleted, but auto-delete is now off for: %s. Turn it back on with `nebla primary-ip update <ref> --auto-delete=true`.\n", pipNames(plan.changed))
			}
			return err
		}
		act, err := a.waitAction(cmd, api, wo, *del)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(act)
		}
		if wo.NoWait {
			fmt.Fprintf(a.env.Stdout, "Server %s is being deleted (action %s)\n", s.Name, id64(act.ID))
			return nil
		}
		fmt.Fprintf(a.env.Stdout, "Server %s deleted\n", s.Name)
		for _, p := range kept {
			fmt.Fprintf(a.env.Stdout, "Kept %s (%s); it stays in the project and counts toward quota\n", p.Name, p.IP)
		}
		return nil
	}
	return cmd
}

// keepPlan is what keepPrimaryIPs did: the IPs asked to be kept, the ones whose auto-delete it turned off, and every IP that survives.
type keepPlan struct {
	kept, changed, survivors []nebla.PrimaryIP
}

func pipNames(ps []nebla.PrimaryIP) string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = fmt.Sprintf("%s (%s)", p.Name, p.IP)
	}
	return strings.Join(names, ", ")
}

// keepPrimaryIPs turns off auto-delete on the server's IPs that should outlive it, before the delete.
func keepPrimaryIPs(ctx context.Context, api *API, s nebla.Server, all bool, refs []string) (keepPlan, error) {
	var plan keepPlan
	if all && len(refs) > 0 {
		return plan, errors.New("use either --keep-ips or --keep-ip, not both")
	}
	sid := id64(s.ID)
	own, err := api.PrimaryIPs(ctx, nebla.PrimaryIPListOpts{Server: sid})
	if err != nil {
		return plan, err
	}
	if all {
		plan.kept = own
	}
	for _, ref := range refs {
		p, err := api.PrimaryIP(ctx, ref)
		if err != nil {
			return plan, err
		}
		if p.Server == nil || p.Server.ID != s.ID {
			return plan, fmt.Errorf("primary IP %q is not assigned to server %s", ref, s.Name)
		}
		plan.kept = append(plan.kept, p)
	}
	off := false
	for _, p := range plan.kept {
		if !p.AutoDelete || p.Protection.Delete {
			continue
		}
		if _, err := api.C.PrimaryIPs.Update(ctx, p.ID, nebla.PrimaryIPUpdateOpts{AutoDelete: &off}); err != nil {
			return plan, err
		}
		plan.changed = append(plan.changed, p)
	}
	// A delete-protected IP is unassigned and kept by the delete itself, whatever its auto-delete.
	for _, p := range own {
		if p.Protection.Delete && p.AutoDelete && !slices.ContainsFunc(plan.kept, func(k nebla.PrimaryIP) bool { return k.ID == p.ID }) {
			plan.kept = append(plan.kept, p)
		}
	}
	// Survivors: the ones just kept plus the ones already stored with auto-delete off.
	for _, p := range own {
		if !p.AutoDelete || slices.ContainsFunc(plan.kept, func(k nebla.PrimaryIP) bool { return k.ID == p.ID }) {
			plan.survivors = append(plan.survivors, p)
		}
	}
	return plan, nil
}

func serverRenameCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "rename <ref> <new-name>",
		Short: "Rename a server",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			newName := args[1]
			if newName == "" {
				return errors.New("new name is empty")
			}
			api, err := a.api()
			if err != nil {
				return err
			}
			s, err := api.Server(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			v, err := api.C.Servers.Update(cmd.Context(), s.ID, nebla.ServerUpdateOpts{Name: &newName})
			if err != nil {
				return err
			}
			if a.flags.output != "table" {
				return a.printer().Object(v)
			}
			fmt.Fprintf(a.env.Stdout, "Server %s renamed to %s\n", s.Name, v.Name)
			return nil
		},
	}
}

// serverPlacementGroup is the name of the server's placement group, or "-".
func serverPlacementGroup(s nebla.Server) string {
	if s.PlacementGroup == nil {
		return "-"
	}
	return s.PlacementGroup.Name
}

// serverImageName is the server's image, or "-" when it was built from a snapshot whose image is gone.
func serverImageName(s nebla.Server) string {
	if s.Image == nil {
		return "-"
	}
	return s.Image.Name
}

func serverUpdateCmd(a *app) *cobra.Command {
	var name string
	var labels []string
	var protectDelete, protectRebuild bool
	cmd := &cobra.Command{Use: "update <ref>", Short: "Rename a server, replace its labels or change its protection", Args: cobra.ExactArgs(1)}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "new name")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable); replaces all labels")
	addServerProtectFlags(f, &protectDelete, &protectRebuild)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		prot := serverProtectionInput(f, protectDelete, protectRebuild)
		if name == "" && len(labels) == 0 && prot == nil {
			return errors.New("nothing to update: pass --name, --label, --protect-delete or --protect-rebuild")
		}
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Server(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		opts := nebla.ServerUpdateOpts{Protection: prot}
		if name != "" {
			opts.Name = &name
		}
		if lbl != nil {
			opts.Labels = &lbl
		}
		upd, err := api.C.Servers.Update(cmd.Context(), s.ID, opts)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(upd)
		}
		fmt.Fprintf(a.env.Stdout, "Server %s updated\n", upd.Name)
		return nil
	}
	return cmd
}
