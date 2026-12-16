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
	"os"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/cli/apiclient"
	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

func newSSHKeyCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "ssh-key", Short: "Manage SSH keys"}

	var name, pubKey, pubKeyFile string
	create := &cobra.Command{
		Use:   "create",
		Short: "Add an SSH key",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (pubKey == "") == (pubKeyFile == "") {
				return errors.New("one of --public-key or --public-key-from-file is required")
			}
			key := pubKey
			if pubKeyFile != "" {
				b, err := os.ReadFile(pubKeyFile)
				if err != nil {
					return err
				}
				key = string(b)
			}
			key = strings.TrimSpace(key)
			if key == "" {
				return errors.New("public key is empty")
			}
			api, err := a.api()
			if err != nil {
				return err
			}
			res, err := api.old.PostSshKeysWithResponse(cmd.Context(), apiclient.PostSshKeysJSONRequestBody{Name: name, PublicKey: key})
			if err != nil {
				return err
			}
			k, err := result(res.StatusCode(), res.Body, res.JSON201)
			if err != nil {
				return err
			}
			if a.flags.output != "table" {
				return a.printer().Object(k)
			}
			fmt.Fprintf(a.env.Stdout, "SSH key %s created\n", id64(k.Id))
			return nil
		},
	}
	create.Flags().StringVar(&name, "name", "", "key name")
	create.Flags().StringVar(&pubKey, "public-key", "", "public key text")
	create.Flags().StringVar(&pubKeyFile, "public-key-from-file", "", "read the public key from a file")
	_ = create.MarkFlagRequired("name")

	list := listCmd(a, "list", "List SSH keys", []string{"ID", "NAME", "FINGERPRINT", "AGE"}, nil,
		func(c *cobra.Command, api *API) ([]nebla.SSHKey, error) { return api.SSHKeys(c.Context()) },
		func(k nebla.SSHKey) []string {
			return []string{id64(k.ID), k.Name, k.Fingerprint, age(k.Created, time.Now())}
		})

	del := &cobra.Command{
		Use:   "delete <ref>",
		Short: "Delete an SSH key by id or name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			k, err := api.SSHKey(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			res, err := api.old.DeleteSshKeyWithResponse(cmd.Context(), k.ID)
			if err != nil {
				return err
			}
			if s := res.StatusCode(); s < 200 || s > 299 {
				return apiErr(s, res.Body)
			}
			if a.flags.output != "table" {
				return a.printer().Object(k)
			}
			fmt.Fprintf(a.env.Stdout, "SSH key %s deleted\n", k.Name)
			return nil
		},
	}

	cmd.AddCommand(create, list, del)
	return cmd
}
