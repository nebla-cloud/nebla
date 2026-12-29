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
import { computed, provide, ref, watch } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { api } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import type { Action } from '@/api/types'
import ActionProgress from '@/components/ActionProgress.vue'
import { actionDone } from '@/components/actionLabel'
import PageHeader from '@/components/PageHeader.vue'
import Panel from '@/components/Panel.vue'
import ProtectionButton from '@/components/ProtectionButton.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import StatusBadge from '@/components/StatusBadge.vue'
import { useActions } from '@/features/activity/queries'
import ServerAlertNotice from '@/features/alerts/ServerAlertNotice.vue'
import { useLocations } from '@/features/servers-create/queries'
import { useCrumbs } from '@/lib/crumbs'
import { formatDate } from '@/lib/format'
import { useCurrentProject, parseProjectId } from '@/lib/project'
import { useActionPoll } from '@/lib/useActionPoll'
import LabelChips from './LabelChips.vue'
import { serverOsLabel } from './osLabel'
import RescueDialog from './RescueDialog.vue'
import RootPasswordDialog from './RootPasswordDialog.vue'
import { useRootPasswordHost } from './rootPasswordHost'
import PowerActions from './PowerActions.vue'
import { updateServer, useServer } from './queries'
import { serverBusyKey } from './shell'

const route = useRoute()
const router = useRouter()
// Tabs are the child routes that carry meta.serverTab.
const allTabs = router
  .getRoutes()
  .filter((r) => r.name && r.meta.serverTab)
  .map((r) => ({ name: r.name!, ...r.meta.serverTab! }))
  .sort((a, b) => a.order - b.order)
const toast = useToast()
const qc = useQueryClient()
const { projectId } = useCurrentProject()
const serverId = computed(() => parseProjectId(route.params.serverId) ?? 0)
const actionId = ref<number | null>(null)
// The names of the servers shown here. An action can end after the page has moved on.
const names = new Map<number, string>()
const { action, running, error: actionError } = useActionPoll(actionId, { onDone: finished })
const { data: server, error: loadError } = useServer(serverId, running)
const locations = useLocations()
const here = computed(() => locations.data.value?.find((l) => l.id === server.value?.location.id))
const tabs = computed(() =>
  allTabs.filter((t) => !server.value || (t.visible?.(here.value, server.value) ?? true)),
)
const runningActions = useActions({ serverId, status: ref('running') })
// Also true after a reload, when the in-session action is gone.
const restoring = computed(
  () =>
    (running.value && action.value?.command === 'restore_backup') ||
    (runningActions.data.value?.pages.some((p) =>
      p.actions.some((a) => a.status === 'running' && a.command === 'restore_backup'),
    ) ??
      false),
)
provide(serverBusyKey, running)
watch(
  server,
  (s) => {
    if (s) names.set(s.id, s.name)
  },
  { immediate: true },
)

// The page is reused for the next server, which this one's action says nothing about.
watch(
  serverId,
  () => {
    actionId.value = null
  },
  { flush: 'sync' },
)

// A panel admin starts a move, so this page follows one it finds running.
watch(
  [
    () =>
      runningActions.data.value?.pages
        .flatMap((p) => p.actions)
        .find(
          (a) =>
            a.command === 'move_server' &&
            a.status === 'running' &&
            a.resources.some((r) => r.type === 'server' && r.id === serverId.value),
        )?.id,
    running,
  ],
  ([id, busy]) => {
    if (id !== undefined && !busy) actionId.value = id
  },
  { immediate: true },
)

useCrumbs(() => [
  { label: 'Servers', to: { name: 'servers', params: { projectId: projectId.value } } },
  ...(server.value ? [{ label: server.value.name }] : []),
])

// The create page hands its create_server action over in history state.
const handoff = router.options.history.state.actionId
if (typeof handoff === 'number') {
  void router.replace({ path: route.fullPath, state: { actionId: null }, force: true })
  void adoptHandoff(handoff, serverId.value)
}

async function adoptHandoff(id: number, sid: number) {
  try {
    const a = await qc.fetchQuery({
      queryKey: ['action', id],
      queryFn: async (): Promise<Action> =>
        unwrap(await api.GET('/actions/{id}', { params: { path: { id } } })),
      staleTime: Infinity,
    })
    const mine = a.resources.some((r) => r.type === 'server' && r.id === sid)
    if (mine && actionId.value === null && serverId.value === sid) actionId.value = id
  } catch {
    // A handoff that can't be read is dropped; the server status still shows.
  }
}

// A new password is held here: the Rebuild tab closes on start, and a snapshot row can go.
const { password: rootPassword, app: appLogin, done: passwordSaved } = useRootPasswordHost()

function started(a: Action) {
  void qc.invalidateQueries({ queryKey: ['actions', projectId.value] })
  // An action that already finished has no progress to follow.
  if (a.status !== 'running') {
    void finished(a)
    return
  }
  // Seed so the buttons lock now, and mark stale so the first poll still runs at once.
  qc.setQueryData(['action', a.id], a)
  void qc.invalidateQueries({ queryKey: ['action', a.id], refetchType: 'none' })
  actionId.value = a.id
  if (
    (route.name === 'server-rebuild' || route.name === 'server-resize') &&
    (a.command === 'rebuild_server' || a.command === 'change_server_type')
  )
    void router.push({
      name: 'server',
      params: { projectId: projectId.value, serverId: serverId.value },
    })
}

