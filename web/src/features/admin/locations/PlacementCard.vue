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
import { ref, watch } from 'vue'
import URadioGroup from '@nuxt/ui/components/RadioGroup.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { AdminLocation } from '@/api/types'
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

watch(
  () => props.location.placement_strategy,
  (s) => (strategy.value = s),
)

async function choose(next: PlacementStrategy) {
  // Not disabled while saving: that would drop keyboard focus.
  if (save.isPending.value) return
  const old = strategy.value
  strategy.value = next
  try {
    await save.mutateAsync(next)
    toast.add({ title: 'Placement saved', color: 'success' })
  } catch (e) {
    strategy.value = old
    toast.add({ title: "Couldn't save placement", description: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <Panel title="Placement">
    <URadioGroup
      :model-value="strategy"
      :items="items"
      legend="How Nebla picks a node for a new server."
      @update:model-value="(v) => choose(v as PlacementStrategy)"
    />
  </Panel>
</template>
