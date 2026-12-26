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
import { refDebounced } from '@vueuse/core'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import ChoiceCard from '@/components/ChoiceCard.vue'
import { useSession } from '@/lib/session'
import { checkboxClass, selectFullClass } from '@/lib/ui'
import {
  count,
  durations,
  kindOf,
  maxLimit,
  metric,
  panelMetrics,
  panelPresets,
  presets as serverPresets,
  reminders,
  serverMetrics,
} from './metrics'
import {
  useChoices,
  useCreateAlert,
  useMatchCount,
  usePeople,
  useUpdateAlert,
  type Alert,
  type AlertInput,
} from './queries'

const props = defineProps<{ alert?: Alert; panel?: boolean }>()
const open = defineModel<boolean>('open', { default: false })

const CUSTOM = 'custom'

const toast = useToast()
const { me, manifest } = useSession()
const members = usePeople(props.panel)
const create = useCreateAlert(props.panel)
const update = useUpdateAlert(props.panel)
const pending = computed(() => create.isPending.value || update.isPending.value)

const presets = props.panel ? panelPresets : serverPresets
const metrics = props.panel ? panelMetrics : serverMetrics
const scopes = [
  { value: 'all', label: 'All, and any added later' },
  ...(props.panel ? [] : [{ value: 'label', label: 'With a label' }]),
  { value: 'chosen', label: 'Choose' },
]

const preset = ref(CUSTOM)
const name = ref('')
const kind = ref<AlertInput['metric']>(metrics[0]!)
const limit = ref('')
const minutes = ref(10)
const scope = ref<AlertInput['scope']>('all')
const selector = ref('')
const targets = ref<string[]>([])
const remind = ref<AlertInput['remind']>('never')
const recipients = ref<number[]>([])
const errors = ref<{ name?: string; limit?: string; targets?: string }>({})
const formError = ref<string | null>(null)

watch(
  open,
  (v) => {
    if (!v) return
    const a = props.alert
    preset.value = a ? CUSTOM : presets[0]!.name
    if (a) {
      name.value = a.name
      kind.value = a.metric
      limit.value = String(a.limit)
      minutes.value = a.for_minutes
    } else applyPreset()
    scope.value = a?.scope ?? 'all'
    selector.value = a?.selector ?? ''
    targets.value = [...(a?.targets ?? [])]
    remind.value = a?.remind ?? 'never'
    recipients.value = a ? a.recipients.map((r) => r.id) : me.value ? [me.value.id] : []
    errors.value = {}
    formError.value = null
  },
  { immediate: true },
)

function applyPreset() {
  const p = presets.find((x) => x.name === preset.value)
  name.value = p?.name ?? ''
  kind.value = p?.metric ?? metrics[0]!
  limit.value = p ? String(p.limit) : ''
  minutes.value = p?.for_minutes ?? 10
  errors.value = {}
}

// Whoever an alert already emails is
// known from the alert, so they stay on it even when the others can't be read.
const people = computed(() => {
  const known = new Map((props.alert?.recipients ?? []).map((r) => [r.id, r]))
  for (const p of members.people.value ?? []) known.set(p.id, p)
  return recipients.value.flatMap((id) => known.get(id) ?? [])
})
const ready = computed(() => !!props.alert || !!members.people.value)
const others = computed(() =>
  (members.people.value ?? []).filter((p) => !recipients.value.includes(p.id)),
)

function addPerson(e: Event) {
  const select = e.target as HTMLSelectElement
  const id = Number(select.value)
  select.value = ''
  if (id) recipients.value = [...recipients.value, id]
}

const target = computed(() => kindOf(kind.value))
const watched = computed(
  () => ({ server: 'Servers', node: 'Nodes', storage: 'Storage' })[target.value],
)
const offered = useChoices(
  props.panel,
  computed(() => open.value && scope.value === 'chosen'),
)
// The metric may have changed from nodes to storage, or back, after some were chosen.
const fits = (key: string) => key.startsWith(`${target.value}:`)
const chosen = computed(() => targets.value.filter(fits))
const choices = computed(() => {
  const known = (offered.choices.value?.targets ?? []).filter((c) => fits(c.key))
  const gone = chosen.value
    .filter((key) => !known.some((c) => c.key === key))
    .map((key) => ({
      key,
      name: props.panel
        ? `${key.slice(key.indexOf('/') + 1)} (not found)`
        : `Server ${key.replace(/^server:/, '')} (deleted)`,
    }))
  return [...known, ...gone]
})

