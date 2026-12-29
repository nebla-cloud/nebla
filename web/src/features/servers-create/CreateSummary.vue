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
import { computed, onBeforeUnmount, ref, useTemplateRef, watch } from 'vue'
import { useElementSize } from '@vueuse/core'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UIcon from '@nuxt/ui/components/Icon.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import Meter from '@/components/Meter.vue'
import Panel from '@/components/Panel.vue'
import type { Location, ServerType, Snapshot } from '@/api/types'
import { formatMemory, typeSpec } from '@/lib/format'
import { osLabel } from '@/features/servers/osLabel'
import type { Image, QuotaLine } from './createServer'

const props = defineProps<{
  formId: string
  location?: Location
  image?: Image
  snapshot?: Snapshot
  // The app's name.
  app?: string
  type?: ServerType
  ipv4: boolean
  ipv6: boolean
  // Names of existing primary IPs picked for a family.
  ipv4Name?: string | null
  ipv6Name?: string | null
  keyCount: number
  email: boolean
  setsLogin: boolean
  placementGroup?: string
  quota: QuotaLine[]
  blocker: string | null
  error: string | null
  submitting: boolean
}>()
const name = defineModel<string>('name', { required: true })
const emit = defineEmits<{ nameInput: [value: string] }>()

const network = computed(() => {
  const parts = [
    props.ipv4 && (props.ipv4Name ? `IPv4 (${props.ipv4Name})` : 'IPv4'),
    props.ipv6 && (props.ipv6Name ? `IPv6 (${props.ipv6Name})` : 'IPv6'),
  ].filter(Boolean)
  return parts.length ? parts.join(' and ') : 'No public address'
})

const keys = computed(() => {
  if (props.keyCount) return `${props.keyCount} ${props.keyCount === 1 ? 'key' : 'keys'}`
  if (props.setsLogin) return 'None'
  return props.email ? 'None, password by email' : 'None, password shown once'
})

const rows = computed(() => [
  { label: 'Location', value: props.location?.name ?? 'Not picked' },
  {
    label: 'Image',
    value: props.snapshot ? props.snapshot.name : props.image ? osLabel(props.image) : 'Not picked',
  },
  ...(props.app ? [{ label: 'App', value: props.app }] : []),
  {
    label: 'Type',
    value: props.type ? `${props.type.name}: ${typeSpec(props.type)}` : 'Not picked',
  },
  { label: 'Networking', value: network.value },
  { label: 'SSH keys', value: keys.value },
  ...(props.placementGroup ? [{ label: 'Placement group', value: props.placementGroup }] : []),
])

const oneLine = computed(() => {
  if (!props.type || !props.location) return 'Pick an image and a type'
  const os = props.snapshot?.name ?? (props.image && osLabel(props.image))
  return [props.type.name, os, props.location.name].filter(Boolean).join(', ')
})

function amount(l: QuotaLine, v: number): string {
  if (l.label === 'Memory') return formatMemory(v)
  if (l.label === 'Disk') return `${v} GB`
  return String(v)
}

function quotaText(l: QuotaLine): string {
  if (l.max <= 0) return `${l.label}: ${amount(l, l.used)}, no limit`
  return `${l.label}: ${amount(l, l.used)} of ${amount(l, l.max)}, ${amount(l, l.after)} after this`
}

// Below lg this is a bar on the bottom edge; tapping its summary opens the rest.
const open = ref(false)
const bar = useTemplateRef<HTMLElement>('bar')
const { height } = useElementSize(bar, undefined, { box: 'border-box' })
const root = document.documentElement.style
watch(height, (h) => {
  if (!open.value) root.setProperty('--nb-bottom-bar', `${Math.round(h)}px`)
})
onBeforeUnmount(() => root.removeProperty('--nb-bottom-bar'))

const over = (l: QuotaLine) => l.max > 0 && l.after > l.used && l.after > l.max
</script>

<template>
  <aside
    aria-label="Summary"
    ref="bar"
    class="fixed inset-x-0 bottom-(--nb-keyboard) z-30 flex max-h-[calc(92dvh-var(--nb-keyboard))] flex-col gap-3 border-t border-default bg-default px-4 py-3 shadow-lg lg:sticky lg:inset-auto lg:top-10 lg:z-10 lg:block lg:max-h-none lg:border-0 lg:bg-transparent lg:p-0 lg:shadow-none"
    @keydown.esc="open = false"
  >
    <div
      v-if="open"
      class="fixed inset-0 -z-10 bg-elevated/75 lg:hidden"
      aria-hidden="true"
      @click="open = false"
    />
    <Panel as="div" class="max-lg:contents">
      <div
        id="create-summary-details"
        class="flex min-h-0 flex-col gap-4 max-lg:overflow-y-auto"
        :class="{ 'max-lg:hidden': !open }"
      >
        <h2 class="nb-h2 text-highlighted">Summary</h2>
        <dl class="grid grid-cols-[5.5rem_1fr] gap-x-3 gap-y-3 text-sm">
          <template v-for="r in rows" :key="r.label">
            <dt class="text-muted">{{ r.label }}</dt>
            <dd class="text-right font-medium wrap-anywhere text-default">{{ r.value }}</dd>
          </template>
        </dl>

        <div v-if="quota.length" class="flex flex-col gap-3 border-t border-default pt-4 text-sm">
          <h3 class="font-semibold text-highlighted">Project quota</h3>
          <ul class="flex flex-col gap-2.5">
            <li v-for="l in quota" :key="l.label">
              <Meter
                v-if="l.max > 0"
                class="flex-col-reverse"
                :value="l.after"
                :max="l.max"
                :label="l.label"
              >
                <span :class="over(l) ? 'text-error' : ''">{{ quotaText(l) }}</span>
              </Meter>
              <span v-else class="text-muted">{{ quotaText(l) }}</span>
            </li>
          </ul>
        </div>

        <UFormField label="Name" name="name">
          <UInput
            v-model="name"
            name="name"
            :form="formId"
            autocomplete="off"
            spellcheck="false"
            class="w-full"
            @update:model-value="emit('nameInput', String($event))"
          />
        </UFormField>
      </div>

      <div class="flex items-center gap-3 lg:mt-2">
        <button
          type="button"
          class="flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-[8px] text-left focus-visible:outline-2 focus-visible:outline-(--nb-focus) lg:hidden"
          aria-controls="create-summary-details"
          :aria-expanded="open"
          @click="open = !open"
        >
          <UIcon
            name="i-lucide-chevron-down"
            class="size-5 shrink-0 text-muted transition-transform"
            :class="{ 'rotate-180': !open }"
            aria-hidden="true"
          />
          <span class="min-w-0">
            <span class="block truncate text-sm font-semibold text-highlighted">{{
              name || 'No name yet'
            }}</span>
            <span class="block truncate text-sm text-muted">{{ oneLine }}</span>
          </span>
        </button>
        <UButton
          type="submit"
          :form="formId"
          :disabled="blocker !== null"
          :loading="submitting"
          class="shrink-0 justify-center lg:h-10 lg:w-full"
        >
          Create server
        </UButton>
      </div>
      <UAlert v-if="error" color="error" variant="subtle" :description="error" class="lg:mt-4" />
      <p v-else-if="blocker" class="text-sm text-muted lg:mt-4">{{ blocker }}</p>
    </Panel>
  </aside>
</template>
