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
import { RouterLink } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UBadge from '@nuxt/ui/components/Badge.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { Action, Snapshot } from '@/api/types'
import ActionProgress from '@/components/ActionProgress.vue'
import Panel from '@/components/Panel.vue'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import ProtectedLock from '@/components/ProtectedLock.vue'
import StatusDot from '@/components/StatusDot.vue'
import { useLocations } from '@/features/servers-create/queries'
import { useServerNames } from '@/features/servers/queries'
import { formatSize } from '@/features/volumes/serverPicker'
import { useCurrentProject } from '@/lib/project'
import { snapshotStatus } from '@/lib/status'
import { useActionPoll } from '@/lib/useActionPoll'
import { anySnapshots } from './available'
import { deletedSource, uploadingLabel } from './copy'
import { useRefreshSnapshots, useSnapshots } from './queries'
import ImportImageModal from './ImportImageModal.vue'
import SnapshotActions from './SnapshotActions.vue'
import RootPasswordDialog from '@/features/servers/RootPasswordDialog.vue'
import { useRootPasswordHost } from '@/features/servers/rootPasswordHost'
import { useUploads } from './uploads'

const toast = useToast()
const { projectId } = useCurrentProject()
const importing = ref(false)
const filters = [
  { label: 'All', value: undefined },
  { label: 'Server', value: 'server' },
  { label: 'Imported', value: 'import' },
] as const
const source = ref<Snapshot['source']>()
const { data: snapshots, isPending, error } = useSnapshots({ source })
const locations = useLocations()
const available = computed(() => anySnapshots(locations.data.value))
const anySource = computed(() => !!snapshots.value?.some((s) => s.server !== null))
const { data: names } = useServerNames(anySource)
const refresh = useRefreshSnapshots()
// Above the rows, so a failed or changed list can't take the password with it.
const { password: rootPassword, done: passwordSaved } = useRootPasswordHost()
const uploads = useUploads()
// The row says Uploading while this tab is still sending the file.
const statusLabel = (s: Snapshot) => {
  const u = uploads.value.find((e) => e.id === s.id && e.state === 'uploading')
  return u ? uploadingLabel(u.sent, u.size) : snapshotStatus(s.status).label
}
const actionId = ref<number | null>(null)
const { action, error: actionError } = useActionPoll(actionId)
watch(
  () => (action.value && action.value.status !== 'running' ? action.value.id : null),
  (id) => {
    if (id !== null) void refresh()
  },
)

const serverName = (s: Snapshot) =>
  s.server === null ? s.server_name : (names.value?.names.get(s.server) ?? s.server_name)

function openImport() {
  importing.value = true
  void locations.refetch()
}

function started(s: Snapshot, a: Action) {
  const importingImage = a.command === 'import_snapshot'
  if (importingImage && source.value === 'server') source.value = 'import'
  toast.add({ title: `${importingImage ? 'Importing' : 'Deleting'} ${s.name}`, color: 'success' })
  actionId.value = a.id
  void refresh()
}
</script>

<template>
  <div class="flex flex-col gap-5">
    <PageHeader
      title="Snapshots"
      description="Save a server's boot disk or import an image to build new servers."
    >
      <template #actions>
        <UButton icon="i-lucide-plus" :disabled="!locations.data.value" @click="openImport"
          >Import image</UButton
        >
      </template>
    </PageHeader>
    <ImportImageModal
      v-model:open="importing"
      :locations="locations.data.value ?? []"
      @started="started"
    />

    <Panel v-if="action?.command === 'import_snapshot' && action.status !== 'success'" as="div">
      <ActionProgress :action="action" />
    </Panel>
    <UAlert v-else-if="actionError" color="error" variant="subtle" :description="actionError" />
    <UAlert
      v-if="locations.error.value"
      color="error"
      variant="subtle"
      :description="errorMessage(locations.error.value)"
    />
    <div class="flex flex-wrap gap-2" role="group" aria-label="Filter by source">
      <UButton
        v-for="f in filters"
        :key="f.label"
        :label="f.label"
        size="sm"
        class="rounded-full"
        :variant="source === f.value ? 'solid' : 'outline'"
        :aria-pressed="source === f.value"
        @click="source = f.value"
      />
    </div>

    <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
    <p
      v-else-if="isPending || (locations.isPending.value && !snapshots?.length)"
      class="text-muted"
    >
      Loading snapshots…
    </p>
    <ListGroup v-else-if="snapshots?.length" label="Snapshots">
      <ListRow v-for="s in snapshots" :key="s.id">
        <template #leading><StatusDot kind="snapshot" :status="s.status" /></template>
        <span class="grid min-w-0 items-center gap-x-4 gap-y-1 md:grid-cols-[1fr_2fr]">
          <span class="flex min-w-0 items-center gap-1.5">
            <ProtectedLock v-if="s.protection.delete" />
            <RouterLink
              :to="{ name: 'snapshot', params: { projectId, snapshotId: s.id } }"
              class="min-w-0 truncate hover:underline focus-visible:outline-2 focus-visible:outline-primary"
            >
              {{ s.name }}
            </RouterLink>
            <UBadge v-if="s.source === 'import'" color="neutral" variant="subtle" size="sm"
              >Imported</UBadge
            >
          </span>
          <span
            class="flex min-w-0 flex-wrap gap-x-4 text-sm font-normal whitespace-normal text-muted md:grid md:grid-cols-[5rem_1fr_1fr_1fr]"
          >
            <span class="tabular-nums">{{ formatSize(s.size) }}</span>
            <span v-if="s.source === 'import'" class="wrap-anywhere">{{
              s.import?.file || '—'
            }}</span>
            <RouterLink
              v-else-if="s.server !== null"
              :to="{ name: 'server', params: { projectId, serverId: s.server } }"
              class="wrap-anywhere hover:underline"
            >
              {{ serverName(s) }}
            </RouterLink>
            <span v-else class="wrap-anywhere">{{ deletedSource(s.server_name) }}</span>
            <span class="hidden sm:inline">{{ s.location.name }}</span>
            <span class="font-medium text-default">{{ statusLabel(s) }}</span>
          </span>
        </span>
        <template #trailing>
          <SnapshotActions
            :snapshot="s"
            :server-name="serverName(s)"
            @started="started(s, $event)"
          />
        </template>
      </ListRow>
    </ListGroup>
    <EmptyState
      v-else-if="source"
      title="No matching snapshots"
      body="Choose All to see snapshots from both sources."
    />
    <EmptyState
      v-else-if="available === false"
      title="Snapshots aren't available here yet"
      body="None of this project's locations offer snapshots yet. Your panel admin can set them up."
    />
    <EmptyState
      v-else
      title="No snapshots yet"
      body="Import an image here or open a server's Snapshots tab to save its boot disk."
    />

    <RootPasswordDialog
      :open="rootPassword !== ''"
      :password="rootPassword"
      @done="passwordSaved"
    />
  </div>
</template>
