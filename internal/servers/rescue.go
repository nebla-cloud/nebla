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

package servers

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/kdomanski/iso9660"
	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/backup"
	"github.com/nebla-cloud/nebla/internal/ent/ipaddress"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/ent/node"
	"github.com/nebla-cloud/nebla/internal/ent/rescuemedia"
	"github.com/nebla-cloud/nebla/internal/ent/servernetwork"
	"github.com/nebla-cloud/nebla/internal/ent/sshkey"
	"github.com/nebla-cloud/nebla/internal/pve"
	rm "github.com/nebla-cloud/nebla/internal/rescuemode"
	"github.com/nebla-cloud/nebla/internal/serverlock"
	"github.com/openwall/yescrypt-go"
	"github.com/riverqueue/river"
)

type RescueStatus struct {
	State     string
	EnteredAt *time.Time
	ErrorCode *string
}

func rescueStatus(row *ent.Server) RescueStatus {
	out := RescueStatus{State: row.RescueState}
	if j := row.RescueSession; j != nil {
		out.EnteredAt = j.EnteredAt
		if j.ErrorCode != "" {
			out.ErrorCode = &j.ErrorCode
		}
	}
	return out
}

type RescueOptions struct {
	SSHKeys   []int64
	ForceStop bool
	Start     bool
}

type RescueArgs struct {
	ServerID  int64  `json:"server_id"`
	ActionID  int64  `json:"action_id"`
	SessionID string `json:"session_id"`
}

func (RescueArgs) Kind() string { return "server_rescue_mode" }

func (RescueArgs) InsertOpts() river.InsertOpts { return insertOpts() }

func rescueHash(password string) (string, error) {
	// yescrypt's final salt character must be canonical. The preceding
	// 21 random base32 characters provide 105 bits of salt.
	b, err := yescrypt.Hash([]byte(password), []byte("$y$j9T$"+rand.Text()[:21]+"."))
	return string(b), err
}

// EnterRescue returns the password only after the reservation commits.
func (s *Service) EnterRescue(ctx context.Context, project, id int64, opt RescueOptions) (actions.Action, string, error) {
	pw, err := generatePassword()
	if err != nil {
		return actions.Action{}, "", err
	}
	verifier, err := rescueHash(pw)
	if err != nil {
		return actions.Action{}, "", err
	}
	opt.Start = true
	act, err := s.queueRescue(ctx, project, id, rm.Enter, opt, verifier)
	if err != nil {
		return actions.Action{}, "", err
	}
	return act, pw, nil
}

func (s *Service) ExitRescue(ctx context.Context, project, id int64, opt RescueOptions) (actions.Action, error) {
	return s.queueRescue(ctx, project, id, rm.Exit, opt, "")
}

func (s *Service) queueRescue(ctx context.Context, project, id int64, cmd string, opt RescueOptions, hash string) (act actions.Action, err error) {
	if s.o.Jobs == nil {
		return act, errNoJobs
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, c *ent.Client) error {
		row, err := LockServerRow(ctx, c, project, id)
		if err != nil {
			return err
		}
		if err = serverlock.CheckBusy(ctx, c, project, id); err != nil {
			return err
		}
		session := row.RescueSession
		state := rm.Exiting
		if cmd == rm.Enter {
			if err = serverlock.CheckMode(row, false); err != nil {
				return err
			}
			if Building(row) || row.Vmid == nil || (row.Status != StatusRunning && row.Status != StatusOff) {
				return apierr.New(409, "invalid_server_state", "Rescue requires a fully built running or powered-off server.")
			}
			if err = canEnter(ctx, c, row); err != nil {
				return err
			}
			loc, err := c.Location.Query().Where(location.ID(row.LocationID)).ForShare().Only(ctx)
			if err != nil {
				return err
			}
			seed, err := newSeed(ctx, c, row, opt.SSHKeys, hash)
			if err != nil {
				return err
			}
			state = rm.Entering
			session = &rm.Session{ID: rand.Text(), Node: row.Node, Storage: loc.IsoStorage, VMID: *row.Vmid, SeedInput: seed}
		} else {
			if session == nil {
				return apierr.New(409, "rescue_inactive", "This server is not in rescue mode.")
			}
			if row.RescueState != rm.Active && row.RescueState != rm.Recovery {
				return serverlock.ErrLocked
			}
		}
		session.Start = opt.Start
		session.Force = opt.ForceStop
		session.ErrorCode = ""
		act, err = s.o.Jobs.StartAction(ctx, tx, c, project, cmd, []actions.Resource{{ID: id, Type: ResourceType}}, func(a int64) river.JobArgs {
			return RescueArgs{ServerID: id, ActionID: a, SessionID: session.ID}
		}, nil)
		if err != nil {
			return err
		}
		session.ActionID = act.ID
		session.Attempt = 0
		return c.Server.UpdateOneID(id).SetRescueState(state).SetRescueSession(session).Exec(ctx)
	})
	return
}

func canEnter(ctx context.Context, c *ent.Client, row *ent.Server) error {
	if row.IsoLeaseUntil != nil && row.IsoLeaseUntil.After(time.Now()) || row.FirewallLeaseUntil != nil && row.FirewallLeaseUntil.After(time.Now()) || row.FirewallGenDesired != row.FirewallGenApplied {
		return serverlock.ErrLocked
	}
	busy, err := c.Backup.Query().Where(backup.ServerID(row.ID), backup.StatusIn(backup.StatusQueued, backup.StatusCreating)).Exist(ctx)
	if err != nil {
		return err
	}
	if busy {
		return serverlock.ErrBackingUp
	}
	busy, err = c.IPAddress.Query().Where(ipaddress.Or(ipaddress.ReleasingFromID(row.ID), ipaddress.PreviousServerID(row.ID), ipaddress.And(ipaddress.ServerID(row.ID), ipaddress.PendingGenNotNil()))).Exist(ctx)
	if err != nil {
		return err
	}
	if busy {
		return serverlock.ErrLocked
	}
	busy, err = c.ServerNetwork.Query().Where(servernetwork.ServerID(row.ID), servernetwork.StateNEQ(servernetwork.StateAttached)).Exist(ctx)
	if err != nil {
		return err
	}
	if busy {
		return serverlock.ErrLocked
	}
	return nil
}

