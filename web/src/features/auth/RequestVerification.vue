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
import { ref } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'

const props = defineProps<{
  email?: string
  invite?: string
  pending?: boolean
  previousToken?: string
}>()
const address = ref('')
const sent = ref(0)
const busy = ref(false)
const error = ref('')

function useDifferentEmail() {
  sent.value = 0
  error.value = ''
}

async function request() {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    unwrap(
      await api.POST('/auth/request-verification', {
        body: {
          email: props.email ?? address.value.trim(),
          invite_token: props.invite,
          pending: props.pending || undefined,
          previous_token: props.previousToken,
        },
      }),
    )
    sent.value++
  } catch (e) {
    error.value =
      e instanceof ApiError && e.status === 503
        ? 'Couldn’t send the verification email. Try again later.'
        : errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <form class="flex flex-col gap-4" @submit.prevent="request">
    <UAlert v-if="error" color="error" variant="subtle" :description="error" />
    <div v-if="sent" role="status" class="text-center text-sm text-muted">
      <p class="mb-1 font-semibold text-highlighted">
        {{ sent === 1 ? 'Check your inbox' : 'Check your inbox again' }}
      </p>
      <p class="wrap-anywhere">
        Open the link sent to {{ email ?? address.trim() }} to continue. It expires in 24 hours.
      </p>
    </div>
    <p v-else-if="email" class="wrap-anywhere text-sm text-muted">
      <template v-if="pending">Use the link sent to {{ email }} or request a new one.</template>
      <template v-else>Verify {{ email }} before joining this project.</template>
    </p>
    <UFormField
      v-else
      label="Email"
      name="email"
      help="We’ll email you a link to finish creating your account."
    >
      <UInput
        v-model="address"
        name="email"
        type="email"
        autocomplete="email"
        icon="i-lucide-mail"
        class="w-full"
        required
        :disabled="busy"
      />
    </UFormField>
    <UButton block size="lg" type="submit" :loading="busy">{{
      sent || pending ? 'Resend verification email' : 'Send verification email'
    }}</UButton>
    <UButton
      v-if="sent && !email"
      block
      variant="ghost"
      color="neutral"
      :disabled="busy"
      @click="useDifferentEmail"
      >Use a different email</UButton
    >
  </form>
</template>
