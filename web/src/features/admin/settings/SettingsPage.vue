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
import UAlert from '@nuxt/ui/components/Alert.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import PageHeader from '@/components/PageHeader.vue'
import Panel from '@/components/Panel.vue'
import { errorMessage } from '@/api/errors'
import { selectClass } from '@/lib/ui'
import { type AdminSettings, useAdminSettings, useSaveSettings } from './queries'

const toast = useToast()
const { data: settings, isPending, error: loadError } = useAdminSettings()
const save = useSaveSettings()

// Follows the pending value while saving, so a failed save snaps back.
const signup = computed(() =>
  save.isPending.value ? save.variables.value!.self_signup : (settings.value?.self_signup ?? false),
)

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
    await save.mutateAsync({ self_signup: signup.value, image_imports: mode })
    toast.add({ title: 'Image import settings saved', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}

async function toggle(on: boolean) {
  try {
    await save.mutateAsync({ self_signup: on })
    toast.add({ title: on ? 'Sign-ups are on' : 'Sign-ups are off', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <div class="flex flex-col gap-6">
    <PageHeader title="Settings" description="Panel-wide options that apply to everyone." />

    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="isPending" class="text-muted">Loading settings…</p>
    <template v-else>
      <Panel title="Sign-ups">
        <USwitch
          :model-value="signup"
          :disabled="save.isPending.value"
          label="Let anyone create an account"
          description="When off, people join only through an invite from a project owner or an account you create."
          @update:model-value="toggle"
        />
      </Panel>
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
    </template>
  </div>
</template>
