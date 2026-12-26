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
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'
import type { Server } from '@/api/types'
import { useCurrentProject } from '@/lib/project'

type S = components['schemas']
export type Alert = S['Alert']
export type AlertInput = S['AlertInput']
export type AlertMetric = S['AlertMetric']
export type AlertIncident = S['AlertIncident']

// The API's limit for a project.
export const ALERT_LIMIT = 20

const REFRESH_MS = 30_000

export function useAlerts() {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['alerts', projectId.value]),
    queryFn: async ({ signal }): Promise<Alert[]> =>
      unwrap(await api.GET('/alerts', { signal })).alerts,
    enabled: computed(() => projectId.value > 0),
    refetchInterval: REFRESH_MS,
  })
}

// What is over its limit now, for the whole project or one server.
export function useActiveIncidents(serverId?: Ref<number>) {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['alert-incidents', projectId.value, 'active', serverId?.value ?? 0]),
    queryFn: async ({ signal }): Promise<AlertIncident[]> => {
      const query = { active: true, limit: 100 }
      return unwrap(
        await api.GET('/alert_incidents', {
          signal,
          params: { query: serverId ? { ...query, server_id: serverId.value } : query },
        }),
      ).incidents
    },
    enabled: computed(() => projectId.value > 0 && (serverId?.value ?? 1) > 0),
    refetchInterval: REFRESH_MS,
  })
}

export function usePastIncidents() {
  const { projectId } = useCurrentProject()
  return useInfiniteQuery({
    queryKey: computed(() => ['alert-incidents', projectId.value, 'past']),
    initialPageParam: null as number | null,
    queryFn: async ({ pageParam, signal }): Promise<S['AlertIncidents']> =>
      unwrap(
        await api.GET('/alert_incidents', {
          signal,
          params: {
            query: { active: false, limit: 20, ...(pageParam ? { before: pageParam } : {}) },
          },
        }),
      ),
    getNextPageParam: (last) => last.next_before ?? undefined,
    enabled: computed(() => projectId.value > 0),
  })
}

// Every server of the project, to choose from.
export function useAllServers(enabled: Ref<boolean>) {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['servers', projectId.value, 'all-pages']),
    queryFn: async ({ signal }): Promise<Server[]> => {
      const servers: Server[] = []
      for (let page = 1; ; page++) {
        const got = unwrap(
          await api.GET('/servers', { signal, params: { query: { page, per_page: 50 } } }),
        )
        servers.push(...got.servers)
        if (!got.servers.length || servers.length >= got.meta.pagination.total_entries)
          return servers
      }
    },
    enabled: computed(() => projectId.value > 0 && enabled.value),
  })
}

// How many servers a label matches now.
export function useMatchCount(selector: Ref<string>) {
  const { projectId } = useCurrentProject()
  return useQuery({
    queryKey: computed(() => ['servers', projectId.value, 'count', selector.value]),
    queryFn: async ({ signal }): Promise<number> =>
      unwrap(
        await api.GET('/servers', {
          signal,
          params: { query: { per_page: 1, label_selector: selector.value } },
        }),
      ).meta.pagination.total_entries,
    enabled: computed(() => projectId.value > 0 && !!selector.value),
    retry: false,
  })
}

function useChange<V, R>(mutationFn: (v: V) => Promise<R>) {
  const qc = useQueryClient()
  const { projectId } = useCurrentProject()
  return useMutation({
    mutationFn,
    // Also after a failure: the alert may have been changed or deleted by someone else.
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: ['alerts', projectId.value] }),
        qc.invalidateQueries({ queryKey: ['alert-incidents', projectId.value] }),
      ]),
  })
}

export function useCreateAlert() {
  return useChange(async (body: AlertInput) => unwrap(await api.POST('/alerts', { body })))
}

export function useUpdateAlert() {
  return useChange(async ({ id, body }: { id: number; body: AlertInput }) =>
    unwrap(await api.PUT('/alerts/{id}', { params: { path: { id } }, body })),
  )
}

export function useDeleteAlert() {
  return useChange(async (id: number): Promise<void> => {
    unwrap(await api.DELETE('/alerts/{id}', { params: { path: { id } } }))
  })
}
