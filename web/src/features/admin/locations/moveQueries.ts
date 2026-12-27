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
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'

export type NodeServer = components['schemas']['AdminNodeServer']
export type MoveCheck = components['schemas']['MoveCheck']
export type MoveTarget = components['schemas']['MoveTarget']
export type MoveInput = components['schemas']['MoveInput']

export const NODE_SERVERS_PER_PAGE = 25

const serversKey = ['admin', 'node-servers']

export function useNodeServers(locationId: Ref<number>, nodeId: Ref<number>, page: Ref<number>) {
  return useQuery({
    queryKey: [...serversKey, locationId, nodeId, page],
    queryFn: async () =>
      unwrap(
        await api.GET('/admin/locations/{id}/nodes/{node_id}/servers', {
          params: {
            path: { id: locationId.value, node_id: nodeId.value },
            query: { page: page.value, per_page: NODE_SERVERS_PER_PAGE },
          },
        }),
      ),
    enabled: computed(() => locationId.value > 0 && nodeId.value > 0),
    refetchInterval: (q) =>
      q.state.data?.servers.some((s) => s.move?.status === 'running') ? 2000 : false,
  })
}

// Proxmox can change between two looks, so a preview is never reused.
export function useMoveCheck(serverId: Ref<number>) {
  return useQuery({
    queryKey: ['admin', 'move-check', serverId],
    queryFn: async (): Promise<MoveCheck> =>
      unwrap(
        await api.GET('/admin/servers/{id}/move', { params: { path: { id: serverId.value } } }),
      ),
    enabled: computed(() => serverId.value > 0),
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
}

export function useStartMove() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (v: { serverId: number; body: MoveInput }) =>
      unwrap(
        await api.POST('/admin/servers/{id}/move', {
          params: { path: { id: v.serverId } },
          body: v.body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: serversKey }),
  })
}