func newSeed(ctx context.Context, c *ent.Client, row *ent.Server, ids []int64, hash string) (*rm.Seed, error) {
	in, err := renderISO(ctx, c, row, 1, false)
	if err != nil {
		return nil, err
	}
	seed := &rm.Seed{Version: 1, Hash: hash, Keys: []string{}, Interfaces: []rm.Interface{}, DNS: []string{}}
	for _, id := range ids {
		k, err := c.SSHKey.Query().Where(sshkey.ProjectID(row.ProjectID), sshkey.ID(id)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil, invalid("choose an SSH key in this project")
		}
		if err != nil {
			return nil, err
		}
		parts := strings.Fields(k.PublicKey)
		if len(parts) < 2 || !slices.Contains([]string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521"}, parts[0]) {
			return nil, invalid("unsupported rescue SSH key")
		}
		key := strings.Join(parts[:2], " ")
		if !slices.Contains(seed.Keys, key) {
			seed.Keys = append(seed.Keys, key)
		}
	}
	nic := rm.Interface{MAC: strings.ToLower(in.MAC), MTU: 1500, Addresses: []string{}, Gateways: []string{}}
	for _, a := range in.IPs {
		nic.Addresses = append(nic.Addresses, fmt.Sprintf("%s/%d", a.IP, a.Prefix))
		if a.Gateway.IsValid() {
			nic.Gateways = append(nic.Gateways, a.Gateway.String())
		}
		for _, addr := range a.DNS {
			if !slices.Contains(seed.DNS, addr.String()) {
				seed.DNS = append(seed.DNS, addr.String())
			}
		}
	}
	for _, a := range in.Floating {
		nic.Addresses = append(nic.Addresses, netip.PrefixFrom(a, a.BitLen()).String())
	}
	seed.Interfaces = append(seed.Interfaces, nic)
	for _, p := range in.Private {
		seed.Interfaces = append(seed.Interfaces, rm.Interface{MAC: strings.ToLower(p.MAC), MTU: p.MTU, Addresses: []string{p.Addr.String()}, Gateways: []string{}})
	}
	data, err := json.Marshal(seed)
	if err != nil {
		return nil, err
	}
	if len(data) > 65536 {
		return nil, invalid("rescue configuration exceeds 64 KiB")
	}
	return seed, nil
}

func seedCD(seed *rm.Seed) (*bytes.Buffer, error) {
	data, err := json.Marshal(seed)
	if err != nil {
		return nil, err
	}
	w, err := iso9660.NewWriter()
	if err != nil {
		return nil, err
	}
	defer w.Cleanup()
	if err = w.AddFile(bytes.NewReader(data), "SEED.JSN"); err != nil {
		return nil, err
	}
	buf := new(bytes.Buffer)
	return buf, w.WriteTo(buf, "NEBLARESCUE")
}

// Treat an empty or permission-filtered inventory as inconclusive.
func confirmedRescueLoss(ctx context.Context, c *ent.Client, pc pve.Client, row *ent.Server) bool {
	j := row.RescueSession
	if j == nil || row.Vmid == nil || *row.Vmid != j.VMID || row.Node != j.Node {
		return false
	}
	for _, path := range []string{"/vms", fmt.Sprintf("/vms/%d", j.VMID)} {
		p, err := pc.Permissions(ctx, path)
		if err != nil || p[path]["VM.Audit"] == 0 && p["/"]["VM.Audit"] == 0 {
			return false
		}
	}
	nodes, err := pc.Nodes(ctx)
	if err != nil {
		return false
	}
	online := map[string]bool{}
	for _, n := range nodes {
		if n.Status != "online" {
			return false
		}
		online[n.Name] = true
	}
	known, err := c.Node.Query().Where(node.LocationID(row.LocationID)).All(ctx)
	if err != nil || !online[j.Node] {
		return false
	}
	for _, n := range known {
		if !online[n.Name] {
			return false
		}
	}
	vms, err := pc.VMs(ctx)
	if err != nil || len(vms) == 0 {
		return false
	}
	for _, v := range vms {
		if v.VMID == j.VMID || hasTag(v.Tags, ServerTag(row.ID)) || !online[v.Node] || v.Status == "unknown" {
			return false
		}
	}
	free, err := pc.VMIDFree(ctx, j.VMID)
	return err == nil && free
}

// ForgetRescueVM requires a locked idle row and proof of permanent loss.
// Clear the VM reference before delete can issue any guest commands.
func ForgetRescueVM(ctx context.Context, c *ent.Client, row *ent.Server, abandon bool) error {
	j := row.RescueSession
	if j.Seed != "" {
		state := "cleanup"
		if abandon {
			state = "quarantined"
		}
		if _, err := c.RescueMedia.Update().Where(rescuemedia.LocationID(row.LocationID), rescuemedia.Volid(j.Seed), rescuemedia.State("seed")).SetState(state).Save(ctx); err != nil {
			return err
		}
	}
	return c.Server.UpdateOneID(row.ID).ClearVmid().ClearCloneNonce().ClearCloneUpid().SetStatus("missing").SetRescueState(rm.Inactive).ClearRescueSession().Exec(ctx)
}
