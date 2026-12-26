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
import UAlert from '@nuxt/ui/components/Alert.vue'
import { errorMessage } from '@/api/errors'
import ListGroup from '@/components/ListGroup.vue'
import { formatDateTime } from '@/lib/format'
import IncidentTarget from './IncidentTarget.vue'
import { reading } from './metrics'
import { ACTIVE_LIMIT, useActiveIncidents } from './queries'

const props = defineProps<{ panel?: boolean }>()
const { data: incidents, isPending, error } = useActiveIncidents(props.panel)
</script>

<template>
  <section aria-label="Active now" class="flex flex-col gap-2">
    <h2 class="nb-h2 text-highlighted">Active now</h2>
    <p v-if="isPending" class="text-sm text-muted">Loading</p>
    <UAlert
      v-else-if="error && !incidents"
      role="alert"
      color="error"
      variant="subtle"
      :description="errorMessage(error)"
    />
    <p v-else-if="!incidents?.length" class="text-sm text-muted">Nothing is over its limit.</p>
    <ListGroup v-else label="Active now">
      <li
        v-for="i in incidents"
        :key="i.id"
        class="flex flex-col gap-1 px-4 py-3.5 text-sm sm:flex-row sm:items-center sm:gap-4"
      >
        <IncidentTarget :incident="i" />
        <span class="flex min-w-0 flex-1 items-center gap-2 text-error">
          <span class="size-2 shrink-0 rounded-full bg-(--nb-err)" aria-hidden="true" />
          {{ reading(i) }}
        </span>
        <span class="shrink-0 text-muted">since {{ formatDateTime(i.started_at) }}</span>
      </li>
    </ListGroup>
    <p v-if="incidents && incidents.length >= ACTIVE_LIMIT" class="text-sm text-muted">
      Showing the newest {{ ACTIVE_LIMIT }}.
    </p>
  </section>
</template>
