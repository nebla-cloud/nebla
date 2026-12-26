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
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/location"
	"github.com/nebla-cloud/nebla/internal/pve"
)

const (
	// listTimeout bounds reading one location for a page that lists what alerts can cover.
	listTimeout = 5 * time.Second
	// listFor is how long that reading is used again.
	listFor = time.Minute
)

func nodeKey(locationID int64, name string) string {
	return fmt.Sprintf("node:%d/%s", locationID, name)
}

func storageKey(locationID int64, s pve.StorageUsage) string {
	return fmt.Sprintf("storage:%d/%s", locationID, storageName(s))
}

// storageName is the storage's id, after its node's name when each node has its own.
func storageName(s pve.StorageUsage) string {
	if s.Node == "" {
		return s.ID
	}
	return s.Node + "/" + s.ID
}

// locationOf returns the location a node or storage target is in, 0 for anything else.
func locationOf(key string) int64 {
	_, rest, _ := strings.Cut(key, ":")
	loc, _, ok := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(loc, 10, 64)
	if !ok || err != nil {
		return 0
	}
	return id
}

// panelTargets lists a location's nodes and storages, with their figures. A node that is offline has none.
func panelTargets(locationID int64, locationName string, u pve.Usage) []target {
	var out []target
	for _, n := range u.Nodes {
		out = append(out, target{key: nodeKey(locationID, n.Name), name: n.Name + " (" + locationName + ")",
			figures: map[Metric]*float64{NodeCPU: scale(n.CPU, 100), NodeMemory: percent(n.Mem, n.MaxMem)}})
	}
	for _, s := range u.Storages {
		out = append(out, target{key: storageKey(locationID, s), name: storageName(s) + " (" + locationName + ")",
			figures: map[Metric]*float64{StorageFull: percent(s.Used, s.Total)}})
	}
	return out
}

// Targets lists the nodes and storages the panel's alerts can cover, as Proxmox reports them.
type Targets struct {
	db      *ent.Client
	proxmox func(ctx context.Context, locationID int64) (pve.Client, error)

	mu    sync.Mutex
	known map[int64]listing
}

type listing struct {
	at    time.Time
	usage pve.Usage // the last one that could be read
	err   error     // why the last read failed
}

func NewTargets(client *ent.Client, proxmox func(ctx context.Context, locationID int64) (pve.Client, error)) *Targets {
	return &Targets{db: client, proxmox: proxmox, known: map[int64]listing{}}
}

// Target is a node or a storage as the panel lists it.
type Target struct {
	Key, Kind, Name, Location string
}

// placed is what one location has.
type placed struct {
	id      int64
	name    string
	usage   pve.Usage
	reached bool
}

// read returns every location, in order of name. One that can't be reached keeps what it last had.
func (t *Targets) read(ctx context.Context) ([]placed, error) {
	locs, err := t.db.Location.Query().Order(location.ByName()).Select(location.FieldID, location.FieldName).All(ctx)
	if err != nil {
		return nil, err
	}
	// Whoever else asks meanwhile waits for this reading instead of making another.
	t.mu.Lock()
	defer t.mu.Unlock()
	now, fresh := time.Now(), make([]listing, len(locs))
	var wg sync.WaitGroup
	for i, l := range locs {
		old := t.known[l.ID]
		if fresh[i] = old; now.Sub(old.at) < listFor {
			continue
		}
		wg.Go(func() {
			// It is kept for others, so it must not fail because this caller went away.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listTimeout)
			defer cancel()
			usage, err := t.usage(ctx, l.ID)
			if err != nil {
				usage = old.usage
			}
			fresh[i] = listing{at: now, usage: usage, err: err}
		})
	}
	wg.Wait()
	clear(t.known)
	out := make([]placed, len(locs))
	for i, l := range locs {
		t.known[l.ID] = fresh[i]
		out[i] = placed{id: l.ID, name: l.Name, usage: fresh[i].usage, reached: fresh[i].err == nil}
	}
	return out, nil
}

func (t *Targets) usage(ctx context.Context, locationID int64) (pve.Usage, error) {
	pc, err := t.proxmox(ctx, locationID)
	if err != nil {
		return pve.Usage{}, err
	}
	return pc.Usage(ctx)
}

// List returns every node and storage, and the names of the locations that can't be reached now.
func (t *Targets) List(ctx context.Context) (all []Target, unreachable []string, err error) {
	places, err := t.read(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range places {
		if !p.reached {
			unreachable = append(unreachable, p.name)
		}
		var here []Target
		for _, n := range p.usage.Nodes {
			here = append(here, Target{Key: nodeKey(p.id, n.Name), Kind: "node", Name: n.Name, Location: p.name})
		}
		for _, s := range p.usage.Storages {
			here = append(here, Target{Key: storageKey(p.id, s), Kind: "storage", Name: storageName(s), Location: p.name})
		}
		slices.SortFunc(here, func(a, b Target) int { return strings.Compare(a.Key, b.Key) })
		all = append(all, here...)
	}
	return all, unreachable, nil
}

// options is what a project's, or the panel's, alerts can cover now.
type options struct {
	targets []target
	// unreachable names the locations that can't be read, whose chosen targets are taken to still exist.
	unreachable map[int64]string
}

func (t *Targets) options(ctx context.Context) (options, error) {
	places, err := t.read(ctx)
	out := options{unreachable: map[int64]string{}}
	for _, p := range places {
		out.targets = append(out.targets, panelTargets(p.id, p.name, p.usage)...)
		if !p.reached {
			out.unreachable[p.id] = p.name
		}
	}
	return out, err
}

// covered counts what the alert covers.
func (o options) covered(a *ent.Alert) int {
	covers, err := scopeOf(a)
	if err != nil {
		return 0
	}
	n, seen := 0, map[string]bool{}
	for _, t := range o.targets {
		if covers(t) {
			n++
			seen[t.key] = true
		}
	}
	for _, key := range a.Targets {
		if !seen[key] && o.unreachable[locationOf(key)] != "" {
			n++
		}
	}
	return n
}

// unreadable lists the servers that a disk alert covers but can't read.
func (o options) unreadable(a *ent.Alert) []Unread {
	covers, err := scopeOf(a)
	if err != nil || Metric(a.Metric) != ServerDiskFull {
		return nil
	}
	var out []Unread
	for _, t := range o.targets {
		if t.unread != nil && covers(t) {
			out = append(out, *t.unread)
		}
	}
	return out
}
