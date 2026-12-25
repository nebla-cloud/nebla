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
package httpapi_test

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/nebla-cloud/nebla/internal/httpapi"
	"github.com/stretchr/testify/require"
)

// covered collects the operations a test made and saw recorded.
var covered coverage

type coverage struct {
	mu   sync.Mutex
	doc  *openapi3.T
	seen map[string]bool
}

// add notes that method path recorded event, which auditedOps has to list.
func (c *coverage) add(t *testing.T, method, path, event string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doc == nil {
		var err error
		c.doc, err = openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")
		require.NoError(t, err)
		c.seen = map[string]bool{}
	}
	got := strings.Split(path, "/")
	for tmpl, item := range c.doc.Paths.Map() {
		op := item.GetOperation(method)
		want := strings.Split(tmpl, "/")
		if op == nil || !slices.EqualFunc(want, got, func(w, g string) bool { return w == g || strings.HasPrefix(w, "{") }) {
			continue
		}
		id := opID(op)
		require.Contains(t, httpapi.AuditedEvents(id), event, "auditedOps[%s]", id)
		c.seen[id] = true
	}
}

// startsAction reports whether op answers with an action. Creating one always records an entry, which internal/actions
// tests for every command.
func startsAction(op *openapi3.Operation) bool {
	for code, res := range op.Responses.Map() {
		if !strings.HasPrefix(code, "2") || res.Value == nil {
			continue
		}
		if mt := res.Value.Content.Get("application/json"); mt != nil && mt.Schema != nil && mt.Schema.Value.Properties["action"] != nil {
			return true
		}
	}
	return false
}

// missing lists the operations in auditedOps that no test saw recorded.
func (c *coverage) missing() []string {
	if c.doc == nil {
		return []string{"all of them"}
	}
	for _, item := range c.doc.Paths.Map() {
		for _, op := range item.Operations() {
			if startsAction(op) {
				c.seen[opID(op)] = true
			}
		}
	}
	return httpapi.AuditedOpsWithout(c.seen)
}

func opID(op *openapi3.Operation) string {
	return strings.ToUpper(op.OperationID[:1]) + op.OperationID[1:]
}

// TestMain also fails a complete run in which an operation in auditedOps was never made and checked.
func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	whole := true
	for _, f := range []string{"test.run", "test.skip", "test.list"} {
		whole = whole && flag.Lookup(f).Value.String() == ""
	}
	if whole && code == 0 {
		if missing := covered.missing(); len(missing) > 0 {
			fmt.Println("operations no audit test covers:", strings.Join(missing, " "))
			code = 1
		}
	}
	os.Exit(code)
}
