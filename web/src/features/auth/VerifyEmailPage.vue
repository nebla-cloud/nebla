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
import { api } from '@/api/client'
import { errorMessage, unwrap } from '@/api/errors'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { resetSession } from '@/lib/session'
import RequestVerification from './RequestVerification.vue'
import { useVerificationLink } from './verification'

const link = useVerificationLink()
const busy = ref(false)
const confirmed = ref(false)
const error = ref('')

async function confirm() {
  if (!link.value.token || busy.value) return
  busy.value = true
  try {
    unwrap(
      await api.POST('/auth/verify-email', {
        body: { token: link.value.token, email: link.value.email },
      }),
    )
    resetSession()
    confirmed.value = true
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <AuthLayout
    v-if="confirmed"
    title="Email verified"
    description="You can now log in with this email address."
  >
    <UButton block size="lg" to="/login">Log in</UButton>
  </AuthLayout>
  <AuthLayout v-else title="Verify your email">
    <div class="flex flex-col gap-4">
      <template v-if="link.token && link.email && !error">
        <p class="text-center text-sm text-muted wrap-anywhere">
          Confirm that you want to use {{ link.email }} for your Nebla account.
        </p>
        <UButton block size="lg" :loading="busy" @click="confirm">Verify email address</UButton>
      </template>
      <template v-else>
        <UAlert
          color="error"
          variant="subtle"
          :description="error || 'Open the verification link in your email.'"
        />
        <RequestVerification
          v-if="link.email"
          :email="link.email"
          :previous-token="link.token"
          pending
        />
      </template>
    </div>
    <template #after
      ><RouterLink to="/login" class="font-medium text-primary">Back to login</RouterLink></template
    >
  </AuthLayout>
</template>
