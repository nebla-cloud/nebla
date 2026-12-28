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
import { computed, nextTick, onBeforeUnmount, reactive, ref, shallowRef, useId, watch } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import URadioGroup from '@nuxt/ui/components/RadioGroup.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { useQueryClient } from '@tanstack/vue-query'
import { ApiError, errorMessage } from '@/api/errors'
import type { AdminLocation } from '@/api/types'
import {
  catalogKey,
  hasVersion,
  locationState,
  useCatalogAction,
  type CatalogData,
  type CatalogEntry,
} from './queries'
import { eolNote, versionLabel, type StoreSystem } from './store'

const props = defineProps<{ system: StoreSystem | undefined; locations: AdminLocation[] }>()
const emit = defineEmits<{ closeAutoFocus: [event: Event] }>()
const open = defineModel<boolean>('open', { default: false })

const qc = useQueryClient()
const toast = useToast()
const mutation = useCatalogAction()
const ids = useId()

// One per opening. A run that outlives its dialog keeps writing to its own, and reports by toast.
interface Session {
  version: string
  chosen: number[]
  // By entry and location: true once added, else why it wasn't.
  results: Record<string, true | string>
  busy: boolean
}
const session = shallowRef<Session>()
const form = ref<HTMLFormElement | null>(null)
watch(
  open,
  (isOpen) => {
    if (!isOpen) return
    session.value = reactive<Session>({
      version: props.system?.versions[0]?.key ?? '',
      chosen: props.locations.length === 1 ? [props.locations[0]!.id] : [],
      results: {},
      busy: false,
    })
  },
  { immediate: true },
)
onBeforeUnmount(() => (session.value = undefined))

const entry = computed(() => props.system?.versions.find((v) => v.key === session.value?.version))
const versions = computed(() => {
  const now = new Date()
  return (props.system?.versions ?? []).map((v) => ({
    value: v.key,
    label: versionLabel(v),
    note: eolNote(v.eol, now),
  }))
})

const resultKey = (key: string, locationId: number) => `${key}@${locationId}`

const rows = computed(() =>
  props.locations.map((l) => {
    const loc = entry.value?.locations.find((x) => x.location_id === l.id)
    const result = session.value?.results[resultKey(entry.value?.key ?? '', l.id)]
    const row = { id: l.id, name: l.name, added: false, disabled: true, note: '', error: '' }
    if (result === true) return { ...row, added: true, note: 'Added' }
    if (!loc) return { ...row, note: 'Not listed' }
    if (hasVersion(loc)) return { ...row, note: 'Already added' }
    if (!loc.available || loc.state === 'unavailable') {
      return { ...row, note: loc.reason ? `Unavailable: ${loc.reason}` : 'Unavailable' }
    }
    const note = loc.state === 'failed' ? 'The last build failed. Adding it tries again.' : ''
    return { ...row, disabled: false, note, error: result ?? '' }
  }),
)
const selected = computed(() =>
  rows.value.filter((r) => !r.disabled && session.value?.chosen.includes(r.id)),
)

// The reason and the error are read with the box they belong to.
function describedBy(r: { id: number; note: string; error: string }): string | undefined {
  const parts = [r.note && `${ids}-note-${r.id}`, r.error && `${ids}-error-${r.id}`]
  return parts.filter(Boolean).join(' ') || undefined
}

function choose(id: number, on: boolean) {
  const s = session.value!
  s.chosen = on ? [...s.chosen, id] : s.chosen.filter((c) => c !== id)
}

function hasNow(key: string, locationId: number): boolean {
  const loc = locationState(qc.getQueryData<CatalogData>(catalogKey), key, locationId)
  return !!loc && hasVersion(loc)
}

// Returns why it wasn't added, or true.
async function addTo(e: CatalogEntry, locationId: number): Promise<true | string> {
  try {
    await mutation.mutateAsync({ key: e.key, locationId, action: 'enable' })
  } catch (err) {
    // Someone else may have added it first; the settle refetch shows that.
    if (!(err instanceof ApiError && err.status === 409 && hasNow(e.key, locationId))) {
      return errorMessage(err)
    }
  }
  return true
}

async function add() {
  const s = session.value
  const e = entry.value
  const targets = selected.value.map((r) => ({ id: r.id, name: r.name }))
  if (!s || !e || s.busy || !targets.length) return
  s.busy = true
  const failed: { id: number; name: string; why: string }[] = []
  // One after another, so the results come in the order shown.
  for (const t of targets) {
    delete s.results[resultKey(e.key, t.id)]
    const result = await addTo(e, t.id)
    s.results[resultKey(e.key, t.id)] = result
    if (result !== true) failed.push({ id: t.id, name: t.name, why: result })
  }
  s.busy = false
  const shown = open.value && session.value === s
  if (!failed.length) {
    toast.add({
      title: `${e.description} added`,
      color: 'success',
      actions: [{ label: 'View installed', to: { name: 'admin-catalog' } }],
    })
    if (shown) open.value = false
  } else if (shown) {
    // The button that had focus was disabled while it worked.
    await nextTick()
    form.value
      ?.querySelector<HTMLElement>(`[data-location="${failed[0]!.id}"] [role="checkbox"]`)
      ?.focus()
  } else {
    for (const f of failed) {
      toast.add({
        title: `Couldn't add ${e.description} in ${f.name}`,
        description: f.why,
        color: 'error',
      })
    }
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="`Add ${system?.system ?? ''}`"
    description="Nebla builds it in the locations you pick."
    :content="{ onCloseAutoFocus: (e: Event) => emit('closeAutoFocus', e) }"
  >
    <template #body>
      <form
        v-if="session"
        id="add-system"
        ref="form"
        class="flex flex-col gap-5"
        @submit.prevent="add"
      >
        <URadioGroup
          v-model="session.version"
          legend="Version"
          :items="versions"
          :disabled="session.busy"
        >
          <!-- The note sits inside the label, so it is part of the radio's name. -->
          <template #label="{ item }">
            {{ item.label }}
            <span v-if="item.note" class="block font-normal text-muted">{{ item.note }}</span>
          </template>
        </URadioGroup>
        <fieldset class="flex min-w-0 flex-col gap-2">
          <legend class="mb-2 text-sm font-medium text-highlighted">Locations</legend>
          <div v-for="r in rows" :key="r.id" :data-location="r.id" class="flex flex-col gap-0.5">
            <UCheckbox
              :model-value="r.added || (!r.disabled && session.chosen.includes(r.id))"
              :label="r.name"
              :disabled="r.disabled || session.busy"
              :aria-describedby="describedBy(r)"
              @update:model-value="choose(r.id, $event === true)"
            >
              <!-- A slot, so the box can point at the reason by id. -->
              <template v-if="r.note" #description>
                <span :id="`${ids}-note-${r.id}`" class="break-words">{{ r.note }}</span>
              </template>
            </UCheckbox>
            <p
              v-if="r.error"
              :id="`${ids}-error-${r.id}`"
              role="alert"
              class="ps-6 text-sm break-words text-error"
            >
              {{ r.error }}
            </p>
          </div>
        </fieldset>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" @click="open = false">Cancel</UButton>
        <UButton
          type="submit"
          form="add-system"
          :loading="session?.busy"
          :disabled="!selected.length"
        >
          Add
        </UButton>
      </div>
    </template>
  </UModal>
</template>
