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
import { ref, watch } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyField from '@/components/CopyField.vue'

// Open while there is a secret; closing forgets it.
const secret = defineModel<string | null>({ required: true })
const copied = ref(false)
const confirmOpen = ref(false)

watch(secret, () => {
  copied.value = false
  confirmOpen.value = false
})

function requestClose(open: boolean) {
  if (open) return
  if (copied.value) secret.value = null
  else confirmOpen.value = true
}
</script>

<template>
  <UModal
    :open="secret !== null"
    title="Signing secret"
    description="Your tool uses it to check that a message came from Nebla."
    @update:open="requestClose"
  >
    <template #body>
      <div v-if="secret" class="flex flex-col gap-4">
        <CopyField :value="secret" label="Your signing secret" mono @copied="copied = true" />
        <p class="text-sm font-semibold text-highlighted">You won't see it again.</p>
      </div>
    </template>
    <template #footer>
      <div class="flex w-full justify-end">
        <UButton @click="requestClose(false)">Done</UButton>
      </div>
    </template>
  </UModal>
  <ConfirmDialog
    v-model:open="confirmOpen"
    title="Close without copying?"
    body="You won't be able to see this secret again, but you can replace it with a new one."
    confirm-label="Close anyway"
    danger
    @confirm="secret = null"
  />
</template>
