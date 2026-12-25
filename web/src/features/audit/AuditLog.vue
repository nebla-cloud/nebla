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
import { computed, ref } from 'vue'
import { RouterLink, useRoute, useRouter, type LocationQueryRaw } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import { errorMessage } from '@/api/errors'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useAdminUsers } from '@/features/admin/users/queries'
import { useMembers } from '@/features/members/queries'
import { useTokens } from '@/features/tokens/queries'
import { formatDate, formatDateTime } from '@/lib/format'
import { useCurrentProject } from '@/lib/project'
import { selectClass } from '@/lib/ui'
import { describe, eventGroups } from './describe'
import { exportUrl, useAuditLog, type AuditEntry, type AuditFilter } from './queries'

// The page a scope belongs to never changes while it is open.
const props = defineProps<{ scope: 'project' | 'admin' }>()
const admin = props.scope === 'admin'

const route = useRoute()
const router = useRouter()
const { projectId: current } = admin ? { projectId: ref(null) } : useCurrentProject()
const projectId = computed(() => current.value)

const ranges = [
  { value: '1', label: 'Last 24 hours' },
  { value: '7', label: 'Last 7 days' },
  { value: '30', label: 'Last 30 days' },
  { value: '90', label: 'Last 90 days' },
  { value: '365', label: 'Last year' },
  { value: 'all', label: 'Any time' },
]
const groups = eventGroups.filter((g) => admin || !g.panel)

const type = computed(() => groups.find((g) => g.key === route.query.type) ?? null)
const range = computed(() => ranges.find((r) => r.value === route.query.days) ?? ranges[2]!)
const actor = computed(() => {
  const m = /^(?:(system)|(user|token):([1-9]\d{0,14}))$/.exec(String(route.query.actor ?? ''))
  if (!m) return null
  if (m[1]) return { key: 'system', kind: 'system' as const, id: undefined }
  return { key: m[0], kind: m[2] as 'user' | 'token', id: Number(m[3]) }
})
const filter = computed<AuditFilter>(() => ({
  events: type.value?.events,
  actorKind: actor.value?.kind,
  actorId: actor.value?.id,
  days: range.value.value === 'all' ? null : Number(range.value.value),
}))

const q = useAuditLog(projectId, filter)
const entries = computed(() => q.data.value?.pages.flatMap((p) => p.entries) ?? [])

const { data: users } = admin ? useAdminUsers(ref(1)) : { data: ref(undefined) }
const { data: members } = useMembers(() => current.value ?? 0)
const { data: tokens } = useTokens(() => current.value ?? 0)

const label = (kind: string, name: string) => (kind === 'token' ? `${name} (API token)` : name)
const people = computed(() => {
  const out = new Map<string, string>()
  for (const m of members.value ?? []) out.set(`user:${m.user_id}`, m.email)
  for (const u of users.value?.users ?? []) out.set(`user:${u.id}`, u.email)
  for (const t of tokens.value ?? []) out.set(`token:${t.id}`, label('token', t.name))
  // People who left and deleted tokens are only in the entries.
  for (const { actor: a } of entries.value)
    if (a.id !== null && !out.has(`${a.kind}:${a.id}`))
      out.set(`${a.kind}:${a.id}`, label(a.kind, a.name))
  const a = actor.value
  if (a && a.id !== undefined && !out.has(a.key))
    out.set(a.key, `${a.kind === 'user' ? 'User' : 'API token'} ${a.id}`)
  return [...out].sort((x, y) => x[1].localeCompare(y[1]))
})

function setQuery(patch: LocationQueryRaw) {
  const query: LocationQueryRaw = { ...route.query, ...patch }
  for (const k of Object.keys(query)) if (!query[k]) delete query[k]
  void router.push({ query })
}
const picked = (e: Event) => (e.target as HTMLSelectElement).value
const setDays = (v: string) => setQuery({ days: v === '30' ? null : v })

const exports = computed(() =>
  (['csv', 'jsonl'] as const).map((format) => ({
    label: format === 'csv' ? 'CSV' : 'JSON Lines',
    icon: format === 'csv' ? 'i-lucide-sheet' : 'i-lucide-braces',
    to: exportUrl(projectId.value, filter.value, format),
    external: true,
    download: '',
  })),
)

function dayOf(iso: string): string {
  const day = formatDate(iso)
  const yesterday = new Date()
  yesterday.setDate(yesterday.getDate() - 1)
  if (day === formatDate(new Date().toISOString())) return 'Today'
  return day === formatDate(yesterday.toISOString()) ? 'Yesterday' : day
}
const clock = (iso: string) => formatDateTime(iso).slice(-5)

