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

package audit

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/ent"
)

const (
	CSV   = "csv"
	JSONL = "jsonl"

	exportPage = 1000
)

var csvHeader = []string{"id", "created_at", "event", "outcome", "actor_kind", "actor_id", "actor_name", "ip", "panel_admin",
	"project_id", "project_name", "resources", "changes", "action_id", "error_code"}

// Export writes every matching entry to w, newest first, holding one page in memory at a time.
func Export(ctx context.Context, db *ent.Client, f Filter, format string, w io.Writer) error {
	var write func([]Row) error
	switch format {
	case CSV:
		cw := csv.NewWriter(w)
		if err := cw.Write(csvHeader); err != nil {
			return err
		}
		write = func(rows []Row) error {
			for _, r := range rows {
				rec, err := csvRecord(r)
				if err != nil {
					return err
				}
				if err := cw.Write(rec); err != nil {
					return err
				}
			}
			cw.Flush()
			return cw.Error()
		}
	case JSONL:
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		write = func(rows []Row) error {
			for _, r := range rows {
				if err := enc.Encode(r); err != nil {
					return err
				}
			}
			return nil
		}
	default:
		return fmt.Errorf("audit: unknown export format %q", format)
	}
	for {
		rows, err := List(ctx, db, f, exportPage)
		if err != nil {
			return err
		}
		if err := write(rows); err != nil {
			return err
		}
		if len(rows) < exportPage {
			return nil
		}
		f.Before = rows[len(rows)-1].ID
	}
}

func csvRecord(r Row) ([]string, error) {
	res, err := json.Marshal(r.Resources)
	if err != nil {
		return nil, err
	}
	ch, err := json.Marshal(r.Changes)
	if err != nil {
		return nil, err
	}
	num := func(n *int64) string {
		if n == nil {
			return ""
		}
		return strconv.FormatInt(*n, 10)
	}
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	p := RowProject{}
	pid := ""
	if r.Project != nil {
		p, pid = *r.Project, strconv.FormatInt(r.Project.ID, 10)
	}
	out := []string{strconv.FormatInt(r.ID, 10), r.CreatedAt.UTC().Format(time.RFC3339Nano), string(r.Event), r.Outcome,
		r.Actor.Kind, num(r.Actor.ID), r.Actor.Name, str(r.IP), strconv.FormatBool(r.PanelAdmin), pid, p.Name,
		string(res), string(ch), num(r.ActionID), str(r.ErrorCode)}
	for i := range out {
		out[i] = safeCell(out[i])
	}
	return out, nil
}

// safeCell stops a spreadsheet from running a cell as a formula.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
