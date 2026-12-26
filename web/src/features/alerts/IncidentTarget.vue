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
import { RouterLink } from 'vue-router'
import { useCurrentProject } from '@/lib/project'
import type { AlertIncident } from './queries'

// The name of what went over its limit, as a link while it is a server that still exists.
const props = defineProps<{ incident: AlertIncident }>()
const { projectId } = useCurrentProject()

const id = /^server:(\d+)$/.exec(props.incident.target)?.[1]
</script>

<template>
  <span class="flex min-w-0 flex-col gap-0.5 sm:w-56">
    <RouterLink
      v-if="id && incident.end_reason !== 'deleted'"
      :to="{ name: 'server', params: { projectId, serverId: id } }"
      class="font-semibold wrap-anywhere text-highlighted hover:underline focus-visible:outline-2 focus-visible:outline-primary"
    >
      {{ incident.target_name }}
    </RouterLink>
    <span v-else class="font-semibold wrap-anywhere text-highlighted">
      {{ incident.target_name }}
    </span>
    <span class="wrap-anywhere text-muted">{{ incident.alert_name }}</span>
  </span>
</template>
