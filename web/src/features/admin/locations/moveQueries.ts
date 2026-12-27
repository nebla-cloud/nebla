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

import { computed, watch, type Ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'

export type NodeServer = components['schemas']['AdminNodeServer']
export type MoveCheck = components['schemas']['MoveCheck']
export type MoveTarget = components['schemas']['MoveTarget']
export type MoveInput = components['schemas']['MoveInput']
export type EmptyCheck = components['schemas']['EmptyCheck']
export type EmptyServer = components['schemas']['EmptyServer']
export type EmptyInput = components['schemas']['EmptyInput']
export type EmptyRun = components['schemas']['EmptyRun']
export type EmptyItem = components['schemas']['EmptyItem']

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

// Emptying a node. The preview is as fresh as a single move's.
export function useEmptyCheck(locationId: Ref<number>, nodeId: Ref<number>, on: Ref<boolean>) {
  return useQuery({
    queryKey: ['admin', 'empty-check', locationId, nodeId],
    queryFn: async (): Promise<EmptyCheck> =>
      unwrap(
        await api.GET('/admin/locations/{id}/nodes/{node_id}/empty', {
          params: { path: { id: locationId.value, node_id: nodeId.value } },
        }),
      ),
    enabled: on,
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
}

const runKey = ['admin', 'empty-run']

export const isOpen = (r?: EmptyRun | null) => r?.status === 'running' || r?.status === 'stopping'

// The node's open run or its last one. Its servers are read again whenever one of them gets on.
export function useEmptyRun(locationId: Ref<number>, nodeId: Ref<number>) {
  const qc = useQueryClient()
  const query = useQuery({
    queryKey: [...runKey, locationId, nodeId],
    queryFn: async () =>
      unwrap(
        await api.GET('/admin/locations/{id}/nodes/{node_id}/empty/run', {
          params: { path: { id: locationId.value, node_id: nodeId.value } },
        }),
      ).run,
    enabled: computed(() => locationId.value > 0 && nodeId.value > 0),
    refetchInterval: (q) => (isOpen(q.state.data) ? 2000 : false),
  })
  watch(
    () => query.data.value?.items.map((i) => i.state).join(),
    (now, before) => {
      if (before !== undefined && now !== before)
        void qc.invalidateQueries({ queryKey: serversKey })
    },
  )
  return query
}

export function useStartEmpty(locationId: Ref<number>, nodeId: Ref<number>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: EmptyInput) =>
      unwrap(
        await api.POST('/admin/locations/{id}/nodes/{node_id}/empty', {
          params: { path: { id: locationId.value, node_id: nodeId.value } },
          body,
        }),
      ),
    // The node was switched off as well.
    onSuccess: () =>
      Promise.all(
        [runKey, serversKey, ['admin', 'locations']].map((queryKey) =>
          qc.invalidateQueries({ queryKey }),
        ),
      ),
  })
}

export function useStopEmpty(locationId: Ref<number>, nodeId: Ref<number>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () =>
      unwrap(
        await api.POST('/admin/locations/{id}/nodes/{node_id}/empty/stop', {
          params: { path: { id: locationId.value, node_id: nodeId.value } },
        }),
      ),
    onSettled: () => qc.invalidateQueries({ queryKey: runKey }),
  })
}