async function finished(a: Action) {
  const id = a.resources.find((r) => r.type === 'server')?.id ?? 0
  const name = names.get(id)
  void qc.invalidateQueries({ queryKey: ['primary-ips', projectId.value] })
  const verb = actionDone(a.command)
  if (name && verb) toast.add({ title: `${name} ${verb}`, color: 'success' })
  if (a.command === 'delete_server' && serverId.value === id)
    await router.push({ name: 'servers', params: { projectId: projectId.value } })
}

watch(
  () => (action.value?.status === 'error' ? action.value.id : null),
  (id) => {
    if (id === null) return
    void qc.invalidateQueries({ queryKey: ['server', projectId.value, serverId.value] })
    void qc.invalidateQueries({ queryKey: ['servers', projectId.value] })
    void qc.invalidateQueries({ queryKey: ['actions', projectId.value] })
  },
)

const protectionFlags = [
  {
    key: 'delete' as const,
    label: 'Delete',
    description: "Blocks deleting this server until it's turned off.",
  },
  {
    key: 'rebuild' as const,
    label: 'Rebuild',
    description: 'Blocks rebuild and restore from a backup.',
  },
]

async function saveProtection(changed: { delete?: boolean; rebuild?: boolean }) {
  const s = await updateServer(serverId.value, { protection: changed })
  qc.setQueryData(['server', projectId.value, s.id], s)
  void qc.invalidateQueries({ queryKey: ['servers', projectId.value] })
}

const subtitle = computed(() => {
  const s = server.value
  if (!s) return undefined
  return `${serverOsLabel(s)} on ${s.server_type.name} in ${s.location.name}, created ${formatDate(s.created)}`
})

// On phones the other tabs skip the summary, so their content isn't a screen further down.
const offOverview = computed(() => (route.name === 'server' ? '' : 'max-sm:hidden'))

const notFound = computed(
  () => !server.value && loadError.value instanceof ApiError && loadError.value.status === 404,
)
</script>

<template>
  <div class="flex flex-col gap-5">
    <UAlert
      v-if="notFound"
      color="error"
      variant="subtle"
      description="This server doesn't exist."
    />
    <UAlert
      v-else-if="loadError && !server"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="!server" class="text-muted">Loading server…</p>

    <template v-else>
      <div class="flex flex-col gap-3">
        <PageHeader :title="server.name" :description="subtitle" stack class="sm:items-center">
          <template #meta>
            <StatusBadge :status="server.status" :restoring="restoring" class="shrink-0" />
          </template>
          <template #actions>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-lucide-terminal"
              :to="{ name: 'server-console', params: { projectId, serverId } }"
            >
              Console
            </UButton>
            <ProtectionButton
              :flags="protectionFlags"
              :value="server.protection"
              :save="saveProtection"
            />
            <RescueDialog
              v-if="
                ['running', 'off'].includes(server.status) || server.rescue.state !== 'inactive'
              "
              :server="server"
              :busy="running"
              @started="started"
            />
            <PowerActions
              :server="server"
              :busy="running"
              class="max-sm:order-first"
              @started="started"
            />
          </template>
        </PageHeader>
        <LabelChips
          v-if="Object.keys(server.labels).length"
          :labels="server.labels"
          :max="8"
          :class="offOverview"
        />
      </div>

      <ServerAlertNotice :server-id="server.id" :class="offOverview" />
      <UAlert
        v-if="server.rescue.state !== 'inactive'"
        color="warning"
        variant="subtle"
        :title="
          server.rescue.state === 'recovery_required'
            ? 'Rescue recovery required'
            : server.rescue.state === 'active'
              ? 'Rescue mode active'
              : server.rescue.state === 'entering'
                ? 'Entering rescue mode'
                : 'Exiting rescue mode'
        "
        :description="
          server.rescue.state === 'recovery_required'
            ? 'Retry exit to restore the original boot settings. If the conflict persists, contact your administrator.'
            : 'Sign in as root from Console. Rebooting keeps rescue mode active. Exit to resume backups or change disks, networking or the installed system.'
        "
      />
      <Panel v-if="action" as="div">
        <ActionProgress :action="action" />
      </Panel>
      <UAlert v-if="actionError" color="error" variant="subtle" :description="actionError" />

      <SectionTabs
        label="Server sections"
        :tabs="
          tabs.map((t) => ({
            key: String(t.name),
            label: t.label,
            to: { name: t.name, params: { projectId, serverId } },
          }))
        "
      />

      <RouterView :server="server" @started="started" />
    </template>

    <RootPasswordDialog
      :open="rootPassword !== '' || appLogin !== null"
      :password="rootPassword"
      :app="appLogin"
      @done="passwordSaved"
    />
  </div>
</template>
