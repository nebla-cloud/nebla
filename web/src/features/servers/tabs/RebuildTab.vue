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
import { computed, inject, ref, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UBadge from '@nuxt/ui/components/Badge.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { api } from '@/api/client'
import { errorMessage, unwrap } from '@/api/errors'
import type { Action, Server } from '@/api/types'
import ChoiceCard from '@/components/ChoiceCard.vue'
import ConfirmByName from '@/components/ConfirmByName.vue'
import ProtectedTip from '@/components/ProtectedTip.vue'
import { useSession } from '@/lib/session'
import { availableImages, availableSnapshots } from '@/features/servers-create/createServer'
import { useImages, useLocations } from '@/features/servers-create/queries'
import { identityWarning, restoreText, snapshotSummary } from '@/features/snapshots/copy'
import { useSnapshots } from '@/features/snapshots/queries'
import { loginOf } from '../app'
import OsBadge from '../OsBadge.vue'
import { noKeyNotice, passwordEmailedToast, rebuildSetsPassword } from '../rootPassword'
import { useRevealPassword } from '../rootPasswordHost'
import { serverBusyKey } from '../shell'

const props = defineProps<{ server: Server }>()
const emit = defineEmits<{ started: [action: Action] }>()
const reveal = useRevealPassword()
const toast = useToast()
const { manifest } = useSession()

const actionBusy = inject(
  serverBusyKey,
  computed(() => false),
)
const busy = computed(() => actionBusy.value || props.server.rescue.state !== 'inactive')
const images = useImages()
const choices = computed(() =>
  availableImages(images.data.value ?? [], props.server.location.id, props.server.location.name),
)
const locations = useLocations()
const offered = computed(
  () => !!locations.data.value?.find((l) => l.id === props.server.location.id)?.snapshots_available,
)
const snapshotsQ = useSnapshots({ enabled: offered })
// Snapshots of this location that fit the disk; the API checks the host.
const snapshots = computed(() =>
  availableSnapshots(snapshotsQ.data.value ?? [], props.server.location.id).filter(
    (s) => s.size <= props.server.disk_gb,
  ),
)
const picked = ref<number | null>(null)
const pickedSnapshot = ref<number | null>(null)
// ChoiceCard values are strings; picked stays the image id.
const pickedValue = computed({
  get: () => (picked.value === null ? undefined : String(picked.value)),
  set: (v) => {
    picked.value = v === undefined ? null : Number(v)
    if (v !== undefined) pickedSnapshot.value = null
  },
})
const snapshotValue = computed({
  get: () => (pickedSnapshot.value === null ? undefined : String(pickedSnapshot.value)),
  set: (v) => {
    pickedSnapshot.value = v === undefined ? null : Number(v)
    if (v !== undefined) picked.value = null
  },
})
const snapshot = computed(() => snapshots.value.find((s) => s.id === pickedSnapshot.value))
// A snapshot of this very server is a restore.
const restoring = computed(() => snapshot.value?.server === props.server.id)
const rebuildWarning = computed(
  () =>
    `Rebuilding erases the disk and reinstalls from the ${snapshot.value ? 'snapshot' : 'image'} you pick. The IP addresses stay the same.`,
)
const passwordNotice = computed(
  () =>
    noKeyNotice({
      email: manifest.value?.password_reset_enabled === true,
      setsLogin: false,
      when: 'rebuild',
    }).body,
)
const hasSource = computed(() => picked.value !== null || snapshot.value !== undefined)
const keepApp = ref(true)
const confirmOpen = ref(false)
const pending = ref(false)
const error = ref('')

watch(
  choices,
  (list) => {
    if (picked.value === null && pickedSnapshot.value === null)
      picked.value =
        list.find((c) => !c.disabledReason && c.image.id === props.server.image?.id)?.image.id ??
        list.find((c) => !c.disabledReason)?.image.id ??
        null
  },
  { immediate: true },
)

async function submit() {
  if (!hasSource.value) return
  pending.value = true
  error.value = ''
  try {
    const res = await api.POST('/servers/{id}/actions/rebuild', {
      params: { path: { id: props.server.id } },
      body: snapshot.value
        ? { snapshot: String(snapshot.value.id) }
        : {
            image: String(picked.value),
            ...(props.server.app && !keepApp.value ? { drop_app: true } : {}),
          },
    })
    const { action, root_password, root_password_emailed, app_password } = unwrap(res)
    const login = loginOf(props.server, app_password)
    confirmOpen.value = false
    // The server page shows it: starting the action leaves this tab.
    if (root_password || login) void reveal(root_password ?? '', login)
    if (root_password_emailed) toast.add(passwordEmailedToast)
    emit('started', action)
  } catch (e) {
    confirmOpen.value = false
    error.value = errorMessage(e)
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <div class="flex max-w-2xl flex-col gap-4">
    <UAlert
      v-if="restoring && snapshot"
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      :title="restoreText(server.name, snapshot)"
      :description="
        snapshot.restore_keeps_identity === false ? identityWarning(server.name) : undefined
      "
    />
    <UAlert
      v-else
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      :title="rebuildWarning"
    />
    <fieldset>
      <legend class="mb-2 text-sm font-semibold text-highlighted">Image</legend>
      <div class="grid gap-2 sm:grid-cols-2">
        <ChoiceCard
          v-for="c in choices"
          :key="c.image.id"
          v-model="pickedValue"
          type="radio"
          name="image"
          :value="String(c.image.id)"
          :disabled="!!c.disabledReason"
        >
          <span class="flex items-center gap-2">
            <OsBadge :name="c.image.os_flavor" />
            {{ c.image.name }}
          </span>
          <template v-if="c.disabledReason" #meta>{{ c.disabledReason }}</template>
        </ChoiceCard>
      </div>
    </fieldset>
    <fieldset v-if="snapshots.length">
      <legend class="mb-2 text-sm font-semibold text-highlighted">Snapshots</legend>
      <div class="grid gap-2 sm:grid-cols-2">
        <ChoiceCard
          v-for="s in snapshots"
          :key="s.id"
          v-model="snapshotValue"
          type="radio"
          name="snapshot"
          :value="String(s.id)"
        >
          <span class="flex flex-wrap items-center gap-2 wrap-anywhere">
            <OsBadge v-if="s.os_flavor" :name="s.os_flavor" />
            {{ s.name }}
            <UBadge v-if="s.source === 'import'" color="neutral" variant="subtle" size="sm"
              >Imported</UBadge
            >
          </span>
          <template #meta
            ><span class="wrap-anywhere">{{ snapshotSummary(s) }}</span></template
          >
        </ChoiceCard>
      </div>
    </fieldset>
    <UAlert
      v-if="hasSource && rebuildSetsPassword(server, snapshot)"
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      :description="passwordNotice"
    />
    <UCheckbox
      v-if="server.app && picked !== null"
      v-model="keepApp"
      name="keep_app"
      :label="`Install ${server.app.name} again`"
      :description="
        server.app.username
          ? 'You get a new admin password, shown once after you start.'
          : undefined
      "
    />
    <p v-if="error" role="alert" class="text-sm text-error">{{ error }}</p>
    <div>
      <ProtectedTip
        :text="server.protection.rebuild ? 'Turn off rebuild protection first.' : undefined"
      >
        <UButton
          color="error"
          :icon="server.protection.rebuild ? 'i-lucide-lock' : undefined"
          :disabled="busy || !hasSource || server.protection.rebuild"
          @click="confirmOpen = true"
        >
          Rebuild
        </UButton>
      </ProtectedTip>
    </div>
    <ConfirmByName
      v-model:open="confirmOpen"
      :name="server.name"
      title="Rebuild this server"
      confirm-label="Rebuild"
      :loading="pending"
      @confirm="submit"
    />
  </div>
</template>
