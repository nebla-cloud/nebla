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
import {
  type AdminSettings,
  type AdminSettingsInput,
  useAdminSettings,
  useSaveSettings,
} from './queries'

const toast = useToast()
const { data: settings, isPending, error: loadError } = useAdminSettings()
const save = useSaveSettings()

// The API wants self_signup on every save, so it goes along unchanged.
async function saveSettings(
  change: Omit<AdminSettingsInput, 'self_signup'>,
  saved: string,
  failed: (why: string) => void = (why) => void toast.add({ title: why, color: 'error' }),
) {
  try {
    await save.mutateAsync({ self_signup: settings.value?.self_signup ?? false, ...change })
    toast.add({ title: saved, color: 'success' })
  } catch (e) {
    failed(errorMessage(e))
  }
}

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
  set: (mode) => void saveSettings({ image_imports: mode }, 'Image import settings saved'),
})

const osListOnline = computed(() =>
  save.isPending.value && save.variables.value?.os_catalog_online !== undefined
    ? save.variables.value.os_catalog_online
    : (settings.value?.os_catalog_online ?? true),
)

function changeOsList(online: boolean) {
  return saveSettings({ os_catalog_online: online }, 'List setting saved')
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
  await saveSettings(
    { audit_retention_days: retentionDays.value },
    'Audit log retention saved',
    (why) => (retentionError.value = why),
  )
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
    <Panel title="OS images and apps">
      <USwitch
        :model-value="osListOnline"
        :disabled="save.isPending.value"
        label="Get the OS and app lists from nebla.dev"
        description="Nebla checks once a day for new systems and apps. The request says nothing about your installation. When off, only the lists built into this version are used, but Nebla still checks the distributions' sites daily for new images of installed systems."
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
