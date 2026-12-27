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
	"fmt"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/pve"
)

var (
	flagsV2    = strings.Fields("cx16 lahf_lm popcnt pni sse4_1 sse4_2 ssse3")
	flagsV2AES = append(slices.Clone(flagsV2), "aes")
	flagsV3    = append(slices.Clone(flagsV2AES), strings.Fields("avx avx2 bmi1 bmi2 f16c fma abm movbe xsave")...)
	flagsV4    = append(slices.Clone(flagsV3), strings.Fields("avx512f avx512bw avx512cd avx512dq avx512vl")...)

	// cpuLevels are the CPU types that need a fixed set of flags, named as in /proc/cpuinfo.
	cpuLevels = map[string][]string{"x86-64-v2": flagsV2, "x86-64-v2-AES": flagsV2AES, "x86-64-v3": flagsV3, "x86-64-v4": flagsV4}
)

// cpuFits is "" when a running VM with this cpu setting can go from one CPU to the other, else why not.
func cpuFits(setting string, from, to pve.CPU) string {
	if !cpuKnown(from) || !cpuKnown(to) {
		return "the CPU couldn't be read"
	}
	if from.Vendor != to.Vendor {
		return "different CPU vendor"
	}
	lacks := func(flags []string) []string {
		return slices.DeleteFunc(slices.Clone(flags), func(f string) bool { return slices.Contains(to.Flags, f) })
	}
	every := lacks(from.Flags)
	// Some flags Proxmox can add have another name in cpuinfo; between equal CPUs that doesn't matter.
	if from.Model == to.Model && len(every) == 0 {
		return ""
	}
	typ, added := cpuSetting(setting)
	if typ == "host" && from.Model != to.Model {
		return "different CPU model"
	}
	missing := every
	if level, ok := cpuLevels[typ]; ok {
		missing = lacks(append(slices.Clone(level), added...))
	}
	const show = 4
	switch n := len(missing); {
	case n == 0:
		return ""
	case n > show:
		return fmt.Sprintf("the CPU has no %s and %d more", strings.Join(missing[:show], ", "), n-show)
	}
	return "the CPU has no " + strings.Join(missing, ", ")
}

// cpuKnown reports whether Proxmox said enough about c to compare it.
func cpuKnown(c pve.CPU) bool { return c.Vendor != "" && c.Model != "" && len(c.Flags) > 0 }

// namesFeatures reports whether the cpu setting asks for a level or a +flag.
func namesFeatures(setting string) bool {
	typ, added := cpuSetting(setting)
	return len(cpuLevels[typ])+len(added) > 0
}

// cpuSetting splits a VM's cpu value into its type and the flags it adds, spelled as in cpuinfo.
func cpuSetting(setting string) (typ string, added []string) {
	for _, p := range strings.Split(setting, ",") {
		k, v, ok := strings.Cut(p, "=")
		switch {
		case !ok:
			typ = p
		case k == "cputype":
			typ = v
		case k == "flags":
			for _, f := range strings.Split(v, ";") {
				if f, ok := strings.CutPrefix(f, "+"); ok {
					added = append(added, strings.ReplaceAll(f, "-", "_"))
				}
			}
		}
	}
	return typ, added
}

// unlistedFlags are what Proxmox can add that cpuinfo doesn't show under that name, so nothing can be said about them.
var unlistedFlags = strings.Fields("hv_tlbflush hv_evmcs nested_virt spec_ctrl virt_ssbd amd_ssbd amd_no_ssb")

// cpuMissing is the first feature the cpu setting names, by level or +flag, that the CPU lacks; "" when it has them all.
// Proxmox doesn't start a VM there.
func cpuMissing(setting string, to pve.CPU) string {
	typ, added := cpuSetting(setting)
	for _, f := range append(slices.Clone(cpuLevels[typ]), added...) {
		if !slices.Contains(to.Flags, f) && !slices.Contains(unlistedFlags, f) {
			return f
		}
	}
	return ""
}
