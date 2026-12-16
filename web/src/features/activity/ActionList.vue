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
import { RouterLink, useRoute } from 'vue-router'
import type { components } from '@/api/schema'
import type { Action } from '@/api/types'
import {
  actionDot as dot,
  actionStatus as status,
  actionTitle,
  relativeTime as relative,
} from '@/components/actionLabel'
import ResourceIcon from '@/components/ResourceIcon.vue'
import ListGroup from '@/components/ListGroup.vue'
import TechnicalDetails from '@/components/TechnicalDetails.vue'
import { parseProjectId, useCurrentProject } from '@/lib/project'
import { useSession } from '@/lib/session'
import { useServerNames } from '@/features/servers/queries'

type AdminAction = components['schemas']['AdminAction']
type Row = Action | AdminAction

const props = defineProps<{
  actions: Row[]
  showResource: boolean
  projectNames?: boolean
  admin?: boolean
}>()

const route = useRoute()
const { me } = useSession()
const inProject = route.meta.side !== 'admin' && parseProjectId(route.params.projectId) !== null
const projectId = inProject ? useCurrentProject().projectId : ref(0)
const { data: index } = inProject
  ? useServerNames(computed(() => props.showResource))
  : { data: ref(undefined) }
const details = computed(() => props.admin || me.value?.is_admin === true)

function projectOf(a: Row): { id: number; name: string } | null {
  return 'project_name' in a ? { id: a.project_id, name: a.project_name } : null
}

function inlineDetail(a: Row): { code: string; detail: string } | undefined {
  if (!a.error || !('detail' in a.error)) return undefined
  return { code: a.error.code, detail: a.error.detail }
}

function duration(a: Row): string {
  const end = a.finished ? new Date(a.finished).getTime() : Date.now()
  const s = Math.max(0, Math.round((end - new Date(a.started).getTime()) / 1000))
  return s < 60 ? `${s} s` : `${Math.round(s / 60)} min`
}

function serverOf(a: Row): { id: number; label: string; found: boolean } | null {
  const r = a.resources.find((x) => x.type === 'server')
  if (!r || !inProject) return null
  const name = index.value?.names.get(r.id)
  if (name !== undefined) return { id: r.id, label: name, found: true }
  return {
    id: r.id,
    label: index.value?.complete ? 'Deleted server' : `Server ${r.id}`,
    found: false,
  }
}
function actionIcon(command: string) {
  if (command.includes('volume')) return 'i-lucide-hard-drive'
  if (command.includes('snapshot')) return 'i-lucide-camera'
  if (command.includes('backup')) return 'i-lucide-archive'
  if (command.includes('firewall')) return 'i-lucide-shield'
  if (command.includes('network') || command.endsWith('_ip')) return 'i-lucide-network'
  return 'i-lucide-server'
}

const rows = computed(() =>
  props.actions.map((a) => ({
    a,
    srv: serverOf(a),
    proj: props.projectNames ? projectOf(a) : null,
  })),
)
</script>

<template>
  <ListGroup>
    <li v-for="{ a, srv, proj } in rows" :key="a.id" class="flex flex-col gap-1 px-4 py-3">
      <div class="flex items-center gap-3">
        <ResourceIcon :name="actionIcon(a.command)" class="max-sm:hidden" />
        <div class="min-w-0 flex-1">
          <span class="font-semibold text-highlighted">{{ actionTitle(a.command) }}</span>
          <div class="flex flex-wrap items-baseline gap-x-2 text-sm wrap-anywhere text-muted">
            <RouterLink
              v-if="proj"
              :to="{ name: 'admin-project', params: { projectId: proj.id } }"
              class="text-sm font-medium text-primary hover:underline"
              >{{ proj.name }}</RouterLink
            >
            <template v-if="showResource && srv">
              <RouterLink
                v-if="srv.found"
                :to="{ name: 'server', params: { projectId, serverId: srv.id } }"
                class="text-sm text-primary hover:underline"
                >{{ srv.label }}</RouterLink
              >
              <span v-else class="text-sm text-muted">{{ srv.label }}</span>
            </template>

            <span v-if="proj || (showResource && srv)" aria-hidden="true">·</span>
            <span>{{ duration(a) }}</span>
          </div>
        </div>
        <div class="flex shrink-0 flex-col items-end gap-1 sm:flex-row sm:items-center sm:gap-4">
          <span class="inline-flex sm:w-32 items-center gap-1.5 text-sm font-medium text-default">
            <span
              data-status-dot
              aria-hidden="true"
              class="size-2 shrink-0 rounded-full"
              :class="dot(a)"
            />
            {{ status(a) }}
          </span>
          <span class="flex flex-col items-end sm:w-40 text-sm text-muted">
            <time :datetime="a.started" :title="new Date(a.started).toLocaleString('en-GB')">{{
              relative(a.started)
            }}</time>
            <time
              v-if="a.finished"
              class="sr-only"
              data-finished
              :datetime="a.finished"
              :title="new Date(a.finished).toLocaleString('en-GB')"
              >finished {{ relative(a.finished) }}</time
            >
          </span>
        </div>
      </div>
      <p v-if="a.status === 'error' && a.error" class="text-sm text-error">
        {{ a.error.message }}
      </p>
      <TechnicalDetails
        v-if="details && a.status === 'error' && a.error"
        :action-id="a.id"
        :detail="admin ? inlineDetail(a) : undefined"
      />
    </li>
  </ListGroup>
</template>
