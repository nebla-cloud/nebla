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

import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'

type S = components['schemas']
export type Webhook = S['Webhook']
export type WebhookInput = S['WebhookInput']
export type WebhookDelivery = S['WebhookDelivery']

// The API's limit for a project, and for the panel.
export const WEBHOOK_LIMIT = 10

// Whose webhooks: a project's, or the panel's when null. It never changes while a page is open.
export type Owner = number | null

const listKey = (owner: Owner) => ['webhooks', owner ?? 'admin']
const deliveriesKey = (owner: Owner, id: number) => ['webhook-deliveries', owner ?? 'admin', id]

// A retry can be hours away, so only something due now is worth asking about often.
function pollFor(ds: (WebhookDelivery | null)[]): number | false {
  const due = ds.flatMap((d) => (d?.next_attempt_at ? [Date.parse(d.next_attempt_at)] : []))
  if (!due.length) return false
  return Math.min(...due) - Date.now() < 10_000 ? 3000 : 30_000
}

export function useWebhooks(owner: Owner) {
  return useQuery({
    queryKey: listKey(owner),
    queryFn: async ({ signal }): Promise<Webhook[]> =>
      (owner === null
        ? unwrap(await api.GET('/admin/webhooks', { signal }))
        : unwrap(
            await api.GET('/projects/{id}/webhooks', { signal, params: { path: { id: owner } } }),
          )
      ).webhooks,
    refetchInterval: (q) => pollFor(q.state.data?.map((w) => w.last_delivery) ?? []),
  })
}

export function useDeliveries(owner: Owner, webhook_id: number) {
  return useInfiniteQuery({
    queryKey: deliveriesKey(owner, webhook_id),
    initialPageParam: null as number | null,
    queryFn: async ({ pageParam, signal }): Promise<S['WebhookDeliveries']> => {
      const query = pageParam ? { before: pageParam } : {}
      return owner === null
        ? unwrap(
            await api.GET('/admin/webhooks/{webhook_id}/deliveries', {
              signal,
              params: { path: { webhook_id }, query },
            }),
          )
        : unwrap(
            await api.GET('/projects/{id}/webhooks/{webhook_id}/deliveries', {
              signal,
              params: { path: { id: owner, webhook_id }, query },
            }),
          )
    },
    getNextPageParam: (last) => last.next_before ?? undefined,
    refetchInterval: (q) => pollFor(q.state.data?.pages.flatMap((p) => p.deliveries) ?? []),
  })
}

function useChange<V, R>(owner: Owner, mutationFn: (v: V) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn,
    // A signing secret must not stay in the cache.
    gcTime: 0,
    // Also after a failure: the webhook may have been changed or deleted by someone else.
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: listKey(owner) }),
        qc.invalidateQueries({ queryKey: ['webhook-deliveries', owner ?? 'admin'] }),
      ]),
  })
}

export function useCreateWebhook(owner: Owner) {
  return useChange(owner, async (body: WebhookInput) =>
    owner === null
      ? unwrap(await api.POST('/admin/webhooks', { body }))
      : unwrap(
          await api.POST('/projects/{id}/webhooks', { params: { path: { id: owner } }, body }),
        ),
  )
}

export function useUpdateWebhook(owner: Owner) {
  return useChange(owner, async ({ id: webhook_id, body }: { id: number; body: WebhookInput }) =>
    owner === null
      ? unwrap(
          await api.PUT('/admin/webhooks/{webhook_id}', { params: { path: { webhook_id } }, body }),
        )
      : unwrap(
          await api.PUT('/projects/{id}/webhooks/{webhook_id}', {
            params: { path: { id: owner, webhook_id } },
            body,
          }),
        ),
  )
}

export function usePauseWebhook(owner: Owner) {
  return useChange(owner, async ({ id: webhook_id, pause }: { id: number; pause: boolean }) => {
    if (owner === null) {
      const params = { path: { webhook_id } }
      return unwrap(
        pause
          ? await api.POST('/admin/webhooks/{webhook_id}/pause', { params })
          : await api.POST('/admin/webhooks/{webhook_id}/resume', { params }),
      )
    }
    const params = { path: { id: owner, webhook_id } }
    return unwrap(
      pause
        ? await api.POST('/projects/{id}/webhooks/{webhook_id}/pause', { params })
        : await api.POST('/projects/{id}/webhooks/{webhook_id}/resume', { params }),
    )
  })
}

export function useReplaceSecret(owner: Owner) {
  return useChange(
    owner,
    async (webhook_id: number): Promise<string> =>
      (owner === null
        ? unwrap(
            await api.POST('/admin/webhooks/{webhook_id}/secret', {
              params: { path: { webhook_id } },
            }),
          )
        : unwrap(
            await api.POST('/projects/{id}/webhooks/{webhook_id}/secret', {
              params: { path: { id: owner, webhook_id } },
            }),
          )
      ).secret,
  )
}

export function useTestWebhook(owner: Owner) {
  return useChange(owner, async (webhook_id: number) =>
    owner === null
      ? unwrap(
          await api.POST('/admin/webhooks/{webhook_id}/test', { params: { path: { webhook_id } } }),
        )
      : unwrap(
          await api.POST('/projects/{id}/webhooks/{webhook_id}/test', {
            params: { path: { id: owner, webhook_id } },
          }),
        ),
  )
}

export function useResendDelivery(owner: Owner, webhook_id: number) {
  return useChange(owner, async (delivery_id: number) =>
    owner === null
      ? unwrap(
          await api.POST('/admin/webhooks/{webhook_id}/deliveries/{delivery_id}/resend', {
            params: { path: { webhook_id, delivery_id } },
          }),
        )
      : unwrap(
          await api.POST('/projects/{id}/webhooks/{webhook_id}/deliveries/{delivery_id}/resend', {
            params: { path: { id: owner, webhook_id, delivery_id } },
          }),
        ),
  )
}

export function useDeleteWebhook(owner: Owner) {
  return useChange(owner, async (webhook_id: number): Promise<void> => {
    if (owner === null)
      unwrap(await api.DELETE('/admin/webhooks/{webhook_id}', { params: { path: { webhook_id } } }))
    else
      unwrap(
        await api.DELETE('/projects/{id}/webhooks/{webhook_id}', {
          params: { path: { id: owner, webhook_id } },
        }),
      )
  })
}
