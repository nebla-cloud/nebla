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
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInputTags from '@nuxt/ui/components/InputTags.vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import ChoiceCard from '@/components/ChoiceCard.vue'
import Panel from '@/components/Panel.vue'
import { errorMessage } from '@/api/errors'
import SsoPanel from './SsoPanel.vue'
import { useSession } from '@/lib/session'
import {
  type AdminSettings,
  type AdminSettingsInput,
  useAdminSettings,
  useSaveSettings,
} from './queries'

const toast = useToast()
const router = useRouter()
const { me, manifest } = useSession()
const { data: settings, isPending, error: loadError } = useAdminSettings()
const save = useSaveSettings()

// Follows the pending value while saving, so a failed save snaps back.
const signup = computed(() =>
  save.isPending.value ? save.variables.value!.self_signup : (settings.value?.self_signup ?? false),
)

async function toggle(on: boolean) {
  try {
    await save.mutateAsync({ self_signup: on })
    toast.add({ title: on ? 'Sign-ups are on' : 'Sign-ups are off', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
  }
}

function saveOne(change: Partial<AdminSettingsInput>) {
  return save.mutateAsync({ self_signup: settings.value?.self_signup ?? false, ...change })
}

const domains = ref<string[]>([])
const domainError = ref<string>()
watch(
  () => settings.value?.signup_domains,
  (v) => (domains.value = [...(v ?? [])]),
  { immediate: true },
)
const domainsChanged = computed(
  () => domains.value.join() !== (settings.value?.signup_domains ?? []).join(),
)

async function saveDomains() {
  domainError.value = undefined
  try {
    domains.value = [...(await saveOne({ signup_domains: domains.value })).signup_domains]
    toast.add({ title: 'Allowed email domains saved', color: 'success' })
  } catch (e) {
    domainError.value = errorMessage(e)
  }
}

type Rule = AdminSettings['require_two_factor']
const rules: { value: Rule; label: string; description: string }[] = [
  { value: 'off', label: 'Off', description: 'People choose for themselves.' },
  { value: 'admins', label: 'Admins', description: 'Only panel admins need it.' },
  { value: 'everyone', label: 'Everyone', description: 'Every account needs it.' },
]
const rule = ref<Rule>('off')
watch(
  () => settings.value?.require_two_factor,
  (v) => (rule.value = v ?? 'off'),
  { immediate: true },
)
const ruleChanged = computed(() => rule.value !== settings.value?.require_two_factor)
const holdsMe = computed(() => ruleChanged.value && rule.value !== 'off' && !me.value?.totp_enabled)

async function saveRule() {
  try {
    await saveOne({ require_two_factor: rule.value })
    toast.add({ title: 'Two-factor rule saved', color: 'success' })
  } catch (e) {
    toast.add({ title: errorMessage(e), color: 'error' })
    return
  }
  if (me.value?.two_factor_setup_required) {
    const next = router.currentRoute.value.fullPath
    await router.replace({ name: 'two-factor-setup', query: { next } })
  }
}
</script>

<template>
  <UAlert v-if="loadError" color="error" variant="subtle" :description="errorMessage(loadError)" />
  <p v-else-if="isPending" class="text-muted">Loading settings…</p>
  <div v-else class="flex flex-col gap-4">
    <Panel title="Sign-ups">
      <USwitch
        :model-value="signup"
        :disabled="save.isPending.value"
        label="Let anyone create an account"
        description="When off, people join only through an invite from a project owner or an account you create."
        @update:model-value="toggle"
      />
    </Panel>

    <Panel title="Allowed email domains">
      <form class="flex flex-col items-start gap-3" novalidate @submit.prevent="saveDomains">
        <UFormField
          label="Domains"
          name="signup_domains"
          class="w-full"
          help="Every new account must use one of these, including invites and accounts you create. Leave empty to allow any."
          :error="domainError"
        >
          <UInputTags
            v-model="domains"
            name="signup_domains"
            placeholder="example.com"
            delimiter=","
            add-on-paste
            add-on-blur
            autocapitalize="none"
            spellcheck="false"
            class="w-full"
          />
        </UFormField>
        <UAlert
          v-if="domains.length && !manifest?.email_verification"
          color="warning"
          variant="subtle"
        >
          <template #description>
            Email isn't set up, so addresses aren't verified. Anyone could sign up with an address
            on these domains.
            <RouterLink to="/admin/settings/email" class="font-medium underline"
              >Set up email</RouterLink
            >
          </template>
        </UAlert>
        <UButton type="submit" :disabled="!domainsChanged || save.isPending.value"
          >Save domains</UButton
        >
      </form>
    </Panel>

    <Panel title="Required two-factor">
      <form class="flex flex-col items-start gap-3" novalidate @submit.prevent="saveRule">
        <fieldset class="grid w-full gap-2.5 sm:grid-cols-3">
          <legend class="sr-only">Who needs two-factor</legend>
          <ChoiceCard
            v-for="r in rules"
            :key="r.value"
            v-model="rule"
            type="radio"
            name="require_two_factor"
            :value="r.value"
          >
            {{ r.label }}
            <template #meta>{{ r.description }}</template>
          </ChoiceCard>
        </fieldset>
        <p class="text-sm text-muted">
          Signing in with a passkey or single sign-on counts. API tokens keep working.
        </p>
        <UAlert
          v-if="holdsMe"
          color="warning"
          variant="subtle"
          description="You don't have an authenticator app yet. Unless you signed in with a passkey, you'll be asked to set one up as soon as you save this."
        />
        <UButton type="submit" :disabled="!ruleChanged || save.isPending.value">Save rule</UButton>
      </form>
    </Panel>

    <SsoPanel />
  </div>
</template>
