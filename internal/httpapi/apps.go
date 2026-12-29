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
	"context"

	"github.com/nebla-cloud/nebla/internal/apigen"
)

func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func nonZero(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func (s *server) GetApps(ctx context.Context, _ apigen.GetAppsRequestObject) (apigen.GetAppsResponseObject, error) {
	if _, err := mustScope(ctx); err != nil {
		return nil, err
	}
	list, err := s.servers.Apps(ctx)
	if err != nil {
		return nil, err
	}
	out := apigen.GetApps200JSONResponse{Apps: make([]apigen.App, len(list))}
	for i, a := range list {
		v := apigen.App{Key: a.Key, Name: a.Name, Summary: a.Summary, Website: a.Website, MinMemoryMb: a.MinMemoryMB, MinDiskGb: a.MinDiskGB,
			Port: nonZero(a.Port), Username: nonEmpty(a.Username)}
		for _, o := range a.OS {
			v.Os = append(v.Os, struct {
				Flavor  string `json:"flavor"`
				Version string `json:"version"`
			}{o.Flavor, o.Version})
		}
		out.Apps[i] = v
	}
	return out, nil
}
