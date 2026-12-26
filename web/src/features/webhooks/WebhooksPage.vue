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
import { computed, ref } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import PageHeader from '@/components/PageHeader.vue'
import { topicNames } from '@/features/audit/describe'
import { formatDateTime } from '@/lib/format'
import DeliveryList from './DeliveryList.vue'
import SecretModal from './SecretModal.vue'
import WebhookForm from './WebhookForm.vue'
import {
  useDeleteWebhook,
  usePauseWebhook,
  useReplaceSecret,
  useTestWebhook,
  useWebhooks,
  WEBHOOK_LIMIT,
  type Owner,
  type Webhook,
} from './queries'

// null is the panel. The owner never changes while the page is open.
const props = defineProps<{ projectId: Owner }>()
const owner = props.projectId

const toast = useToast()
const { data: webhooks, isPending, error } = useWebhooks(owner)
const pause = usePauseWebhook(owner)
const test = useTestWebhook(owner)
const replace = useReplaceSecret(owner)
const remove = useDeleteWebhook(owner)

const full = computed(() => (webhooks.value?.length ?? 0) >= WEBHOOK_LIMIT)
const formOpen = ref(false)
const target = ref<Webhook>()
const secret = ref<string | null>(null)
const replacing = ref(false)
const deleting = ref(false)
const shown = ref<number | null>(null)

// The rest of the address often holds a secret, so it only shows in the form.
function host(url: string): string {
  return URL.canParse(url) ? new URL(url).host : url
}

function status(w: Webhook): { label: string; dot: string; text: string } {
  if (w.needs_secret)
    return { label: 'Needs a new secret', dot: 'bg-(--nb-err)', text: 'text-error' }
  if (w.status === 'active') return { label: 'Active', dot: 'bg-(--nb-run)', text: 'text-default' }
  return w.paused_reason === 'failing'
    ? { label: 'Paused after 3 days of failures', dot: 'bg-(--nb-err)', text: 'text-error' }
    : { label: 'Paused', dot: 'bg-(--nb-off)', text: 'text-default' }
}

const results = {
  pending: 'waiting',
  delivered: 'delivered',
  failed: 'failed',
  cancelled: 'not sent',
}

async function attempt(what: string, run: () => Promise<unknown>): Promise<boolean> {
  try {
    await run()
    return true
  } catch (e) {
    toast.add({ title: what, description: errorMessage(e), color: 'error' })
    return false
  }
}

function openForm(w?: Webhook) {
  target.value = w
  formOpen.value = true
}

async function setPaused(w: Webhook, on: boolean) {
  const ok = await attempt(`Couldn't ${on ? 'pause' : 'resume'} ${w.name}`, () =>
    pause.mutateAsync({ id: w.id, pause: on }),
  )
  if (ok) toast.add({ title: `${on ? 'Paused' : 'Resumed'} ${w.name}`, color: 'success' })
}

async function sendTest(w: Webhook) {
  if (await attempt(`Couldn't test ${w.name}`, () => test.mutateAsync(w.id))) shown.value = w.id
}

async function confirmReplace() {
  const w = target.value
  if (!w) return
  await attempt(`Couldn't replace the secret of ${w.name}`, async () => {
    secret.value = await replace.mutateAsync(w.id)
  })
  replacing.value = false
}

async function confirmDelete() {
  const w = target.value
  if (!w) return
  if (await attempt(`Couldn't delete ${w.name}`, () => remove.mutateAsync(w.id)))
    toast.add({ title: `Deleted ${w.name}`, color: 'success' })
  deleting.value = false
}

