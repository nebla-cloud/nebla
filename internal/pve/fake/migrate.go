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
package fake

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/pve"
)

var defaultCPU = pve.CPU{Vendor: "AuthenticAMD", Model: "AMD EPYC 7401P 24-Core Processor",
	Flags: strings.Fields("fpu vme de pse tsc msr pae mce pni ssse3 fma cx16 sse4_1 sse4_2 movbe popcnt aes xsave avx f16c lahf_lm abm bmi1 avx2 bmi2")}

// FailMigrate ends the next migrate of vmid with exit, having cleaned up and released the lock.
func (s *Server) FailMigrate(vmid int, exit string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failMigrate == nil {
		s.failMigrate = map[int]string{}
	}
	s.failMigrate[vmid] = exit
}

// KillMigrate kills the worker of the next migrate of vmid: the lock and the copied disks stay.
func (s *Server) KillMigrate(vmid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.killMigrate == nil {
		s.killMigrate = map[int]bool{}
	}
	s.killMigrate[vmid] = true
}

// DropMigrateReply starts the next migrate of vmid, then cuts the connection without an answer.
func (s *Server) DropMigrateReply(vmid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropMigrate == nil {
		s.dropMigrate = map[int]bool{}
	}
	s.dropMigrate[vmid] = true
}

// MigrateForm is what the last accepted migrate request of vmid asked for.
func (s *Server) MigrateForm(vmid int) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.migrateForm[vmid])
}

// SetCPU sets the processor a node's status reports.
func (s *Server) SetCPU(nodeName string, c pve.CPU) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Flags = slices.Clone(c.Flags)
	s.nodes[nodeName].cpuInfo = &c
}

// SetBridges sets the bridges a node lists, VNets included.
func (s *Server) SetBridges(nodeName string, bridges ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes[nodeName].bridges = append([]string{}, bridges...)
}

// migrateDisk is one disk key of a VM on storage local to its node.
type migrateDisk struct {
	key, volid, opts string // opts is the config value after the volid
	size             int64
	cdrom            bool
}

// iso reports a CD image, which unlike a cloud-init drive cannot move with the VM.
func (d migrateDisk) iso() bool { return d.cdrom && strings.Contains(d.volid, ":iso/") }

// localDisks lists v's disks that aren't on shared storage, by key; caller holds s.mu.
func (s *Server) localDisks(v *vm) []migrateDisk {
	var out []migrateDisk
	for _, k := range slices.Sorted(maps.Keys(v.config)) {
		if !isDiskKey(k) && !strings.HasPrefix(k, "unused") {
			continue
		}
		volid, opts, _ := strings.Cut(v.config[k], ",")
		sid, _, ok := strings.Cut(volid, ":")
		if !ok { // "none"
			continue
		}
		if n := s.nodes[v.node]; n != nil && n.storages[sid] != nil && n.storages[sid].shared {
			continue
		}
		d := migrateDisk{key: k, volid: volid, opts: opts, cdrom: strings.Contains(opts, "media=cdrom")}
		if st, ok := s.storageOf(v.node, volid); ok {
			d.size = st.vols[volid].size
		} else {
			d.size = optSize(opts)
		}
		out = append(out, d)
	}
	return out
}

var resourceKey = regexp.MustCompile(`^(usb|hostpci|serial|parallel)\d+$`)

// localResources lists the config keys Proxmox takes for hardware of the node.
func localResources(cfg map[string]string) []string {
	out := []string{}
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		if k == "ivshmem" || resourceKey.MatchString(k) && cfg[k] != "socket" && !strings.HasPrefix(cfg[k], "spice") {
			out = append(out, k)
		}
	}
	return out
}

// optSize reads size=<n>[KMGT] from a disk's options.
func optSize(opts string) int64 {
	for _, p := range strings.Split(opts, ",") {
		if v, ok := strings.CutPrefix(p, "size="); ok {
			shift := 0
			if i := strings.IndexAny(v, "KMGT"); i >= 0 {
				shift, v = 10*(1+strings.IndexByte("KMGT", v[i])), v[:i]
			}
			n, _ := strconv.ParseInt(v, 10, 64)
			return n << shift
		}
	}
	return 0
}

var volumeOwner = regexp.MustCompile(`(?:vm|base)-(\d+)-`)

