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
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

func newSnapshotCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "snapshot", Short: "Manage snapshots"}
	cmd.AddCommand(snapshotCreateCmd(a), snapshotImportCmd(a), snapshotListCmd(a), snapshotDescribeCmd(a), snapshotUpdateCmd(a),
		snapshotRestoreCmd(a), snapshotDeleteCmd(a))
	return cmd
}

// stdinTTY reports whether stdin is an interactive terminal.
func (a *app) stdinTTY() bool {
	f, ok := a.env.Stdin.(*os.File)
	return ok && a.env.IsTerminal != nil && a.env.IsTerminal(int(f.Fd()))
}

func snapshotServer(s nebla.Snapshot) string {
	if s.Source == "import" {
		return "-"
	}
	if s.Server == nil {
		return s.ServerName + " (deleted)"
	}
	return s.ServerName
}

// finishSnapshotAction prints the result of a snapshot create or import: right away with --no-wait, otherwise
// after the action finishes. pending and done complete "Snapshot <name> is ..." in the table output.
func (a *app) finishSnapshotAction(cmd *cobra.Command, api *API, created nebla.SnapshotCreateResult, wo *waitOpts, pending, done string) error {
	out := a.env.Stdout
	if wo.NoWait {
		if a.flags.output != "table" {
			return a.printer().Object(created)
		}
		fmt.Fprintf(out, "Snapshot %s is %s (action %s)\n", created.Snapshot.Name, pending, id64(created.Action.ID))
		return nil
	}
	after := func(err error) error {
		return fmt.Errorf("snapshot %s was started, but: %w", id64(created.Snapshot.ID), err)
	}
	api.Timeout = wo.Timeout
	actions, err := api.Wait(cmd.Context(), a.env.Stderr, a.stderrTTY(), created.Action.ID)
	if err != nil {
		return after(err)
	}
	snap, err := api.Snapshot(cmd.Context(), id64(created.Snapshot.ID))
	if err != nil {
		return after(err)
	}
	if a.flags.output != "table" {
		return a.printer().Object(map[string]any{"snapshot": snap, "action": actions[0]})
	}
	fmt.Fprintf(out, "Snapshot %s %s\n", snap.Name, done)
	return nil
}

func snapshotCreateCmd(a *app) *cobra.Command {
	var (
		name, description string
		labels            []string
		forceStop, yes    bool
		protectDelete     bool
	)
	cmd := &cobra.Command{Use: "create <server>", Short: "Snapshot a server's boot disk", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		srv, err := api.Server(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if srv.Status == nebla.ServerStatusRunning {
			fmt.Fprintf(a.env.Stderr, "%s is running. It will be shut down, saved and started again.\n", srv.Name)
			if a.stdinTTY() && !yes {
				if err := a.confirm(cmd.Context(), "Continue?"); err != nil {
					return err
				}
			}
		}
		// An explicit empty --description is not sent; the panel reads it as absent.
		created, err := api.C.Snapshots.Create(cmd.Context(), nebla.SnapshotCreateOpts{
			Server: id64(srv.ID), Name: name, Description: description, Labels: lbl,
			ForceStop: forceStop, Protection: protectionInput(cmd.Flags(), protectDelete),
		})
		if err != nil {
			return err
		}
		return a.finishSnapshotAction(cmd, api, created, wo, "being created", "created")
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "snapshot name (default <server>-<YYYYMMDD-HHMM> in UTC)")
	f.StringVar(&description, "description", "", "description")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable)")
	addProtectDeleteFlag(f, &protectDelete)
	f.BoolVar(&forceStop, "force-stop", false, "power the server off if it doesn't shut down in time")
	f.BoolVarP(&yes, "yes", "y", false, "do not ask before shutting down a running server")
	return cmd
}

