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

package rescuemode

import (
	"errors"
	"maps"
	"regexp"
	"strings"
)

var ErrConflict = errors.New("rescue boot configuration changed")
var device = regexp.MustCompile(`^((scsi|ide|sata|virtio|net|efidisk|tpmstate|unused)[0-9]+|arch|memory|scsihw|bios|machine|smbios1|vmgenid|boot|bootdisk|onboot)$`)

// Snapshot preserves absence as well as the exact PVE spelling of each value.
func Snapshot(cfg map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range cfg {
		if device.MatchString(k) {
			out[k] = v
		}
	}
	return out
}

func cd(raw, vol string) bool {
	fields := strings.Split(raw, ",")
	if vol == "" || strings.TrimPrefix(fields[0], "file=") != vol {
		return false
	}
	optical := false
	for _, f := range fields[1:] {
		if f == "media=cdrom" {
			optical = true
			continue
		}
		if !strings.HasPrefix(f, "size=") {
			return false
		}
	}
	return optical
}

func (s Session) sameHardware(cfg map[string]string) bool {
	a, b := Snapshot(cfg), maps.Clone(s.Original)
	for _, k := range []string{"sata0", "sata1", "boot", "bootdisk", "onboot"} {
		delete(a, k)
		delete(b, k)
	}
	return s.Original != nil && cfg["lock"] == "" && maps.Equal(a, b)
}

func (s Session) RescueReady(cfg map[string]string) bool {
	return s.sameHardware(cfg) && cd(cfg["sata0"], s.Live) && cd(cfg["sata1"], s.Seed) && cfg["boot"] == "order=sata0" && cfg["bootdisk"] == "" && cfg["onboot"] == "0"
}

func (s Session) NormalReady(cfg map[string]string) bool {
	return s.Original != nil && cfg["lock"] == "" && maps.Equal(Snapshot(cfg), s.Original)
}

// Next returns a single stopped-VM write. The caller journals it and reads both
// config views again after each write. Never include a disk key in an update.
func (s Session) Next(cfg map[string]string, enter bool) (map[string]string, error) {
	if !s.sameHardware(cfg) {
		return nil, ErrConflict
	}
	if s.NormalReady(cfg) {
		if !enter {
			return nil, nil
		}
		if cfg["onboot"] != "0" {
			return map[string]string{"onboot": "0"}, nil
		}
	}
	if cfg["onboot"] != "0" {
		return nil, ErrConflict
	}
	if s.RescueReady(cfg) {
		if enter {
			return nil, nil
		}
		return map[string]string{"delete": "sata0,sata1"}, nil
	}
	_, a := cfg["sata0"]
	_, b := cfg["sata1"]
	if a != b || a && (!cd(cfg["sata0"], s.Live) || !cd(cfg["sata1"], s.Seed)) {
		return nil, ErrConflict
	}
	original := s.Original["boot"]
	same := cfg["boot"] == original && cfg["bootdisk"] == s.Original["bootdisk"]
	if a {
		// PVE appends new CD drives to an existing order in either order.
		appended := strings.HasPrefix(original, "order=") && (cfg["boot"] == original+";sata0;sata1" || cfg["boot"] == original+";sata1;sata0") && cfg["bootdisk"] == s.Original["bootdisk"]
		if !same && !appended {
			return nil, ErrConflict
		}
		if !enter {
			return map[string]string{"delete": "sata0,sata1"}, nil
		}
		return map[string]string{"boot": "order=sata0"}, nil
	}
	if enter {
		if !same || s.Live == "" || s.Seed == "" {
			return nil, ErrConflict
		}
		return map[string]string{"sata0": s.Live + ",media=cdrom", "sata1": s.Seed + ",media=cdrom"}, nil
	}
	if !same && (strings.TrimSpace(cfg["boot"]) != "" || cfg["bootdisk"] != "") {
		return nil, ErrConflict
	}
	restore := map[string]string{}
	var remove []string
	for _, k := range []string{"boot", "bootdisk"} {
		want, ok := s.Original[k]
		have, present := cfg[k]
		if ok != present || want != have {
			if ok {
				restore[k] = want
			} else {
				remove = append(remove, k)
			}
		}
	}
	if len(remove) > 0 {
		restore["delete"] = strings.Join(remove, ",")
	}
	if len(restore) > 0 {
		return restore, nil
	}
	if value, ok := s.Original["onboot"]; ok {
		return map[string]string{"onboot": value}, nil
	}
	return map[string]string{"delete": "onboot"}, nil
}

// Recognized accepts only the two sides of the last synchronous PUT. A
// configuration belonging to another checkpoint is drift, even if it could
// otherwise be a valid intermediate state.
func (s Session) Recognized(cfg map[string]string) bool {
	if !s.sameHardware(cfg) {
		return false
	}
	actual := Snapshot(cfg)
	if maps.Equal(s.Before, actual) {
		return true
	}
	if s.Intent != "config" || s.Before == nil {
		return false
	}
	want := maps.Clone(s.Before)
	for k, v := range s.Patch {
		if k == "delete" {
			for _, key := range strings.Split(v, ",") {
				delete(want, key)
			}
		} else {
			want[k] = v
		}
	}
	switch {
	case s.Patch["sata0"] != "":
		if !cd(actual["sata0"], s.Live) || !cd(actual["sata1"], s.Seed) {
			return false
		}
		for _, k := range []string{"sata0", "sata1"} {
			want[k] = actual[k]
		}
		if strings.HasPrefix(want["boot"], "order=") && (actual["boot"] == want["boot"]+";sata0;sata1" || actual["boot"] == want["boot"]+";sata1;sata0") {
			want["boot"] = actual["boot"]
		}
	case s.Patch["boot"] == "order=sata0":
		delete(want, "bootdisk")
	case s.Patch["delete"] == "sata0,sata1":
		if s.Before["boot"] == "order=sata0" {
			want["boot"] = " "
		} else if strings.HasPrefix(s.Before["boot"], "order=") {
			want["boot"] = s.Original["boot"]
		}
	}
	return maps.Equal(actual, want)
}

// SupportedPVE reports whether rescue was proven on this Proxmox release. Boot order handling can change between
// releases, so a new one stays refused until it has been tested.
func SupportedPVE(version string) bool {
	return strings.HasPrefix(version, "9.2.") || strings.HasPrefix(version, "9.3.")
}
