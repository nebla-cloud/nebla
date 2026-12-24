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
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, useTemplateRef } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import {
  type PublicKeyCredentialRequestOptionsJSON,
  WebAuthnAbortService,
  browserSupportsWebAuthnAutofill,
  startAuthentication,
} from '@simplewebauthn/browser'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { isCancel, passkeysUsable } from '@/features/auth/passkey'
import OrDivider from './OrDivider.vue'
import RequestVerification from './RequestVerification.vue'
import SsoButton from './SsoButton.vue'
import { ssoErrorText } from './sso'
import { safeNext } from '@/router/guards'
import { setMe, useSession } from '@/lib/session'

const route = useRoute()
const router = useRouter()
const { manifest } = useSession()

const form = reactive({ email: '', password: '', totp: '' })
const pendingEmail = ref('')
const needsTotp = ref(false)
const showPassword = ref(false)
const busy = ref(false)
const error = ref<string | null>(ssoErrorText(route.query.sso_error))
// While only single sign-on is allowed, the password form is for admins and stays out of the way.
const adminSignIn = ref(false)
const ssoOnly = computed(() => !!manifest.value?.sso?.only && !adminSignIn.value)
const totpInput = useTemplateRef<{ inputRef?: HTMLInputElement }>('totpInput')

const passkeys = computed(() => passkeysUsable(manifest.value?.passkey_origin))
const failedText = "That passkey didn't work. Try again, or log in with your password."
// Challenges live 5 minutes; refresh the autofill one after 4.
const STALE_MS = 4 * 60 * 1000
let active = true
let autofill = false
let condGen = 0
let condIssuedAt = 0

async function finishLogin(user: Parameters<typeof setMe>[0]) {
  setMe(user)
  await router.replace(safeNext(route.query.next) ?? '/')
}

async function verify(challengeId: string, credential: unknown) {
  const user = unwrap(
    await api.POST('/auth/passkey/finish', {
      body: {
        challenge_id: challengeId,
        credential: credential as Record<string, unknown>,
      },
    }),
  )
  if (!active) return false
  await finishLogin(user)
  return true
}

function armAutofill() {
  if (!active || busy.value || !autofill) return
  condIssuedAt = 0
  void conditionalLogin(++condGen)
}

async function conditionalLogin(gen: number) {
  const current = () => active && gen === condGen && !busy.value
  try {
    const begin = unwrap(await api.POST('/auth/passkey/begin'))
    if (!current()) return
    condIssuedAt = Date.now()
    const optionsJSON = begin.options as unknown as PublicKeyCredentialRequestOptionsJSON
    const credential = await startAuthentication({ optionsJSON, useBrowserAutofill: true })
    if (!active) return
    await verify(begin.challenge_id, credential)
  } catch (e) {
    if (!current()) return
    if (isCancel(e)) {
      armAutofill()
    } else if (e instanceof ApiError && e.code === 'passkey_failed') {
      error.value = failedText
      armAutofill()
    } else if (e instanceof ApiError && e.code === 'email_verification_required') {
      error.value = errorMessage(e)
      armAutofill()
    }
  }
}

async function buttonLogin() {
  if (busy.value) return
  busy.value = true
  error.value = null
  let done = false
  try {
    const begin = unwrap(await api.POST('/auth/passkey/begin'))
    if (!active) return
    const optionsJSON = begin.options as unknown as PublicKeyCredentialRequestOptionsJSON
    const credential = await startAuthentication({ optionsJSON })
    if (!active) return
    done = await verify(begin.challenge_id, credential)
  } catch (e) {
    if (isCancel(e) || !active) return
    if (e instanceof ApiError && e.code === 'passkey_failed') {
      error.value = failedText
    } else {
      error.value = errorMessage(e)
    }
  } finally {
    busy.value = false
    if (!done) armAutofill()
  }
}

function refreshIfStale() {
  if (document.visibilityState === 'hidden' || !active || busy.value || !autofill) return
  if (!condIssuedAt || Date.now() - condIssuedAt <= STALE_MS) return
  WebAuthnAbortService.cancelCeremony()
  armAutofill()
}

onMounted(async () => {
  document.addEventListener('visibilitychange', refreshIfStale)
  window.addEventListener('focus', refreshIfStale)
  autofill = !ssoOnly.value && passkeys.value && (await browserSupportsWebAuthnAutofill())
  armAutofill()
})

onBeforeUnmount(() => {
  active = false
  document.removeEventListener('visibilitychange', refreshIfStale)
  window.removeEventListener('focus', refreshIfStale)
  WebAuthnAbortService.cancelCeremony()
})

