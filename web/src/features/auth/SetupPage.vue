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
import { useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { api } from '@/api/client'
import { errorMessage, unwrap } from '@/api/errors'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { useSession } from '@/lib/session'

const router = useRouter()
const session = useSession()

const form = reactive({ name: '', email: '', password: '' })
const busy = ref(false)
const error = ref<string | null>(null)

async function submit() {
  if (busy.value) return
  if (!form.name.trim() || !form.email.trim() || !form.password) {
    error.value = 'Fill in your name, email and password.'
    return
  }
  busy.value = true
  error.value = null
  try {
    unwrap(
      await api.POST('/setup', {
        body: { name: form.name.trim(), email: form.email.trim(), password: form.password },
      }),
    )
    unwrap(
      await api.POST('/auth/login', {
        body: { email: form.email.trim(), password: form.password },
      }),
    )
    await session.refresh()
    await router.replace('/')
  } catch (e) {
    error.value = errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthLayout
    title="Create the admin account"
    description="You're the first person here, so this account becomes the panel admin."
  >
    <form class="flex flex-col gap-4" novalidate @submit.prevent="submit">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <UFormField label="Name" name="name">
        <UInput
          icon="i-lucide-user"
          v-model="form.name"
          name="name"
          autocomplete="name"
          required
          class="w-full"
        />
      </UFormField>
      <UFormField label="Email" name="email">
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
      <UFormField label="Password" name="password">
        <UInput
          icon="i-lucide-lock-keyhole"
          v-model="form.password"
          name="password"
          type="password"
          autocomplete="new-password"
          required
          class="w-full"
        />
      </UFormField>
      <UButton type="submit" block size="lg" :loading="busy">Create account</UButton>
    </form>
  </AuthLayout>
</template>