const typed = refDebounced(selector, 250)
const matching = computed(() => (scope.value === 'label' ? typed.value.trim() : ''))
const matches = useMatchCount(matching)

function setOpen(v: boolean) {
  if (!pending.value) open.value = v
}

const sentence = (s: string) => `${s.charAt(0).toUpperCase()}${s.slice(1)}`

function check(): boolean {
  const e: typeof errors.value = {}
  const most = maxLimit(kind.value)
  const n = Number(limit.value)
  if (!name.value.trim()) e.name = 'Enter a name.'
  else if (name.value.trim().length > 100) e.name = 'Use 100 characters or fewer.'
  if (!Number.isInteger(n) || n < 1 || n > most) e.limit = `Enter a whole number from 1 to ${most}.`
  if (scope.value === 'label' && !selector.value.trim())
    e.targets = 'Enter a label, such as env=prod.'
  if (scope.value === 'chosen' && !chosen.value.length)
    e.targets = `Choose at least one ${target.value}.`
  errors.value = e
  return !Object.keys(e).length
}

async function submit() {
  if (pending.value || !ready.value) return
  formError.value = null
  if (!check()) return
  const body: AlertInput = {
    name: name.value.trim(),
    metric: kind.value,
    limit: Number(limit.value),
    for_minutes: metric(kind.value).lasts ? minutes.value : 0,
    scope: scope.value,
    remind: remind.value,
    recipients: people.value.map((p) => p.id),
    enabled: props.alert?.enabled ?? true,
    ...(scope.value === 'label' ? { selector: selector.value.trim() } : {}),
    ...(scope.value === 'chosen' ? { targets: chosen.value } : {}),
  }
  try {
    if (props.alert) await update.mutateAsync({ id: props.alert.id, body })
    else await create.mutateAsync(body)
    open.value = false
    toast.add({ title: `${props.alert ? 'Saved' : 'Added'} ${body.name}`, color: 'success' })
  } catch (e) {
    formError.value = sentence(errorMessage(e))
  }
}
</script>

