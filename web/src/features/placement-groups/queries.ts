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

import { computed, type Ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { PlacementGroup } from '@/api/types'
import { useCurrentProject } from '@/lib/project'

// A project holds at most 50 groups, so one page has them all.
export function usePlacementGroups() {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['placement-groups', projectId.value]),
    queryFn: async (): Promise<PlacementGroup[]> =>
      unwrap(await api.GET('/placement_groups', { params: { query: { per_page: 50 } } }))
        .placement_groups,
    enabled: computed(() => projectId.value > 0),
  })
}

export function usePlacementGroup(id: Ref<number>) {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['placement-group', projectId.value, id.value]),
    queryFn: async (): Promise<PlacementGroup> =>
      unwrap(await api.GET('/placement_groups/{id}', { params: { path: { id: id.value } } })),
    enabled: computed(() => projectId.value > 0 && id.value > 0),
  })
}

// Refreshes everything a group change can touch.
export function useRefreshPlacementGroups() {
  const qc = useQueryClient()
  const { projectId } = useCurrentProject()
  return () =>
    Promise.all(
      ['placement-groups', 'placement-group', 'servers', 'server'].map((k) =>
        qc.invalidateQueries({ queryKey: [k, projectId.value] }),
      ),
    )
}

type GroupBody = { name: string; labels: Record<string, string> }

export async function createPlacementGroup(body: GroupBody): Promise<PlacementGroup> {
  return unwrap(await api.POST('/placement_groups', { body })).placement_group
}

export async function updatePlacementGroup(id: number, body: GroupBody): Promise<PlacementGroup> {
  return unwrap(await api.PUT('/placement_groups/{id}', { params: { path: { id } }, body }))
}

export async function deletePlacementGroup(id: number): Promise<void> {
  unwrap(await api.DELETE('/placement_groups/{id}', { params: { path: { id } } }))
}

const names = new Intl.ListFormat('en-GB', { type: 'conjunction' })

export function separation(g: PlacementGroup): string {
  if (g.separated) return 'Separated'
  const shared = g.conflicts.map((c) => `${names.format(c.map((m) => m.name))} share a host`)
  return ['Not separated', shared.join('; ')].filter(Boolean).join(': ')
}
