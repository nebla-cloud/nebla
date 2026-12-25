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

package httpapi

import (
	"io/fs"
	"net/http"
	"slices"
)

func SPAHandler(dist fs.FS, placeholder []byte) http.Handler { return spaHandler(dist, placeholder) }

func AuditedEvents(op string) []string {
	var out []string
	for _, e := range auditedOps[op] {
		out = append(out, string(e))
	}
	return out
}

// AuditedOpsWithout lists the audited operations not in seen.
func AuditedOpsWithout(seen map[string]bool) []string {
	var out []string
	for op := range auditedOps {
		if !seen[op] {
			out = append(out, op)
		}
	}
	slices.Sort(out)
	return out
}
