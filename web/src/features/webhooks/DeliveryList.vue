<!--
Copyright (C) 2026 The Nebla contributors

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
-->

<script setup lang="ts">
import { computed } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import { formatDateTime } from '@/lib/format'
import {
  useDeliveries,
  useResendDelivery,
  type Owner,
  type Webhook,
  type WebhookDelivery,
} from './queries'

const props = defineProps<{ owner: Owner; webhook: Webhook }>()

const toast = useToast()
const q = useDeliveries(props.owner, props.webhook.id)
const resend = useResendDelivery(props.owner, props.webhook.id)
const deliveries = computed(() => q.data.value?.pages.flatMap((p) => p.deliveries) ?? [])

const reasons: Record<NonNullable<WebhookDelivery['error']>, string> = {
  timeout: 'No reply within 10 seconds.',
  connection_failed: "Couldn't connect.",
  tls_failed: "The certificate isn't valid.",
  address_not_allowed: "The address isn't allowed, or its host can't be found.",
  redirect: "Answered with a redirect, which Nebla doesn't follow.",
  bad_status: 'Answered with an error.',
  secret_unreadable: "The signing secret can't be read. Replace it with a new one.",
}

function reason(d: WebhookDelivery): string | null {
  if (!d.error) return null
  return d.error === 'bad_status' && d.response_code
    ? `Answered with ${d.response_code}.`
    : reasons[d.error]
}

function result(d: WebhookDelivery): string {
  switch (d.status) {
    case 'delivered':
      return d.response_code ? `Delivered (${d.response_code})` : 'Delivered'
    case 'cancelled':
      return 'Not sent, because the webhook was paused'
    case 'failed':
      return d.attempts === 1 ? 'Failed' : `Failed after ${d.attempts} tries`
    default:
      return d.attempts && d.next_attempt_at
        ? `Waiting to retry at ${formatDateTime(d.next_attempt_at)}`
        : 'Sending'
  }
}

async function again(d: WebhookDelivery) {
  try {
    await resend.mutateAsync(d.id)
  } catch (e) {
    toast.add({ title: "Couldn't resend it", description: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <div class="flex flex-col items-start gap-2 px-4 py-3 text-sm">
    <p v-if="q.isPending.value" class="text-muted">Loading deliveries</p>
    <p v-else-if="!deliveries.length && !q.error.value" class="text-muted">
      Nothing sent yet. Send a test to check that it works.
    </p>
    <ul
      v-else-if="deliveries.length"
      :aria-label="`Deliveries of ${webhook.name}`"
      class="w-full divide-y divide-default"
    >
      <li
        v-for="d in deliveries"
        :key="d.id"
        data-delivery
        class="flex flex-col gap-x-4 gap-y-1 py-2.5 sm:flex-row sm:items-center"
      >
        <time class="shrink-0 text-muted sm:w-40" :datetime="d.created_at">{{
          formatDateTime(d.created_at)
        }}</time>
        <span class="min-w-0 wrap-anywhere font-mono text-xs text-highlighted sm:w-56">{{
          d.event
        }}</span>
        <span class="flex min-w-0 flex-1 flex-col">
          <span :class="d.status === 'failed' ? 'text-error' : 'text-default'">{{
            result(d)
          }}</span>
          <span v-if="reason(d)" class="text-muted">{{ reason(d) }}</span>
        </span>
        <UButton
          color="neutral"
          variant="ghost"
          size="sm"
          class="self-start sm:self-auto"
          :disabled="webhook.status === 'paused' || resend.isPending.value"
          :aria-label="`Resend ${d.event}`"
          @click="again(d)"
        >
          Resend
        </UButton>
      </li>
    </ul>
    <p v-if="q.error.value" role="alert" class="text-error">{{ errorMessage(q.error.value) }}</p>
    <UButton
      v-if="q.hasNextPage.value"
      label="Load more"
      variant="outline"
      size="sm"
      :loading="q.isFetchingNextPage.value"
      @click="q.fetchNextPage()"
    />
  </div>
</template>
