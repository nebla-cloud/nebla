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
import { useAllUsers } from '@/features/admin/users/queries'
import { useMembers } from '@/features/members/queries'
import { useCurrentProject } from '@/lib/project'

type S = components['schemas']
export type Alert = S['Alert']
export type AlertInput = S['AlertInput']
export type AlertMetric = S['AlertMetric']
export type AlertIncident = S['AlertIncident']

// The API's limit for a project.
export const ALERT_LIMIT = 20

// The most the API returns at once.
export const ACTIVE_LIMIT = 100

const REFRESH_MS = 30_000

// Whose alerts: the panel's own, or those of the project that is open.
function useOwner(panel: boolean) {
  const { projectId } = useCurrentProject()
  return {
    owner: computed(() => (panel ? 'admin' : projectId.value)),
    known: computed(() => panel || projectId.value > 0),
  }
}

// unreachable names the locations whose nodes and storage can't be checked now.
export function useAlerts(panel = false) {
  const { owner, known } = useOwner(panel)
  return useQuery({
    queryKey: computed(() => ['alerts', owner.value]),
    queryFn: async ({ signal }): Promise<S['AdminAlerts']> =>
      panel
        ? unwrap(await api.GET('/admin/alerts', { signal }))
        : { ...unwrap(await api.GET('/alerts', { signal })), unreachable: [] },
    enabled: known,
    refetchInterval: REFRESH_MS,
  })
}

// What is over its limit now, for the whole project or one server.
export function useActiveIncidents(panel = false, serverId?: Ref<number>) {
  const { owner, known } = useOwner(panel)
  return useQuery({
    queryKey: computed(() => ['alert-incidents', owner.value, 'active', serverId?.value ?? 0]),
    queryFn: async ({ signal }): Promise<AlertIncident[]> => {
      const query = { active: true, limit: ACTIVE_LIMIT }
      if (panel)
        return unwrap(await api.GET('/admin/alert_incidents', { signal, params: { query } }))
          .incidents
      return unwrap(
        await api.GET('/alert_incidents', {
          signal,
          params: { query: serverId ? { ...query, server_id: serverId.value } : query },
        }),
      ).incidents
    },
    enabled: computed(() => known.value && (serverId?.value ?? 1) > 0),
    refetchInterval: REFRESH_MS,
  })
}

export function usePastIncidents(panel = false) {
  const { owner, known } = useOwner(panel)
  return useInfiniteQuery({
    queryKey: computed(() => ['alert-incidents', owner.value, 'past']),
    initialPageParam: null as number | null,
    queryFn: async ({ pageParam, signal }): Promise<S['AlertIncidents']> => {
      const query = { active: false, limit: 20, ...(pageParam ? { before: pageParam } : {}) }
      return unwrap(
        await (panel
          ? api.GET('/admin/alert_incidents', { signal, params: { query } })
          : api.GET('/alert_incidents', { signal, params: { query } })),
      )
    },
    getNextPageParam: (last) => last.next_before ?? undefined,
    enabled: known,
  })
}

// Every server of the project, to choose from.
function useAllServers(enabled: Ref<boolean>) {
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

export type Person = { id: number; name: string; email: string }

// Who an alert can email. A panel admin can open a project without being a member of it.
export function usePeople(panel: boolean) {
  const { projectId } = useCurrentProject()
  if (panel) {
    const { data, isPending, error } = useAllUsers()
    const people = computed(() => data.value?.filter((u) => u.is_admin) as Person[] | undefined)
    return { people, isPending, error }
  }
  const { data, isPending, error } = useMembers(projectId)
  const people = computed((): Person[] | undefined =>
    data.value?.map(({ user_id: id, name, email }) => ({ id, name, email })),
  )
  return { people, isPending, error }
}

export type Choices = { targets: { key: string; name: string }[]; unreachable: string[] }

// What an alert can be set to watch.
export function useChoices(panel: boolean, enabled: Ref<boolean>) {
  if (!panel) {
    const { data, isPending, error } = useAllServers(enabled)
    const choices = computed(
      (): Choices | undefined =>
        data.value && {
          targets: data.value.map((s) => ({ key: `server:${s.id}`, name: s.name })),
          unreachable: [],
        },
    )
    return { choices, isPending, error }
  }
  const { data, isPending, error } = useQuery({
    queryKey: ['alert-targets'],
    queryFn: async ({ signal }) => unwrap(await api.GET('/admin/alert_targets', { signal })),
    enabled,
  })
  const choices = computed(
    (): Choices | undefined =>
      data.value && {
        targets: data.value.targets.map((t) => ({
          key: t.target,
          name: `${t.name} (${t.location})`,
        })),
        unreachable: data.value.unreachable,
      },
  )
  return { choices, isPending, error }
}

function useChange<V, R>(panel: boolean, mutationFn: (v: V) => Promise<R>) {
  const qc = useQueryClient()
  const { owner } = useOwner(panel)
  return useMutation({
    mutationFn,
    // Also after a failure: the alert may have been changed or deleted by someone else.
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: ['alerts', owner.value] }),
        qc.invalidateQueries({ queryKey: ['alert-incidents', owner.value] }),
      ]),
  })
}

export function useCreateAlert(panel = false) {
  return useChange(panel, async (body: AlertInput) =>
    unwrap(await (panel ? api.POST('/admin/alerts', { body }) : api.POST('/alerts', { body }))),
  )
}

export function useUpdateAlert(panel = false) {
  return useChange(panel, async ({ id, body }: { id: number; body: AlertInput }) => {
    const params = { path: { id } }
    return unwrap(
      await (panel
        ? api.PUT('/admin/alerts/{id}', { params, body })
        : api.PUT('/alerts/{id}', { params, body })),
    )
  })
}

// Pauses or resumes an alert as it is now, so that an edit someone else just made is kept.
export function useEnableAlert(panel = false) {
  const update = useUpdateAlert(panel)
  return async (id: number, enabled: boolean) => {
    const params = { path: { id } }
    const a = unwrap(
      await (panel
        ? api.GET('/admin/alerts/{id}', { params })
        : api.GET('/alerts/{id}', { params })),
    )
    const { name, metric, limit, for_minutes, scope, selector, targets, remind } = a
    const recipients = a.recipients.map((r) => r.id)
    const body = {
      ...{ name, metric, limit, for_minutes, scope, selector, targets, remind },
      recipients,
      enabled,
    }
    return update.mutateAsync({ id, body })
  }
}

export function useDeleteAlert(panel = false) {
  return useChange(panel, async (id: number): Promise<void> => {
    const params = { path: { id } }
    unwrap(
      await (panel
        ? api.DELETE('/admin/alerts/{id}', { params })
        : api.DELETE('/alerts/{id}', { params })),
    )
  })
}
