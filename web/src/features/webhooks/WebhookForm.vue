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
import { computed, ref, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { ApiError, errorMessage } from '@/api/errors'
import { eventGroups } from '@/features/audit/describe'
import type { AuditTopic } from '@/features/audit/queries'
import { checkboxClass } from '@/lib/ui'
import { useCreateWebhook, useUpdateWebhook, type Owner, type Webhook } from './queries'

const props = defineProps<{ owner: Owner; webhook?: Webhook }>()
const emit = defineEmits<{ created: [secret: string] }>()
const open = defineModel<boolean>('open', { default: false })

const create = useCreateWebhook(props.owner)
const update = useUpdateWebhook(props.owner)
const pending = computed(() => create.isPending.value || update.isPending.value)
const groups = eventGroups.filter((g) => props.owner === null || !g.panel)

const name = ref('')
const url = ref('')
const everything = ref(true)
const topics = ref<AuditTopic[]>([])
const errors = ref<{ name?: string; url?: string; topics?: string }>({})
const formError = ref<string | null>(null)

watch(
  open,
  (v) => {
    if (!v) return
    name.value = props.webhook?.name ?? ''
    url.value = props.webhook?.url ?? ''
    topics.value = [...(props.webhook?.topics ?? [])]
    everything.value = !topics.value.length
    errors.value = {}
    formError.value = null
  },
  { immediate: true },
)

const chosen = (g: (typeof groups)[number]) =>
  g.topics.filter((t) => topics.value.includes(t)).length

function toggle(g: (typeof groups)[number], on: boolean) {
  const rest = topics.value.filter((t) => !g.topics.includes(t))
  topics.value = on ? [...rest, ...g.topics] : rest
}

const sentence = (s: string) => `${s.charAt(0).toUpperCase()}${s.slice(1)}`

// While it is being saved the window stays: closing it would lose the secret of a new webhook.
function setOpen(v: boolean) {
  if (!pending.value) open.value = v
}

async function submit() {
  if (pending.value) return
  formError.value = null
  const body = {
    name: name.value.trim(),
    url: url.value.trim(),
    topics: everything.value ? [] : topics.value,
  }
  const e: typeof errors.value = {}
  if (!body.name) e.name = 'Enter a name.'
  else if (body.name.length > 100) e.name = 'Use 100 characters or fewer.'
  if (!body.url) e.url = 'Enter a URL.'
  if (!everything.value && !topics.value.length) e.topics = 'Choose at least one.'
  errors.value = e
  if (Object.keys(e).length) return
  try {
    if (props.webhook) {
      await update.mutateAsync({ id: props.webhook.id, body })
      open.value = false
    } else {
      const { secret } = await create.mutateAsync(body)
      open.value = false
      emit('created', secret)
    }
  } catch (err) {
    if (err instanceof ApiError && err.code === 'webhook_url_invalid')
      errors.value = { url: sentence(err.message) }
    else formError.value = sentence(errorMessage(err))
  }
}
</script>

<template>
  <UModal
    :open="open"
    :title="webhook ? `Edit ${webhook.name}` : 'Add webhook'"
    :description="webhook ? undefined : 'Nebla sends each event to this address as it happens.'"
    @update:open="setOpen"
  >
    <template #body>
      <form id="webhook-form" class="flex flex-col gap-4" novalidate @submit.prevent="submit">
        <UAlert v-if="formError" color="error" variant="subtle" :description="formError" />
        <UFormField label="Name" name="name" :error="errors.name">
          <UInput v-model="name" name="name" autocomplete="off" class="w-full" />
        </UFormField>
        <UFormField
          label="URL"
          name="url"
          :help="
            owner === null
              ? 'Private addresses work too.'
              : 'Must start with https:// and be reachable from the internet.'
          "
          :error="errors.url"
        >
          <UInput
            v-model="url"
            name="url"
            type="url"
            autocomplete="off"
            placeholder="https://hooks.example.com/nebla"
            class="w-full"
          />
        </UFormField>
        <fieldset
          class="flex flex-col gap-2"
          :aria-describedby="errors.topics ? 'webhook-topics-error' : undefined"
        >
          <legend class="mb-2 text-sm font-medium text-default">Events</legend>
          <label class="flex items-center gap-2 text-sm text-default">
            <input
              v-model="everything"
              type="radio"
              name="events"
              :value="true"
              :class="checkboxClass"
            />
            Everything
          </label>
          <label class="flex items-center gap-2 text-sm text-default">
            <input
              v-model="everything"
              type="radio"
              name="events"
              :value="false"
              :class="checkboxClass"
            />
            Only these
          </label>
          <p v-if="errors.topics" id="webhook-topics-error" role="alert" class="text-sm text-error">
            {{ errors.topics }}
          </p>
          <div v-if="!everything" class="grid gap-2 pl-6 sm:grid-cols-2">
            <label
              v-for="g in groups"
              :key="g.key"
              class="flex items-center gap-2 text-sm text-default"
            >
              <input
                type="checkbox"
                name="topics"
                :value="g.key"
                :checked="chosen(g) === g.topics.length"
                :indeterminate="chosen(g) > 0 && chosen(g) < g.topics.length"
                :class="checkboxClass"
                :aria-describedby="g.key === 'alerts' ? 'webhook-alerts-note' : undefined"
                @change="toggle(g, ($event.target as HTMLInputElement).checked)"
              />
              {{ g.label }}
            </label>
          </div>
          <p v-if="!everything" id="webhook-alerts-note" class="pl-6 text-sm text-muted">
            Alerts covers alerts that trigger or recover, and changes to alerts.
          </p>
        </fieldset>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="setOpen(false)">
          Cancel
        </UButton>
        <UButton type="submit" form="webhook-form" :loading="pending">
          {{ webhook ? 'Save changes' : 'Add webhook' }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
