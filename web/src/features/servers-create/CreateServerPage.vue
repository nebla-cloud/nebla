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
import { useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UBadge from '@nuxt/ui/components/Badge.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UCollapsible from '@nuxt/ui/components/Collapsible.vue'
import UIcon from '@nuxt/ui/components/Icon.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import type { components } from '@/api/schema'
import ChoiceCard from '@/components/ChoiceCard.vue'
import EmptyState from '@/components/EmptyState.vue'
import PageHeader from '@/components/PageHeader.vue'
import Step from '@/components/Step.vue'
import StepList from '@/components/StepList.vue'
import TerminalBlock from '@/components/TerminalBlock.vue'
import { useCrumbs } from '@/lib/crumbs'
import { formatMemory } from '@/lib/format'
import { selectFullClass } from '@/lib/ui'
import { useCurrentProject } from '@/lib/project'
import { useSession } from '@/lib/session'
import { installNote, loginOf, type AppLogin } from '@/features/servers/app'
import OsBadge from '@/features/servers/OsBadge.vue'
import RootPasswordDialog from '@/features/servers/RootPasswordDialog.vue'
import { noKeyNotice, passwordEmailedToast, setsLogin } from '@/features/servers/rootPassword'
import { osParts } from '@/features/servers/osLabel'
import { useServers } from '@/features/servers/queries'
import { DEFAULT_KEEP } from '@/features/backups/queries'
import AddSshKeyModal from '@/features/sshkeys/AddSshKeyModal.vue'
import { usePrimaryIPs } from '@/features/primary-ips/queries'
import { useSshKeys, type SshKey } from '@/features/sshkeys/queries'
import { snapshotSummary } from '@/features/snapshots/copy'
import { useSnapshots } from '@/features/snapshots/queries'
import FirewallPicker from '@/features/firewalls/FirewallPicker.vue'
import NetworkPicker from '@/features/networks/NetworkPicker.vue'
import PlacementGroupPicker from '@/features/placement-groups/PlacementGroupPicker.vue'
import { usePlacementGroups } from '@/features/placement-groups/queries'
import CreateSummary from './CreateSummary.vue'
import {
  MAX_USER_DATA,
  PICK_FAMILY,
  availableApps,
  availableImages,
  availableSnapshots,
  availableTypes,
  createBlocker,
  defaultName,
  existingIPs,
  newIPCount,
  networkChoice,
  noAddresses,
  pickFamilies,
  publicNet,
  quotaAfter,
  reconcile,
  userDataBytes,
  type CreateContext,
  type CreateForm,
} from './createServer'
import { useApps, useImages, useLocations, useServerTypes } from './queries'

const FORM_ID = 'create-server'

const router = useRouter()
const route = useRoute()
const qc = useQueryClient()
const toast = useToast()
const { projectId, project } = useCurrentProject()
const { manifest } = useSession()
const locationsQ = useLocations()
const imagesQ = useImages()
const typesQ = useServerTypes()
const appsQ = useApps()
const snapshotsOffered = computed(() => !!locationsQ.data.value?.some((l) => l.snapshots_available))
const snapshotsQ = useSnapshots({ enabled: snapshotsOffered })
const { data: sshKeys } = useSshKeys()
const { data: servers } = useServers()
const { data: primaryIps } = usePrimaryIPs()
const { data: placementGroups } = usePlacementGroups()

useCrumbs(() => [
  { label: 'Servers', to: { name: 'servers', params: { projectId: projectId.value } } },
  { label: 'Create server' },
])

const form = reactive<CreateForm>({
  locationId: null,
  imageId: null,
  snapshotId: null,
  appKey: null,
  typeId: null,
  ipv4: true,
  ipv6: false,
  ipv4Existing: null,
  ipv6Existing: null,
  sshKeyIds: [],
  userData: '',
  name: '',
  nameTouched: false,
})
const ipTouched = ref(false)
const backups = ref(false)
const firewallIds = ref<number[]>([])
const networkIds = ref<number[]>([])
const groupId = ref<number | null>(null)
const groupError = ref<string | null>(null)
watch(groupId, () => (groupError.value = null))
const submitting = ref(false)
const submitError = ref<string | null>(null)
const email = computed(() => manifest.value?.password_reset_enabled === true)
const ownLogin = computed(() => setsLogin(form.userData))
const notice = computed(() =>
  noKeyNotice({ email: email.value, setsLogin: ownLogin.value, when: 'create' }),
)
// Held here only, until the user has saved it.
const rootPassword = ref('')
const appLogin = ref<AppLogin | null>(null)
const passwordOpen = ref(false)
let created = { serverId: 0, actionId: 0 }

// ChoiceCard values are strings; the form keeps numeric ids.
function idValue(key: 'locationId' | 'imageId' | 'snapshotId' | 'typeId') {
  return computed({
    get: () => (form[key] === null ? undefined : String(form[key])),
    set: (v: unknown) => {
      form[key] = v == null ? null : Number(v)
      // An image and a snapshot are alternatives.
      if (v != null && key === 'imageId') form.snapshotId = null
      if (v != null && key === 'snapshotId') form.imageId = null
    },
  })
}
const locationValue = idValue('locationId')
const imageValue = idValue('imageId')
const snapshotValue = idValue('snapshotId')
const typeValue = idValue('typeId')
const appValue = computed({
  get: () => form.appKey ?? '',
  set: (v: unknown) => {
    form.appKey = (v as string) || null
    applyReconcile()
  },
})
const keyValues = computed({
  get: () => form.sshKeyIds.map(String),
  set: (v: unknown) => (form.sshKeyIds = (v as string[]).map(Number)),
})

const ctx = computed<CreateContext>(() => ({
  locations: locationsQ.data.value ?? [],
  images: imagesQ.data.value ?? [],
  types: typesQ.data.value ?? [],
  snapshots: snapshotsQ.data.value ?? [],
  apps: appsQ.data.value ?? [],
}))
const loading = computed(
  () => locationsQ.isPending.value || imagesQ.isPending.value || typesQ.isPending.value,
)
const loadError = computed(
  () => locationsQ.error.value ?? imagesQ.error.value ?? typesQ.error.value ?? null,
)

const location = computed(() => ctx.value.locations.find((l) => l.id === form.locationId))
const image = computed(() => ctx.value.images.find((i) => i.id === form.imageId))
const snapshot = computed(() => (ctx.value.snapshots ?? []).find((s) => s.id === form.snapshotId))
const app = computed(() => (ctx.value.apps ?? []).find((a) => a.key === form.appKey))
const appOptions = computed(() =>
  location.value ? availableApps(ctx.value.apps ?? [], ctx.value.images, location.value.id) : [],
)
const serverType = computed(() => ctx.value.types.find((t) => t.id === form.typeId))
const imageOptions = computed(() =>
  location.value
    ? availableImages(ctx.value.images, location.value.id, location.value.name, app.value)
    : [],
)
const snapshotOptions = computed(() =>
  location.value ? availableSnapshots(ctx.value.snapshots ?? [], location.value.id) : [],
)
const typeOptions = computed(() =>
  location.value
    ? availableTypes(
        ctx.value.types,
        location.value.id,
        location.value.name,
        snapshot.value?.size ?? 0,
        app.value,
      )
    : [],
)
const nets = computed(() =>
  location.value ? networkChoice(location.value) : { ipv4: null, ipv6: null },
)
const backupsOn = computed(() => backups.value && location.value?.backups_available === true)
const backupSlots = computed(() => {
  const max = project.value?.quota?.max_backups ?? 0
  return max > 0
    ? `Uses ${DEFAULT_KEEP} of your ${max} backup slots`
    : `Uses ${DEFAULT_KEEP} backup slots`
})
const backupsOk = computed(() => {
  const p = project.value
  if (!backupsOn.value || !p?.quota || !p.usage) return true
  const max = p.quota.max_backups
  return max <= 0 || p.usage.backups_reserved + DEFAULT_KEEP <= max
})
const existing = computed(() => (servers.value ?? []).map((s) => s.name))
const reusable = computed(() => ({
  ipv4: location.value ? existingIPs(primaryIps.value ?? [], location.value.id, 'ipv4') : [],
  ipv6: location.value ? existingIPs(primaryIps.value ?? [], location.value.id, 'ipv6') : [],
}))
const existingValue = (fam: 'ipv4' | 'ipv6') =>
  computed({
    get: () => (form[`${fam}Existing`] === null ? '' : String(form[`${fam}Existing`])),
    set: (v: string) => (form[`${fam}Existing`] = v === '' ? null : Number(v)),
  })
const existingValues = { ipv4: existingValue('ipv4'), ipv6: existingValue('ipv6') }
const pickedName = (fam: 'ipv4' | 'ipv6') =>
  reusable.value[fam].find((p) => p.id === form[`${fam}Existing`])?.name ?? null

function applyReconcile() {
  Object.assign(form, reconcile({ ...form }, ctx.value))
}

// Picks sensible defaults once the catalog has loaded.
let seeded = false
// A ?snapshot= link picks that snapshot once the snapshots have loaded.
let linked = typeof route.query.snapshot !== 'string'
function applyLink() {
  if (linked || !seeded || !snapshotsQ.data.value) return
  linked = true
  const wanted = snapshotsQ.data.value.find(
    (s) => s.status === 'available' && String(s.id) === route.query.snapshot,
  )
  const loc = ctx.value.locations.find((l) => l.id === wanted?.location.id)
  if (!wanted || !loc) return
  form.locationId = loc.id
  Object.assign(form, pickFamilies({ ...form }, loc))
  form.snapshotId = wanted.id
  form.imageId = null
  form.typeId =
    availableTypes(ctx.value.types, loc.id, '', wanted.size).find((o) => !o.disabledReason)?.type
      .id ?? null
}
watch(
  [ctx, loading],
  () => {
    if (loading.value) return
    if (!seeded) {
      seeded = true
      const loc = ctx.value.locations[0]
      if (!loc) return
      form.locationId = loc.id
      Object.assign(form, pickFamilies({ ...form }, loc))
      form.imageId =
        availableImages(ctx.value.images, loc.id).find((o) => !o.disabledReason)?.image.id ?? null
      form.typeId =
        availableTypes(ctx.value.types, loc.id).find((o) => !o.disabledReason)?.type.id ?? null
    }
    applyLink()
    applyReconcile()
  },
  { immediate: true },
)

watch(
  () => form.locationId,
  (id, old) => {
    if (old == null || id === old) return
    if (!ipTouched.value) form.ipv4 = true
    const loc = ctx.value.locations.find((l) => l.id === id)
    if (loc) Object.assign(form, pickFamilies({ ...form }, loc))
    submitError.value = null
    networkIds.value = []
    applyReconcile()
  },
)

watch(
  [image, snapshot, serverType, existing, app],
  () => {
    const source = app.value ? { name: app.value.key } : (snapshot.value ?? image.value)
    if (form.nameTouched || !source || !serverType.value) return
    form.name = defaultName(source, serverType.value, existing.value)
  },
  { immediate: true },
)

watch(reusable, (r) => {
  for (const fam of ['ipv4', 'ipv6'] as const) {
    const id = form[`${fam}Existing`]
    if (id !== null && !r[fam].some((p) => p.id === id)) form[`${fam}Existing`] = null
  }
})

function onNameInput(v: string) {
  form.nameTouched = v.trim() !== ''
}

const quota = computed(() => {
  const p = project.value
  if (!p?.quota || !p.usage || !serverType.value) return { ok: true, lines: [] }
  return quotaAfter(p.quota, p.usage, serverType.value, newIPCount(form))
})

const blocker = computed(() =>
  submitting.value
    ? null
    : createBlocker(form, ctx.value, {
        quotaOk: quota.value.ok,
        existing: existing.value,
        backupsOk: backupsOk.value,
      }),
)

const userDataSize = computed(() => userDataBytes(form.userData))
const userDataLabel = computed(() => {
  const kib = userDataSize.value / 1024
  return `${kib < 10 ? kib.toFixed(1) : Math.round(kib)} KiB of ${MAX_USER_DATA / 1024} KiB`
})

const keyModal = ref(false)
function keyCreated(k: SshKey) {
  qc.setQueryData<SshKey[]>(['ssh-keys', projectId.value], (old) =>
    old?.some((x) => x.id === k.id) ? old : [...(old ?? []), k],
  )
  if (!form.sshKeyIds.includes(k.id)) form.sshKeyIds.push(k.id)
}

function openServer() {
  return router.push({
    name: 'server',
    params: { projectId: projectId.value, serverId: created.serverId },
    state: { actionId: created.actionId },
  })
}

async function passwordSaved() {
  try {
    // A blocked navigation resolves to its failure.
    if (!(await openServer())) return
  } catch {
    // The dialog comes back below.
  }
  passwordOpen.value = true
}

async function submit() {
  if (submitting.value || blocker.value) return
  submitting.value = true
  submitError.value = groupError.value = null
  const body = {
    name: form.name.trim(),
    location: String(form.locationId),
    ...(form.snapshotId !== null
      ? { snapshot: String(form.snapshotId) }
      : { image: String(form.imageId) }),
    server_type: String(form.typeId),
    ssh_keys: form.sshKeyIds.map(String),
    public_net: publicNet(form),
    ...(form.appKey ? { app: form.appKey } : {}),
    ...(form.userData.trim() ? { user_data: form.userData } : {}),
    ...(backupsOn.value ? { backups: { enabled: true, keep: DEFAULT_KEEP } } : {}),
    ...(firewallIds.value.length
      ? { firewalls: firewallIds.value.map((firewall) => ({ firewall })) }
      : {}),
    ...(networkIds.value.length
      ? { networks: networkIds.value.map((network) => ({ network: String(network) })) }
      : {}),
    ...(groupId.value !== null ? { placement_group: String(groupId.value) } : {}),
  } as components['schemas']['ServerInput']
  try {
    const res = unwrap(await api.POST('/servers', { body }))
    qc.setQueryData(['action', res.action.id], res.action)
    qc.setQueryData(['server', projectId.value, res.server.id], res.server)
    void qc.invalidateQueries({ queryKey: ['servers', projectId.value] })
    void qc.invalidateQueries({ queryKey: ['project', projectId.value] })
    if (groupId.value !== null)
      for (const k of ['placement-groups', 'placement-group'])
        void qc.invalidateQueries({ queryKey: [k, projectId.value] })
    created = { serverId: res.server.id, actionId: res.action.id }
    if (res.root_password_emailed) toast.add(passwordEmailedToast)
    if (res.root_password || res.app_password) {
      rootPassword.value = res.root_password ?? ''
      appLogin.value = loginOf(res.server, res.app_password)
      passwordOpen.value = true
    } else await openServer()
  } catch (e) {
    submitError.value = errorMessage(e)
    if (e instanceof ApiError && e.code === 'placement_group_full')
      groupError.value = submitError.value
  } finally {
    // The form stays locked while a password is on screen.
    if (!rootPassword.value && !appLogin.value) submitting.value = false
  }
}

const cards = 'flex flex-wrap gap-2.5'
</script>

<template>
  <div class="flex flex-col gap-6 max-lg:pb-(--nb-bottom-bar)">
    <PageHeader title="Create server" />

    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="loading" class="text-muted">Loading…</p>
    <EmptyState
      v-else-if="!ctx.locations.length"
      title="Nowhere to create a server yet"
      body="No locations yet. Ask your Nebla admin to connect one."
    />

    <div
      v-else
      class="grid items-start gap-8 lg:grid-cols-[minmax(0,1fr)_18rem] xl:grid-cols-[minmax(0,1fr)_20rem]"
    >
      <form :id="FORM_ID" class="min-w-0" novalidate @submit.prevent="submit">
        <StepList numbered>
          <Step title="Location" :done="form.locationId !== null">
            <fieldset>
              <legend class="sr-only">Location</legend>
              <div :class="cards">
                <ChoiceCard
                  v-for="l in ctx.locations"
                  :key="l.id"
                  v-model="locationValue"
                  type="radio"
                  name="location"
                  :value="String(l.id)"
                  :disabled="snapshot !== undefined && l.id !== snapshot.location.id"
                  class="min-w-36"
                >
                  {{ l.name }}
                </ChoiceCard>
              </div>
              <p v-if="snapshot" class="mt-2 text-xs text-muted">
                The snapshot is in {{ snapshot.location.name }}, so the server goes there.
              </p>
            </fieldset>
            <div v-if="location?.backups_available" class="mt-3">
              <UCheckbox
                v-model="backups"
                name="backups"
                :label="`Enable daily backups (keep ${DEFAULT_KEEP})`"
                :description="backupSlots"
              />
            </div>
          </Step>

          <Step title="Image" :done="form.imageId !== null || form.snapshotId !== null">
            <fieldset>
              <legend class="sr-only">Image</legend>
              <p v-if="!imageOptions.length" class="text-sm text-muted">
                No images yet. Ask your Nebla admin to enable one.
              </p>
              <div v-else :class="cards">
                <ChoiceCard
                  v-for="o in imageOptions"
                  :key="o.image.id"
                  v-model="imageValue"
                  type="radio"
                  name="image"
                  :value="String(o.image.id)"
                  :disabled="!!o.disabledReason"
                  :title="o.disabledReason ?? o.image.name"
                  class="min-w-40"
                >
                  <span class="flex items-center gap-2.5">
                    <OsBadge :name="o.image.os_flavor" size="lg" />
                    <span class="flex min-w-0 flex-col">
                      <span>{{ osParts(o.image)?.name ?? o.image.name }}</span>{{ ' ' }}
                      <span
                        v-if="o.disabledReason || osParts(o.image)?.version"
                        class="text-[12.5px] font-normal text-muted"
                        >{{ o.disabledReason ?? osParts(o.image)?.version }}</span
                      >
                    </span>
                  </span>
                </ChoiceCard>
              </div>
              <p v-if="imageOptions.some((o) => o.disabledReason)" class="mt-2 text-xs text-muted">
                {{
                  app
                    ? `Dashed images can't be used with ${app.name} here.`
                    : `Dashed images aren't available in ${location?.name}.`
                }}
              </p>
            </fieldset>
            <fieldset v-if="snapshotOptions.length" class="mt-4">
              <legend class="mb-2 text-sm font-semibold text-highlighted">Snapshots</legend>
              <div :class="cards">
                <ChoiceCard
                  v-for="s in snapshotOptions"
                  :key="s.id"
                  v-model="snapshotValue"
                  type="radio"
                  name="snapshot"
                  :value="String(s.id)"
                  :disabled="!!app"
                  :title="s.name"
                  class="min-w-40"
                >
                  <span class="flex items-center gap-2.5">
                    <OsBadge v-if="s.os_flavor" :name="s.os_flavor" size="lg" />
                    <span class="flex min-w-0 flex-col">
                      <span class="flex flex-wrap items-center gap-1.5 wrap-anywhere">
                        {{ s.name }}
                        <UBadge
                          v-if="s.source === 'import'"
                          color="neutral"
                          variant="subtle"
                          size="sm"
                        >
                          Imported
                        </UBadge>
                      </span>
                      <span class="text-[12.5px] font-normal wrap-anywhere text-muted">
                        {{ snapshotSummary(s) }}
                      </span>
                    </span>
                  </span>
                </ChoiceCard>
              </div>
            </fieldset>
          </Step>

          <Step v-if="appOptions.length" title="App" :done="!!app">
            <fieldset>
              <legend class="sr-only">App</legend>
              <div class="grid grid-cols-[repeat(auto-fill,minmax(13rem,1fr))] gap-2.5">
                <ChoiceCard v-model="appValue" type="radio" name="app" value="">
                  No app
                  <template #meta>Just the system</template>
                </ChoiceCard>
                <ChoiceCard
                  v-for="o in appOptions"
                  :key="o.app.key"
                  v-model="appValue"
                  type="radio"
                  name="app"
                  :value="o.app.key"
                  :disabled="!!o.disabledReason"
                >
                  {{ o.app.name }}
                  <template #meta>{{ o.disabledReason ?? o.app.summary }}</template>
                </ChoiceCard>
              </div>
              <p v-if="app" class="mt-2 max-w-xl text-xs text-muted">
                {{ installNote(app.name) }}
                <template v-if="app.username"
                  >Its admin password is shown once after you create the server.</template
                >
              </p>
            </fieldset>
          </Step>

          <Step title="Type" :done="form.typeId !== null">
            <fieldset>
              <legend class="sr-only">Type</legend>
              <p v-if="!typeOptions.length" class="text-sm text-muted">
                No server types yet. Ask your Nebla admin to add one.
              </p>
              <div v-else class="grid grid-cols-[repeat(auto-fill,minmax(10rem,1fr))] gap-2.5">
                <ChoiceCard
                  v-for="o in typeOptions"
                  :key="o.type.id"
                  v-model="typeValue"
                  type="radio"
                  name="server_type"
                  variant="arch"
                  :value="String(o.type.id)"
                  :disabled="!!o.disabledReason"
                >
                  <span class="text-[1.0625rem]">{{ o.type.name }}</span>
                  <template #meta>
                    <span v-if="o.disabledReason">{{ o.disabledReason }}</span>
                    <span v-else class="flex flex-wrap gap-x-2.5">
                      <span>{{ o.type.cores }} vCPU</span>
                      <span>{{ formatMemory(o.type.memory_mb) }}</span>
                      <span>{{ o.type.disk_gb }} GB</span>
                    </span>
                  </template>
                </ChoiceCard>
              </div>
            </fieldset>
          </Step>

          <Step title="Networking" :done="form.ipv4 || form.ipv6">
            <fieldset>
              <legend class="sr-only">Networking</legend>
              <div :class="cards">
                <ChoiceCard
                  v-for="fam in ['ipv4', 'ipv6'] as const"
                  :key="fam"
                  v-model="form[fam]"
                  type="checkbox"
                  :name="fam"
                  :value="fam"
                  :disabled="!!nets[fam] && !reusable[fam].length"
                  :title="nets[fam] ?? undefined"
                  class="min-w-36"
                  @update:model-value="ipTouched = true"
                >
                  {{ fam === 'ipv4' ? 'IPv4' : 'IPv6' }}
                </ChoiceCard>
              </div>
              <div v-for="fam in ['ipv4', 'ipv6'] as const" :key="`${fam}-source`">
                <label
                  v-if="form[fam] && reusable[fam].length"
                  class="mt-3 flex max-w-sm flex-col gap-1 text-sm"
                >
                  <span class="text-muted">{{ fam === 'ipv4' ? 'IPv4' : 'IPv6' }} address</span>
                  <select
                    v-model="existingValues[fam].value"
                    :name="`${fam}_source`"
                    :class="selectFullClass"
                  >
                    <option value="">New address</option>
                    <option v-for="p in reusable[fam]" :key="p.id" :value="String(p.id)">
                      Use an existing IP: {{ p.name }} ({{ p.ip }})
                    </option>
                  </select>
                </label>
              </div>
              <p v-if="nets.ipv4 && nets.ipv6" class="mt-2 text-xs text-muted">
                {{ noAddresses(location?.name ?? '') }}
              </p>
              <template v-else>
                <ul v-if="nets.ipv4 || nets.ipv6" class="mt-2 text-xs text-muted">
                  <li v-if="nets.ipv4">{{ nets.ipv4 }}</li>
                  <li v-if="nets.ipv6">{{ nets.ipv6 }}</li>
                </ul>
                <p v-if="!form.ipv4 && !form.ipv6" class="mt-2 text-xs text-muted">
                  {{ PICK_FAMILY }}
                </p>
              </template>
            </fieldset>
          </Step>

          <Step title="SSH keys" :done="form.sshKeyIds.length > 0">
            <fieldset>
              <legend class="sr-only">SSH keys</legend>
              <div :class="cards">
                <ChoiceCard
                  v-for="k in sshKeys ?? []"
                  :key="k.id"
                  v-model="keyValues"
                  type="checkbox"
                  name="ssh_key"
                  :value="String(k.id)"
                  class="min-w-36"
                >
                  {{ k.name }}
                </ChoiceCard>
                <button
                  type="button"
                  class="flex min-w-36 cursor-pointer items-center gap-1.5 rounded-[12px] border border-dashed border-accented bg-default px-3.5 py-3 font-semibold text-default hover:bg-elevated focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-(--nb-focus)"
                  @click="keyModal = true"
                >
                  <UIcon name="i-lucide-plus" class="size-4" />
                  Add key
                </button>
              </div>
              <p v-if="!sshKeys?.length" class="mt-2 text-xs text-muted">
                No SSH keys in this project yet.
              </p>
              <UAlert
                v-if="!form.sshKeyIds.length"
                color="warning"
                variant="subtle"
                icon="i-lucide-triangle-alert"
                :title="notice.title"
                :description="notice.body"
                class="mt-3 max-w-xl"
              />
              <AddSshKeyModal v-model:open="keyModal" @created="keyCreated" />
            </fieldset>
          </Step>

          <!-- New sections: add a <Step> here; numbers follow position. -->

          <FirewallPicker v-model="firewallIds" />

          <NetworkPicker v-model="networkIds" :location="location" />

          <PlacementGroupPicker v-model="groupId" :error="groupError" />

          <Step title="Cloud-init" :done="form.userData.trim() !== ''">
            <UCollapsible :unmount-on-hide="false">
              <UButton
                color="neutral"
                variant="ghost"
                trailing-icon="i-lucide-chevron-down"
                class="-ml-2.5 text-muted"
                :ui="{ trailingIcon: 'group-data-[state=open]:rotate-180 transition-transform' }"
              >
                Add user data (optional)
              </UButton>
              <template #content>
                <div class="flex max-w-xl flex-col gap-1.5 pt-2">
                  <label for="user_data" class="text-sm text-muted">
                    User data, sent to the server on first boot.
                  </label>
                  <TerminalBlock
                    caption="user-data"
                    class="has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-(--nb-focus)"
                  >
                    <textarea
                      id="user_data"
                      v-model="form.userData"
                      name="user_data"
                      rows="8"
                      spellcheck="false"
                      placeholder="#cloud-config"
                      class="block w-full resize-y bg-transparent outline-none pointer-coarse:text-base placeholder:text-(--nb-term-muted)"
                    />
                  </TerminalBlock>
                  <p
                    class="text-xs"
                    :class="userDataSize > MAX_USER_DATA ? 'text-error' : 'text-muted'"
                    aria-live="polite"
                  >
                    {{ userDataLabel }}
                  </p>
                </div>
              </template>
            </UCollapsible>
          </Step>
        </StepList>
      </form>

      <CreateSummary
        v-model:name="form.name"
        :form-id="FORM_ID"
        :location="location"
        :image="image"
        :snapshot="snapshot"
        :app="app?.name"
        :type="serverType"
        :ipv4="form.ipv4"
        :ipv6="form.ipv6"
        :ipv4-name="pickedName('ipv4')"
        :ipv6-name="pickedName('ipv6')"
        :placement-group="placementGroups?.find((g) => g.id === groupId)?.name"
        :key-count="form.sshKeyIds.length"
        :email="email"
        :sets-login="ownLogin"
        :quota="quota.lines"
        :blocker="blocker"
        :error="submitError"
        :submitting="submitting"
        @name-input="onNameInput"
      />
    </div>

    <RootPasswordDialog
      v-model:open="passwordOpen"
      :password="rootPassword"
      :app="appLogin"
      @done="passwordSaved"
    />
  </div>
</template>
