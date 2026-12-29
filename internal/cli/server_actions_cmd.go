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
	"fmt"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

type serverActionCall func(api *API, cmd *cobra.Command, id int64) (*nebla.Action, error)

// rebuildOutput is a rebuild's JSON and YAML output: the action's fields plus any new root password.
type rebuildOutput struct {
	nebla.Action
	RootPassword        *string `json:"root_password"`
	RootPasswordEmailed bool    `json:"root_password_emailed"`
	AppPassword         *string `json:"app_password"`
}

// printRootPassword shows a new root password in table output; nil means there is none to show.
func (a *app) printRootPassword(password *string) {
	if password == nil || a.flags.output != "table" {
		return
	}
	fmt.Fprintf(a.env.Stdout, "Root password: %s\n", *password)
	fmt.Fprintln(a.env.Stderr, "Shown once. Save it now.")
}

// printAppPassword shows a new app password in table output; nil means there is none to show.
func (a *app) printAppPassword(password *string) {
	if password == nil || a.flags.output != "table" {
		return
	}
	fmt.Fprintf(a.env.Stdout, "App password: %s\n", *password)
	fmt.Fprintln(a.env.Stderr, "Shown once. Save it now.")
}

// runRebuild is runServerAction for a rebuild, which may make a new root password.
func runRebuild(a *app, cmd *cobra.Command, wo *waitOpts, ref string, opts nebla.ServerRebuildOpts, done string) error {
	out := &rebuildOutput{}
	call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
		res, err := api.C.Servers.RebuildWithPassword(c.Context(), id, opts)
		if err != nil {
			return nil, err
		}
		out.RootPassword, out.RootPasswordEmailed, out.AppPassword = res.RootPassword, res.RootPasswordEmailed, res.AppPassword
		a.printRootPassword(res.RootPassword)
		a.printAppPassword(res.AppPassword)
		return &res.Action, nil
	}
	return runServerAction(a, cmd, wo, ref, call, done, out)
}

// runServerAction resolves the server, starts the action and waits unless --no-wait.
// rebuild is nil for every action but a rebuild.
func runServerAction(a *app, cmd *cobra.Command, wo *waitOpts, ref string, call serverActionCall, done string, rebuild *rebuildOutput) error {
	api, err := a.api()
	if err != nil {
		return err
	}
	s, err := api.Server(cmd.Context(), ref)
	if err != nil {
		return err
	}
	v, err := call(api, cmd, s.ID)
	if err != nil {
		return err
	}
	act, err := a.waitAction(cmd, api, wo, *v)
	if err != nil {
		// JSON and YAML have printed nothing yet, so the password would be lost.
		if rebuild != nil && (rebuild.RootPassword != nil || rebuild.AppPassword != nil) && a.flags.output != "table" {
			rebuild.Action = act
			_ = a.printer().Object(rebuild)
		}
		return err
	}
	if a.flags.output != "table" {
		if rebuild != nil {
			rebuild.Action = act
			return a.printer().Object(rebuild)
		}
		return a.printer().Object(act)
	}
	if wo.NoWait {
		fmt.Fprintf(a.env.Stdout, "Server %s: action %s started\n", s.Name, id64(act.ID))
		return nil
	}
	fmt.Fprintf(a.env.Stdout, "Server %s %s\n", s.Name, done)
	return nil
}

func serverActionCmds(a *app) []*cobra.Command {
	table := []struct {
		use, short, past string
		call             serverActionCall
	}{
		{"poweron", "Power on a server", "powered on", func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.PowerOn(c.Context(), id)
		}},
		{"poweroff", "Power off a server", "powered off", func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.PowerOff(c.Context(), id)
		}},
		{"reboot", "Reboot a server", "rebooted", func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.Reboot(c.Context(), id)
		}},
		{"reset", "Hard reset a server", "reset", func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.Reset(c.Context(), id)
		}},
		{"shutdown", "Gracefully shut down a server", "shut down", func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.Shutdown(c.Context(), id)
		}},
	}
	var cmds []*cobra.Command
	for _, e := range table {
		e := e
		cmd := &cobra.Command{Use: e.use + " <ref>", Short: e.short, Args: cobra.ExactArgs(1)}
		wo := addWaitFlags(cmd)
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			return runServerAction(a, cmd, wo, args[0], e.call, e.past, nil)
		}
		cmds = append(cmds, cmd)
	}
	return append(cmds, serverRescueCmd(a, true), serverRescueCmd(a, false), serverRebuildCmd(a), serverChangeTypeCmd(a), serverResetPasswordCmd(a),
		serverNetworkCmd(a, "attach-to-network", "Attach a server to a private network", "attached to", true),
		serverNetworkCmd(a, "detach-from-network", "Detach a server from a private network", "detached from", false),
		serverJoinPlacementGroupCmd(a), serverLeavePlacementGroupCmd(a))
}

