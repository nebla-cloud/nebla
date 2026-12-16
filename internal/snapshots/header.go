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

package snapshots

import (
	"encoding/binary"
	"io"
	"regexp"
	"strings"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/servers"
)

const (
	qcow2HeaderLen = 80
	vmdkHeaderLen  = 512
	sector         = 512
	// maxDescriptorEnd caps how much of a vmdk is held to read its embedded descriptor.
	maxDescriptorEnd = 1 << 20
)

// headerCheck passes its reader through and, from the first bytes, refuses images that make qemu-img read other
// files on the node: qcow2 backing files and external data files, vmdk descriptors with parent or foreign extents.
// It holds only the header (qcow2 80 bytes; vmdk up to the end of the embedded descriptor, at most 1 MiB).
type headerCheck struct {
	r      io.Reader
	format string
	buf    []byte
	need   int
	done   bool
	// err is the verdict when the image is refused; every later Read returns it.
	err error
}

func newHeaderCheck(r io.Reader, format string) *headerCheck {
	// The first chunk is the magic; the format then says how much more it needs.
	return &headerCheck{r: r, format: format, need: 4, done: format == "raw"}
}

func (h *headerCheck) Read(p []byte) (int, error) {
	if h.err != nil {
		return 0, h.err
	}
	n, err := h.r.Read(p)
	if !h.done && n > 0 {
		if h.feed(p[:n]); h.err != nil {
			return 0, h.err
		}
	}
	if err == io.EOF {
		if ferr := h.finish(); ferr != nil {
			return 0, ferr
		}
	}
	return n, err
}

// feed adds the next bytes to the held header and decides as soon as it has what the format needs.
func (h *headerCheck) feed(p []byte) {
	for len(p) > 0 && !h.done {
		take := min(len(p), max(h.need-len(h.buf), 1))
		h.buf = append(h.buf, p[:take]...)
		p = p[take:]
		need, err := inspectImage(h.format, h.buf)
		if err != nil {
			h.err, h.buf = err, nil
			return
		}
		h.need = need
		if len(h.buf) >= need {
			h.done, h.buf = true, nil
		}
	}
}

// finish settles an input that ended before the verdict: the file is too short to be the format.
func (h *headerCheck) finish() error {
	if h.err == nil && !h.done {
		h.err = notImage(h.format)
		h.buf = nil
	}
	return h.err
}

func notImage(format string) error {
	return servers.PermanentCode(actions.CodeImageInvalid, "The file isn't a %s image.", format)
}

func refuse(msg string) error {
	return servers.PermanentCode(actions.CodeImageInvalid, "%s", msg)
}

// inspectImage judges the first bytes b of a format image. It returns how many bytes it needs in all: once len(b)
// reaches that and err is nil, the image passed.
func inspectImage(format string, b []byte) (need int, err error) {
	switch format {
	case "qcow2":
		return inspectQcow2(b)
	case "vmdk":
		return inspectVmdk(b)
	}
	return 0, nil
}

func inspectQcow2(b []byte) (int, error) {
	if len(b) >= 4 && string(b[:4]) != "QFI\xfb" {
		return 0, notImage("qcow2")
	}
	if len(b) < qcow2HeaderLen {
		return qcow2HeaderLen, nil
	}
	if binary.BigEndian.Uint64(b[8:16]) != 0 {
		return 0, refuse("The qcow2 image has a backing file; only standalone images can be imported.")
	}
	// Version 2 has no feature bits; from version 3 the incompatible features sit at bytes 72 to 79.
	if binary.BigEndian.Uint32(b[4:8]) >= 3 && binary.BigEndian.Uint64(b[72:80])&(1<<2) != 0 {
		return 0, refuse("The qcow2 image uses an external data file; only standalone images can be imported.")
	}
	return qcow2HeaderLen, nil
}

var (
	vmdkCreateTypeRE = regexp.MustCompile(`(?m)^\s*createType\s*=\s*"([^"]*)"\s*$`)
	vmdkParentCIDRE  = regexp.MustCompile(`(?mi)^\s*parentCID\s*=\s*(\S+)\s*$`)
	// vmdkExtentRE is an extent line: access, sectors, type, and an optional quoted file name.
	vmdkExtentRE = regexp.MustCompile(`(?m)^\s*(RW|RDONLY|NOACCESS)\s+[+-]?\d+\s+(\S+)(?:\s+"([^"]*)")?`)
)

func inspectVmdk(b []byte) (int, error) {
	if len(b) >= 4 && string(b[:4]) != "KDMV" {
		return 0, notImage("vmdk")
	}
	if len(b) < vmdkHeaderLen {
		return vmdkHeaderLen, nil
	}
	// Both fields are in sectors; compare before multiplying so a huge value can't wrap.
	off, size := binary.LittleEndian.Uint64(b[28:36]), binary.LittleEndian.Uint64(b[36:44])
	const maxSectors = maxDescriptorEnd / sector
	if off < 1 || size < 1 || off > maxSectors || size > maxSectors || off+size > maxSectors {
		return 0, refuse("The vmdk image has no usable embedded descriptor; only standalone sparse images can be imported.")
	}
	// qemu reads a fixed 20 sectors from the descriptor offset whatever descriptorSize says, so hold at least that.
	const qemuDescSize = 20 * sector
	end := max(int((off+size)*sector), int(off*sector)+qemuDescSize)
	if end > maxDescriptorEnd {
		return 0, refuse("The vmdk image has no usable embedded descriptor; only standalone sparse images can be imported.")
	}
	if len(b) < end {
		return end, nil
	}
	desc := b[off*sector : end]
	if i := strings.IndexByte(string(desc), 0); i >= 0 {
		desc = desc[:i]
	}
	return end, checkVmdkDescriptor(string(desc))
}

func checkVmdkDescriptor(d string) error {
	m := vmdkCreateTypeRE.FindStringSubmatch(d)
	if m == nil || (m[1] != "monolithicSparse" && m[1] != "streamOptimized") {
		return refuse("The vmdk image isn't a single sparse file (monolithicSparse or streamOptimized); other layouts can't be imported.")
	}
	// qemu finds the parent with a plain substring search, so a comment or a shared line can't hide it.
	if strings.Contains(d, "parentFileNameHint") {
		return refuse("The vmdk image has a parent disk; only standalone images can be imported.")
	}
	if p := vmdkParentCIDRE.FindStringSubmatch(d); p != nil && !strings.EqualFold(p[1], "ffffffff") {
		return refuse("The vmdk image has a parent disk; only standalone images can be imported.")
	}
	extents := vmdkExtentRE.FindAllStringSubmatch(d, -1)
	if len(extents) != 1 {
		return refuse("The vmdk image must have exactly one extent in the file itself.")
	}
	e := extents[0]
	// A bare file name is the image's own name from when it was made; a path or another type would reach other files.
	if !strings.EqualFold(e[2], "SPARSE") || e[3] == "" || strings.ContainsAny(e[3], `/\`) || strings.Contains(e[3], "..") {
		return refuse("The vmdk image refers to other files; only standalone images can be imported.")
	}
	return nil
}
