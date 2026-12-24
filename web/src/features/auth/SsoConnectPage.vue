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
import { computed, nextTick, reactive, ref, useTemplateRef } from 'vue'
import { useRouter } from 'vue-router'
import { useQuery } from '@tanstack/vue-query'
import {
  type PublicKeyCredentialRequestOptionsJSON,
  startAuthentication,
} from '@simplewebauthn/browser'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import type { components } from '@/api/schema'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { setMe, useSession } from '@/lib/session'
import { safeNext } from '@/router/guards'
import OrDivider from './OrDivider.vue'
import { isCancel, passkeysUsable } from './passkey'

const router = useRouter()
const { manifest, me } = useSession()

const {
  data: pending,
  isPending,
  error: loadError,
} = useQuery({
  queryKey: ['sso', 'connect'],
  queryFn: async () => unwrap(await api.GET('/auth/sso/connect')),
  retry: false,
  gcTime: 0,
  staleTime: Infinity,
})

const form = reactive({ password: '', totp: '' })
const needsTotp = ref(false)
const busy = ref(false)
const error = ref<string | null>(null)
const totpInput = useTemplateRef<{ inputRef?: HTMLInputElement }>('totpInput')
const provider = computed(() => manifest.value?.sso?.name ?? 'single sign-on')
const passkey = computed(
  () => !!pending.value?.has_passkeys && passkeysUsable(manifest.value?.passkey_origin),
)
const back = computed(() => (me.value ? '/account' : '/login'))

async function connect(body: components['schemas']['SsoConnectInput']) {
  setMe(unwrap(await api.POST('/auth/sso/connect', { body })))
  await router.replace(safeNext(pending.value?.next) ?? '/')
}

async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = null
  try {
    await fn()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'totp_required' && !needsTotp.value) {
      needsTotp.value = true
      await nextTick()
      totpInput.value?.inputRef?.focus()
    } else if (e instanceof ApiError && e.code === 'invalid_credentials') {
      error.value = needsTotp.value ? 'Wrong password or code.' : 'Wrong password.'
    } else if (e instanceof ApiError && e.code === 'passkey_failed') {
      error.value = `That passkey isn't for ${pending.value?.email}.`
    } else if (!isCancel(e)) {
      error.value = errorMessage(e)
    }
  } finally {
    busy.value = false
  }
}

const withPassword = () =>
  run(() =>
    connect({
      password: form.password,
      ...(needsTotp.value ? { totp_code: form.totp.trim() } : {}),
    }),
  )

const withPasskey = () =>
  run(async () => {
    const begin = unwrap(await api.POST('/auth/passkey/begin'))
    const optionsJSON = begin.options as unknown as PublicKeyCredentialRequestOptionsJSON
    const credential = await startAuthentication({ optionsJSON })
    await connect({
      challenge_id: begin.challenge_id,
      credential: credential as unknown as Record<string, unknown>,
    })
  })
</script>

<template>
  <AuthLayout v-if="isPending" title="Connect your account">
    <p class="text-center text-sm text-muted">Loading…</p>
  </AuthLayout>
  <AuthLayout v-else-if="!pending" title="Connect your account">
    <div class="flex flex-col gap-4">
      <UAlert color="error" variant="subtle" :description="errorMessage(loadError)" />
      <UButton :to="back" block size="lg">Start again</UButton>
    </div>
  </AuthLayout>
  <AuthLayout
    v-else
    title="Connect your account"
    :description="`Confirm that the Nebla account ${pending.email} is yours. After that, ${provider} is all you need to log in.`"
  >
    <div class="flex flex-col gap-4">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <form
        v-if="pending.has_password"
        class="flex flex-col gap-4"
        novalidate
        @submit.prevent="withPassword"
      >
        <UFormField label="Nebla password" name="password">
          <UInput
            v-model="form.password"
            name="password"
            type="password"
            icon="i-lucide-lock-keyhole"
            autocomplete="current-password"
            class="w-full"
          />
        </UFormField>
        <UFormField v-if="needsTotp" label="Authentication code" name="totp_code">
          <UInput
            ref="totpInput"
            v-model="form.totp"
            name="totp_code"
            inputmode="numeric"
            autocomplete="one-time-code"
            maxlength="8"
            class="w-full"
          />
        </UFormField>
        <UButton type="submit" block size="lg" :loading="busy">Connect and continue</UButton>
      </form>
      <OrDivider v-if="pending.has_password && passkey" />
      <UButton
        v-if="passkey"
        block
        size="lg"
        color="neutral"
        variant="outline"
        icon="i-lucide-key-round"
        :disabled="busy"
        @click="withPasskey"
        >Use a passkey</UButton
      >
      <p v-if="!pending.has_password && !passkey" class="text-sm text-muted">
        This account has no password or passkey to confirm with. Ask your administrator to set a
        password for it.
      </p>
    </div>
    <template #after>
      <RouterLink :to="back" class="font-medium text-primary">Cancel</RouterLink>
    </template>
  </AuthLayout>
</template>
