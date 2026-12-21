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
import { RouterLink, useRoute, useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { setMe } from '@/lib/session'

const route = useRoute()
const router = useRouter()
const toast = useToast()

// Read once from the raw fragment, so it never reaches a request URL, and stays put while we navigate away.
const token = new URLSearchParams(route.fullPath.split('#')[1] ?? '').get('token') ?? ''

const password = ref('')
const busy = ref(false)
const expired = ref(!token)
const error = ref<string | null>(null)
const passwordError = ref<string | null>(null)

async function submit() {
  if (busy.value) return
  error.value = null
  passwordError.value = null
  if (password.value.length < 10) {
    passwordError.value = 'Use at least 10 characters for the password.'
    return
  }
  busy.value = true
  try {
    unwrap(await api.POST('/auth/password/reset', { body: { token, password: password.value } }))
    // The server ended every session of this user, so drop ours before showing the login page.
    setMe(null)
    toast.add({ title: 'Password changed. Log in with your new password.', color: 'success' })
    await router.replace('/login')
  } catch (e) {
    if (e instanceof ApiError && e.code === 'invalid_reset_token') expired.value = true
    else error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthLayout title="Choose a new password">
    <div v-if="expired" class="flex flex-col gap-4">
      <UAlert
        color="error"
        variant="subtle"
        description="This link has expired or was already used."
      />
      <UButton block size="lg" :to="{ name: 'forgot-password' }">Request another link</UButton>
    </div>
    <form v-else class="flex flex-col gap-4" novalidate @submit.prevent="submit">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <UFormField
        label="New password"
        name="password"
        hint="At least 10 characters"
        :error="passwordError || undefined"
      >
        <UInput
          icon="i-lucide-lock-keyhole"
          v-model="password"
          name="password"
          type="password"
          autocomplete="new-password"
          required
          class="w-full"
        />
      </UFormField>
      <UButton type="submit" block size="lg" :loading="busy">Change password</UButton>
    </form>
    <template #after>
      <RouterLink :to="{ name: 'login' }" class="font-medium text-primary"
        >Back to log in</RouterLink
      >
    </template>
  </AuthLayout>
</template>
