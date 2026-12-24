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
import { computed, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { api, reportUnauthorized } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import type { InvitePreview } from '@/api/types'
import AuthLayout from '@/layouts/AuthLayout.vue'
import OrDivider from './OrDivider.vue'
import RequestVerification from './RequestVerification.vue'
import SsoButton from './SsoButton.vue'
import { ssoErrorText } from './sso'
import { useVerificationLink } from './verification'
import { roleLabel } from '@/lib/roles'
import { useSession } from '@/lib/session'

const route = useRoute()
const router = useRouter()
const qc = useQueryClient()
const link = useVerificationLink()
const { me, refresh, logout, manifest } = useSession()

const token = computed(() => String(route.params.token))
const preview = useQuery({
  queryKey: computed(() => ['invite', token.value]),
  queryFn: async (): Promise<InvitePreview> =>
    unwrap(await api.GET('/invites/{token}', { params: { path: { token: token.value } } })),
  retry: false,
})

const gone = computed(
  () => preview.error.value instanceof ApiError && preview.error.value.status === 404,
)
const invite = computed(() => preview.data.value)
const sameEmail = computed(
  () =>
    !!me.value &&
    !!invite.value &&
    me.value.email.toLowerCase() === invite.value.email.toLowerCase(),
)

const offerSso = computed(
  () =>
    !me.value &&
    !!manifest.value?.sso &&
    !manifest.value.sso.only &&
    !invite.value?.account_exists &&
    !invite.value?.email_domain_blocked,
)
const form = reactive({ name: '', password: '' })
const busy = ref(false)
const error = ref<string | null>(ssoErrorText(route.query.sso_error))
const ssoOnly = computed(() => !!manifest.value?.sso?.only)

async function accept(body?: { name: string; password: string; verification_token?: string }) {
  if (busy.value) return
  error.value = null
  if (body && body.password.length < 10) {
    error.value = 'Use at least 10 characters for the password.'
    return
  }
  busy.value = true
  try {
    const project = unwrap(
      await api.POST('/invites/{token}/accept', {
        params: { path: { token: token.value } },
        body,
      }),
    )
    if (body) await refresh()
    await qc.invalidateQueries({ queryKey: ['projects'] })
    await router.replace(`/p/${project.id}/servers`)
  } catch (e) {
    if (e instanceof ApiError && e.code === 'already_member') {
      await router.replace('/')
    } else if (
      e instanceof ApiError &&
      (e.code === 'unauthorized' || e.code === 'login_required')
    ) {
      reportUnauthorized()
    } else {
      error.value = errorMessage(e)
    }
  } finally {
    busy.value = false
  }
}

function roleCopy(r: InvitePreview['role']): string {
  if (r === 'read_only') return 'with read-only access'
  return `as ${r === 'owner' || r === 'admin' ? 'an' : 'a'} ${roleLabel(r).toLowerCase()}`
}

async function logOut() {
  await logout()
  qc.clear()
}

function create() {
  return accept({
    name: form.name.trim(),
    password: form.password,
    verification_token: link.value.token,
  })
}
</script>

<template>
  <AuthLayout v-if="preview.isPending.value" title="Invite">
    <p class="text-sm text-muted">Loading invite</p>
  </AuthLayout>

  <AuthLayout v-else-if="!invite" title="Invite">
    <UAlert
      color="error"
      variant="subtle"
      :description="
        gone
          ? 'This invite link no longer works. Ask for a new one.'
          : errorMessage(preview.error.value)
      "
    />
  </AuthLayout>

  <AuthLayout
    v-else-if="me && !sameEmail"
    title="Wrong account"
    :description="`This invite is for ${invite.email}. You're logged in as ${me.email}.`"
  >
    <UButton block color="neutral" variant="outline" @click="logOut">Log out</UButton>
  </AuthLayout>

  <AuthLayout
    v-else
    :title="`Join ${invite.project_name}`"
    :description="`${invite.inviter_name} invited you ${roleCopy(invite.role)}.`"
  >
    <div class="flex flex-col gap-4">
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <UButton v-if="me" block size="lg" :loading="busy" @click="accept()">Join</UButton>
      <UButton
        v-else-if="invite.account_exists"
        block
        size="lg"
        :to="{ name: 'login', query: { next: `/invite/${token}` } }"
      >
        Log in to accept
      </UButton>
      <SsoButton
        v-else-if="ssoOnly && !invite.email_domain_blocked"
        primary
        :next="`/invite/${token}`"
      />
      <RequestVerification
        v-else-if="invite.can_create_account && manifest?.email_verification && !link.token"
        :key="token"
        :email="invite.email"
        :invite="token"
      />
      <form
        v-else-if="invite.can_create_account"
        class="flex flex-col gap-4"
        novalidate
        @submit.prevent="create"
      >
        <RouterLink
          v-if="error && link.token"
          :to="route.path"
          class="text-sm font-medium text-primary"
          >Request a new verification link</RouterLink
        >
        <UFormField label="Email" name="email">
          <UInput
            icon="i-lucide-mail"
            :model-value="invite.email"
            name="email"
            disabled
            class="w-full"
          />
        </UFormField>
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
        <UFormField label="Password" name="password" hint="At least 10 characters">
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
        <UButton type="submit" block size="lg" :loading="busy">Create account and join</UButton>
      </form>
      <p v-else-if="invite.email_domain_blocked" class="text-sm text-muted">
        New accounts are limited to certain email domains, and {{ invite.email }} isn't in one of
        them. Ask the person who invited you to use a different address.
      </p>
      <p v-else class="text-sm text-muted">
        Ask the person who invited you to have an admin create your account.
      </p>
      <template v-if="offerSso">
        <OrDivider />
        <SsoButton :next="`/invite/${token}`" :disabled="busy" />
      </template>
    </div>
  </AuthLayout>
</template>
