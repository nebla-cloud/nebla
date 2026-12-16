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
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

func newVolumeCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "volume", Short: "Manage volumes"}
	cmd.AddCommand(volumeCreateCmd(a), volumeListCmd(a), volumeDescribeCmd(a), volumeUpdateCmd(a),
		volumeAttachCmd(a), volumeDetachCmd(a), volumeResizeCmd(a), volumeDeleteCmd(a))
	return cmd
}

func sizeString(gb int) string { return fmt.Sprintf("%d GB", gb) }

// serverNames maps server ids to names; ids it cannot resolve stay unmapped.
func serverNames(ctx context.Context, api *API, vols ...nebla.Volume) map[int64]string {
	names := map[int64]string{}
	for _, v := range vols {
		if v.Server != nil {
			list, err := api.Servers(ctx, nebla.ServerListOpts{})
			if err == nil {
				for _, s := range list {
					names[s.ID] = s.Name
				}
			}
			break
		}
	}
	return names
}

func volumeServer(v nebla.Volume, names map[int64]string) string {
	if v.Server == nil {
		return "-"
	}
	if n, ok := names[*v.Server]; ok {
		return n
	}
	return id64(*v.Server)
}

func volumeCreateCmd(a *app) *cobra.Command {
	var (
		name, location, server string
		size                   int
		labels                 []string
		protectDelete          bool
	)
	cmd := &cobra.Command{Use: "create", Short: "Create a volume", Args: cobra.NoArgs}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		opts := nebla.VolumeCreateOpts{Name: name, Size: size, Location: location, Labels: lbl, Protection: protectionInput(cmd.Flags(), protectDelete)}
		if server != "" {
			s, err := api.Server(cmd.Context(), server)
			if err != nil {
				return err
			}
			opts.Server = id64(s.ID)
		}
		created, err := api.C.Volumes.Create(cmd.Context(), opts)
		if err != nil {
			return err
		}
		out := a.env.Stdout
		if wo.NoWait {
			if a.flags.output != "table" {
				return a.printer().Object(created)
			}
			fmt.Fprintf(out, "Volume %s is being created (action %s)\n", id64(created.Volume.ID), id64(created.Action.ID))
			return nil
		}
		after := func(err error) error {
			return fmt.Errorf("volume %s was created, but: %w", id64(created.Volume.ID), err)
		}
		api.Timeout = wo.Timeout
		done, err := api.Wait(cmd.Context(), a.env.Stderr, a.stderrTTY(), created.Action.ID)
		if err != nil {
			return after(err)
		}
		vol, err := api.C.Volumes.Get(cmd.Context(), created.Volume.ID)
		if err != nil {
			return after(err)
		}
		if a.flags.output != "table" {
			return a.printer().Object(map[string]any{"volume": vol, "action": done[0]})
		}
		fmt.Fprintf(out, "Volume %s created\n", id64(vol.ID))
		return nil
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "volume name")
	f.IntVar(&size, "size", 0, "size in GB")
	f.StringVar(&location, "location", "", "location id or name (optional with --server)")
	f.StringVar(&server, "server", "", "server id or name to attach to")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable)")
	addProtectDeleteFlag(f, &protectDelete)
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("size")
	return cmd
}

func volumeListCmd(a *app) *cobra.Command {
	var selector, server string
	var volNames map[int64]string
	return listCmd(a, "list", "List volumes",
		[]string{"ID", "NAME", "SIZE", "SERVER", "LOCATION", "STATUS"},
		func(c *cobra.Command) {
			c.Flags().StringVarP(&selector, "selector", "l", "", "label selector, e.g. env=prod")
			c.Flags().StringVar(&server, "server", "", "only volumes attached to this server id or name")
		},
		func(c *cobra.Command, api *API) ([]nebla.Volume, error) {
			var p nebla.VolumeListOpts
			if selector != "" {
				p.LabelSelector = selector
			}
			if server != "" {
				s, err := api.Server(c.Context(), server)
				if err != nil {
					return nil, err
				}
				ref := id64(s.ID)
				p.Server = ref
			}
			vols, err := api.Volumes(c.Context(), p)
			if err != nil {
				return nil, err
			}
			if a.flags.output == "table" {
				volNames = serverNames(c.Context(), api, vols...)
			}
			return vols, nil
		},
		func(v nebla.Volume) []string {
			return []string{id64(v.ID), v.Name, sizeString(v.Size), volumeServer(v, volNames), v.Location.Name, string(v.Status)}
		})
}

func volumeDescribeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "describe <ref>",
		Short: "Show a volume by id or name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			v, err := api.Volume(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			p := a.printer()
			if a.flags.output != "table" {
				return p.Object(v)
			}
			p.KV([][2]string{
				{"ID", id64(v.ID)},
				{"Name", v.Name},
				{"Status", string(v.Status)},
				{"Created", v.Created.Format(time.RFC3339)},
				{"Size", sizeString(v.Size)},
				{"Location", v.Location.Name},
				{"Server", volumeServer(v, serverNames(cmd.Context(), api, v))},
				{"Linux device", v.LinuxDevice},
				{"Labels", labelString(v.Labels)},
				{"Protection", protectionLine(v.Protection.Delete, nil)},
			})
			return nil
		},
	}
}

func volumeUpdateCmd(a *app) *cobra.Command {
	var name string
	var labels []string
	var protectDelete bool
	cmd := &cobra.Command{Use: "update <ref>", Short: "Rename a volume, replace its labels or change its protection", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringArrayVar(&labels, "label", nil, "label as key=value (repeatable); replaces all labels")
	addProtectDeleteFlag(cmd.Flags(), &protectDelete)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		prot := protectionInput(cmd.Flags(), protectDelete)
		if name == "" && len(labels) == 0 && prot == nil {
			return errors.New("nothing to update: pass --name, --label or --protect-delete")
		}
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		v, err := api.Volume(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		opts := nebla.VolumeUpdateOpts{Protection: prot}
		if name != "" {
			opts.Name = &name
		}
		if lbl != nil {
			opts.Labels = &lbl
		}
		upd, err := api.C.Volumes.Update(cmd.Context(), v.ID, opts)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(upd)
		}
		fmt.Fprintf(a.env.Stdout, "Volume %s updated\n", upd.Name)
		return nil
	}
	return cmd
}

// actionCall starts a volume action.
type actionCall func(api *API, cmd *cobra.Command, id int64) (*nebla.Action, error)

// runVolumeAction resolves the volume, starts the action and waits unless --no-wait.
func runVolumeAction(a *app, cmd *cobra.Command, wo *waitOpts, ref string, call actionCall, done string) error {
	api, err := a.api()
	if err != nil {
		return err
	}
	v, err := api.Volume(cmd.Context(), ref)
	if err != nil {
		return err
	}
	started, err := call(api, cmd, v.ID)
	if err != nil {
		return err
	}
	act, err := a.waitAction(cmd, api, wo, *started)
	if err != nil {
		return err
	}
	if a.flags.output != "table" {
		return a.printer().Object(act)
	}
	if wo.NoWait {
		fmt.Fprintf(a.env.Stdout, "Volume %s: action %s started\n", v.Name, id64(act.ID))
		return nil
	}
	fmt.Fprintf(a.env.Stdout, "Volume %s %s\n", v.Name, done)
	return nil
}

func volumeAttachCmd(a *app) *cobra.Command {
	var server string
	cmd := &cobra.Command{Use: "attach <ref>", Short: "Attach a volume to a server", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().StringVar(&server, "server", "", "server id or name")
	_ = cmd.MarkFlagRequired("server")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			s, err := api.Server(c.Context(), server)
			if err != nil {
				return nil, err
			}
			return api.C.Volumes.Attach(c.Context(), id, nebla.VolumeAttachOpts{Server: id64(s.ID)})
		}
		return runVolumeAction(a, cmd, wo, args[0], call, "attached to "+server)
	}
	return cmd
}

func volumeDetachCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "detach <ref>", Short: "Detach a volume from its server", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Volumes.Detach(c.Context(), id)
		}
		return runVolumeAction(a, cmd, wo, args[0], call, "detached")
	}
	return cmd
}

func volumeResizeCmd(a *app) *cobra.Command {
	var size int
	cmd := &cobra.Command{Use: "resize <ref>", Short: "Grow a volume", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().IntVar(&size, "size", 0, "new size in GB")
	_ = cmd.MarkFlagRequired("size")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Volumes.Resize(c.Context(), id, nebla.VolumeResizeOpts{Size: size})
		}
		return runVolumeAction(a, cmd, wo, args[0], call, "resized to "+sizeString(size))
	}
	return cmd
}

func volumeDeleteCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "delete <ref>", Short: "Delete a volume by id or name", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		api, err := a.api()
		if err != nil {
			return err
		}
		v, err := api.Volume(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		del, err := api.C.Volumes.Delete(cmd.Context(), v.ID)
		if err != nil {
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
			fmt.Fprintf(a.env.Stdout, "Volume %s is being deleted (action %s)\n", v.Name, id64(act.ID))
			return nil
		}
		fmt.Fprintf(a.env.Stdout, "Volume %s deleted\n", v.Name)
		return nil
	}
	return cmd
}
