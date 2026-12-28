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
import USwitch from '@nuxt/ui/components/Switch.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import Panel from '@/components/Panel.vue'
import { errorMessage } from '@/api/errors'
import { selectClass } from '@/lib/ui'
import { type AdminSettings, useAdminSettings, useSaveSettings } from './queries'

const toast = useToast()
const { data: settings, isPending, error: loadError } = useAdminSettings()
const save = useSaveSettings()

type ImportMode = AdminSettings['image_imports']
const modes = {
  off: { label: 'Off', description: "Members can't import images." },
  public: {
    label: 'Public addresses only',
    description: 'Members can import from public addresses only.',
  },
  any: {
    label: 'Any address',
    description:
      'Members can import from any address the panel can reach, including your private network.',
  },
}
const imports = computed<ImportMode>({
  get: () =>
    (save.isPending.value && save.variables.value?.image_imports) ||
    settings.value?.image_imports ||
    'public',
  set: (mode) => void changeImports(mode),
})

async function changeImports(mode: ImportMode) {
  try {
    await save.mutateAsync({
      self_signup: settings.value?.self_signup ?? false,
      image_imports: mode,
    })
    toast.add({ title: 'Image import settings saved', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}

const osListOnline = computed(() =>
  save.isPending.value && save.variables.value?.os_catalog_online !== undefined
    ? save.variables.value.os_catalog_online
    : (settings.value?.os_catalog_online ?? true),
)

async function changeOsList(online: boolean) {
  try {
    await save.mutateAsync({
      self_signup: settings.value?.self_signup ?? false,
      os_catalog_online: online,
    })
    toast.add({ title: 'OS list setting saved', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}

const retentions = [
  { value: '90', label: '90 days' },
  { value: '365', label: '1 year' },
  { value: '730', label: '2 years' },
  { value: '0', label: 'Forever' },
  { value: 'custom', label: 'Custom' },
]
const retention = ref('365')
const customDays = ref('')
const retentionError = ref<string>()
watch(
  () => settings.value?.audit_retention_days,
  (days = 365) => {
    const known = retentions.some((r) => r.value === String(days))
    retention.value = known ? String(days) : 'custom'
    customDays.value = known ? '' : String(days)
  },
  { immediate: true },
)
// null while the custom number isn't one the panel accepts; an empty box must not mean forever.
const retentionDays = computed(() => {
  if (retention.value !== 'custom') return Number(retention.value)
  const n = Number(customDays.value)
  return Number.isInteger(n) && n >= 30 && n <= 3650 ? n : null
})
const deletes = computed(() => {
  const now = settings.value?.audit_retention_days
  const next = retentionDays.value
  return !!next && now !== undefined && (now === 0 || next < now)
})

async function saveRetention() {
  retentionError.value = undefined
  if (retentionDays.value === null) {
    retentionError.value = 'Enter 30 to 3650 days.'
    return
  }
  try {
    await save.mutateAsync({
      self_signup: settings.value?.self_signup ?? false,
      audit_retention_days: retentionDays.value,
    })
    toast.add({ title: 'Audit log retention saved', color: 'success' })
  } catch (e) {
    retentionError.value = errorMessage(e)
  }
}
</script>

<template>
  <UAlert v-if="loadError" color="error" variant="subtle" :description="errorMessage(loadError)" />
  <p v-else-if="isPending" class="text-muted">Loading settings…</p>
  <div v-else class="flex flex-col gap-4">
    <Panel title="Image imports">
      <label for="image_imports" class="sr-only">Image imports</label>
      <select
        v-model="imports"
        id="image_imports"
        name="image_imports"
        :class="selectClass"
        :disabled="save.isPending.value"
        aria-describedby="image-import-policy"
      >
        <option v-for="(mode, value) in modes" :key="value" :value="value">
          {{ mode.label }}
        </option>
      </select>
      <p id="image-import-policy" class="mt-2 text-sm text-muted" aria-live="polite">
        {{ modes[imports].description }}
      </p>
    </Panel>
    <Panel title="OS images">
      <USwitch
        :model-value="osListOnline"
        :disabled="save.isPending.value"
        label="Get the OS list from nebla.dev"
        description="Nebla checks once a day for new systems. The request says nothing about your installation. When off, only the list built into this version is used."
        @update:model-value="changeOsList"
      />
    </Panel>
    <Panel title="Audit log">
      <form class="flex flex-col items-start gap-3" novalidate @submit.prevent="saveRetention">
        <UFormField
          label="Keep entries for"
          name="audit_retention_days"
          help="Older entries are deleted once a day."
          :error="retentionError"
        >
          <div class="flex flex-wrap items-center gap-2">
            <select
              v-model="retention"
              name="audit_retention"
              aria-label="Keep entries for"
              :class="selectClass"
              @change="retentionError = undefined"
            >
              <option v-for="r in retentions" :key="r.value" :value="r.value">
                {{ r.label }}
              </option>
            </select>
            <span v-if="retention === 'custom'" class="flex items-center gap-2">
              <UInput
                v-model="customDays"
                name="audit_retention_days"
                inputmode="numeric"
                aria-label="Days"
                class="w-24"
              />
              <span class="text-sm text-muted">days</span>
            </span>
          </div>
        </UFormField>
        <UAlert
          v-if="deletes"
          color="warning"
          variant="subtle"
          :description="`Entries older than ${retentionDays} days will be deleted for good.`"
        />
        <UButton
          type="submit"
          :disabled="
            save.isPending.value || retentionDays === (settings?.audit_retention_days ?? 365)
          "
          >Save retention</UButton
        >
      </form>
    </Panel>
  </div>
</template>