func snapshotImportCmd(a *app) *cobra.Command {
	var (
		location, name, format, checksum, osFlavor, osVersion, description string
		labels                                                             []string
		protectDelete, quiet                                               bool
		chunkSize                                                          int64
	)
	cmd := &cobra.Command{Use: "import <url|file>", Short: "Import a disk image from a URL or a local file as a snapshot", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		if !isImportURL(args[0]) {
			opts := nebla.SnapshotUploadOpts{
				Location: location, Name: name, Format: format, Checksum: checksum,
				OSFlavor: osFlavor, OSVersion: osVersion, Description: description, Labels: lbl,
				Protection: protectionInput(cmd.Flags(), protectDelete), ChunkSize: chunkSize,
			}
			return a.importLocalFile(cmd, api, args[0], opts, wo, !quiet && a.stderrTTY())
		}
		created, err := api.C.Snapshots.Import(cmd.Context(), nebla.SnapshotImportOpts{
			URL: args[0], Location: location, Name: name, Format: format, Checksum: checksum,
			OSFlavor: osFlavor, OSVersion: osVersion, Description: description, Labels: lbl,
			Protection: protectionInput(cmd.Flags(), protectDelete),
		})
		if err != nil {
			return err
		}
		return a.finishSnapshotAction(cmd, api, created, wo, "being imported", "imported")
	}
	f := cmd.Flags()
	f.StringVar(&location, "location", "", "location id or name")
	_ = cmd.MarkFlagRequired("location")
	f.StringVar(&name, "name", "", "snapshot name (default <file name>-<YYYYMMDD-HHMM> in UTC)")
	f.StringVar(&format, "format", "", "image format: qcow2, raw or vmdk (default from the URL's extension)")
	f.StringVar(&checksum, "checksum", "", "expected checksum as sha256:<hex> or sha512:<hex>")
	f.StringVar(&osFlavor, "os-flavor", "", "operating system, e.g. debian")
	f.StringVar(&osVersion, "os-version", "", "operating system version, e.g. 13")
	f.StringVar(&description, "description", "", "description")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable)")
	addProtectDeleteFlag(f, &protectDelete)
	f.BoolVarP(&quiet, "quiet", "q", false, "do not show upload progress")
	f.Int64Var(&chunkSize, "chunk-size", 0, "bytes per upload request (default 32 MiB)")
	_ = f.MarkHidden("chunk-size")
	return cmd
}

