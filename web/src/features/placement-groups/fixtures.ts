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

import { http } from 'msw'
import type { PlacementGroup } from '@/api/types'
import { json, server } from '@/test/server'

export function makePlacementGroup(over: Partial<PlacementGroup> = {}): PlacementGroup {
  return {
    id: 1,
    name: 'web',
    labels: {},
    servers: [],
    separated: true,
    conflicts: [],
    created: '2026-12-01T10:00:00Z',
    ...over,
  }
}

const db = [
  { server: 7, name: 'db-1' },
  { server: 8, name: 'db-2' },
]

// Two servers that ended up on one host.
export const sharedGroup = () =>
  makePlacementGroup({ id: 2, name: 'db', servers: db, separated: false, conflicts: [db] })

export function serveGroups(groups: PlacementGroup[]) {
  server.use(
    http.get('*/v1/placement_groups', () =>
      json(200, {
        placement_groups: groups,
        meta: { pagination: { page: 1, per_page: 50, total_entries: groups.length } },
      }),
    ),
  )
}
