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

package alerts

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/alert"
	"github.com/nebla-cloud/nebla/internal/ent/server"
	"github.com/nebla-cloud/nebla/internal/ent/serverdiskreading"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
)

const (
	// diskInterval is how often the disks of servers under a disk alert are read.
	diskInterval = 5 * time.Minute
	// diskFresh is how long a reading counts, so that a missed one does no harm.
	diskFresh = 3 * diskInterval
	// agentTimeout bounds one guest agent, and agentsAtOnce how many are asked at the same time.
	agentTimeout = 5 * time.Second
	agentsAtOnce = 4
)

// passedOver are the filesystems that are read-only, and so always full, or temporary. Windows calls a mounted CD CDFS or UDF.
var passedOver = []string{"squashfs", "iso9660", "cdfs", "udf", "tmpfs", "devtmpfs", "overlay", "erofs"}

// Fullest returns the filesystem with the highest use, leaving out those in passedOver.
func Fullest(fs []pve.Filesystem) (percent float64, mount string, ok bool) {
	for _, f := range fs {
		if f.Total <= 0 || slices.Contains(passedOver, strings.ToLower(f.Type)) {
			continue
		}
		if p := float64(f.Used) / float64(f.Total) * 100; !ok || p > percent {
			percent, mount, ok = p, f.Mount, true
		}
	}
	return percent, mount, ok
}

// ReadDisks asks the guest agents of a location's servers under a disk alert how full their disks are, and saves the answers.
func (c *Checker) ReadDisks(ctx context.Context, locationID int64) error {
	watched, err := c.diskServers(ctx, locationID)
	if err != nil || len(watched) == 0 {
		return err
	}
	pc, err := c.o.Proxmox(ctx, locationID)
	if err != nil {
		return err
	}
	usage, err := func() (pve.Usage, error) {
		ctx, cancel := context.WithTimeout(ctx, readTimeout)
		defer cancel()
		return pc.Usage(ctx)
	}()
	if err != nil {
		return err
	}
	vms := map[int]pve.VMUsage{}
	for _, v := range usage.VMs {
		vms[v.VMID] = v
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	turns := make(chan struct{}, agentsAtOnce)
	for _, s := range watched {
		v, ok := vms[*s.Vmid]
		if !ok || v.Status != "running" || !servers.OwnedBy(v.VM, s.ID) {
			continue
		}
		turns <- struct{}{}
		if ctx.Err() != nil {
			break // those left out come first next time
		}
		wg.Go(func() {
			defer func() { <-turns }()
			if err := c.readDisk(ctx, pc, s.ID, v); err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(append(errs, ctx.Err())...)
}

// diskServers lists the location's running servers under a disk alert, the one read longest ago first.
func (c *Checker) diskServers(ctx context.Context, locationID int64) ([]*ent.Server, error) {
	alerts, err := c.o.Ent.Alert.Query().Where(alert.Enabled(true), alert.Metric(string(ServerDiskFull)), alert.ProjectIDNotNil()).All(ctx)
	if err != nil || len(alerts) == 0 {
		return nil, err
	}
	covers := map[int64][]func(target) bool{}
	for _, a := range alerts {
		if fn, err := scopeOf(a); err == nil {
			covers[*a.ProjectID] = append(covers[*a.ProjectID], fn)
		}
	}
	rows, err := c.o.Ent.Server.Query().Where(server.LocationID(locationID), server.StatusEQ(server.StatusRunning), server.VmidNotNil()).
		Order(server.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(s *ent.Server) bool {
		t := target{key: serverKey(s.ID), labels: s.Labels}
		return !slices.ContainsFunc(covers[s.ProjectID], func(fn func(target) bool) bool { return fn(t) })
	})
	seen, err := diskReadings(ctx, c.o.Ent, rows)
	slices.SortStableFunc(rows, func(a, b *ent.Server) int { return seen[a.ID].at.Compare(seen[b.ID].at) })
	return rows, err
}

// diskReading is what is known about a server's disks.
type diskReading struct {
	percent *float64
	mount   string
	reason  string // why it couldn't be read, else ""
	at      time.Time
}

func diskReadings(ctx context.Context, client *ent.Client, of []*ent.Server) (map[int64]diskReading, error) {
	ids := make([]int64, len(of))
	for i, s := range of {
		ids[i] = s.ID
	}
	rows, err := client.ServerDiskReading.Query().Where(serverdiskreading.ServerIDIn(ids...)).All(ctx)
	out := make(map[int64]diskReading, len(rows))
	for _, r := range rows {
		d := diskReading{percent: r.Percent, mount: r.Mount, at: r.CheckedAt}
		if r.Reason != nil {
			d.reason = string(*r.Reason)
		}
		out[r.ServerID] = d
	}
	return out, err
}

// readDisk asks one server's agent and saves the answer, or why there is none.
func (c *Checker) readDisk(ctx context.Context, pc pve.Client, serverID int64, v pve.VMUsage) error {
	actx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	fs, err := pc.GuestFilesystems(actx, v.Node, v.VMID)
	row := c.o.Ent.ServerDiskReading.Create().SetServerID(serverID).SetCheckedAt(c.o.Now())
	percent, mount, ok := Fullest(fs)
	switch {
	case ok:
		row.SetPercent(percent).SetMount(mount)
	case ctx.Err() != nil, errors.Is(err, pve.ErrVMNotRunning):
		return ctx.Err()
	default:
		why, err := c.whyUnread(ctx, pc, v, err)
		if err != nil {
			return err
		}
		row.SetReason(why)
	}
	return row.OnConflictColumns(serverdiskreading.FieldServerID).UpdateNewValues().Update(func(u *ent.ServerDiskReadingUpsert) {
		if ok { // UpdateNewValues leaves alone what this row doesn't set
			u.ClearReason()
		} else {
			u.ClearPercent()
		}
	}).Exec(ctx)
}

// whyUnread explains a failed read. It returns the error itself when that says nothing about the agent.
func (c *Checker) whyUnread(ctx context.Context, pc pve.Client, v pve.VMUsage, err error) (serverdiskreading.Reason, error) {
	var answer *pve.Error
	switch {
	case errors.Is(err, pve.ErrAgentNotConfigured):
		return serverdiskreading.ReasonAgentOff, nil
	case errors.As(err, &answer) && answer.Status == http.StatusForbidden:
		return serverdiskreading.ReasonNotAllowed, nil
	case errors.Is(err, pve.ErrAgentNotRunning):
		// Proxmox says the same when the option is off, or was turned on without a power cycle since.
		cfg, err := pc.CurrentConfig(ctx, v.Node, v.VMID)
		if err != nil {
			return "", err
		}
		if !servers.AgentEnabled(cfg["agent"]) {
			return serverdiskreading.ReasonAgentOff, nil
		}
	case err != nil && !errors.Is(err, pve.ErrAgentFailed) && !errors.Is(err, context.DeadlineExceeded):
		return "", err
	}
	return serverdiskreading.ReasonAgentNotAnswering, nil
}
