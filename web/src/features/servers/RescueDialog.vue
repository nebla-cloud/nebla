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
import { useRoute } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { api } from '@/api/client'
import { errorMessage, unwrap } from '@/api/errors'
import type { Action, Server } from '@/api/types'
import CopyField from '@/components/CopyField.vue'
import { useSshKeys } from '@/features/sshkeys/queries'

const props = defineProps<{ server: Server; busy?: boolean }>()
const emit = defineEmits<{ started: [action: Action] }>()
const route = useRoute()
const open = ref(false)
const entering = ref(false)
const force = ref(false)
const start = ref(true)
const selected = ref<number[]>([])
const pending = ref(false)
const error = ref('')
const password = ref('')
const keys = useSshKeys(computed(() => open.value && entering.value && !password.value))
const state = computed(() => props.server.rescue.state)
const label = computed(() =>
  state.value === 'inactive'
    ? 'Enter rescue mode'
    : state.value === 'recovery_required'
      ? 'Retry rescue exit'
      : 'Exit rescue mode',
)
let generation = 0
watch(
  () => [props.server.id, route.fullPath],
  () => {
    open.value = false
  },
)
watch(
  open,
  (visible) => {
    generation++
    password.value = ''
    error.value = ''
    selected.value = []
    force.value = false
    start.value = true
    if (visible) entering.value = state.value === 'inactive'
  },
  { flush: 'sync' },
)
async function submit() {
  const mine = generation
  pending.value = true
  error.value = ''
  try {
    const params = { path: { id: props.server.id } }
    if (entering.value) {
      const data = unwrap(
        await api.POST('/servers/{id}/actions/enter_rescue', {
          params,
          body: { ssh_keys: selected.value, force_stop: force.value },
        }),
      )
      if (mine !== generation) return
      password.value = data.rescue_password
      emit('started', data.action)
    } else {
      const data = unwrap(
        await api.POST('/servers/{id}/actions/exit_rescue', {
          params,
          body: { start: start.value, force_stop: force.value },
        }),
      )
      if (mine !== generation) return
      open.value = false
      emit('started', data.action)
    }
  } catch (e) {
    if (mine === generation) error.value = errorMessage(e)
  } finally {
    pending.value = false
  }
}
</script>
<template>
  <UButton
    color="neutral"
    variant="outline"
    icon="i-lucide-life-buoy"
    :disabled="busy || pending || ['entering', 'exiting'].includes(state)"
    @click="open = true"
    >{{ label }}</UButton
  >
  <UModal
    v-model:open="open"
    :title="
      password ? 'Rescue console password' : entering ? 'Enter rescue mode' : 'Exit rescue mode'
    "
    :dismissible="!pending && !password"
    :close="!pending && !password"
  >
    <template #body>
      <div class="flex flex-col gap-4 text-sm">
        <template v-if="password">
          <CopyField :value="password" label="Root password" mono />
          <p class="text-warning">Save this password now. It is shown only once.</p>
          <p>
            When rescue mode is active, open the console and sign in as root. This password works
            until you exit rescue mode. SSH accepts selected keys only. Existing firewall rules
            still apply.
          </p>
        </template>
        <template v-else>
          <template v-if="entering">
            <p>
              {{ server.name }} will shut down and boot a temporary Linux system. Root can write to
              all attached disks. Scheduled backups pause until you exit. Rebooting keeps rescue
              mode active.
            </p>
            <fieldset class="flex flex-col gap-2">
              <legend class="mb-2 font-medium">SSH keys (optional)</legend>
              <p v-if="keys.isLoading.value">Loading SSH keys…</p>
              <p v-else-if="keys.isError.value">
                Couldn’t load SSH keys. You can still use the console.
              </p>
              <label v-for="key in keys.data.value" :key="key.id"
                ><input v-model="selected" type="checkbox" :value="key.id" /> {{ key.name }}</label
              >
              <p v-if="!selected.length" class="text-muted">
                Only console login will be available.
              </p>
            </fieldset>
          </template>
          <template v-else>
            <p>
              Finish repairs and unmount disks first. Shutting down discards files in rescue memory
              and restores the original boot settings.
            </p>
            <label
              ><input v-model="start" type="checkbox" /> Start {{ server.name }} from its installed
              disk</label
            >
          </template>
          <label
            ><input v-model="force" type="checkbox" /> Force power off if shutdown times out.
            Unsaved data may be lost.</label
          >
          <UAlert v-if="error" color="error" :description="error" />
        </template>
      </div>
    </template>
    <template #footer>
      <UButton v-if="password" @click="open = false">I’ve saved the password</UButton>
      <template v-else>
        <UButton color="neutral" variant="outline" :disabled="pending" @click="open = false"
          >Cancel</UButton
        >
        <UButton :loading="pending" :disabled="busy" @click="submit">{{
          entering ? 'Enter rescue mode' : 'Exit rescue mode'
        }}</UButton>
      </template>
    </template>
  </UModal>
</template>
