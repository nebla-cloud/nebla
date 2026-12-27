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

package servers_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

func TestCPUFits(t *testing.T) {
	v2 := strings.Fields("fpu vme cx16 lahf_lm popcnt pni sse4_1 sse4_2 ssse3")
	aes := append(slices.Clone(v2), "aes")
	v3 := append(slices.Clone(aes), strings.Fields("avx avx2 bmi1 bmi2 f16c fma abm movbe xsave")...)
	v4 := append(slices.Clone(v3), strings.Fields("avx512f avx512bw avx512cd avx512dq avx512vl")...)
	without := func(flags []string, f string) []string {
		return slices.DeleteFunc(slices.Clone(flags), func(x string) bool { return x == f })
	}
	cpu := func(model string, flags []string) pve.CPU {
		vendor := "AuthenticAMD"
		if strings.HasPrefix(model, "Xeon") {
			vendor = "GenuineIntel"
		}
		return pve.CPU{Vendor: vendor, Model: model, Flags: flags}
	}
	rome, milan := cpu("EPYC 7402", v3), cpu("EPYC 7443", append(slices.Clone(v3), "vaes"))
	for _, tc := range []struct {
		name, setting string
		from, to      pve.CPU
		want          string
	}{
		{"host, same model", "host", rome, rome, ""},
		{"host, other model", "host", rome, milan, "different CPU model"},
		{"host, same model with a flag switched off", "host", rome, cpu(rome.Model, without(v3, "avx2")), "the CPU has no avx2"},
		{"host, same model with more flags", "host", rome, cpu(rome.Model, v4), ""},
		{"no vendor", "kvm64", pve.CPU{Model: "a", Flags: v2}, pve.CPU{Model: "a", Flags: v2}, "the CPU couldn't be read"},
		{"no models", "host", cpu("", v2), cpu("", v2), "the CPU couldn't be read"},
		{"no source flags", "kvm64", cpu("a", nil), rome, "the CPU couldn't be read"},
		{"no target flags", "kvm64", rome, cpu("a", nil), "the CPU couldn't be read"},
		{"host spelled out", "cputype=host,flags=+aes;-pcid", rome, milan, "different CPU model"},
		{"host after its flags", "flags=+aes,cputype=host", rome, milan, "different CPU model"},
		{"Intel to AMD", "x86-64-v2-AES", cpu("Xeon", v3), rome, "different CPU vendor"},
		{"AMD to Intel", "kvm64", rome, cpu("Xeon", v3), "different CPU vendor"},
		{"v2", "x86-64-v2", rome, cpu("old", v2), ""},
		{"v2 without popcnt", "x86-64-v2", rome, cpu("old", without(v2, "popcnt")), "the CPU has no popcnt"},
		{"v2-AES", "x86-64-v2-AES", rome, cpu("old", aes), ""},
		{"v2-AES without aes", "x86-64-v2-AES", rome, cpu("old", v2), "the CPU has no aes"},
		{"v3", "x86-64-v3", cpu("new", v4), rome, ""},
		{"v3 without several", "x86-64-v3", rome, cpu("old", without(without(v3, "avx2"), "abm")), "the CPU has no avx2, abm"},
		{"v3 onto v2", "x86-64-v3", rome, cpu("old", without(v3, "xsave")), "the CPU has no xsave"},
		{"v4", "x86-64-v4", cpu("new", v4), cpu("newer", v4), ""},
		{"v4 without avx512vl", "x86-64-v4", cpu("new", v4), cpu("old", without(v4, "avx512vl")), "the CPU has no avx512vl"},
		{"added flag there", "x86-64-v2-AES,flags=+avx2", rome, milan, ""},
		{"added flag missing", "x86-64-v2-AES,flags=+avx2", rome, cpu("old", aes), "the CPU has no avx2"},
		{"removed flag isn't needed", "x86-64-v2-AES,flags=-avx2;-pcid", rome, cpu("old", aes), ""},
		{"Proxmox spells it with a dash", "x86-64-v2,flags=+md-clear", rome, cpu("old", append(slices.Clone(v2), "md_clear")), ""},
		{"kvm64 onto fewer flags", "kvm64", milan, rome, "the CPU has no vaes"},
		{"kvm64 onto more flags", "kvm64", rome, milan, ""},
		{"named model with a flag", "EPYC,flags=+avx2", milan, rome, "the CPU has no vaes"},
		{"default type", "", milan, rome, "the CPU has no vaes"},
		{"default type onto more flags", "", rome, milan, ""},
		// hv flags come from QEMU, and no CPU lists them.
		{"same CPU always fits", "x86-64-v2,flags=+hv-tlbflush", rome, rome, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, servers.CPUFits(tc.setting, tc.from, tc.to))
		})
	}
}

func TestCPUMissing(t *testing.T) {
	v2 := strings.Fields("cx16 lahf_lm popcnt pni sse4_1 sse4_2 ssse3")
	for _, tc := range []struct {
		setting string
		flags   []string
		want    string
	}{
		{"x86-64-v2", v2, ""},
		{"x86-64-v2-AES", v2, "aes"},
		{"x86-64-v3", append(slices.Clone(v2), "aes", "avx"), "avx2"},
		{"x86-64-v4", nil, "cx16"},
		{"cputype=x86-64-v2,flags=+avx2;+aes", append(slices.Clone(v2), "aes"), "avx2"},
		{"x86-64-v2,flags=-aes", v2, ""},
		{"host", nil, ""},
		{"host,flags=+pdpe1gb", nil, "pdpe1gb"},
		{"EPYC", nil, ""},
		{"kvm64,flags=+md-clear", nil, "md_clear"},
		{"kvm64,flags=+md-clear", []string{"md_clear"}, ""},
		{"", nil, ""},
		// No CPU lists these, whether it has them or not.
		{"kvm64,flags=+hv-tlbflush;+hv-evmcs;+nested-virt;+spec-ctrl;+virt-ssbd;+amd-ssbd;+amd-no-ssb", nil, ""},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			require.Equal(t, tc.want, servers.CPUMissing(tc.setting, pve.CPU{Flags: tc.flags}))
		})
	}
}