// ownerOf is the VMID a local volume belongs to, 0 when it names none; caller holds s.mu.
func (s *Server) ownerOf(nodeName, volid string) int {
	if st, ok := s.storageOf(nodeName, volid); ok && st.vols[volid].vmid != 0 {
		return st.vols[volid].vmid
	}
	m := volumeOwner.FindStringSubmatch(volid)
	if m == nil {
		return 0
	}
	id, _ := strconv.Atoi(m[1])
	return id
}

// runMigrate is what a due migrate task does; caller holds s.mu. Every refusal comes before any copy.
func (s *Server) runMigrate(v *vm, vmid int, f map[string]string) string {
	if s.vms[vmid] != v {
		return "migration aborted"
	}
	if exit, ok := s.failMigrate[vmid]; ok {
		delete(s.failMigrate, vmid)
		delete(v.config, "lock")
		return exit
	}
	target := s.nodes[f["target"]]
	disks := s.localDisks(v)
	refused := func(d migrateDisk) bool {
		sid, _, _ := strings.Cut(d.volid, ":")
		st := target.storages[cmp.Or(f["targetstorage"], sid)]
		owner := s.ownerOf(v.node, d.volid)
		return d.iso() || owner != 0 && owner != vmid || st == nil ||
			v.status == "running" && !d.cdrom && f["with-local-disks"] != "1"
	}
	if target == nil || slices.ContainsFunc(disks, refused) {
		delete(v.config, "lock")
		return "migration aborted"
	}
	killed := s.killMigrate[vmid]
	delete(s.killMigrate, vmid)
	for _, d := range disks {
		sid, rest, _ := strings.Cut(d.volid, ":")
		to := cmp.Or(f["targetstorage"], sid)
		st := target.storages[to]
		name := path.Base(rest)
		ext := path.Ext(name)
		name = strings.TrimSuffix(name, ext)
		volidFor := func(name string) string {
			if st.file() {
				return fmt.Sprintf("%s:%d/%s%s", to, vmid, name, cmp.Or(ext, ".raw"))
			}
			return to + ":" + name
		}
		volid := volidFor(name)
		for i := 0; st.vols[volid] != nil; i++ {
			volid = volidFor(fmt.Sprintf("vm-%d-disk-%d", vmid, i))
		}
		if st.vols == nil {
			st.vols = map[string]*volume{}
		}
		st.vols[volid] = &volume{size: d.size, vmid: vmid}
		if killed {
			continue
		}
		if src, ok := s.storageOf(v.node, d.volid); ok {
			delete(src.vols, d.volid)
		}
		if d.opts != "" {
			volid += "," + d.opts
		}
		v.config[d.key] = volid
	}
	if killed {
		return "unexpected status"
	}
	v.node, v.idle = f["target"], ""
	v.rev++
	delete(v.config, "lock")
	return "OK"
}

