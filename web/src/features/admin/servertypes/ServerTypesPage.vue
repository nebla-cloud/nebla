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
import UAlert from '@nuxt/ui/components/Alert.vue'
import UBadge from '@nuxt/ui/components/Badge.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { ServerType } from '@/api/types'
import ConfirmByName from '@/components/ConfirmByName.vue'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useAdminLocations } from '@/lib/adminQueries'
import { formatMemory } from '@/lib/format'
import ServerTypeForm from './ServerTypeForm.vue'
import { useAdminServerTypes, useDeleteServerType } from './queries'

const toast = useToast()
const { data: types, isPending, error: loadError } = useAdminServerTypes()
const { data: locations } = useAdminLocations()
const del = useDeleteServerType()

const formOpen = ref(false)
const editing = ref<ServerType | undefined>()
const removing = ref<ServerType | null>(null)
const removeOpen = computed({
  get: () => removing.value !== null,
  set: (v) => {
    if (!v) removing.value = null
  },
})
const removeError = ref<string | null>(null)

function openForm(t?: ServerType) {
  editing.value = t
  formOpen.value = true
}

function scope(t: ServerType): string {
  if (!t.locations.length) return 'All locations'
  const names = new Map(locations.value?.map((l) => [l.id, l.name]))
  return t.locations.map((id) => names.get(id) ?? `Location ${id}`).join(', ')
}

function saved() {
  formOpen.value = false
  toast.add({ title: 'Server type saved', color: 'success' })
}

async function remove() {
  if (!removing.value) return
  removeError.value = null
  try {
    await del.mutateAsync(removing.value.id)
    toast.add({ title: `Deleted ${removing.value.name}`, color: 'success' })
    removing.value = null
  } catch (e) {
    removeError.value = errorMessage(e)
    toast.add({ title: removeError.value, color: 'error' })
  }
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <PageHeader title="Server types" description="Hardware configurations available to projects.">
      <template #actions>
        <UButton icon="i-lucide-plus" @click="openForm()">New server type</UButton>
      </template>
    </PageHeader>

    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="isPending" class="text-muted">Loading server types…</p>
    <EmptyState
      v-else-if="!types?.length"
      title="No server types yet"
      body="A server type sets the cores, memory and disk people get when they create a server."
    >
      <UButton @click="openForm()">New server type</UButton>
    </EmptyState>
    <ListGroup v-else>
      <template #head>
        <div
          aria-hidden="true"
          class="hidden grid-cols-[2fr_1fr_1fr_1fr] gap-3 border-b border-default bg-(--nb-soft) py-2.5 ps-4 pe-44 text-[12.5px] font-medium text-muted md:grid"
        >
          <span>Type</span><span>vCPU</span><span>Memory</span><span>Disk</span>
        </div>
      </template>
      <ListRow v-for="t in types" :key="t.id">
        <span
          class="grid items-center gap-x-3 gap-y-1 whitespace-normal text-sm font-normal text-default md:grid-cols-[2fr_1fr_1fr_1fr]"
        >
          <span class="flex min-w-0 flex-col gap-0.5 font-semibold text-highlighted">
            <span class="flex items-center gap-2">
              <span class="truncate">{{ t.name }}</span>
              <UBadge v-if="t.deprecated" color="neutral" variant="subtle">Deprecated</UBadge>
            </span>
            <span class="text-sm font-normal text-muted">{{ scope(t) }}</span>
          </span>
          <span>{{ t.cores }}<span class="md:hidden"> vCPU</span></span>
          <span>{{ formatMemory(t.memory_mb) }}<span class="md:hidden"> memory</span></span>
          <span>{{ t.disk_gb }} GB<span class="md:hidden"> disk</span></span>
        </span>
        <template #trailing>
          <div class="flex flex-col justify-end gap-1 sm:flex-row md:w-[148px]">
            <UButton
              color="neutral"
              variant="ghost"
              :aria-label="`Edit ${t.name}`"
              @click="openForm(t)"
            >
              Edit
            </UButton>
            <UButton
              color="error"
              variant="ghost"
              :aria-label="`Delete ${t.name}`"
              @click="removing = t"
            >
              Delete
            </UButton>
          </div>
        </template>
      </ListRow>
    </ListGroup>

    <UModal
      v-model:open="formOpen"
      :title="editing ? `Edit ${editing.name}` : 'New server type'"
      description="Memory is in GB; Nebla stores it in MB."
    >
      <template #body>
        <ServerTypeForm
          :key="editing?.id ?? 'new'"
          :item="editing"
          @done="saved"
          @cancel="formOpen = false"
        />
      </template>
    </UModal>

    <ConfirmByName
      v-model:open="removeOpen"
      :name="removing?.name ?? ''"
      title="Delete this server type?"
      confirm-label="Delete server type"
      :loading="del.isPending.value"
      @confirm="remove"
    />
  </div>
</template>
