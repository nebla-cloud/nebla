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
import { computed, toRef } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import Panel from '@/components/Panel.vue'
import { formatDateTime } from '@/lib/format'
import { isOpen, useStopEmpty, type EmptyItem, type EmptyRun } from './moveQueries'
import { count, period } from './moveText'
import { useUpdateNode } from './queries'

const props = defineProps<{
  run: EmptyRun
  locationId: number
  nodeId: number
  // enabled is whether the node takes new servers.
  enabled: boolean
}>()
const emit = defineEmits<{ again: [] }>()

const toast = useToast()
const stop = useStopEmpty(toRef(props, 'locationId'), toRef(props, 'nodeId'))
const updateNode = useUpdateNode(props.locationId)

const open = computed(() => isOpen(props.run))
const moved = computed(
  () => props.run.items.filter((i) => i.state === 'moved' || i.state === 'not_started').length,
)
const moving = computed(() => props.run.items.find((i) => i.state === 'moving'))
const stayed = computed(
  () =>
    props.run.items.filter((i) => ['queued', 'waiting', 'skipped', 'failed'].includes(i.state))
      .length,
)

const title = computed(() => {
  const n = props.run.node
  switch (props.run.status) {
    case 'running':
      return `Emptying ${n}`
    case 'stopping':
      return `Stopping`
    case 'stopped':
      return `Emptying ${n} was stopped`
    case 'failed':
      return `Emptying ${n} was given up`
  }
  if (!stayed.value) return `All servers have left ${n}`
  return `${count(stayed.value, 'server')} ${stayed.value === 1 ? 'is' : 'are'} still on ${n}`
})

const since = (i: EmptyItem) => (i.since ? ` since ${formatDateTime(i.since)}` : '')

// What is worth a line of its own; the rest is in the count.
function line(i: EmptyItem): string {
  switch (i.state) {
    case 'moving':
      return `${i.name}: moving to ${i.to}${since(i)}`
    case 'waiting':
      return `${i.name}: ${period(i.reason)}${open.value ? ` Waiting${since(i)}` : ''}`
    case 'skipped':
      return `${i.name}: ${period(i.reason)}`
    case 'failed':
      return `${i.name} failed${i.reason ? `: ${period(i.reason)}` : '.'}`
    case 'not_started':
      return `${i.name} moved to ${i.to} but didn't start${i.reason ? `: ${period(i.reason)}` : '.'}`
    case 'queued':
      return open.value ? '' : `${i.name}: Not tried.`
    case 'moved':
      return i.reason ? `${i.name}: ${period(i.reason)}` : ''
  }
  return ''
}
const lines = computed(() =>
  props.run.items
    .map((i, n) => ({
      key: n,
      text: line(i),
      bad: i.state === 'failed' || i.state === 'not_started',
    }))
    .filter((l) => l.text),
)

async function attempt(what: string, f: () => Promise<unknown>) {
  try {
    await f()
  } catch (e) {
    toast.add({ title: `Couldn't ${what}`, description: errorMessage(e), color: 'error' })
  }
}
const askStop = () => attempt('stop it', () => stop.mutateAsync())
const switchOn = () =>
  attempt(`switch on ${props.run.node}`, () =>
    updateNode.mutateAsync({ nodeId: props.nodeId, body: { enabled: true } }),
  )
</script>

<template>
  <Panel :title="title" data-testid="empty-run">
    <div class="flex flex-col gap-3 text-sm">
      <p role="status" class="text-default">
        <span
          v-if="open"
          aria-hidden="true"
          class="me-1.5 inline-block size-2 rounded-full bg-[var(--nb-busy)] motion-safe:animate-pulse"
        />
        {{ moved }} of {{ run.items.length }} moved
      </p>
      <p v-if="run.reason" class="wrap-anywhere text-default">
        {{ period(run.reason)
        }}<template v-if="run.status === 'running'"> Nebla tries again for up to an hour.</template>
      </p>
      <p v-if="run.status === 'stopping' && moving" class="text-default">
        It stops when {{ moving.name }} has moved.
      </p>
      <ul v-if="lines.length" class="flex flex-col gap-1 text-muted">
        <li v-for="l in lines" :key="l.key" class="wrap-anywhere" :class="{ 'text-error': l.bad }">
          {{ l.text }}
        </li>
      </ul>
      <p v-if="run.finished" class="text-muted">
        Started by {{ run.started_by }}, ended {{ formatDateTime(run.finished) }}.
      </p>
      <div class="flex flex-wrap gap-2 empty:hidden">
        <UButton
          v-if="run.status === 'running'"
          color="neutral"
          variant="outline"
          :loading="stop.isPending.value"
          @click="askStop"
        >
          Stop
        </UButton>
        <UButton v-if="!open && stayed" color="neutral" variant="outline" @click="emit('again')">
          Try again
        </UButton>
        <UButton
          v-if="!open && !enabled"
          color="neutral"
          variant="outline"
          :loading="updateNode.isPending.value"
          @click="switchOn"
        >
          Switch on for new servers
        </UButton>
      </div>
    </div>
  </Panel>
</template>