func (s *Server) routesMigrate(mux *http.ServeMux, form func(*http.Request) map[string]string,
	nodeFor func(*http.Request) (*node, *apiErr), vmFor func(*http.Request) (*vm, int, *apiErr)) {
	// allowed answers 403 without VM.Migrate on the VM; caller holds s.mu.
	allowed := func(r *http.Request) *apiErr {
		id := r.PathValue("vmid")
		for _, p := range []string{"/vms/" + id, "/vms", "/"} {
			if privs, ok := s.perms[p]; ok {
				if privs["VM.Migrate"] == 0 {
					return &apiErr{403, "Permission check failed (/vms/" + id + ", VM.Migrate)"}
				}
				break
			}
		}
		return nil
	}
	s.handle(mux, "GET /nodes/{node}/qemu/{vmid}/migrate", false, func(r *http.Request, _ bool) (any, *apiErr) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if e := allowed(r); e != nil {
			return nil, e
		}
		v, _, e := vmFor(r)
		if e != nil {
			return nil, e
		}
		want := r.URL.Query().Get("target")
		disks, missing := []map[string]any{}, []string{}
		for _, d := range s.localDisks(v) {
			unused, cdrom := 0, 0
			if strings.HasPrefix(d.key, "unused") {
				unused = 1
			}
			if d.cdrom {
				cdrom = 1
			}
			disks = append(disks, map[string]any{"volid": d.volid, "drivename": d.key, "size": d.size, "cdrom": cdrom,
				"shared": 0, "is_attached": 1 - unused, "is_unused": unused})
			sid, _, _ := strings.Cut(d.volid, ":")
			if n := s.nodes[want]; n != nil && n.storages[sid] == nil && !slices.Contains(missing, sid) {
				missing = append(missing, sid)
			}
		}
		why := map[string]any{}
		if len(missing) > 0 {
			why["unavailable_storages"] = missing
		}
		running := 0
		if v.process() {
			running = 1
		}
		allowedNodes := []string{}
		if want != "" && len(why) == 0 {
			allowedNodes = append(allowedNodes, want)
		}
		return map[string]any{"running": running, "allowed_nodes": allowedNodes, "not_allowed_nodes": map[string]any{want: why},
			"local_disks": disks, "local_resources": localResources(v.config), "mapped-resources": []string{}}, nil
	})
	s.handle(mux, "POST /nodes/{node}/qemu/{vmid}/migrate", true, func(r *http.Request, failed bool) (any, *apiErr) {
		f := form(r)
		s.mu.Lock()
		defer s.mu.Unlock()
		if e := allowed(r); e != nil {
			return nil, e
		}
		v, id, e := vmFor(r)
		if e != nil {
			return nil, e
		}
		if l := v.config["lock"]; l != "" {
			return nil, &apiErr{500, "VM is locked (" + l + ")"}
		}
		if _, ok := s.nodes[f["target"]]; !ok || f["target"] == v.node {
			return nil, &apiErr{400, "parameter verification failed: target"}
		}
		if v.process() && f["online"] != "1" {
			return nil, &apiErr{500, "can't migrate running VM without --online"}
		}
		if failed {
			return s.newTask(v.node, "qmigrate", id, failPtr(true), nil), nil
		}
		if s.migrateForm == nil {
			s.migrateForm = map[int]map[string]string{}
		}
		s.migrateForm[id] = f
		v.config["lock"] = "migrate"
		up := s.newTask(v.node, "qmigrate", id, nil, func() string { return s.runMigrate(v, id, f) })
		if s.dropMigrate[id] {
			delete(s.dropMigrate, id)
			panic(http.ErrAbortHandler)
		}
		return up, nil
	})
	s.handle(mux, "GET /nodes/{node}/tasks", false, func(r *http.Request, _ bool) (any, *apiErr) {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := time.Now()
		s.sweepAt(now)
		vmid, _ := strconv.Atoi(r.URL.Query().Get("vmid"))
		out := []map[string]any{}
		for _, id := range slices.Sorted(maps.Keys(s.tasks)) {
			tk := s.tasks[id]
			running := tk.held || now.Before(tk.ready)
			if s.hideTasks || tk.node != r.PathValue("node") || vmid != 0 && tk.vmid != vmid || r.URL.Query().Get("source") == "active" && !running && !s.listEnded {
				continue
			}
			row := map[string]any{"upid": id, "type": tk.kind, "node": tk.node, "id": strconv.Itoa(tk.vmid), "status": "RUNNING"}
			if !running {
				row["status"], row["endtime"] = tk.exit, now.Unix()
			}
			out = append(out, row)
		}
		return out, nil
	})
	s.handle(mux, "GET /nodes/{node}/status", false, func(r *http.Request, _ bool) (any, *apiErr) {
		s.mu.Lock()
		defer s.mu.Unlock()
		n, e := nodeFor(r)
		if e != nil {
			return nil, e
		}
		c := cmp.Or(n.cpuInfo, &defaultCPU)
		return map[string]any{"cpuinfo": map[string]any{"vendor": c.Vendor, "model": c.Model, "flags": strings.Join(c.Flags, " ")}}, nil
	})
	s.handle(mux, "GET /nodes/{node}/network", false, func(r *http.Request, _ bool) (any, *apiErr) {
		s.mu.Lock()
		defer s.mu.Unlock()
		n, e := nodeFor(r)
		if e != nil {
			return nil, e
		}
		names := n.bridges
		if names == nil {
			names = []string{"vmbr0"}
			if r.URL.Query().Get("type") == "any_bridge" && !s.sdnDeny {
				for _, vn := range s.vnets {
					if slices.ContainsFunc(s.zones, func(z pve.SDNZone) bool {
						return z.Zone == vn.Zone && (len(z.Nodes) == 0 || slices.Contains(z.Nodes, n.name))
					}) {
						names = append(names, vn.VNet)
					}
				}
			}
		}
		out := []map[string]any{}
		for _, name := range names {
			out = append(out, map[string]any{"iface": name, "type": "bridge"})
		}
		return out, nil
	})
}
