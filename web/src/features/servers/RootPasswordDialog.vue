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
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import type { AppLogin } from './app'
import RootPasswordReveal from './RootPasswordReveal.vue'

defineProps<{ password: string; app?: AppLogin | null }>()
const emit = defineEmits<{ done: [] }>()
const open = defineModel<boolean>('open', { default: false })

function done() {
  open.value = false
  emit('done')
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="app ? (password ? 'New passwords' : `New ${app.name} password`) : 'New root password'"
    :dismissible="false"
    :close="false"
  >
    <template #body>
      <RootPasswordReveal :password="password" :app="app" />
    </template>
    <template #footer>
      <div class="flex w-full justify-end">
        <UButton @click="done">Done</UButton>
      </div>
    </template>
  </UModal>
</template>
