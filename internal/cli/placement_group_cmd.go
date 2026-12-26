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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

func newPlacementGroupCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "placement-group", Short: "Manage placement groups, which keep servers on different hosts"}
	cmd.AddCommand(pgListCmd(a), pgDescribeCmd(a), pgCreateCmd(a), pgUpdateCmd(a), pgDeleteCmd(a))
	return cmd
}

func pgListCmd(a *app) *cobra.Command {
	var selector string
	return listCmd(a, "list", "List placement groups",
		[]string{"ID", "NAME", "SERVERS", "SEPARATED"},
		func(c *cobra.Command) {
			c.Flags().StringVarP(&selector, "selector", "l", "", "label selector, e.g. env=prod")
		},
		func(c *cobra.Command, api *API) ([]nebla.PlacementGroup, error) {
			return api.PlacementGroups(c.Context(), nebla.PlacementGroupListOpts{LabelSelector: selector})
		},
		func(g nebla.PlacementGroup) []string {
			return []string{id64(g.ID), g.Name, strconv.Itoa(len(g.Servers)), pgSeparated(g)}
		})
}

func pgServerNames(servers []nebla.PlacementGroupServer) []string {
	names := make([]string, len(servers))
	for i, s := range servers {
		names[i] = s.Name
	}
	return names
}

// pgSeparated is "yes", or "no" and which servers share a host.
func pgSeparated(g nebla.PlacementGroup) string {
	if g.Separated {
		return "yes"
	}
	parts := make([]string, 0, len(g.Conflicts))
	for _, c := range g.Conflicts {
		names := pgServerNames(c)
		if len(names) < 2 {
			continue
		}
		last := len(names) - 1
		parts = append(parts, strings.Join(names[:last], ", ")+" and "+names[last]+" share a host")
	}
	if len(parts) == 0 {
		return "no"
	}
	return "no: " + strings.Join(parts, "; ")
}

func pgDescribeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "describe <ref>",
		Short: "Show a placement group by id or name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			g, err := api.PlacementGroup(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			p := a.printer()
			if a.flags.output != "table" {
				return p.Object(g)
			}
			servers := "-"
			if len(g.Servers) > 0 {
				servers = strings.Join(pgServerNames(g.Servers), ", ")
			}
			p.KV([][2]string{
				{"ID", id64(g.ID)},
				{"Name", g.Name},
				{"Created", g.Created.Format(time.RFC3339)},
				{"Servers", servers},
				{"Separated", pgSeparated(g)},
				{"Labels", labelString(g.Labels)},
			})
			return nil
		},
	}
}

func pgCreateCmd(a *app) *cobra.Command {
	var name string
	var labels []string
	cmd := &cobra.Command{Use: "create", Short: "Create a placement group", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&name, "name", "", "placement group name")
	cmd.Flags().StringArrayVar(&labels, "label", nil, "label as key=value (repeatable)")
	_ = cmd.MarkFlagRequired("name")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		created, err := api.C.PlacementGroups.Create(cmd.Context(), nebla.PlacementGroupCreateOpts{Name: name, Labels: lbl})
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(created)
		}
		fmt.Fprintf(a.env.Stdout, "Placement group %s created\n", created.Name)
		return nil
	}
	return cmd
}

func pgUpdateCmd(a *app) *cobra.Command {
	var name string
	var labels []string
	cmd := &cobra.Command{Use: "update <ref>", Short: "Change a placement group's name or labels", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringArrayVar(&labels, "label", nil, "label as key=value (repeatable); replaces all labels")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("name") && len(labels) == 0 {
			return errors.New("nothing to update: pass --name or --label")
		}
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		g, err := api.PlacementGroup(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		var opts nebla.PlacementGroupUpdateOpts
		if cmd.Flags().Changed("name") {
			opts.Name = &name
		}
		if lbl != nil {
			opts.Labels = &lbl
		}
		upd, err := api.C.PlacementGroups.Update(cmd.Context(), g.ID, opts)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(upd)
		}
		fmt.Fprintf(a.env.Stdout, "Placement group %s updated\n", upd.Name)
		return nil
	}
	return cmd
}

func pgDeleteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <ref>",
		Short: "Delete a placement group; its servers stay",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			g, err := api.PlacementGroup(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := api.C.PlacementGroups.Delete(cmd.Context(), g.ID); err != nil {
				return err
			}
			if a.flags.output != "table" {
				return nil
			}
			fmt.Fprintf(a.env.Stdout, "Placement group %s deleted\n", g.Name)
			return nil
		},
	}
}

func serverJoinPlacementGroupCmd(a *app) *cobra.Command {
	var group string
	cmd := &cobra.Command{Use: "add-to-placement-group <server>", Short: "Add a server to a placement group, leaving the one it is in", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&group, "placement-group", "", "placement group id or name")
	_ = cmd.MarkFlagRequired("placement-group")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if group == "" {
			return errors.New("--placement-group needs an id or name; to leave a group use remove-from-placement-group")
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Server(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		upd, err := api.C.Servers.Update(cmd.Context(), s.ID, nebla.ServerUpdateOpts{PlacementGroup: &group})
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(upd)
		}
		if upd.PlacementGroup != nil {
			group = upd.PlacementGroup.Name
		}
		fmt.Fprintf(a.env.Stdout, "Server %s added to placement group %s\n", upd.Name, group)
		return nil
	}
	return cmd
}

func serverLeavePlacementGroupCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove-from-placement-group <server>",
		Short: "Take a server out of its placement group",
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
			if s.PlacementGroup == nil {
				return fmt.Errorf("server %s is not in a placement group", s.Name)
			}
			none := ""
			upd, err := api.C.Servers.Update(cmd.Context(), s.ID, nebla.ServerUpdateOpts{PlacementGroup: &none})
			if err != nil {
				return err
			}
			if a.flags.output != "table" {
				return a.printer().Object(upd)
			}
			fmt.Fprintf(a.env.Stdout, "Server %s removed from placement group %s\n", upd.Name, s.PlacementGroup.Name)
			return nil
		},
	}
}
