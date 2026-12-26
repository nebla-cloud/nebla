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
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { AdminLocation } from '@/api/types'
import ChoiceCard from '@/components/ChoiceCard.vue'
import Panel from '@/components/Panel.vue'
import { useSetPlacement, type PlacementStrategy } from './queries'

const props = defineProps<{ location: Pick<AdminLocation, 'id' | 'placement_strategy'> }>()

const items: { value: PlacementStrategy; label: string; description: string }[] = [
  {
    value: 'spread',
    label: 'Spread out',
    description: 'Use the node with the most free memory.',
  },
  {
    value: 'fill',
    label: 'Fill up',
    description: 'Use the fullest node that still has room.',
  },
]

const toast = useToast()
const save = useSetPlacement(props.location.id)
const strategy = ref<PlacementStrategy>(props.location.placement_strategy)

const saved = ref<PlacementStrategy>(props.location.placement_strategy)

watch(
  () => props.location.placement_strategy,
  (s) => {
    saved.value = s
    if (!save.isPending.value) strategy.value = s
  },
)

const picked = computed({ get: () => strategy.value, set: (v) => void choose(v) })

// Saves one choice at a time; a change made during a save is saved right after it.
async function choose(next: PlacementStrategy) {
  strategy.value = next
  if (save.isPending.value) return
  try {
    while (strategy.value !== saved.value) {
      const sending = strategy.value
      await save.mutateAsync(sending)
      saved.value = sending
    }
    toast.add({ title: 'Placement saved', color: 'success' })
  } catch (e) {
    strategy.value = saved.value
    toast.add({ title: "Couldn't save placement", description: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <Panel title="Placement">
    <fieldset class="grid gap-2.5 sm:grid-cols-2">
      <legend class="mb-2.5 text-sm text-muted">How Nebla picks a node for a new server.</legend>
      <ChoiceCard
        v-for="i in items"
        :key="i.value"
        v-model="picked"
        type="radio"
        name="placement_strategy"
        :value="i.value"
      >
        {{ i.label }}
        <template #meta>{{ i.description }}</template>
      </ChoiceCard>
    </fieldset>
  </Panel>
</template>
