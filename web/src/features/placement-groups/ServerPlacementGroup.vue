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
import { RouterLink } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { Server } from '@/api/types'
import { updateServer } from '@/features/servers/queries'
import { useCurrentProject } from '@/lib/project'
import { canWrite } from '@/lib/roles'
import { selectFullClass } from '@/lib/ui'
import { usePlacementGroups, useRefreshPlacementGroups } from './queries'

// One row of a server's description list.
const props = defineProps<{ server: Server }>()

const qc = useQueryClient()
const toast = useToast()
const { projectId, project } = useCurrentProject()
const writable = computed(() => !!project.value && canWrite(project.value.role))
const { data: groups } = usePlacementGroups()
const refresh = useRefreshPlacementGroups()

const editing = ref(false)
const picked = ref('')
const error = ref<string | null>(null)
const saving = ref(false)
const current = () => String(props.server.placement_group?.id ?? '')

function edit() {
  picked.value = current()
  error.value = null
  editing.value = true
}

async function save() {
  if (saving.value) return
  if (picked.value === current()) return void (editing.value = false)
  error.value = null
  saving.value = true
  try {
    const s = await updateServer(props.server.id, { placement_group: picked.value })
    qc.setQueryData(['server', projectId.value, s.id], s)
    editing.value = false
    toast.add({ title: 'Placement group saved', color: 'success' })
    void refresh()
  } catch (e) {
    error.value = errorMessage(e)
    picked.value = current()
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <template v-if="server.placement_group || groups?.length">
    <dt class="text-muted">Placement group</dt>
    <dd class="flex min-w-0 flex-wrap items-center gap-2 font-medium text-highlighted">
      <form
        v-if="editing"
        class="flex w-full flex-wrap items-center gap-2"
        novalidate
        @submit.prevent="save"
      >
        <select
          v-model="picked"
          name="placement_group"
          aria-label="Placement group"
          :aria-invalid="error ? true : undefined"
          :aria-describedby="error ? 'server-placement-group-error' : undefined"
          :class="selectFullClass"
          class="max-w-xs"
        >
          <option value="">None</option>
          <option v-for="g in groups" :key="g.id" :value="String(g.id)">{{ g.name }}</option>
        </select>
        <UButton type="submit" :loading="saving">Save</UButton>
        <UButton color="neutral" variant="ghost" @click="editing = false">Cancel</UButton>
        <p
          v-if="error"
          id="server-placement-group-error"
          role="alert"
          class="basis-full font-normal text-error"
        >
          {{ error }}
        </p>
      </form>
      <template v-else>
        <RouterLink
          v-if="server.placement_group"
          :to="{
            name: 'placement-group',
            params: { projectId, groupId: server.placement_group.id },
          }"
          class="break-all underline underline-offset-2 hover:text-primary focus-visible:outline-2 focus-visible:outline-primary"
          >{{ server.placement_group.name }}</RouterLink
        >
        <span v-else class="font-normal text-muted">None</span>
        <UButton
          v-if="writable"
          color="neutral"
          variant="link"
          size="xs"
          icon="i-lucide-pencil"
          @click="edit"
        >
          Change group
        </UButton>
      </template>
    </dd>
  </template>
</template>
