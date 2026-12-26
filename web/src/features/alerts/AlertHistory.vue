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
import { computed, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { errorMessage } from '@/api/errors'
import ListGroup from '@/components/ListGroup.vue'
import { formatDateTime } from '@/lib/format'
import IncidentTarget from './IncidentTarget.vue'
import { condition, ending, howLong, peak } from './metrics'
import { useActiveIncidents, usePastIncidents } from './queries'

const props = defineProps<{ panel?: boolean }>()
const q = usePastIncidents(props.panel)
const incidents = computed(() => q.data.value?.pages.flatMap((p) => p.incidents) ?? [])

// What is no longer active has moved here.
const { data: active } = useActiveIncidents(props.panel)
watch(active, (now, before) => {
  if (before?.some((b) => !now?.some((n) => n.id === b.id))) void q.refetch()
})
</script>

<template>
  <section aria-label="History" class="flex flex-col gap-2">
    <h2 class="nb-h2 text-highlighted">History</h2>
    <p v-if="q.isPending.value" class="text-sm text-muted">Loading</p>
    <p v-else-if="!incidents.length && !q.error.value" class="text-sm text-muted">
      No alerts in the last 30 days.
    </p>
    <ListGroup v-else-if="incidents.length" label="History">
      <li
        v-for="i in incidents"
        :key="i.id"
        class="flex flex-col gap-1 px-4 py-3.5 text-sm sm:flex-row sm:items-center sm:gap-4"
      >
        <IncidentTarget :incident="i" />
        <span class="flex min-w-0 flex-1 flex-col gap-0.5">
          <span class="text-default">{{ condition(i) }}, {{ peak(i) }}</span>
          <span v-if="ending(i)" class="text-muted">{{ ending(i) }}</span>
        </span>
        <span class="shrink-0 text-muted">
          {{ formatDateTime(i.started_at)
          }}<template v-if="i.ended_at">, for {{ howLong(i.started_at, i.ended_at) }}</template>
        </span>
      </li>
    </ListGroup>
    <UAlert
      v-if="q.error.value"
      role="alert"
      color="error"
      variant="subtle"
      :description="errorMessage(q.error.value)"
    />
    <UButton
      v-if="q.hasNextPage.value"
      class="self-start"
      label="Load more"
      variant="outline"
      size="sm"
      :loading="q.isFetchingNextPage.value"
      @click="q.fetchNextPage()"
    />
  </section>
</template>
