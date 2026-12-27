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
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { errorMessage } from '@/api/errors'
import type { Server } from '@/api/types'
import AdminPager from '@/components/AdminPager.vue'
import ListGroup from '@/components/ListGroup.vue'
import PageHeader from '@/components/PageHeader.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import { useAdminLocations } from '@/lib/adminQueries'
import { useCrumbs } from '@/lib/crumbs'
import { formatMemory } from '@/lib/format'
import { usePageClamp } from '@/lib/usePageClamp'
import EmptyNodeModal from './EmptyNodeModal.vue'
import EmptyRunCard from './EmptyRunCard.vue'
import MoveGrantAlert from './MoveGrantAlert.vue'
import MoveServerModal from './MoveServerModal.vue'
import {
  isOpen,
  NODE_SERVERS_PER_PAGE,
  useEmptyRun,
  useNodeServers,
  type NodeServer,
} from './moveQueries'
import { useMoveResults } from './moveResults'

const route = useRoute()
const router = useRouter()
const locationId = computed(() => Number(route.params.locationId))
const nodeId = computed(() => Number(route.params.nodeId))
const page = computed(() => Math.max(1, Number.parseInt(String(route.query.page ?? '1'), 10) || 1))

const { data: locations, isPending: locating, error: locationError } = useAdminLocations()
const location = computed(() => locations.value?.find((l) => l.id === locationId.value))
const node = computed(() => location.value?.nodes.find((n) => n.id === nodeId.value))
const { data, isPending, error } = useNodeServers(locationId, nodeId, page)
const servers = computed(() => data.value?.servers ?? [])
const total = computed(() => data.value?.meta.pagination.total_entries ?? 0)
const { data: emptyRun } = useEmptyRun(locationId, nodeId)
const emptying = computed(() => isOpen(emptyRun.value))
// Once the node takes servers again, how it was emptied is history.
const showRun = computed(() => emptying.value || node.value?.enabled === false)
const emptyOpen = ref(false)
// A run shows its own results.
useMoveResults(
  computed(() => (emptying.value ? [] : servers.value)),
  locationId,
  locations,
)
usePageClamp(
  page,
  computed(() => data.value?.servers.length),
  total,
  NODE_SERVERS_PER_PAGE,
)

useCrumbs(() => [
  { label: 'Locations', to: { name: 'admin-locations' } },
  {
    label: location.value?.name ?? 'Location',
    to: { name: 'admin-location', params: { locationId: locationId.value } },
  },
  { label: node.value?.name ?? 'Node' },
])

const moving = ref(false)
const picked = ref<NodeServer | null>(null)

function startMove(s: NodeServer) {
  picked.value = s
  moving.value = true
}

function setPage(p: number) {
  void router.push({ query: { ...route.query, page: String(p) } })
}

const running = (s: NodeServer) => s.move?.status === 'running'
</script>

<template>
  <div class="flex max-w-3xl flex-col gap-5">
    <UAlert
      v-if="locationError"
      color="error"
      variant="subtle"
      :description="errorMessage(locationError)"
    />
    <p v-else-if="locating" class="text-muted">Loading node…</p>
    <UAlert
      v-else-if="!location || !node"
      color="error"
      variant="subtle"
      description="This node doesn't exist."
    />

    <template v-else>
      <PageHeader :title="node.name" :description="`A node in ${location.name}.`" stack>
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            :disabled="!location.move_ok || location.nodes.length < 2 || emptying"
            @click="emptyOpen = true"
          >
            Empty node
          </UButton>
        </template>
      </PageHeader>
      <MoveGrantAlert v-if="!location.move_ok && location.nodes.length >= 2" />
      <EmptyRunCard
        v-if="emptyRun && showRun"
        :run="emptyRun"
        :location-id="locationId"
        :node-id="nodeId"
        :enabled="node.enabled"
        @again="emptyOpen = true"
      />

      <section class="flex flex-col gap-3">
        <h2 class="nb-h2 text-highlighted">Servers</h2>
        <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
        <p v-if="isPending && !error" class="text-muted">Loading servers…</p>
        <p v-else-if="data && !servers.length" class="text-sm text-muted">
          No servers on this node.
        </p>
        <ListGroup v-else-if="servers.length" label="Servers">
          <li v-for="s in servers" :key="s.id" class="flex flex-col gap-2 p-4">
            <div class="flex items-center gap-4">
              <div class="flex min-w-0 flex-1 flex-col">
                <span class="font-bold wrap-anywhere text-highlighted">{{ s.name }}</span>
                <span class="text-sm wrap-anywhere text-muted">
                  {{ s.project.name }}, {{ formatMemory(s.memory_mb) }} memory
                </span>
              </div>
              <!-- Stacked on phones, so a long name keeps its width. -->
              <div
                class="flex shrink-0 flex-col items-end gap-2 sm:flex-row sm:items-center sm:gap-4"
              >
                <StatusBadge :status="s.status as Server['status']" />
                <UButton
                  color="neutral"
                  variant="outline"
                  :aria-label="`Move ${s.name}`"
                  :disabled="!location.move_ok || running(s)"
                  @click="startMove(s)"
                >
                  Move
                </UButton>
              </div>
            </div>
            <p v-if="s.move && running(s)" role="status" class="text-sm text-muted">
              <span
                aria-hidden="true"
                class="me-1.5 inline-block size-2 rounded-full bg-[var(--nb-busy)] motion-safe:animate-pulse"
              />
              Moving to {{ s.move.to }}<span v-if="s.move.note">. {{ s.move.note }}</span>
            </p>
            <p v-else-if="s.move?.status === 'error'" class="text-sm wrap-anywhere text-error">
              The last move failed<span v-if="s.move.note">: {{ s.move.note }}</span>
            </p>
            <p v-else-if="s.move?.note" class="text-sm wrap-anywhere text-muted">
              Last move: {{ s.move.note }}
            </p>
          </li>
        </ListGroup>
        <AdminPager
          :page="page"
          :per-page="NODE_SERVERS_PER_PAGE"
          :total="total"
          @update:page="setPage"
        />
      </section>

      <EmptyNodeModal
        v-model:open="emptyOpen"
        :location-id="locationId"
        :node-id="nodeId"
        :node="node.name"
      />
      <MoveServerModal v-model:open="moving" :server="picked" :node="node.name" />
    </template>
  </div>
</template>
