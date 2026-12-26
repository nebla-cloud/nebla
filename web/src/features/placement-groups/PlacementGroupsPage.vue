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
import type { PlacementGroup } from '@/api/types'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import ResourceIcon from '@/components/ResourceIcon.vue'
import { useCurrentProject } from '@/lib/project'
import { canWrite } from '@/lib/roles'
import PlacementGroupModal from './PlacementGroupModal.vue'
import { separation, usePlacementGroups, useRefreshPlacementGroups } from './queries'

const router = useRouter()
const toast = useToast()
const { projectId, project } = useCurrentProject()
const writable = computed(() => !!project.value && canWrite(project.value.role))
const { data: groups, isPending, error } = usePlacementGroups()
const refresh = useRefreshPlacementGroups()
const creating = ref(false)

const count = (g: PlacementGroup) =>
  `${g.servers.length} ${g.servers.length === 1 ? 'server' : 'servers'}`

async function created(g: PlacementGroup) {
  toast.add({ title: `Created ${g.name}`, color: 'success' })
  void refresh()
  await router.push({
    name: 'placement-group',
    params: { projectId: projectId.value, groupId: g.id },
  })
}
</script>

<template>
  <div class="flex flex-col gap-5">
    <PageHeader title="Placement groups" description="Keep servers on different hosts." stack>
      <template v-if="writable && groups?.length" #actions>
        <UButton icon="i-lucide-plus" @click="creating = true">Create group</UButton>
      </template>
    </PageHeader>

    <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
    <p v-else-if="isPending" class="text-muted">Loading placement groups…</p>
    <EmptyState
      v-else-if="!groups?.length"
      title="No placement groups yet"
      body="Servers in a placement group never share a host, so one host failing can't take them all down."
    >
      <UButton v-if="writable" icon="i-lucide-plus" @click="creating = true">Create group</UButton>
    </EmptyState>
    <ListGroup v-else label="Placement groups">
      <ListRow
        v-for="g in groups"
        :key="g.id"
        :to="{ name: 'placement-group', params: { projectId, groupId: g.id } }"
      >
        <template #leading><ResourceIcon name="i-lucide-ungroup" /></template>
        <span class="flex min-w-0 flex-col gap-1">
          <span class="truncate">{{ g.name }}</span>
          <span
            class="text-sm font-normal wrap-anywhere whitespace-normal"
            :class="g.separated ? 'text-muted' : 'text-warning'"
            >{{ separation(g) }}</span
          >
        </span>
        <template #meta>{{ count(g) }}</template>
      </ListRow>
    </ListGroup>

    <PlacementGroupModal v-model:open="creating" @saved="created" />
  </div>
</template>