// isImportURL reports whether an import argument is a URL the panel fetches itself.
func isImportURL(arg string) bool {
	l := strings.ToLower(arg)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// importLocalFile uploads path as a new snapshot. An interrupt cancels the upload and deletes the snapshot.
func (a *app) importLocalFile(cmd *cobra.Command, api *API, path string, opts nebla.SnapshotUploadOpts, wo *waitOpts, progress bool) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot import %s: %w", path, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("cannot import %s: it is a directory", path)
	}
	if fi.Size() == 0 {
		return fmt.Errorf("cannot import %s: the file is empty", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot import %s: %w", path, err)
	}
	defer f.Close()
	opts.FileName = filepath.Base(path)
	opts.Size = fi.Size()
	if progress {
		p := &uploadProgress{w: a.env.Stderr, name: opts.FileName, start: time.Now()}
		opts.Progress = p.update
		defer p.done()
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	created, err := api.C.Snapshots.Upload(ctx, opts, f)
	if err != nil {
		if ctx.Err() != nil {
			return a.abandonUpload(api, created)
		}
		if created.Snapshot.ID != 0 {
			return fmt.Errorf("upload of snapshot %s failed: %w", id64(created.Snapshot.ID), err)
		}
		return err
	}
	return a.finishSnapshotAction(cmd, api, created, wo, "being imported", "imported")
}

// abandonUpload cancels an interrupted upload, waits for its action to fail and deletes the snapshot.
// It runs on a fresh context because the command's is already cancelled.
func (a *app) abandonUpload(api *API, created nebla.SnapshotCreateResult) error {
	if created.Snapshot.ID == 0 {
		return errors.New("upload cancelled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := created.Snapshot.ID
	stuck := func(err error) error {
		return fmt.Errorf("upload cancelled, but snapshot %s was not cleaned up: %w; delete it with `nebla snapshot delete %s`", id64(id), err, id64(id))
	}
	if err := api.C.Snapshots.CancelUpload(ctx, id); err != nil {
		return stuck(err)
	}
	api.Timeout = 0
	// The cancelled import action ends in error; only a wait that could not finish matters.
	if _, err := api.Wait(ctx, io.Discard, false, created.Action.ID); err != nil && ctx.Err() != nil {
		return stuck(err)
	}
	del, err := api.C.Snapshots.Delete(ctx, id)
	if err != nil {
		return stuck(err)
	}
	if del != nil {
		if _, err := api.Wait(ctx, io.Discard, false, del.ID); err != nil {
			return stuck(err)
		}
	}
	return errors.New("upload cancelled; snapshot deleted")
}

// uploadProgress redraws one status line on a terminal.
type uploadProgress struct {
	w     io.Writer
	name  string
	start time.Time
	drawn bool
}

func (p *uploadProgress) update(sent, total int64) {
	p.drawn = true
	fmt.Fprintf(p.w, "\r\033[K%s", progressLine(p.name, sent, total, time.Since(p.start)))
}

// done ends the line so later output starts fresh.
func (p *uploadProgress) done() {
	if p.drawn {
		fmt.Fprintln(p.w)
	}
}

// progressLine formats "<file>  34%  1.2 GiB / 3.5 GiB  48 MiB/s  0:49 left".
func progressLine(name string, sent, total int64, elapsed time.Duration) string {
	pct := 0
	if total > 0 {
		pct = int(sent * 100 / total)
	}
	line := fmt.Sprintf("%s  %d%%  %s / %s", name, pct, byteSize(sent), byteSize(total))
	if secs := elapsed.Seconds(); secs > 0 && sent > 0 {
		rate := float64(sent) / secs
		left := time.Duration(float64(total-sent)/rate) * time.Second
		line += fmt.Sprintf("  %s/s  %d:%02d left", byteSize(int64(rate)), int(left.Minutes()), int(left.Seconds())%60)
	}
	return line
}

// byteSize formats n with binary units, e.g. 1.2 GiB.
func byteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}

func snapshotListCmd(a *app) *cobra.Command {
	var selector, server, location, source string
	return listCmd(a, "list", "List snapshots",
		[]string{"ID", "NAME", "SOURCE", "SIZE", "SERVER", "LOCATION", "STATUS", "AGE"},
		func(c *cobra.Command) {
			c.Flags().StringVarP(&selector, "selector", "l", "", "label selector, e.g. env=prod")
			c.Flags().StringVar(&server, "server", "", "only snapshots of this server id or name")
			c.Flags().StringVar(&location, "location", "", "only snapshots in this location id or name")
			c.Flags().StringVar(&source, "source", "", "only snapshots from this source: server or import")
		},
		func(c *cobra.Command, api *API) ([]nebla.Snapshot, error) {
			var p nebla.SnapshotListOpts
			if selector != "" {
				p.LabelSelector = selector
			}
			if server != "" {
				p.Server = server
			}
			if location != "" {
				p.Location = location
			}
			if source != "" {
				p.Source = source
			}
			return api.Snapshots(c.Context(), p)
		},
		func(s nebla.Snapshot) []string {
			return []string{id64(s.ID), s.Name, s.Source, sizeString(s.Size), snapshotServer(s), s.Location.Name, string(s.Status), age(s.Created, time.Now())}
		})
}

func snapshotDescribeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "describe <ref>",
		Short: "Show a snapshot by id or name",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := a.api()
			if err != nil {
				return err
			}
			s, err := api.Snapshot(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			p := a.printer()
			if a.flags.output != "table" {
				return p.Object(s)
			}
			rows := [][2]string{
				{"ID", id64(s.ID)},
				{"Name", s.Name},
				{"Description", s.Description},
				{"Status", string(s.Status)},
				{"Created", s.Created.Format(time.RFC3339)},
				{"Size", sizeString(s.Size)},
				{"Source", s.Source},
			}
			if s.Import != nil {
				rows = append(rows, [2]string{"File", s.Import.File}, [2]string{"Format", s.Import.Format},
					[2]string{"Checksum", s.Import.Checksum})
			} else {
				rows = append(rows, [2]string{"Server", snapshotServer(s)})
			}
			p.KV(append(rows,
				[2]string{"Location", s.Location.Name},
				[2]string{"OS", strings.TrimSpace(s.OSFlavor + " " + s.OSVersion)},
				[2]string{"Labels", labelString(s.Labels)},
				[2]string{"Protection", protectionLine(s.Protection.Delete, nil)},
			))
			return nil
		},
	}
}

