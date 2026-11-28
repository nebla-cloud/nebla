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
import { useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { api } from '@/api/client'
import { errorMessage, unwrap } from '@/api/errors'
import type { Action, Server } from '@/api/types'
import CopyField from '@/components/CopyField.vue'
import { useCurrentProject } from '@/lib/project'

const props = withDefaults(defineProps<{ server: Server; showOpenConsole?: boolean }>(), {
  showOpenConsole: true,
})
const emit = defineEmits<{ started: [action: Action] }>()
const open = defineModel<boolean>('open', { default: false })

const router = useRouter()
const qc = useQueryClient()
const route = useRoute()
const { projectId } = useCurrentProject()
const password = ref<string | null>(null)
const error = ref<string | null>(null)
const pending = ref(false)
let session = 0
const canOpenConsole = computed(() => props.showOpenConsole && route.name !== 'server-console')

watch(open, (v) => {
  if (!v) {
    session++
    password.value = null
  }
  error.value = null
})

async function submit() {
  error.value = null
  pending.value = true
  const mine = session
  try {
    const res = unwrap(
      await api.POST('/servers/{id}/actions/reset_password', {
        params: { path: { id: props.server.id } },
      }),
    )
    emit('started', res.action)
    if (mine === session) password.value = res.root_password
  } catch (e) {
    // A failed reset leaves a failed action behind.
    void qc.invalidateQueries({ queryKey: ['actions', projectId.value] })
    if (mine === session) error.value = errorMessage(e)
  } finally {
    pending.value = false
  }
}

function openConsole() {
  open.value = false
  void router.push({
    name: 'server-console',
    params: { projectId: projectId.value, serverId: props.server.id },
  })
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="password === null ? 'Reset root password' : 'New root password'"
    :description="
      password === null
        ? `Sets a new random root password on ${server.name} through the QEMU guest agent, for logging in from the console. The old password stops working. SSH keys don't change.`
        : undefined
    "
    :dismissible="password === null && !pending"
    :close="password === null && !pending"
  >
    <template v-if="password !== null" #body>
      <div class="flex flex-col gap-4">
        <CopyField :value="password" label="Root password" mono />
        <p class="text-sm text-warning">This is shown only once. Save it now.</p>
      </div>
    </template>
    <template v-else-if="error" #body>
      <UAlert color="error" variant="subtle" :description="error" />
    </template>
    <template #footer>
      <div v-if="password === null" class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="open = false">
          Cancel</UButton
        >
        <UButton :loading="pending" @click="submit">Reset password</UButton>
      </div>
      <div v-else class="flex w-full justify-end gap-2">
        <UButton v-if="canOpenConsole" color="neutral" variant="outline" @click="openConsole">
          Open console
        </UButton>
        <UButton @click="open = false">Done</UButton>
      </div>
    </template>
  </UModal>
</template>
