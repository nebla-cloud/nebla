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
	"maps"
	"strings"
	"testing"
)

func TestBootReplay(t *testing.T) {
	for _, boot := range []string{"order=scsi0;net0", "cdn", ""} {
		for _, on := range []string{"", "1", "0"} {
			t.Run(boot+"/"+on, func(t *testing.T) {
				orig := map[string]string{"scsi0": "pool:disk", "scsi1": "pool:vol", "ide2": "local:iso/normal.iso,media=cdrom"}
				if boot != "" {
					orig["boot"] = boot
				}
				if boot == "cdn" {
					orig["bootdisk"] = "scsi0"
				}
				if on != "" {
					orig["onboot"] = on
				}
				s := Session{Original: Snapshot(orig), Live: "local:iso/live.iso", Seed: "local:iso/seed.iso"}
				cfg := maps.Clone(orig)
				for _, enter := range []bool{true, false} {
					for i := 0; ; i++ {
						if i > 6 {
							t.Fatal("transition loop")
						}
						patch, err := s.Next(cfg, enter)
						if err != nil {
							t.Fatal(i, err, cfg)
						}
						if len(patch) == 0 {
							break
						}
						s.Before, s.Patch, s.Intent = Snapshot(cfg), patch, "config"
						if !s.Recognized(cfg) {
							t.Fatal("lost request", cfg)
						}
						// Simulate a crash before sending, then a lost reply after PVE applies it.
						again, e := s.Next(cfg, enter)
						if e != nil || !maps.Equal(again, patch) {
							t.Fatal("non-idempotent intent")
						}
						for k, v := range patch {
							switch k {
							case "sata0", "sata1", "boot", "bootdisk", "onboot":
								cfg[k] = v
							case "delete":
								for _, key := range strings.Split(v, ",") {
									if !strings.Contains(",boot,bootdisk,onboot,sata0,sata1,", ","+key+",") {
										t.Fatal(key)
									}
									delete(cfg, key)
								}
							default:
								t.Fatal("unsafe write", k)
							}
						}
						if patch["sata0"] != "" {
							if patch["boot"] != "" {
								t.Fatal("combined write")
							}
							if strings.HasPrefix(boot, "order=") {
								cfg["boot"] = boot + ";sata1;sata0"
							}
						}
						if patch["boot"] == "order=sata0" {
							delete(cfg, "bootdisk")
						}
						if strings.Contains(patch["delete"], "sata0") {
							cfg["boot"] = " "
						}
						if !s.Recognized(cfg) {
							t.Fatal("lost response", cfg, patch)
						}
						if !enter && s.RescueReady(cfg) {
							t.Fatal("still in rescue")
						}
					}
					if enter {
						if !s.RescueReady(cfg) {
							t.Fatal(cfg)
						}
						for k, v := range map[string]string{"sata0": "", "sata1": "pool:volume", "boot": "order=sata0;scsi0", "scsi0": "pool:other", "ide2": "foreign", "onboot": "1"} {
							bad := maps.Clone(cfg)
							if v == "" {
								delete(bad, k)
							} else {
								bad[k] = v
							}
							if s.RescueReady(bad) {
								t.Fatal("unsafe start", k)
							}
							if _, err := s.Next(bad, false); err == nil {
								t.Fatal("unsafe restore", k)
							}
						}
					} else if !maps.Equal(cfg, orig) {
						t.Fatal(cfg, orig)
					}
				}
			})
		}
	}
}

func TestSupportedPVE(t *testing.T) {
	for v, want := range map[string]bool{"9.2.32": true, "9.3.1": true, "8.4.1": false, "9.1.9": false, "9.4.0": false,
		"9.30.1": false, "19.2.1": false, "": false} {
		if got := SupportedPVE(v); got != want {
			t.Errorf("SupportedPVE(%q) = %v", v, got)
		}
	}
}
