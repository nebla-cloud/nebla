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
import Step from '@/components/Step.vue'
import { selectFullClass } from '@/lib/ui'
import { usePlacementGroups } from './queries'

defineProps<{ error?: string | null }>()
const model = defineModel<number | null>({ default: null })

const { data: groups } = usePlacementGroups()
const picked = computed({
  get: () => (model.value === null ? '' : String(model.value)),
  set: (v: string) => (model.value = v === '' ? null : Number(v)),
})
</script>

<template>
  <Step v-if="groups?.length" title="Placement group" :done="model !== null">
    <select
      v-model="picked"
      name="placement_group"
      aria-label="Placement group"
      aria-describedby="placement-group-help"
      :aria-invalid="error ? true : undefined"
      :class="selectFullClass"
      class="max-w-sm"
    >
      <option value="">None</option>
      <option v-for="g in groups" :key="g.id" :value="String(g.id)">{{ g.name }}</option>
    </select>
    <div id="placement-group-help" class="mt-2 text-xs">
      <p v-if="error" role="alert" class="text-error">{{ error }}</p>
      <p v-else class="text-muted">Servers in the same group never share a host.</p>
    </div>
  </Step>
</template>