func serverRebuildCmd(a *app) *cobra.Command {
	var image, snapshot string
	var dropApp bool
	cmd := &cobra.Command{Use: "rebuild <ref>", Short: "Rebuild a server from an image or a snapshot", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().StringVar(&image, "image", "", "image id or name")
	cmd.Flags().StringVar(&snapshot, "snapshot", "", "snapshot id or name")
	cmd.Flags().BoolVar(&dropApp, "drop-app", false, "don't install the server's app again")
	cmd.MarkFlagsMutuallyExclusive("image", "snapshot")
	cmd.MarkFlagsOneRequired("image", "snapshot")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		body, from := nebla.ServerRebuildOpts{Image: image, DropApp: dropApp}, image
		if snapshot != "" {
			body, from = nebla.ServerRebuildOpts{Snapshot: snapshot, DropApp: dropApp}, snapshot
		}
		return runRebuild(a, cmd, wo, args[0], body, "rebuilt from "+from)
	}
	return cmd
}

func serverChangeTypeCmd(a *app) *cobra.Command {
	var typ string
	var upgrade bool
	cmd := &cobra.Command{Use: "change-type <ref>", Short: "Change the type of a stopped server", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().StringVar(&typ, "type", "", "server type id or name")
	cmd.Flags().BoolVar(&upgrade, "upgrade-disk", false, "grow the disk to the new type's size")
	_ = cmd.MarkFlagRequired("type")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.ChangeType(c.Context(), id, nebla.ServerChangeTypeOpts{ServerType: typ, UpgradeDisk: upgrade})
		}
		return runServerAction(a, cmd, wo, args[0], call, "changed to "+typ, nil)
	}
	return cmd
}

func serverResetPasswordCmd(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "reset-password <ref>", Short: "Set a new random root password through the guest agent", Args: cobra.ExactArgs(1)}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Server(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if !yes {
			if err := a.confirm(cmd.Context(), fmt.Sprintf("Reset the root password of %s? The old password stops working.", s.Name)); err != nil {
				return err
			}
		}
		v, err := api.C.Servers.ResetPassword(cmd.Context(), s.ID)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(v)
		}
		a.printRootPassword(&v.RootPassword)
		return nil
	}
	return cmd
}

func serverRescueCmd(a *app, enter bool) *cobra.Command {
	var force, yes, noStart bool
	var keys []string
	cmd := &cobra.Command{Use: "exit-rescue <ref>", Short: "Restore the installed OS after rescue", Args: cobra.ExactArgs(1)}
	if enter {
		cmd.Use = "enter-rescue <ref>"
		cmd.Short = "Boot a temporary repair system"
		cmd.Flags().StringArrayVar(&keys, "ssh-key", nil, "project SSH key ID or name (repeatable)")
	} else {
		cmd.Flags().BoolVar(&noStart, "no-start", false, "restore boot settings and leave the server off")
	}
	cmd.Flags().BoolVar(&force, "force-stop", false, "allow a hard stop after graceful shutdown times out")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip confirmation")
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
		var ids []int64
		for _, key := range keys {
			k, err := api.SSHKey(cmd.Context(), key)
			if err != nil {
				return err
			}
			ids = append(ids, k.ID)
		}
		msg := "Exit rescue mode on " + s.Name + "? Sync and unmount repaired disks first."
		if enter {
			msg = "Restart " + s.Name + " in rescue mode? All attached disks will be writable and backups will pause."
		}
		if force {
			msg += " A forced stop may lose unsaved data."
		}
		if !yes {
			if err = a.confirm(cmd.Context(), msg); err != nil {
				return err
			}
		}
		var act nebla.Action
		if enter {
			result, err := api.C.Servers.EnterRescue(cmd.Context(), s.ID, nebla.ServerEnterRescueOpts{SSHKeys: ids, ForceStop: force})
			if err != nil {
				return err
			}
			act = result.Action
			// Deliver the one-time secret before any fallible polling.
			if a.flags.output == "table" {
				if _, err = fmt.Fprintf(a.env.Stdout, "Root console password (shown once): %s\n", result.RescuePassword); err != nil {
					return err
				}
			} else if err = a.printer().Object(result); err != nil {
				return err
			}
		} else {
			start := !noStart
			v, err := api.C.Servers.ExitRescue(cmd.Context(), s.ID, nebla.ServerExitRescueOpts{Start: &start, ForceStop: force})
			if err != nil {
				return err
			}
			act = *v
		}
		done, err := a.waitAction(cmd, api, wo, act)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			if !enter {
				return a.printer().Object(done)
			}
			return nil
		}
		fmt.Fprintf(a.env.Stdout, "%s: %s (action %d, %s)\n", s.Name, done.Command, done.ID, done.Status)
		return nil
	}
	return cmd
}
