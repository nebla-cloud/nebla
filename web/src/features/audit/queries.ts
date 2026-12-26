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
import { useInfiniteQuery } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'

export type AuditEntry = components['schemas']['AuditEntry']
export type AuditEvent = components['schemas']['AuditEvent']
export type AuditTopic = components['schemas']['AuditTopic']
type Log = components['schemas']['AuditLog']

export interface AuditFilter {
  events?: AuditEvent[]
  actorKind?: 'user' | 'token' | 'system'
  actorId?: number
  // null is all time.
  days: number | null
}

function toQuery(f: AuditFilter) {
  return {
    ...(f.events ? { event: f.events } : {}),
    ...(f.actorKind ? { actor_kind: f.actorKind } : {}),
    ...(f.actorId ? { actor_id: f.actorId } : {}),
    ...(f.days ? { since: new Date(Date.now() - f.days * 86_400_000).toISOString() } : {}),
  }
}

// projectId is null for the whole panel's log.
export function useAuditLog(projectId: Ref<number | null>, filter: Ref<AuditFilter>) {
  return useInfiniteQuery({
    queryKey: computed(() => ['audit-log', projectId.value ?? 'admin', filter.value]),
    initialPageParam: null as number | null,
    queryFn: async ({ pageParam, signal }): Promise<Log> => {
      const query = { ...toQuery(filter.value), ...(pageParam ? { before: pageParam } : {}) }
      const id = projectId.value
      return id === null
        ? unwrap(await api.GET('/admin/audit_log', { signal, params: { query } }))
        : unwrap(
            await api.GET('/projects/{id}/audit_log', { signal, params: { path: { id }, query } }),
          )
    },
    getNextPageParam: (last) => last.next_before ?? undefined,
    enabled: computed(() => projectId.value !== 0),
  })
}

export function exportUrl(projectId: number | null, f: AuditFilter, format: 'csv' | 'jsonl') {
  const q = new URLSearchParams({ format })
  for (const [k, v] of Object.entries(toQuery(f)))
    for (const x of Array.isArray(v) ? v : [v]) q.append(k, String(x))
  return `/v1${projectId === null ? '/admin' : `/projects/${projectId}`}/audit_log/export?${q}`
}
