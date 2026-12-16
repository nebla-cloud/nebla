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
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { Action, Volume } from '@/api/types'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import Panel from '@/components/Panel.vue'
import Meter from '@/components/Meter.vue'
import PageHeader from '@/components/PageHeader.vue'
import ProtectedLock from '@/components/ProtectedLock.vue'
import ResourceIcon from '@/components/ResourceIcon.vue'
import StatusDot from '@/components/StatusDot.vue'
import { useLocations } from '@/features/servers-create/queries'
import { useServerNames } from '@/features/servers/queries'
import { useCurrentProject } from '@/lib/project'
import { volumeStatus } from '@/lib/status'
import { useActionPoll } from '@/lib/useActionPoll'
import { anyVolumes } from './available'
import CreateVolumeModal from './CreateVolumeModal.vue'
import { useRefreshVolumes, useVolumes } from './queries'
import { formatSize } from './serverPicker'

const toast = useToast()
const { projectId } = useCurrentProject()
const { data: volumes, isPending, error } = useVolumes()
const locations = useLocations()
const available = computed(() => anyVolumes(locations.data.value))
const filters = ['All', 'Attached', 'Not attached'] as const
const filter = ref<(typeof filters)[number]>('All')
const visible = computed(() =>
  volumes.value?.filter(
    (v) => filter.value === 'All' || (filter.value === 'Attached') === (v.server !== null),
  ),
)
const storage = computed(() => {
  let total = 0
  let attached = 0
  for (const volume of volumes.value ?? []) {
    total += volume.size
    if (volume.server !== null) attached += volume.size
  }
  return { total, attached }
})
const anyAttached = computed(() => !!volumes.value?.some((v) => v.server !== null))
const { data: names } = useServerNames(anyAttached)
const refresh = useRefreshVolumes()
const creating = ref(false)
// A create that also attaches passes through available, so follow the action to its end.
const actionId = ref<number | null>(null)
const { action } = useActionPoll(actionId)
watch(
  () => (action.value && action.value.status !== 'running' ? action.value.id : null),
  (id) => {
    if (id !== null) void refresh()
  },
)

// Attached rows name their server; the rest show their status.
function state(v: Volume): string {
  if (v.status !== 'attached' || v.server === null) return volumeStatus(v.status).label
  return names.value?.names.get(v.server) ?? 'Attached'
}

function created(v: Volume, a: Action) {
  toast.add({ title: `Creating ${v.name}`, color: 'success' })
  actionId.value = a.id
  void refresh()
}
</script>

<template>
  <div class="flex flex-col gap-5">
    <PageHeader
      title="Volumes"
      description="Extra disk space for your servers. A volume keeps its data when you detach it."
    >
      <template v-if="available && volumes?.length" #actions>
        <UButton icon="i-lucide-plus" @click="creating = true">Create volume</UButton>
      </template>
    </PageHeader>

    <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
    <p v-else-if="isPending || (locations.isPending.value && !volumes?.length)" class="text-muted">
      Loading volumes…
    </p>
    <template v-else-if="volumes?.length">
      <Panel title="Allocated storage">
        <template #header-actions
          ><strong class="text-highlighted tabular-nums">{{
            formatSize(storage.total)
          }}</strong></template
        >
        <Meter label="Attached storage in GB" :max="storage.total" :value="storage.attached">
          {{ formatSize(storage.attached) }} attached ·
          {{ formatSize(storage.total - storage.attached) }} not attached
        </Meter>
      </Panel>
      <div role="group" aria-label="Filter by attachment" class="flex flex-wrap gap-2">
        <button
          v-for="option in filters"
          :key="option"
          type="button"
          :aria-pressed="filter === option"
          @click="filter = option"
          class="h-[30px] cursor-pointer rounded-full border border-default px-3 text-sm font-medium hover:bg-elevated aria-pressed:border-inverted aria-pressed:bg-inverted aria-pressed:text-inverted"
        >
          {{ option }}
        </button>
      </div>
      <ListGroup v-if="visible?.length" label="Volumes">
        <ListRow
          v-for="v in visible"
          :key="v.id"
          :to="{ name: 'volume', params: { projectId, volumeId: v.id } }"
        >
          <template #leading><ResourceIcon name="i-lucide-hard-drive" /></template>
          <span
            class="grid items-center gap-x-4 gap-y-1 sm:grid-cols-[minmax(0,1fr)_6rem_minmax(0,1fr)]"
          >
            <span class="min-w-0">
              <span class="flex items-center gap-1.5">
                <ProtectedLock v-if="v.protection.delete" />
                <span class="truncate">{{ v.name }}</span>
              </span>
              <span class="block truncate text-sm font-normal text-muted">{{
                v.location.name
              }}</span>
            </span>
            <span class="text-sm font-normal text-default tabular-nums">{{
              formatSize(v.size)
            }}</span>
            <span class="flex items-center gap-2 text-sm font-normal text-muted">
              <StatusDot kind="volume" :status="v.status" />
              <span class="truncate">{{ state(v) }}</span>
            </span>
          </span>
        </ListRow>
      </ListGroup>
      <p v-else class="text-muted">No volumes match this filter.</p>
    </template>
    <EmptyState
      v-else-if="available === false"
      title="Volumes aren't available here yet"
      body="None of this project's locations offer volumes yet. Your panel admin can set them up."
    />
    <EmptyState
      v-else
      title="No volumes yet"
      body="A volume is extra disk space you attach to a server. It keeps its data when you detach it, rebuild the server or delete it."
    >
      <UButton icon="i-lucide-plus" @click="creating = true">Create volume</UButton>
    </EmptyState>

    <CreateVolumeModal v-model:open="creating" @created="created" />
  </div>
</template>
