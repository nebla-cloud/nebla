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

	"github.com/nebla-cloud/nebla/internal/cli/apiclient"
	"github.com/spf13/cobra"
)

type actionCall func(api *API, cmd *cobra.Command, id int64) (*apiclient.ActionCreated, error)

// runServerAction resolves the server, starts the action and waits unless --no-wait.
func runServerAction(a *app, cmd *cobra.Command, wo *waitOpts, ref string, call actionCall, done string) error {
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
	act := v.Action
	if !wo.NoWait {
		api.Timeout = wo.Timeout
		fin, err := api.Wait(cmd.Context(), a.env.Stderr, a.stderrTTY(), act.Id)
		if err != nil {
			return err
		}
		act = oldAction(fin[0])
	}
	if a.flags.output != "table" {
		return a.printer().Object(act)
	}
	if wo.NoWait {
		fmt.Fprintf(a.env.Stdout, "Server %s: action %s started\n", s.Name, id64(act.Id))
		return nil
	}
	fmt.Fprintf(a.env.Stdout, "Server %s %s\n", s.Name, done)
	return nil
}

func serverActionCmds(a *app) []*cobra.Command {
	table := []struct {
		use, short, past string
		call             actionCall
	}{
		{"poweron", "Power on a server", "powered on", func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.PoweronServerWithResponse(c.Context(), id)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}},
		{"poweroff", "Power off a server", "powered off", func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.PoweroffServerWithResponse(c.Context(), id)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}},
		{"reboot", "Reboot a server", "rebooted", func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.RebootServerWithResponse(c.Context(), id)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}},
		{"reset", "Hard reset a server", "reset", func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.ResetServerWithResponse(c.Context(), id)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}},
		{"shutdown", "Gracefully shut down a server", "shut down", func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.ShutdownServerWithResponse(c.Context(), id)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}},
	}
	var cmds []*cobra.Command
	for _, e := range table {
		e := e
		cmd := &cobra.Command{Use: e.use + " <ref>", Short: e.short, Args: cobra.ExactArgs(1)}
		wo := addWaitFlags(cmd)
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			return runServerAction(a, cmd, wo, args[0], e.call, e.past)
		}
		cmds = append(cmds, cmd)
	}
	return append(cmds, serverRebuildCmd(a), serverChangeTypeCmd(a), serverResetPasswordCmd(a),
		serverNetworkCmd(a, "attach-to-network", "Attach a server to a private network", "attached to", true),
		serverNetworkCmd(a, "detach-from-network", "Detach a server from a private network", "detached from", false))
}

func serverRebuildCmd(a *app) *cobra.Command {
	var image, snapshot string
	cmd := &cobra.Command{Use: "rebuild <ref>", Short: "Rebuild a server from an image or a snapshot", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().StringVar(&image, "image", "", "image id or name")
	cmd.Flags().StringVar(&snapshot, "snapshot", "", "snapshot id or name")
	cmd.MarkFlagsMutuallyExclusive("image", "snapshot")
	cmd.MarkFlagsOneRequired("image", "snapshot")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		body, from := apiclient.RebuildInput{Image: &image}, image
		if snapshot != "" {
			body, from = apiclient.RebuildInput{Snapshot: &snapshot}, snapshot
		}
		call := func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.RebuildServerWithResponse(c.Context(), id, body)
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}
		return runServerAction(a, cmd, wo, args[0], call, "rebuilt from "+from)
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
		call := func(api *API, c *cobra.Command, id int64) (*apiclient.ActionCreated, error) {
			r, err := api.old.ChangeServerTypeWithResponse(c.Context(), id, apiclient.ChangeTypeInput{ServerType: typ, UpgradeDisk: upgrade})
			if err != nil {
				return nil, err
			}
			return result(r.StatusCode(), r.Body, r.JSON201)
		}
		return runServerAction(a, cmd, wo, args[0], call, "changed to "+typ)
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
		r, err := api.old.ResetServerPasswordWithResponse(cmd.Context(), s.ID)
		if err != nil {
			return err
		}
		v, err := result(r.StatusCode(), r.Body, r.JSON201)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(v)
		}
		fmt.Fprintf(a.env.Stdout, "Root password: %s\n", v.RootPassword)
		fmt.Fprintln(a.env.Stderr, "Shown once. Save it now.")
		return nil
	}
	return cmd
}
