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

package snapshots_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/nebla-cloud/nebla/internal/snapshots"
	"github.com/stretchr/testify/require"
)

// vmdkImage builds a sparse vmdk: the 512-byte header, the descriptor at sector descOff, and pad bytes.
func vmdkImage(descOff, descSectors uint64, descriptor string, pad int) []byte {
	end := (descOff + descSectors) * 512
	b := make([]byte, max(512, int(end))+pad)
	copy(b, "KDMV")
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint64(b[28:], descOff)
	binary.LittleEndian.PutUint64(b[36:], descSectors)
	copy(b[descOff*512:], descriptor)
	return b
}

func descriptor(createType string, extents ...string) string {
	s := "# Disk DescriptorFile\nversion=1\nCID=fffffffe\nparentCID=ffffffff\ncreateType=\"" + createType + "\"\n\n# Extent description\n"
	for _, e := range extents {
		s += e + "\n"
	}
	return s + "\n# The Disk Data Base\nddb.virtualHWVersion = \"4\"\n"
}

const sparseExtent = `RW 2048 SPARSE "disk.vmdk"`

// checkImage reads all of body through the header check and returns the error it ends with.
func checkImage(format string, body []byte, chunk int) error {
	var r io.Reader = bytes.NewReader(body)
	if chunk > 0 {
		r = iotest.OneByteReader(r)
	}
	hc := snapshots.HeaderCheck(r, format)
	got, err := io.ReadAll(hc)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, body) {
		return io.ErrShortWrite
	}
	return snapshots.FinishHeaderCheck(hc)
}

func requireInvalid(t *testing.T, err error, contains string) {
	t.Helper()
	require.Error(t, err)
	f := servers.Classify(err)
	require.Equal(t, actions.CodeImageInvalid, f.Code, "%v", err)
	require.Contains(t, err.Error(), contains)
}

func TestHeaderCheckQcow2(t *testing.T) {
	require.NoError(t, checkImage("qcow2", qcowHeader(3, 0, 0, 1000), 0))
	require.NoError(t, checkImage("qcow2", qcowHeader(2, 0, 0, 1000), 0))
	require.NoError(t, checkImage("qcow2", qcowHeader(3, 0, 1|2|8, 10), 0), "other incompatible features are fine")
	require.NoError(t, checkImage("qcow2", qcowHeader(2, 0, 1<<2, 10), 0), "version 2 has no feature bits")
	require.NoError(t, checkImage("qcow2", qcowHeader(3, 0, 0, 1000), 1), "read one byte at a time")

	requireInvalid(t, checkImage("qcow2", qcowHeader(3, 512, 0, 1000), 0), "backing file")
	requireInvalid(t, checkImage("qcow2", qcowHeader(2, 1<<40, 0, 1000), 0), "backing file")
	requireInvalid(t, checkImage("qcow2", qcowHeader(3, 0, 1<<2, 1000), 0), "external data file")
	requireInvalid(t, checkImage("qcow2", qcowHeader(3, 512, 0, 1000), 1), "backing file")
	requireInvalid(t, checkImage("qcow2", []byte("not a disk image at all, just text that is long enough to read a header from"), 0), "The file isn't a qcow2 image.")
	requireInvalid(t, checkImage("qcow2", append([]byte("KDMV"), make([]byte, 600)...), 0), "The file isn't a qcow2 image.")
	requireInvalid(t, checkImage("qcow2", qcowHeader(3, 0, 0, 0)[:40], 0), "The file isn't a qcow2 image.")
	requireInvalid(t, checkImage("qcow2", nil, 0), "The file isn't a qcow2 image.")
}

