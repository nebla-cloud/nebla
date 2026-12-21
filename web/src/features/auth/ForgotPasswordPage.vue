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
import { reactive, ref } from 'vue'
import { RouterLink } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import AuthLayout from '@/layouts/AuthLayout.vue'

const form = reactive({ email: '' })
const busy = ref(false)
const sent = ref(false)
const error = ref<string | null>(null)
const emailError = ref<string | null>(null)

async function submit() {
  if (busy.value) return
  error.value = null
  emailError.value = null
  busy.value = true
  try {
    unwrap(await api.POST('/auth/password/forgot', { body: { email: form.email.trim() } }))
    sent.value = true
  } catch (e) {
    if (e instanceof ApiError && e.status === 422) emailError.value = errorMessage(e)
    else error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthLayout
    title="Forgot your password?"
    :description="
      sent ? undefined : 'Enter your email and we\'ll send you a link to choose a new one.'
    "
  >
    <p v-if="sent" role="status" class="text-center text-sm text-toned">
      If that email has an account, we've sent a link. It works for one hour.
    </p>
    <form v-else class="flex flex-col gap-4" novalidate @submit.prevent="submit">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <UFormField label="Email" name="email" :error="emailError || undefined">
        <UInput
          icon="i-lucide-mail"
          v-model="form.email"
          name="email"
          type="email"
          autocomplete="username"
          required
          class="w-full"
        />
      </UFormField>
      <UButton type="submit" block size="lg" :loading="busy">Send reset link</UButton>
    </form>
    <template #after>
      <RouterLink :to="{ name: 'login' }" class="font-medium text-primary"
        >Back to log in</RouterLink
      >
    </template>
  </AuthLayout>
</template>