async function showAdminSignIn() {
  adminSignIn.value = true
  error.value = null
  autofill = passkeys.value && (await browserSupportsWebAuthnAutofill())
  armAutofill()
}

async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = null
  try {
    const body = needsTotp.value
      ? { email: form.email, password: form.password, totp_code: form.totp.trim() }
      : { email: form.email, password: form.password }
    const user = unwrap(await api.POST('/auth/login', { body }))
    setMe(user)
    await router.replace(safeNext(route.query.next) ?? '/')
  } catch (e) {
    if (e instanceof ApiError && e.code === 'email_verification_required') {
      pendingEmail.value = form.email.trim()
      form.password = ''
    } else if (e instanceof ApiError && e.code === 'totp_required' && !needsTotp.value) {
      needsTotp.value = true
      showPassword.value = false
      await nextTick()
      totpInput.value?.inputRef?.focus()
    } else {
      error.value = errorMessage(e)
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthLayout v-if="pendingEmail" title="Verify your email">
    <RequestVerification :email="pendingEmail" pending />
    <template #after
      ><UButton variant="link" @click="pendingEmail = ''">Back to login</UButton></template
    >
  </AuthLayout>
  <AuthLayout
    v-else
    title="Welcome back"
    :description="
      needsTotp ? 'Enter the 6-digit code from your authenticator app.' : 'Log in to your console'
    "
  >
    <div v-if="ssoOnly" class="flex flex-col gap-4">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <SsoButton primary :next="safeNext(route.query.next)" />
    </div>
    <form v-else class="flex flex-col gap-4" novalidate @submit.prevent="submit">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <UFormField label="Email" name="email">
        <UInput
          v-model="form.email"
          name="email"
          type="email"
          icon="i-lucide-mail"
          placeholder="you@example.com"
          :autocomplete="passkeys ? 'username webauthn' : 'username'"
          required
          class="w-full"
          :disabled="needsTotp"
        />
      </UFormField>
      <UFormField label="Password" name="password">
        <UInput
          v-model="form.password"
          name="password"
          icon="i-lucide-lock-keyhole"
          :type="showPassword ? 'text' : 'password'"
          autocomplete="current-password"
          required
          class="w-full"
          :disabled="needsTotp"
        >
          <template v-if="!needsTotp" #trailing>
            <UButton
              type="button"
              color="neutral"
              variant="link"
              :aria-label="showPassword ? 'Hide password' : 'Show password'"
              :icon="showPassword ? 'i-lucide-eye-off' : 'i-lucide-eye'"
              @click="showPassword = !showPassword"
            />
          </template>
        </UInput>
      </UFormField>
      <UFormField v-if="needsTotp" label="Authentication code" name="totp_code">
        <UInput
          ref="totpInput"
          v-model="form.totp"
          name="totp_code"
          inputmode="numeric"
          autocomplete="one-time-code"
          maxlength="8"
          required
          class="w-full"
        />
      </UFormField>
      <UButton
        type="submit"
        trailing-icon="i-lucide-arrow-right"
        :ui="{ trailingIcon: 'ms-0' }"
        block
        size="lg"
        :loading="busy"
        >Log in</UButton
      >
      <template v-if="(passkeys || manifest?.sso) && !needsTotp">
        <OrDivider data-passkey-divider />
        <SsoButton :next="safeNext(route.query.next)" :disabled="busy" />
        <UButton
          v-if="passkeys"
          type="button"
          block
          size="lg"
          color="neutral"
          variant="outline"
          icon="i-lucide-key-round"
          :disabled="busy"
          @click="buttonLogin"
          >Log in with a passkey</UButton
        >
      </template>
    </form>
    <template
      v-if="ssoOnly || manifest?.signup_enabled || (manifest?.password_reset_enabled && !needsTotp)"
      #after
    >
      <button
        v-if="ssoOnly"
        type="button"
        class="cursor-pointer font-medium text-primary"
        @click="showAdminSignIn"
      >
        Admin sign-in
      </button>
      <div v-else class="flex flex-col gap-2">
        <span v-if="manifest?.signup_enabled">
          New here?
          <RouterLink
            :to="{ name: 'signup' }"
            class="nb-gradient-underline pb-0.5 font-semibold text-primary"
            >Create an account</RouterLink
          >
        </span>
        <RouterLink
          v-if="manifest?.password_reset_enabled && !needsTotp"
          :to="{ name: 'forgot-password' }"
          class="font-medium text-primary"
          >Forgot password?</RouterLink
        >
      </div>
    </template>
  </AuthLayout>
</template>