<template>
  <UModal :open="open" :title="alert ? `Edit ${alert.name}` : 'Add alert'" @update:open="setOpen">
    <template #body>
      <form id="alert-form" class="flex flex-col gap-4" novalidate @submit.prevent="submit">
        <UAlert
          v-if="formError"
          role="alert"
          color="error"
          variant="subtle"
          :description="formError"
        />
        <fieldset v-if="!alert">
          <legend class="mb-2 text-sm font-medium text-default">Start from</legend>
          <div class="grid gap-2 sm:grid-cols-2">
            <ChoiceCard
              v-for="p in presets"
              :key="p.name"
              v-model="preset"
              type="radio"
              name="preset"
              :value="p.name"
              @change="applyPreset"
            >
              {{ p.name }}
            </ChoiceCard>
            <ChoiceCard
              v-model="preset"
              type="radio"
              name="preset"
              :value="CUSTOM"
              @change="applyPreset"
            >
              Custom
            </ChoiceCard>
          </div>
        </fieldset>
        <UFormField label="Name" name="name" :error="errors.name">
          <UInput v-model="name" name="name" autocomplete="off" class="w-full" />
        </UFormField>
        <UFormField label="Watch" name="metric" :help="metric(kind).note">
          <select v-model="kind" name="metric" aria-label="Watch" :class="selectFullClass">
            <option v-for="m in metrics" :key="m" :value="m">{{ metric(m).label }}</option>
          </select>
        </UFormField>
        <div class="grid gap-4 sm:grid-cols-2">
          <UFormField :label="`Above (${metric(kind).unit})`" name="limit" :error="errors.limit">
            <UInput
              v-model="limit"
              name="limit"
              inputmode="numeric"
              autocomplete="off"
              class="w-full"
            />
          </UFormField>
          <UFormField v-if="metric(kind).lasts" label="For at least" name="for_minutes">
            <select
              v-model="minutes"
              name="for_minutes"
              aria-label="For at least"
              :class="selectFullClass"
            >
              <option v-for="d in durations" :key="d.minutes" :value="d.minutes">
                {{ d.label }}
              </option>
            </select>
          </UFormField>
        </div>

        <fieldset
          class="flex flex-col gap-2"
          :aria-describedby="errors.targets ? 'alert-targets-error' : undefined"
        >
          <legend class="mb-2 text-sm font-medium text-default">{{ watched }}</legend>
          <label
            v-for="s in scopes"
            :key="s.value"
            class="flex items-center gap-2 text-sm text-default"
          >
            <input
              v-model="scope"
              type="radio"
              name="scope"
              :value="s.value"
              :class="checkboxClass"
            />
            {{ s.label }}
          </label>
          <div v-if="scope === 'label'" class="flex flex-col gap-1.5 pl-6">
            <UInput
              v-model="selector"
              name="selector"
              aria-label="Label"
              placeholder="env=prod"
              autocomplete="off"
              class="w-full font-mono"
            />
            <p v-if="matching" aria-live="polite" class="text-sm text-muted">
              <span v-if="matches.error.value" class="text-error">{{
                sentence(errorMessage(matches.error.value))
              }}</span>
              <template v-else-if="matches.data.value === undefined">Checking</template>
              <span v-else-if="!matches.data.value" class="text-warning">No servers match</span>
              <template v-else>Matches {{ count(matches.data.value, 'server') }} now</template>
            </p>
          </div>
          <div v-if="scope === 'chosen'" class="flex max-h-48 flex-col gap-2 overflow-y-auto pl-6">
            <p v-if="offered.isPending.value" class="text-sm text-muted">Loading</p>
            <p v-else-if="offered.error.value" class="text-sm text-error">
              {{ errorMessage(offered.error.value) }}
            </p>
            <template v-else>
              <p v-if="offered.choices.value?.unreachable.length" class="text-sm text-warning">
                Can't reach {{ offered.choices.value.unreachable.join(', ') }} now, so some may be
                missing.
              </p>
              <p v-if="!choices.length" class="text-sm text-muted">
                {{ panel ? 'Nothing found.' : 'This project has no servers yet.' }}
              </p>
              <label
                v-for="c in choices"
                :key="c.key"
                class="flex items-center gap-2 text-sm wrap-anywhere text-default"
              >
                <input
                  v-model="targets"
                  type="checkbox"
                  name="targets"
                  :value="c.key"
                  :class="checkboxClass"
                />
                {{ c.name }}
              </label>
            </template>
          </div>
          <p v-if="errors.targets" id="alert-targets-error" role="alert" class="text-sm text-error">
            {{ errors.targets }}
          </p>
        </fieldset>

        <div class="flex flex-col gap-2">
          <h3 id="alert-people" class="text-sm font-medium text-default">Email</h3>
          <p v-if="members.isPending.value" class="text-sm text-muted">Loading people</p>
          <p
            v-else-if="members.error.value && !members.people.value"
            role="alert"
            class="text-sm text-error"
          >
            {{ errorMessage(members.error.value) }}
          </p>
          <template v-if="ready">
            <ul v-if="people.length" aria-labelledby="alert-people" class="flex flex-col gap-1.5">
              <li
                v-for="p in people"
                :key="p.id"
                class="flex items-center justify-between gap-2 text-sm"
              >
                <span class="flex min-w-0 flex-col">
                  <span class="wrap-anywhere text-highlighted">{{ p.name || p.email }}</span>
                  <span v-if="p.name" class="wrap-anywhere text-muted">{{ p.email }}</span>
                </span>
                <UButton
                  color="neutral"
                  variant="ghost"
                  size="sm"
                  icon="i-lucide-x"
                  :aria-label="`Remove ${p.name || p.email}`"
                  @click="recipients = recipients.filter((id) => id !== p.id)"
                />
              </li>
            </ul>
            <p v-else class="text-sm text-muted">
              It only shows here and won't be emailed to anyone.
            </p>
            <select
              v-if="others.length"
              name="person"
              aria-label="Add a person"
              :class="selectFullClass"
              @change="addPerson"
            >
              <option value="">Add a person</option>
              <option v-for="p in others" :key="p.id" :value="p.id">
                {{ p.name ? `${p.name} (${p.email})` : p.email }}
              </option>
            </select>
            <p
              v-if="people.length && !manifest?.password_reset_enabled"
              class="text-sm text-warning"
            >
              Email isn't set up on this panel yet, so alerts only show here until
              {{ panel ? 'you set it up in Settings' : 'an admin sets it up' }}.
            </p>
          </template>
        </div>
        <UFormField
          v-if="people.length"
          label="Remind while it lasts"
          name="remind"
          help="There is always an email when it triggers and when it recovers."
        >
          <select
            v-model="remind"
            name="remind"
            aria-label="Remind while it lasts"
            :class="selectFullClass"
          >
            <option v-for="r in reminders" :key="r.value" :value="r.value">{{ r.label }}</option>
          </select>
        </UFormField>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="setOpen(false)">
          Cancel
        </UButton>
        <UButton type="submit" form="alert-form" :loading="pending" :disabled="!ready">
          {{ alert ? 'Save changes' : 'Add alert' }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
