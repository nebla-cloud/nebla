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
import { errorMessage } from '@/api/errors'
import type { PlacementGroup } from '@/api/types'
import { parseLabels } from '@/features/firewalls/labelsInput'
import { createPlacementGroup, updatePlacementGroup } from './queries'

// Edits the group when one is given, creates one otherwise.
const props = defineProps<{ group?: PlacementGroup }>()
const emit = defineEmits<{ saved: [group: PlacementGroup] }>()
const open = defineModel<boolean>('open', { default: false })

const NAME = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/

const name = ref('')
const labels = ref('')
const nameError = ref<string | null>(null)
const labelsError = ref<string | null>(null)
const formError = ref<string | null>(null)
const pending = ref(false)
const action = computed(() => (props.group ? 'Save' : 'Create group'))

watch(
  open,
  (v) => {
    if (!v) return
    name.value = props.group?.name ?? ''
    labels.value = Object.entries(props.group?.labels ?? {})
      .map(([k, value]) => (value ? `${k}=${value}` : k))
      .join(', ')
    nameError.value = labelsError.value = formError.value = null
  },
  { immediate: true },
)

async function submit() {
  if (pending.value) return
  nameError.value = labelsError.value = formError.value = null
  const n = name.value.trim()
  if (!NAME.test(n))
    nameError.value =
      'Use lowercase letters, digits and dashes, starting and ending with a letter or digit.'
  const parsed = parseLabels(labels.value)
  if ('error' in parsed) labelsError.value = parsed.error
  if (nameError.value || 'error' in parsed) return
  pending.value = true
  try {
    const body = { name: n, labels: parsed.labels }
    const saved = props.group
      ? await updatePlacementGroup(props.group.id, body)
      : await createPlacementGroup(body)
    open.value = false
    emit('saved', saved)
  } catch (e) {
    formError.value = errorMessage(e)
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="group ? 'Edit placement group' : 'Create placement group'"
    description="Servers in a placement group never share a host."
  >
    <template #body>
      <form id="placement-group" class="flex flex-col gap-4" novalidate @submit.prevent="submit">
        <UAlert v-if="formError" color="error" variant="subtle" :description="formError" />
        <UFormField label="Name" name="name" :error="nameError ?? undefined">
          <UInput v-model="name" name="name" autocomplete="off" spellcheck="false" class="w-full" />
        </UFormField>
        <UFormField
          label="Labels"
          name="labels"
          hint="Optional"
          help="Comma-separated, like tier=web, env=prod."
          :error="labelsError ?? undefined"
        >
          <UInput v-model="labels" name="labels" autocomplete="off" class="w-full font-mono" />
        </UFormField>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" @click="open = false">Cancel</UButton>
        <UButton type="submit" form="placement-group" :loading="pending">{{ action }}</UButton>
      </div>
    </template>
  </UModal>
</template>