func snapshotUpdateCmd(a *app) *cobra.Command {
	var name, description string
	var labels []string
	var protectDelete bool
	cmd := &cobra.Command{Use: "update <ref>", Short: "Rename a snapshot, change its description, replace its labels or change its protection", Args: cobra.ExactArgs(1)}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "new name")
	f.StringVar(&description, "description", "", "new description")
	f.StringArrayVar(&labels, "label", nil, "label as key=value (repeatable); replaces all labels")
	addProtectDeleteFlag(f, &protectDelete)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		setDesc := f.Changed("description")
		if name == "" && !setDesc && len(labels) == 0 && !f.Changed("protect-delete") {
			return errors.New("nothing to update: pass --name, --description, --label or --protect-delete")
		}
		lbl, err := parseLabels(labels)
		if err != nil {
			return err
		}
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Snapshot(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		opts := nebla.SnapshotUpdateOpts{Protection: protectionInput(f, protectDelete)}
		if name != "" {
			opts.Name = &name
		}
		if setDesc {
			opts.Description = &description
		}
		if lbl != nil {
			opts.Labels = &lbl
		}
		upd, err := api.C.Snapshots.Update(cmd.Context(), s.ID, opts)
		if err != nil {
			return err
		}
		if a.flags.output != "table" {
			return a.printer().Object(upd)
		}
		fmt.Fprintf(a.env.Stdout, "Snapshot %s updated\n", upd.Name)
		return nil
	}
	return cmd
}

func snapshotRestoreCmd(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "restore <snapshot>", Short: "Rebuild the snapshot's server from it", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		api, err := a.api()
		if err != nil {
			return err
		}
		snap, err := api.Snapshot(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		if snap.Server == nil {
			return fmt.Errorf("This snapshot's server no longer exists. Use `nebla server create --snapshot %s` instead.", args[0])
		}
		srv, err := api.Server(cmd.Context(), id64(*snap.Server))
		if err != nil {
			return err
		}
		if snap.RestoreKeepsIdentity != nil && !*snap.RestoreKeepsIdentity {
			fmt.Fprintf(a.env.Stderr, "%s's network changed since this snapshot. It will come back with new SSH host keys and run its user data again.\n", srv.Name)
		}
		if a.stdinTTY() && !yes {
			if err := a.confirm(cmd.Context(), fmt.Sprintf("Restore %s from %s? Its boot disk will be replaced.", srv.Name, snap.Name)); err != nil {
				return err
			}
		}
		call := func(api *API, c *cobra.Command, id int64) (*nebla.Action, error) {
			return api.C.Servers.Rebuild(c.Context(), id, nebla.ServerRebuildOpts{Snapshot: id64(snap.ID)})
		}
		return runServerAction(a, cmd, wo, id64(srv.ID), call, "restored from "+snap.Name)
	}
	return cmd
}

func snapshotDeleteCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "delete <ref>", Short: "Delete a snapshot by id or name", Args: cobra.ExactArgs(1)}
	wo := addWaitFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		api, err := a.api()
		if err != nil {
			return err
		}
		s, err := api.Snapshot(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		del, err := api.C.Snapshots.Delete(cmd.Context(), s.ID)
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
			fmt.Fprintf(a.env.Stdout, "Snapshot %s is being deleted (action %s)\n", s.Name, id64(act.ID))
			return nil
		}
		fmt.Fprintf(a.env.Stdout, "Snapshot %s deleted\n", s.Name)
		return nil
	}
	return cmd
}
