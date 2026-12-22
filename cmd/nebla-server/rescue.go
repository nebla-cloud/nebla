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

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/nebla-cloud/nebla/internal/serverlock"
	"github.com/nebla-cloud/nebla/internal/servers"
)

// Maintenance runs locally. Abandonment only reads the cluster inventory.
func rescueMaintenance(ctx context.Context, conn *sql.DB, args []string, out io.Writer, cat *catalog.Service) error {
	flags := flag.NewFlagSet("rescue", flag.ContinueOnError)
	id := flags.Int64("server", 0, "server ID")
	abandon := flags.Bool("abandon", false, "forget a permanently lost, fenced VM")
	ack := flags.Bool("ack", false, "confirm a power request with a lost reply has settled")
	session := flags.String("session", "", "session ID")
	action := flags.Int64("action", 0, "action ID")
	upid := flags.String("upid", "", "exact unavailable task ID")
	intent := flags.String("intent", "", "power operation")
	actor := flags.String("actor", "", "operator identity")
	reason := flags.String("reason", "", "reason for acknowledgement")
	evidence := flags.String("evidence", "", "task history reference")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *id <= 0 || flags.NArg() != 0 {
		return errors.New("expected --server ID")
	}
	var inspected *ent.Server
	if *abandon {
		var err error
		inspected, err = db.EntFromSQL(conn).Server.Get(ctx, *id)
		if err != nil {
			return err
		}
		if inspected.RescueSession == nil {
			return errors.New("no rescue session")
		}
		if pc, e := cat.ProxmoxFor(ctx, inspected.LocationID); e != nil {
			return e
		} else if vms, e := pc.VMs(ctx); e == nil {
			for _, v := range vms {
				if v.VMID == inspected.RescueSession.VMID || inspected.Vmid != nil && v.VMID == *inspected.Vmid || slices.Contains(servers.SplitTags(v.Tags), servers.ServerTag(*id)) {
					return errors.New("VM or ownership tag still present")
				}
			}
		}

	}
	return db.WithTx(ctx, conn, func(_ *sql.Tx, c *ent.Client) error {
		row, err := c.Server.Query().Where(server.ID(*id)).ForUpdate().Only(ctx)
		if err != nil {
			return err
		}
		j := row.RescueSession
		if j == nil {
			return errors.New("no rescue session")
		}
		if !*ack && !*abandon {
			// Allowlist fields. SeedInput contains the password verifier.
			return json.NewEncoder(out).Encode(map[string]any{"state": row.RescueState, "session": j.ID, "action": j.ActionID, "node": j.Node, "vmid": j.VMID, "step": j.Step, "intent": j.Intent, "upid": j.UPID, "original": j.Original, "before": j.Before, "patch": j.Patch, "live": j.Live, "seed": j.Seed})
		}
		if *abandon {
			if inspected.LocationID != row.LocationID || inspected.RescueSession.ID != j.ID || inspected.RescueSession.ActionID != j.ActionID || *ack || j.ID != *session || j.ActionID != *action || (row.RescueState != rm.Recovery && row.RescueState != rm.Active) {
				return errors.New("no matching idle rescue session")
			}
		} else if row.RescueState != rm.Recovery || j.ID != *session || j.ActionID != *action || j.Intent != *intent || j.UPID != *upid || (j.Intent != "start" && j.Intent != "stop" && j.Intent != "shutdown") {
			return errors.New("no matching unresolved rescue power request")
		}
		if strings.TrimSpace(*actor) == "" || strings.TrimSpace(*reason) == "" || strings.TrimSpace(*evidence) == "" {
			return errors.New("actor, reason and evidence are required")
		}
		if err = serverlock.CheckBusy(ctx, c, row.ProjectID, row.ID); err != nil {
			return err
		}
		if *abandon {
			slog.Warn("operator requested abandonment of lost rescue VM", "server_id", row.ID, "session", j.ID, "action_id", j.ActionID, "vmid", j.VMID, "node", j.Node, "seed", j.Seed, "actor", *actor, "reason", *reason, "evidence", *evidence)
			return servers.ForgetRescueVM(ctx, c, row, true)
		}
		j.Intent = ""
		j.UPID = ""
		if j.Step == "normal" {
			j.Step = "acknowledged"
		}
		if err = c.Server.UpdateOneID(row.ID).SetRescueSession(j).Exec(ctx); err != nil {
			return err
		}
		slog.Warn("operator acknowledged rescue power request", "server_id", row.ID, "session", j.ID, "action_id", j.ActionID, "intent", *intent, "upid", *upid, "actor", *actor, "reason", *reason, "evidence", *evidence)
		return nil
	})
}
