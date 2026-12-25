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
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/stretchr/testify/require"
)

// A route that changes something must record it, or say here why it doesn't.
func TestEveryMutatingRouteIsAudited(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
	require.NoError(t, err)
	known := map[audit.Event]bool{}
	for _, e := range audit.Events() {
		known[e] = true
	}
	all := map[string]bool{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			id := strings.ToUpper(op.OperationID[:1]) + op.OperationID[1:]
			all[id] = true
			if method == http.MethodGet {
				continue
			}
			n := 0
			if ev, ok := auditedOps[id]; ok {
				require.NotEmpty(t, ev, id)
				for _, e := range ev {
					require.True(t, known[e], "%s: unknown event %s", id, e)
				}
				n++
			}
			if why, ok := auditExempt[id]; ok {
				require.NotEmpty(t, why, id)
				n++
			}
			if auditPending[id] {
				n++
			}
			require.Equal(t, 1, n, "%s %s (%s) must be in exactly one audit map", method, path, id)
		}
	}
	for id := range auditedOps {
		require.True(t, all[id], "auditedOps has unknown op %s", id)
	}
	for id := range auditExempt {
		require.True(t, all[id], "auditExempt has unknown op %s", id)
	}
	for id := range auditPending {
		require.True(t, all[id], "auditPending has unknown op %s", id)
	}
}
