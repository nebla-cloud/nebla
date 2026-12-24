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
import { watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import CopyField from '@/components/CopyField.vue'
import QrCode from '@/features/account/QrCode.vue'
import { useTotpEnrollment } from '@/features/account/totpEnrollment'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { useSession } from '@/lib/session'
import { safeNext } from '@/router/guards'

const route = useRoute()
const router = useRouter()
const qc = useQueryClient()
const { me, manifest, logout } = useSession()
const { enrollment, password, code, busy, error, grouped, run, enroll, verify } =
  useTotpEnrollment()

watch(
  () => !!me.value && !me.value.two_factor_setup_required,
  (done) => {
    if (done) void router.replace(safeNext(route.query.next) ?? '/')
  },
)

function logOut() {
  return run(async () => {
    await logout()
    qc.clear()
    await router.replace({ name: 'login', query: route.query })
  })
}
</script>

<template>
  <AuthLayout
    title="Set up two-factor"
    description="Your administrator requires it for this account."
  >
    <div class="flex flex-col gap-4">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <template v-if="enrollment">
        <p class="text-sm text-muted">
          Scan this code with your authenticator app, or type the key in by hand. Then enter the
          6-digit code it shows.
        </p>
        <QrCode :value="enrollment.otpauth_url" class="self-center" />
        <CopyField label="Key" :value="grouped" :copy-value="enrollment.secret" mono />
        <form class="flex flex-col gap-4" novalidate @submit.prevent="verify">
          <UFormField label="Authentication code" name="code">
            <UInput
              v-model="code"
              name="code"
              inputmode="numeric"
              autocomplete="one-time-code"
              maxlength="8"
              class="w-full"
            />
          </UFormField>
          <UButton type="submit" block size="lg" :loading="busy">Verify and continue</UButton>
        </form>
      </template>
      <form v-else class="flex flex-col gap-4" novalidate @submit.prevent="enroll">
        <UFormField label="Current password" name="password">
          <UInput
            v-model="password"
            icon="i-lucide-lock-keyhole"
            name="password"
            type="password"
            autocomplete="current-password"
            class="w-full"
          />
        </UFormField>
        <UButton type="submit" block size="lg" :loading="busy">Continue</UButton>
      </form>
    </div>
    <template #after>
      <p v-if="manifest?.passkey_origin" class="mb-2">
        Have a passkey? Log out, then sign in with it.
      </p>
      <p v-if="manifest?.sso && me?.sso_connected" class="mb-2">
        Or log out, then continue with {{ manifest.sso.name }}.
      </p>
      <button
        type="button"
        class="cursor-pointer font-medium text-primary"
        :disabled="busy"
        @click="logOut"
      >
        Log out
      </button>
    </template>
  </AuthLayout>
</template>