function menu(w: Webhook) {
  const paused = w.status === 'paused'
  return [
    [
      { label: 'Edit', icon: 'i-lucide-pencil', onSelect: () => openForm(w) },
      {
        label: 'Send test',
        icon: 'i-lucide-send',
        disabled: paused,
        onSelect: () => void sendTest(w),
      },
      {
        label: paused ? 'Resume' : 'Pause',
        icon: paused ? 'i-lucide-play' : 'i-lucide-pause',
        onSelect: () => void setPaused(w, !paused),
      },
      {
        label: 'New secret',
        icon: 'i-lucide-key-round',
        onSelect: () => {
          target.value = w
          replacing.value = true
        },
      },
    ],
    [
      {
        label: 'Delete',
        icon: 'i-lucide-trash-2',
        color: 'error' as const,
        onSelect: () => {
          target.value = w
          deleting.value = true
        },
      },
    ],
  ]
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <PageHeader
      title="Webhooks"
      :description="
        owner === null
          ? 'Send what happens on the whole panel to your own tools.'
          : 'Send what happens in this project to your own tools. Only owners can see this.'
      "
    >
      <template v-if="webhooks?.length" #actions>
        <p v-if="full" id="webhooks-full" class="text-sm text-muted">
          There can be at most {{ WEBHOOK_LIMIT }} webhooks.
        </p>
        <UButton
          icon="i-lucide-plus"
          :disabled="full"
          :aria-describedby="full ? 'webhooks-full' : undefined"
          @click="openForm()"
          >Add webhook</UButton
        >
      </template>
    </PageHeader>

    <p v-if="isPending" class="text-muted">Loading webhooks</p>
    <UAlert
      v-else-if="error && !webhooks"
      role="alert"
      color="error"
      variant="subtle"
      :description="errorMessage(error)"
    />
    <EmptyState
      v-else-if="!webhooks?.length"
      title="No webhooks yet"
      :body="
        owner === null
          ? 'A webhook sends each event on the panel to an address of yours, signed so you can check it.'
          : 'A webhook sends each event in this project to an address of yours, signed so you can check it.'
      "
    >
      <UButton icon="i-lucide-plus" @click="openForm()">Add webhook</UButton>
    </EmptyState>
    <ListGroup v-else label="Webhooks">
      <li v-for="w in webhooks" :key="w.id">
        <div class="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-center">
          <div class="flex min-w-0 flex-1 flex-col gap-0.5 text-sm">
            <span class="font-semibold wrap-anywhere text-highlighted">{{ w.name }}</span>
            <span class="wrap-anywhere text-muted">{{ host(w.url) }}</span>
            <span class="wrap-anywhere text-muted">Events: {{ topicNames(w.topics) }}</span>
          </div>
          <div class="flex min-w-0 flex-col gap-0.5 text-sm sm:w-64">
            <span data-status class="flex items-center gap-2" :class="status(w).text">
              <span
                class="inline-block size-2 shrink-0 rounded-full"
                :class="status(w).dot"
                aria-hidden="true"
              />{{ status(w).label }}
            </span>
            <span class="text-muted">
              <template v-if="w.last_delivery">
                Last delivery {{ results[w.last_delivery.status] }},
                {{ formatDateTime(w.last_delivery.last_attempt_at ?? w.last_delivery.created_at) }}
              </template>
              <template v-else>Nothing sent yet</template>
            </span>
          </div>
          <div class="flex shrink-0 items-center gap-2">
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              :trailing-icon="shown === w.id ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
              :aria-label="`Deliveries of ${w.name}`"
              :aria-expanded="shown === w.id"
              @click="shown = shown === w.id ? null : w.id"
            >
              Deliveries
            </UButton>
            <UDropdownMenu :items="menu(w)" :content="{ align: 'end' }">
              <UButton
                color="neutral"
                variant="ghost"
                size="sm"
                icon="i-lucide-ellipsis"
                :aria-label="`More actions for ${w.name}`"
              />
            </UDropdownMenu>
          </div>
        </div>
        <DeliveryList
          v-if="shown === w.id"
          :owner="owner"
          :webhook="w"
          class="border-t border-default bg-(--nb-soft)"
        />
      </li>
    </ListGroup>

    <WebhookForm
      v-model:open="formOpen"
      :owner="owner"
      :webhook="target"
      @created="secret = $event"
    />
    <SecretModal v-model="secret" />
    <ConfirmDialog
      v-model:open="replacing"
      :title="`Replace the secret of ${target?.name ?? 'webhook'}?`"
      body="The old secret stops working at once, so your tool has to use the new one before it can check messages again."
      confirm-label="Replace secret"
      danger
      :loading="replace.isPending.value"
      @confirm="confirmReplace"
    />
    <ConfirmDialog
      v-model:open="deleting"
      :title="`Delete ${target?.name ?? 'webhook'}?`"
      body="Nebla stops sending to it at once, and its list of deliveries is deleted too."
      confirm-label="Delete webhook"
      danger
      :loading="remove.isPending.value"
      @confirm="confirmDelete"
    />
  </div>
</template>
