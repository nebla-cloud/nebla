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
import { computed, nextTick, reactive, ref, useTemplateRef, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import Panel from '@/components/Panel.vue'
import { useSession } from '@/lib/session'
import { selectClass } from '@/lib/ui'
import {
  type EmailSettings,
  type EmailSettingsInput,
  useEmailSettings,
  useRemoveEmail,
  useSaveEmail,
  useTestEmail,
} from './queries'

type Security = EmailSettings['security']

const defaultPort: Record<Security, number> = { starttls: 587, tls: 465, none: 25 }
const securityLabels: Record<Security, string> = {
  starttls: 'STARTTLS',
  tls: 'TLS',
  none: 'None',
}
const fromPlaceholder = `nebla@${location.hostname}`

const toast = useToast()
const { me } = useSession()
const { data: settings, isPending, error: loadError } = useEmailSettings()
const save = useSaveEmail()
const remove = useRemoveEmail()
const test = useTestEmail()

const form = reactive({
  host: '',
  port: 587,
  security: 'starttls' as Security,
  username: '',
  from: '',
  password: '',
})
// The port follows the security choice until someone edits it.
const portTouched = ref(false)
// Replace was pressed, so the password input is open.
const replacing = ref(false)
const testError = ref('')
const removing = ref(false)
const passwordField = useTemplateRef<{ $el: HTMLElement }>('passwordField')

watch(
  settings,
  (s) => {
    if (!s) return
    form.host = s.host
    form.port = s.port
    form.security = s.security
    form.username = s.username
    form.from = s.from
    form.password = ''
    replacing.value = false
    portTouched.value = s.port !== defaultPort[s.security]
  },
  { immediate: true },
)

function setSecurity(v: Security) {
  form.security = v
  if (!portTouched.value) form.port = defaultPort[v]
}

function setPort(v: string | number) {
  form.port = Number(v) || 0
  portTouched.value = true
}

// The server won't reuse the saved password for a different server or username.
const moved = computed(() => {
  const s = settings.value
  return (
    !!s &&
    (form.host !== s.host ||
      form.port !== s.port ||
      form.security !== s.security ||
      form.username !== s.username)
  )
})
const savedPassword = computed(() => settings.value?.password_set ?? false)
const passwordOpen = computed(
  () => !savedPassword.value || replacing.value || moved.value || !!settings.value?.needs_password,
)

const source = computed(() => {
  const s = settings.value
  if (!s) return ''
  if (s.needs_password) return "The saved password can't be read. Enter it again."
  if (s.source === 'panel') return 'Using the settings saved here.'
  if (s.source === 'env') return 'Using PANEL_SMTP_URL. Saving here replaces it.'
  return "Email isn't set up, so invites and password resets aren't sent."
})

const resetLabel = computed(() =>
  settings.value?.env_available ? 'Reset to default' : 'Remove email settings',
)

function body(): EmailSettingsInput {
  return {
    host: form.host,
    port: form.port,
    security: form.security,
    username: form.username,
    from: form.from,
    ...(passwordOpen.value && form.password !== '' ? { password: form.password } : {}),
  }
}

async function replace() {
  replacing.value = true
  await nextTick()
  passwordField.value?.$el.querySelector('input')?.focus()
}

async function submit() {
  testError.value = ''
  try {
    await save.mutateAsync(body())
    form.password = ''
    replacing.value = false
    // The typed password has no business staying in the mutation cache.
    save.reset()
    toast.add({ title: 'Email settings saved', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}

async function sendTest() {
  testError.value = ''
  try {
    await test.mutateAsync(body())
    toast.add({ title: `Test email sent to ${me.value?.email ?? 'you'}`, color: 'success' })
  } catch (e) {
    testError.value = errorMessage(e)
  } finally {
    test.reset()
  }
}

async function confirmRemove() {
  try {
    await remove.mutateAsync()
    removing.value = false
    toast.add({ title: 'Email settings removed', color: 'success' })
  } catch (e) {
    removing.value = false
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}
</script>

<template>
  <UAlert v-if="loadError" color="error" variant="subtle" :description="errorMessage(loadError)" />
  <p v-else-if="isPending" class="text-muted">Loading settings…</p>
  <Panel v-else title="Email">
    <p class="text-sm text-muted">{{ source }}</p>
    <p class="mt-1 text-sm text-muted">
      While email is set up, new accounts must verify their address.
    </p>

    <form class="mt-4 flex flex-col gap-4" novalidate @submit.prevent="submit">
      <div class="grid gap-4 sm:grid-cols-[1fr_8rem]">
        <UFormField label="Host" name="host">
          <UInput v-model="form.host" name="host" class="w-full" autocomplete="off" />
        </UFormField>
        <UFormField label="Port" name="port">
          <UInput
            :model-value="form.port"
            name="port"
            type="number"
            class="w-full"
            @update:model-value="setPort"
          />
        </UFormField>
      </div>

      <div class="flex flex-col gap-1.5">
        <label for="email-security" class="text-sm font-medium text-highlighted">Security</label>
        <select
          id="email-security"
          name="security"
          :value="form.security"
          :class="selectClass"
          @change="setSecurity(($event.target as HTMLSelectElement).value as Security)"
        >
          <option v-for="(label, value) in securityLabels" :key="value" :value="value">
            {{ label }}
          </option>
        </select>
      </div>

      <UFormField label="Username" name="username">
        <UInput v-model="form.username" name="username" class="w-full" autocomplete="off" />
      </UFormField>

      <UFormField
        ref="passwordField"
        label="Password"
        name="password"
        :hint="
          moved && savedPassword
            ? 'Enter the password again for a different server or username.'
            : undefined
        "
      >
        <UInput
          v-if="passwordOpen"
          v-model="form.password"
          name="password"
          type="password"
          class="w-full"
          autocomplete="new-password"
        />
        <div v-else class="flex items-center gap-3">
          <span class="text-sm text-highlighted">Saved</span>
          <UButton color="neutral" variant="outline" size="sm" @click="replace">Replace</UButton>
        </div>
      </UFormField>

      <UFormField label="From" name="from">
        <UInput
          v-model="form.from"
          name="from"
          type="email"
          class="w-full"
          autocomplete="off"
          :placeholder="fromPlaceholder"
        />
      </UFormField>

      <UAlert
        v-if="testError"
        color="error"
        variant="subtle"
        role="alert"
        :description="testError"
      />

      <div class="flex flex-wrap items-center gap-2">
        <UButton type="submit" :loading="save.isPending.value" :disabled="test.isPending.value">
          Save
        </UButton>
        <UButton
          color="neutral"
          variant="outline"
          :loading="test.isPending.value"
          :disabled="save.isPending.value"
          @click="sendTest"
        >
          Send test email
        </UButton>
        <UButton
          v-if="settings?.source === 'panel'"
          color="error"
          variant="ghost"
          class="sm:ml-auto"
          @click="removing = true"
        >
          {{ resetLabel }}
        </UButton>
      </div>
    </form>

    <ConfirmDialog
      v-model:open="removing"
      :title="`${resetLabel}?`"
      :body="
        settings?.env_available
          ? 'The panel goes back to PANEL_SMTP_URL.'
          : 'Invites and password resets stop being sent until email is set up again.'
      "
      :confirm-label="resetLabel"
      danger
      :loading="remove.isPending.value"
      @confirm="confirmRemove"
    />
  </Panel>
</template>