const days = computed(() => {
  const out: { day: string; rows: { e: AuditEntry; d: ReturnType<typeof describe> }[] }[] = []
  for (const e of entries.value) {
    const day = dayOf(e.created_at)
    if (out.at(-1)?.day !== day) out.push({ day, rows: [] })
    out.at(-1)!.rows.push({ e, d: describe(e) })
  }
  return out
})
const empty = computed(() => {
  if (type.value || actor.value) return 'Nothing matches these filters.'
  if (range.value.value === 'all') return 'Nothing has been recorded yet.'
  return `Nothing in the ${range.value.label.toLowerCase()}.`
})
</script>

<template>
  <div class="flex flex-col gap-4">
    <PageHeader
      title="Audit log"
      :description="
        admin
          ? 'Who changed what, across the whole panel.'
          : 'Who changed what in this project. Only owners can see this.'
      "
    >
      <template #actions>
        <UDropdownMenu :items="exports" :content="{ align: 'end' }">
          <UButton
            label="Export"
            color="neutral"
            variant="outline"
            icon="i-lucide-download"
            trailing-icon="i-lucide-chevron-down"
          />
        </UDropdownMenu>
      </template>
    </PageHeader>

    <div class="flex flex-wrap items-center gap-3">
      <select
        :value="type?.key ?? ''"
        aria-label="Filter by event"
        :class="selectClass"
        @change="setQuery({ type: picked($event) })"
      >
        <option value="">Any event</option>
        <option v-for="g in groups" :key="g.key" :value="g.key">{{ g.label }}</option>
      </select>
      <select
        :value="actor?.key ?? ''"
        aria-label="Filter by person"
        :class="[selectClass, 'sm:max-w-72']"
        @change="setQuery({ actor: picked($event) })"
      >
        <option value="">Anyone</option>
        <option v-for="[key, name] in people" :key="key" :value="key">{{ name }}</option>
        <option value="system">Nebla</option>
      </select>
      <select
        :value="range.value"
        aria-label="Filter by date"
        :class="selectClass"
        @change="setDays(picked($event))"
      >
        <option v-for="r in ranges" :key="r.value" :value="r.value">{{ r.label }}</option>
      </select>
    </div>

    <p v-if="q.isPending.value" class="text-muted">Loading the audit log</p>
    <UAlert
      v-else-if="q.error.value && !entries.length"
      role="alert"
      color="error"
      variant="subtle"
      :description="errorMessage(q.error.value)"
    />
    <EmptyState v-else-if="!entries.length" title="No entries" :body="empty" />
    <template v-else>
      <section v-for="{ day, rows } in days" :key="day" class="flex flex-col gap-2">
        <h2 class="text-sm font-semibold text-muted">{{ day }}</h2>
        <ListGroup :label="day">
          <li
            v-for="{ e, d } in rows"
            :key="e.id"
            class="flex flex-col gap-x-4 gap-y-1 px-4 py-3 text-sm sm:flex-row sm:items-baseline"
          >
            <div class="flex gap-x-3 sm:contents">
              <time
                class="shrink-0 text-muted sm:w-12"
                :datetime="e.created_at"
                :title="formatDateTime(e.created_at)"
                >{{ clock(e.created_at) }}</time
              >
              <span class="min-w-0 wrap-anywhere text-default sm:w-56 sm:shrink-0">
                {{ e.actor.name }}
                <span v-if="e.actor.kind === 'token'" class="text-muted">API token</span>
                <span v-else-if="e.panel_admin" class="text-muted">Panel admin</span>
              </span>
            </div>
            <div class="flex min-w-0 flex-1 flex-col gap-0.5 wrap-anywhere">
              <span class="font-semibold text-highlighted">{{ d.text }}</span>
              <span v-for="(line, i) in d.details" :key="i" class="text-muted">{{ line }}</span>
              <span v-if="d.error" class="text-error">{{ d.error }}</span>
              <RouterLink
                v-if="admin && e.project"
                :to="{ name: 'admin-project', params: { projectId: e.project.id } }"
                class="self-start font-medium text-primary hover:underline"
                >{{ e.project.name || `Project ${e.project.id}` }}</RouterLink
              >
            </div>
            <span v-if="e.ip" class="shrink-0 font-mono text-xs text-muted sm:text-right">{{
              e.ip
            }}</span>
          </li>
        </ListGroup>
      </section>
      <p v-if="q.error.value" role="alert" class="text-sm text-error">
        {{ errorMessage(q.error.value) }}
      </p>
      <UButton
        v-if="q.hasNextPage.value"
        label="Load more"
        variant="outline"
        class="self-start"
        :loading="q.isFetchingNextPage.value"
        @click="q.fetchNextPage()"
      />
    </template>
  </div>
</template>
