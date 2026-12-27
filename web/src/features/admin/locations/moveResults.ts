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

import { computed, ref, watch, type Ref } from 'vue'
import { useQueries } from '@tanstack/vue-query'
import { useToast } from '@nuxt/ui/composables/useToast'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { AdminLocation } from '@/api/types'
import type { NodeServer } from './moveQueries'

type Followed = { action: number; name: string; from: string; to: string; location: number }

const running = (s: NodeServer) => s.move?.status === 'running'

// Only a list of servers has a good move's note, and Proxmox decides which node the server is on.
async function whereItIs(nodes: AdminLocation['nodes'], m: Followed) {
  const order = nodes
    .filter((n) => n.name !== m.from)
    .sort((a, b) => Number(b.name === m.to) - Number(a.name === m.to))
  for (const n of order) {
    for (let page = 1, more = true; more; page++) {
      const { servers, meta } = unwrap(
        await api.GET('/admin/locations/{id}/nodes/{node_id}/servers', {
          params: { path: { id: m.location, node_id: n.id }, query: { page, per_page: 50 } },
        }),
      )
      const move = servers.find((s) => s.move?.action_id === m.action)?.move
      if (move) return { node: n.name, note: move.note }
      more = servers.length > 0 && page * 50 < meta.pagination.total_entries
    }
  }
  return { node: m.to, note: '' }
}

// useMoveResults shows how each move ends that was seen running in servers. A server that moved is no longer in that list.
export function useMoveResults(
  servers: Ref<NodeServer[]>,
  locationId: Ref<number>,
  locations: Ref<AdminLocation[] | undefined>,
) {
  const toast = useToast()
  const followed = ref<Followed[]>([])
  watch(
    servers,
    (rows) => {
      for (const s of rows) {
        const m = s.move
        if (m && running(s) && !followed.value.some((f) => f.action === m.action_id))
          followed.value.push({
            action: m.action_id,
            name: s.name,
            from: m.from,
            to: m.to,
            location: locationId.value,
          })
      }
    },
    { immediate: true },
  )

  // While the list still shows a move, it says enough.
  const unseen = computed(() =>
    followed.value.filter(
      (f) => !servers.value.some((s) => running(s) && s.move!.action_id === f.action),
    ),
  )
  const results = useQueries({
    queries: computed(() =>
      unseen.value.map((f) => ({
        queryKey: ['admin', 'move-result', f.action],
        queryFn: async () => {
          const a = unwrap(
            await api.GET('/admin/actions/{id}', { params: { path: { id: f.action } } }),
          )
          if (a.status !== 'success') return { f, status: a.status, error: a.error }
          // The move worked, whether its note can be read or not.
          const nodes = locations.value?.find((l) => l.id === f.location)?.nodes ?? []
          const at = await whereItIs(nodes, f).catch(() => ({
            node: f.to,
            note: '',
          }))
          return { f, status: a.status, error: a.error, ...at }
        },
        gcTime: 0,
        refetchInterval: (q: { state: { data?: { status: string } } }) =>
          q.state.data && q.state.data.status !== 'running' ? false : 2000,
      })),
    ),
  })

  watch(results, (all) => {
    for (const { data } of all) {
      if (!data || data.status === 'running') continue
      if (!followed.value.some((f) => f.action === data.f.action)) continue
      followed.value = followed.value.filter((f) => f.action !== data.f.action)
      const { name } = data.f
      // What an admin has to do stays until it is closed.
      if (data.status === 'success') {
        const { node, note } = data as { node: string; note: string }
        toast.add({
          title: `${name} moved to ${node}`,
          description: note || undefined,
          color: 'success',
          ...(note ? { duration: 0 } : {}),
        })
        continue
      }
      toast.add({
        title:
          data.error?.code === 'move_not_started'
            ? `${name} moved but didn't start`
            : `${name} wasn't moved`,
        description: data.error?.detail || data.error?.message,
        color: 'error',
        duration: 0,
      })
    }
  })
}
