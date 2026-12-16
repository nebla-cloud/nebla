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
import { computed } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import { useQueries } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { Project } from '@/api/types'
import { actionDot, actionStatus, actionTitle, relativeTime } from '@/components/actionLabel'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'

const props = defineProps<{ projects: Project[] }>()
const activityLinks = computed(() =>
  props.projects.map((p) => ({ label: p.name, to: `/p/${p.id}/activity` })),
)
function projectAction(command: string) {
  const title = actionTitle(command)
  return command.endsWith('_server') || command === 'change_server_type' ? `${title} server` : title
}

const limit = 3
// The project picker has no active route scope. Each request must specify its own membership.
const results = useQueries({
  queries: computed(() =>
    props.projects.map(({ id }) => ({
      queryKey: ['recent-actions', id],
      queryFn: async ({ signal }: { signal: AbortSignal }) =>
        unwrap(
          await api.GET('/actions', {
            signal,
            headers: { 'Project-ID': String(id) },
            params: { query: { per_page: limit, sort: 'id:desc' } },
          }),
        ).actions,
      staleTime: 30_000,
      retry: false,
    })),
  ),
})
const rows = computed(() =>
  results.value
    .flatMap(
      ({ data }, i) => data?.map((action) => ({ action, project: props.projects[i]! })) ?? [],
    )
    .sort((x, y) => y.action.id - x.action.id)
    .slice(0, limit),
)
</script>

<template>
  <section class="mt-3 flex flex-col gap-3">
    <div class="flex items-center justify-between">
      <h2 class="nb-h2 text-highlighted">Recent activity</h2>
      <UButton
        v-if="activityLinks.length === 1"
        :to="activityLinks[0]?.to"
        color="neutral"
        variant="ghost"
        size="sm"
        >View all</UButton
      >
      <UDropdownMenu v-else :items="activityLinks">
        <UButton color="neutral" variant="ghost" size="sm" trailing-icon="i-lucide-chevron-down"
          >View all</UButton
        >
      </UDropdownMenu>
    </div>
    <ListGroup v-if="rows.length">
      <ListRow
        v-for="{ action, project } in rows"
        :key="action.id"
        :to="`/p/${project.id}/activity`"
      >
        <template #leading>
          <span class="block size-2 rounded-full" :class="actionDot(action)" />
        </template>
        <span class="flex flex-col items-start gap-0.5 whitespace-normal">
          <span>{{ projectAction(action.command) }}</span>
          <span class="max-w-full truncate text-sm font-normal text-muted">
            {{ project.name }}
            <span v-if="action.resources.length">
              · {{ action.resources[0]!.type }} #{{ action.resources[0]!.id }}</span
            >
          </span>
        </span>
        <template #meta>
          <span class="flex flex-col items-end gap-1 sm:flex-row sm:items-center sm:gap-5">
            <span class="font-medium text-default">{{ actionStatus(action) }}</span>
            <time class="text-end sm:w-24" :datetime="action.started">{{
              relativeTime(action.started)
            }}</time>
          </span>
        </template>
      </ListRow>
    </ListGroup>
    <p v-if="results.some((r) => r.isError)" class="text-sm text-muted">
      Some project activity couldn't be loaded.
    </p>
    <p v-else-if="!rows.length" class="text-sm text-muted">
      {{ results.some((r) => r.isPending) ? 'Loading activity…' : 'No activity yet.' }}
    </p>
  </section>
</template>