func TestHeaderCheckVmdk(t *testing.T) {
	ok := func(createType string) []byte {
		return vmdkImage(1, 20, descriptor(createType, sparseExtent), 4096)
	}
	require.NoError(t, checkImage("vmdk", ok("monolithicSparse"), 0))
	require.NoError(t, checkImage("vmdk", ok("streamOptimized"), 0))
	require.NoError(t, checkImage("vmdk", ok("streamOptimized"), 1))

	bad := map[string][]byte{
		"createType":       vmdkImage(1, 20, descriptor("monolithicFlat", `RW 2048 FLAT "disk-flat.vmdk" 0`), 0),
		"twoFile":          vmdkImage(1, 20, descriptor("twoGbMaxExtentSparse", `RW 2048 SPARSE "a-s001.vmdk"`), 0),
		"flatExtent":       vmdkImage(1, 20, descriptor("monolithicSparse", `RW 2048 FLAT "/etc/shadow" 0`), 0),
		"vmfsExtent":       vmdkImage(1, 20, descriptor("monolithicSparse", `RW 2048 VMFS "other-flat.vmdk"`), 0),
		"zeroExtent":       vmdkImage(1, 20, descriptor("monolithicSparse", `RW 2048 ZERO`), 0),
		"pathExtent":       vmdkImage(1, 20, descriptor("monolithicSparse", `RW 2048 SPARSE "/etc/passwd"`), 0),
		"parentDirExtent":  vmdkImage(1, 20, descriptor("monolithicSparse", `RW 2048 SPARSE "../other.vmdk"`), 0),
		"twoExtents":       vmdkImage(1, 20, descriptor("monolithicSparse", sparseExtent, `RW 2048 SPARSE "x.vmdk"`), 0),
		"noExtent":         vmdkImage(1, 20, descriptor("monolithicSparse"), 0),
		"parentHint":       vmdkImage(1, 20, strings.Replace(descriptor("monolithicSparse", sparseExtent), "parentCID=ffffffff", "parentCID=12345678\nparentFileNameHint=\"/etc/passwd\"", 1), 0),
		"commentedHint":    vmdkImage(1, 20, strings.Replace(descriptor("monolithicSparse", sparseExtent), "version=1", "#parentFileNameHint=\"/etc/passwd\"", 1), 0),
		"hintOnSharedLine": vmdkImage(1, 20, strings.Replace(descriptor("monolithicSparse", sparseExtent), "version=1", "ddb.x = \"1\" parentFileNameHint=\"/etc/passwd\"", 1), 0),
		"hintPastDescriptorSize": func() []byte {
			d := descriptor("monolithicSparse", sparseExtent)
			b := vmdkImage(1, 20, d+strings.Repeat("\n", 600)+"parentFileNameHint=\"/etc/passwd\"\n", 0)
			binary.LittleEndian.PutUint64(b[36:], 1) // declares one sector; qemu reads 20
			return b
		}(),
		"signedExtent":     vmdkImage(1, 20, descriptor("monolithicSparse", `RW +2048 FLAT "/etc/shadow" 0`), 0),
		"noDescriptor":     vmdkImage(0, 0, "", 100),
		"descriptorTooBig": vmdkImage(1, 4096, descriptor("monolithicSparse", sparseExtent), 0),
		"descriptorHuge": func() []byte {
			b := vmdkImage(1, 20, descriptor("monolithicSparse", sparseExtent), 0)
			binary.LittleEndian.PutUint64(b[36:], 1<<62)
			return b
		}(),
		"descriptorOffHuge": func() []byte {
			b := vmdkImage(1, 20, descriptor("monolithicSparse", sparseExtent), 0)
			binary.LittleEndian.PutUint64(b[28:], ^uint64(0))
			return b
		}(),
		"overflowSum": func() []byte {
			b := vmdkImage(1, 20, descriptor("monolithicSparse", sparseExtent), 0)
			binary.LittleEndian.PutUint64(b[28:], 1<<63)
			binary.LittleEndian.PutUint64(b[36:], 1<<63)
			return b
		}(),
		"descriptorInHeader": vmdkImage(0, 20, descriptor("monolithicSparse", sparseExtent), 0),
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			requireInvalid(t, checkImage("vmdk", body, 0), "")
		})
	}
	requireInvalid(t, checkImage("vmdk", []byte(descriptor("monolithicFlat", `RW 2048 FLAT "/etc/shadow" 0`)), 0), "The file isn't a vmdk image.")
	requireInvalid(t, checkImage("vmdk", qcowHeader(3, 0, 0, 600), 0), "The file isn't a vmdk image.")
	requireInvalid(t, checkImage("vmdk", ok("monolithicSparse")[:300], 0), "The file isn't a vmdk image.")
	requireInvalid(t, checkImage("vmdk", ok("monolithicSparse")[:700], 0), "The file isn't a vmdk image.")
}

func TestHeaderCheckRawAndBuffering(t *testing.T) {
	require.NoError(t, checkImage("raw", []byte("anything"), 0))
	require.NoError(t, checkImage("raw", qcowHeader(3, 512, 1<<2, 100), 0), "raw is not inspected")

	// Only the header is held: a large clean body streams through and the check keeps nothing after its verdict.
	big := qcowHeader(3, 0, 0, 5<<20)
	require.NoError(t, checkImage("qcow2", big, 0))
	// A body that errors after the verdict still surfaces its own error.
	r := snapshots.HeaderCheck(io.MultiReader(bytes.NewReader(qcowHeader(3, 0, 0, 10)), iotest.ErrReader(io.ErrUnexpectedEOF)), "qcow2")
	_, err := io.ReadAll(r)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}
