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
import { computed, reactive, ref, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { ApiError, errorMessage } from '@/api/errors'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyField from '@/components/CopyField.vue'
import Panel from '@/components/Panel.vue'
import { type SsoSettings, useRemoveSso, useSaveSso, useSsoSettings } from './queries'

const toast = useToast()
const { data: settings, isPending, error: loadError } = useSsoSettings()
const save = useSaveSso()
const remove = useRemoveSso()

const form = reactive({
  name: '',
  issuer: '',
  client_id: '',
  client_secret: '',
  create_accounts: true,
  trust_email: false,
  only: false,
})
const error = ref('')
const secretError = ref('')
const removing = ref(false)

const plain = ['name', 'issuer', 'client_id', 'create_accounts', 'trust_email', 'only'] as const
const baseline = ref<SsoSettings>()
function load(s: SsoSettings) {
  baseline.value = s
  for (const k of plain) Object.assign(form, { [k]: s[k] })
  form.client_secret = ''
}
const dirty = computed(
  () =>
    !!baseline.value &&
    (form.client_secret !== '' || plain.some((k) => form[k] !== baseline.value![k])),
)
// A refetch must not wipe what someone is typing.
watch(
  settings,
  (s) => {
    if (s && !dirty.value) load(s)
  },
  { immediate: true },
)

const moved = computed(
  () =>
    !!settings.value?.configured &&
    form.issuer.trim().replace(/\/$/, '') !== settings.value.issuer.replace(/\/$/, ''),
)
// Another address or client is a different setup, which nobody has signed in with yet.
const tested = computed(
  () =>
    !!settings.value?.tested && !moved.value && form.client_id.trim() === settings.value.client_id,
)

async function submit() {
  error.value = secretError.value = ''
  try {
    load(
      await save.mutateAsync({
        name: form.name,
        issuer: form.issuer,
        client_id: form.client_id,
        ...(form.client_secret ? { client_secret: form.client_secret } : {}),
        create_accounts: form.create_accounts,
        trust_email: form.trust_email,
        only: form.only && tested.value,
      }),
    )
    toast.add({ title: 'Single sign-on saved', color: 'success' })
  } catch (e) {
    if (e instanceof ApiError && e.code === 'secret_required') secretError.value = errorMessage(e)
    else error.value = errorMessage(e)
  }
}

async function confirmRemove() {
  try {
    await remove.mutateAsync()
    if (settings.value) load(settings.value)
    removing.value = false
    toast.add({ title: 'Single sign-on is off', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <Panel title="Single sign-on">
    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="isPending || !settings" class="text-muted">Loading single sign-on…</p>
    <form v-else class="flex flex-col gap-4" novalidate @submit.prevent="submit">
      <p class="text-sm text-muted">
        Let people log in with your own OpenID Connect provider, like Authentik, Keycloak, Authelia
        or Pocket ID.
      </p>
      <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      <CopyField label="Callback address, to add in your provider" :value="settings.callback_url" />
      <div class="grid gap-4 sm:grid-cols-2">
        <UFormField label="Button name" name="sso_name" help="Shown as “Continue with …”.">
          <UInput v-model="form.name" name="sso_name" maxlength="40" class="w-full" />
        </UFormField>
        <UFormField label="Provider address" name="sso_issuer" help="Also called the issuer URL.">
          <UInput
            v-model="form.issuer"
            name="sso_issuer"
            type="url"
            placeholder="https://auth.example.com"
            class="w-full"
          />
        </UFormField>
        <UFormField label="Client ID" name="sso_client_id">
          <UInput
            v-model="form.client_id"
            name="sso_client_id"
            autocomplete="off"
            spellcheck="false"
            class="w-full"
          />
        </UFormField>
        <UFormField
          label="Client secret"
          name="sso_client_secret"
          :error="
            secretError ||
            (settings.needs_secret ? 'The saved secret can\'t be read. Enter it again.' : undefined)
          "
        >
          <UInput
            v-model="form.client_secret"
            name="sso_client_secret"
            type="password"
            autocomplete="off"
            :placeholder="settings.secret_set && !moved ? 'Saved. Leave empty to keep it.' : ''"
            class="w-full"
          />
        </UFormField>
      </div>
      <USwitch
        v-model="form.create_accounts"
        label="Create accounts for new people"
        description="Anyone your provider lets in gets an account the first time they log in. Allowed email domains still apply."
      />
      <USwitch
        v-model="form.trust_email"
        label="Trust this provider's email addresses"
        description="Turn on only if your provider doesn't mark addresses as verified and people can't change their own."
      />
      <USwitch
        :model-value="form.only && tested"
        :disabled="!tested"
        :ui="{ root: 'opacity-100' }"
        label="Only allow single sign-on"
        :description="
          tested
            ? 'Members can\'t use a password or passkey. Admins still can, so you can\'t be locked out.'
            : 'Save, then log in with it once before you turn this on.'
        "
        @update:model-value="form.only = $event"
      />
      <UAlert
        v-if="form.only && tested && !settings.only"
        color="warning"
        variant="subtle"
        description="Members who didn't log in with single sign-on will be signed out when you save this."
      />
      <UAlert
        v-if="moved"
        color="warning"
        variant="subtle"
        description="People have to connect their accounts again after you change the provider. Accounts without a password need one from you first."
      />
      <p class="text-sm text-muted">
        Logging in this way counts as two-factor. Nebla can't check that your provider asks for it.
      </p>
      <div class="flex flex-wrap gap-2">
        <UButton type="submit" :disabled="!dirty" :loading="save.isPending.value"
          >Save single sign-on</UButton
        >
        <UButton
          v-if="settings.configured"
          color="error"
          variant="ghost"
          :disabled="save.isPending.value"
          @click="removing = true"
          >Remove</UButton
        >
      </div>
    </form>
    <ConfirmDialog
      v-model:open="removing"
      title="Remove single sign-on?"
      body="Nobody can log in with it any more. Accounts stay, but people without a password need one from you."
      confirm-label="Remove"
      danger
      :loading="remove.isPending.value"
      @confirm="confirmRemove"
    />
  </Panel>
</template>
