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
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { AdminLocation } from '@/api/types'
import { useUpdateNode } from './queries'

type Node = AdminLocation['nodes'][number]

const props = defineProps<{
  locationId: number
  node: Pick<Node, 'id' | 'name' | 'memory_limit_percent' | 'memory_promised' | 'max_mem'>
}>()

const gb = (bytes: number) => `${Math.round(bytes / 1024 ** 3)} GB`
const shown = (limit: number) => (limit ? String(limit) : '')

const toast = useToast()
const update = useUpdateNode(props.locationId)
const limit = ref(shown(props.node.memory_limit_percent))
const error = ref<string>()
const over = computed(() => props.node.memory_promised > props.node.max_mem)

watch(
  () => props.node.memory_limit_percent,
  (l) => (limit.value = shown(l)),
)

async function submit() {
  error.value = undefined
  const text = limit.value.trim()
  const value = text === '' ? 0 : Number(text)
  if (text !== '' && !(Number.isInteger(value) && value >= 10 && value <= 400)) {
    error.value = 'Enter a number from 10 to 400.'
    return
  }
  try {
    await update.mutateAsync({ nodeId: props.node.id, body: { memory_limit_percent: value } })
    toast.add({ title: 'Memory limit saved', color: 'success' })
  } catch (e) {
    error.value = errorMessage(e)
  }
}
</script>

<template>
  <form class="flex flex-col gap-1 sm:max-w-md" novalidate @submit.prevent="submit">
    <UFormField
      label="Memory limit"
      :name="`memory-limit-${node.id}`"
      :error="error"
      :ui="{ help: 'text-xs' }"
      help="New servers stop when the servers here add up to this much of the node's memory. Leave blank for no limit."
    >
      <div class="flex gap-2">
        <UInput
          v-model="limit"
          class="flex-1"
          inputmode="numeric"
          autocomplete="off"
          placeholder="No limit"
        >
          <template #trailing><span class="text-sm text-muted">%</span></template>
        </UInput>
        <UButton
          type="submit"
          color="neutral"
          variant="outline"
          :loading="update.isPending.value"
          :aria-label="`Save memory limit for ${node.name}`"
        >
          Save
        </UButton>
      </div>
    </UFormField>
    <p
      class="text-xs tabular-nums"
      :class="over ? 'text-warning' : 'text-muted'"
      data-testid="promised"
    >
      {{ gb(node.memory_promised) }} of {{ gb(node.max_mem) }} promised to servers
    </p>
  </form>
</template>
