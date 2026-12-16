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
import { useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { Network } from '@/api/types'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import ResourceIcon from '@/components/ResourceIcon.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useCurrentProject } from '@/lib/project'
import CreateNetworkModal from './CreateNetworkModal.vue'
import { useNetworks, useRefreshNetworks } from './queries'

const toast = useToast()
const router = useRouter()
const { projectId } = useCurrentProject()
const { data: networks, isPending, error } = useNetworks()
const refresh = useRefreshNetworks()
const creating = ref(false)
const hasNetworks = computed(() => !!networks.value?.length)

const groups = computed(() => {
  const byLocation = new Map<number, Network[]>()
  for (const network of networks.value ?? []) {
    const group = byLocation.get(network.location.id) ?? []
    group.push(network)
    byLocation.set(network.location.id, group)
  }
  return Array.from(byLocation, ([id, items]) => ({ id, name: items[0]!.location.name, items }))
})

const count = (n: Network) => `${n.servers.length} ${n.servers.length === 1 ? 'server' : 'servers'}`

async function created(n: Network) {
  toast.add({ title: `Created ${n.name}`, color: 'success' })
  void refresh()
  await router.push({ name: 'network', params: { projectId: projectId.value, networkId: n.id } })
}
</script>

<template>
  <div class="flex flex-col gap-5">
    <PageHeader
      title="Networks"
      description="Private networks that connect your servers in one location."
    >
      <template v-if="hasNetworks" #actions>
        <UButton icon="i-lucide-plus" @click="creating = true">Create network</UButton>
      </template>
    </PageHeader>

    <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
    <p v-else-if="isPending" class="text-muted">Loading networks…</p>
    <template v-else-if="hasNetworks">
      <section v-for="group in groups" :key="group.id" class="flex flex-col gap-3">
        <h2 class="nb-h2 text-highlighted">{{ group.name }}</h2>
        <ListGroup :label="group.name">
          <ListRow
            v-for="n in group.items"
            :key="n.id"
            :to="{ name: 'network', params: { projectId, networkId: n.id } }"
          >
            <template #leading><ResourceIcon name="i-lucide-network" /></template>
            <span class="grid items-center gap-1 sm:grid-cols-2">
              <span class="truncate">{{ n.name }}</span>
              <span class="nb-mono text-sm font-normal whitespace-normal text-muted">{{
                n.ip_range
              }}</span>
            </span>
            <template #meta>{{ count(n) }}</template>
          </ListRow>
        </ListGroup>
      </section>
    </template>
    <EmptyState
      v-else
      title="No networks yet"
      body="A private network lets servers in the same location talk to each other without using the internet."
    >
      <UButton icon="i-lucide-plus" @click="creating = true">Create network</UButton>
    </EmptyState>

    <CreateNetworkModal v-model:open="creating" @created="created" />
  </div>
</template>
