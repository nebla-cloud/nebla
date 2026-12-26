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
import { useToast } from '@nuxt/ui/composables/useToast'
import { ApiError, errorMessage } from '@/api/errors'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import LabelChip from '@/components/LabelChip.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import ResourceIcon from '@/components/ResourceIcon.vue'
import { useCrumbs } from '@/lib/crumbs'
import { parseProjectId, useCurrentProject } from '@/lib/project'
import { canWrite } from '@/lib/roles'
import PlacementGroupModal from './PlacementGroupModal.vue'
import {
  deletePlacementGroup,
  separation,
  usePlacementGroup,
  useRefreshPlacementGroups,
} from './queries'

const route = useRoute()
const router = useRouter()
const toast = useToast()
const { projectId, project } = useCurrentProject()
const writable = computed(() => !!project.value && canWrite(project.value.role))
const id = computed(() => parseProjectId(route.params.groupId) ?? 0)
const { data: group, error } = usePlacementGroup(id)
const refresh = useRefreshPlacementGroups()

useCrumbs(() => [
  {
    label: 'Placement groups',
    to: { name: 'placement-groups', params: { projectId: projectId.value } },
  },
  { label: group.value?.name ?? 'Placement group' },
])

const editing = ref(false)
const deleting = ref(false)
const pending = ref(false)
const notFound = computed(() => error.value instanceof ApiError && error.value.status === 404)

async function remove() {
  const g = group.value
  if (!g) return
  pending.value = true
  try {
    await deletePlacementGroup(g.id)
    deleting.value = false
    toast.add({ title: `Deleted ${g.name}`, color: 'success' })
    await router.push({ name: 'placement-groups', params: { projectId: projectId.value } })
    void refresh()
  } catch (e) {
    deleting.value = false
    toast.add({ title: `Couldn't delete ${g.name}`, description: errorMessage(e), color: 'error' })
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <div class="flex max-w-3xl flex-col gap-5">
    <UAlert
      v-if="notFound"
      color="error"
      variant="subtle"
      description="This placement group doesn't exist."
    />
    <UAlert
      v-else-if="error && !group"
      color="error"
      variant="subtle"
      :description="errorMessage(error)"
    />
    <p v-else-if="!group" class="text-muted">Loading placement group…</p>

    <template v-else>
      <PageHeader :title="group.name" stack>
        <template v-if="Object.keys(group.labels).length" #meta>
          <span class="flex flex-wrap gap-1">
            <LabelChip v-for="(v, k) in group.labels" :key="k" :k="String(k)" :v="v" />
          </span>
        </template>
        <template v-if="writable" #actions>
          <UButton color="neutral" variant="outline" icon="i-lucide-pencil" @click="editing = true">
            Edit
          </UButton>
          <UButton color="error" variant="outline" icon="i-lucide-trash-2" @click="deleting = true">
            Delete
          </UButton>
        </template>
      </PageHeader>

      <UAlert
        v-if="!group.separated"
        color="warning"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :title="separation(group)"
        description="Ask a panel admin to move one of them."
      />
      <p v-else class="text-sm text-muted">Servers in this group never share a host.</p>

      <section class="flex flex-col gap-3">
        <h2 class="nb-h2 text-highlighted">Servers</h2>
        <p v-if="!group.servers.length" class="text-sm text-muted">
          No servers in this group yet. Pick the group when you create a server, or change it on a
          server's page.
        </p>
        <ListGroup v-else label="Servers">
          <ListRow
            v-for="s in group.servers"
            :key="s.server"
            :to="{ name: 'server', params: { projectId, serverId: s.server } }"
          >
            <template #leading><ResourceIcon name="i-lucide-server" /></template>
            {{ s.name }}
          </ListRow>
        </ListGroup>
      </section>

      <PlacementGroupModal v-model:open="editing" :group="group" @saved="refresh" />
      <ConfirmDialog
        v-model:open="deleting"
        :title="`Delete ${group.name}?`"
        body="The servers stay. They just may share a host from now on."
        confirm-label="Delete group"
        danger
        :loading="pending"
        @confirm="remove"
      />
    </template>
  </div>
</template>
