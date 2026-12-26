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
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { formatDateTime } from '@/lib/format'
import { useCurrentProject } from '@/lib/project'
import { count, reading } from './metrics'
import { useActiveIncidents } from './queries'

const props = defineProps<{ serverId: number }>()
const { projectId } = useCurrentProject()
const { data: incidents } = useActiveIncidents(
  false,
  computed(() => props.serverId),
)
</script>

<template>
  <UAlert
    v-if="incidents?.length"
    color="error"
    variant="subtle"
    icon="i-lucide-bell"
    :title="
      incidents.length === 1 ? incidents[0]!.alert_name : count(incidents.length, 'active alert')
    "
  >
    <template #description>
      <ul class="flex flex-col gap-0.5">
        <li v-for="i in incidents" :key="i.id">
          {{ reading(i) }}, since {{ formatDateTime(i.started_at) }}
        </li>
      </ul>
    </template>
    <template #actions>
      <UButton
        color="neutral"
        variant="outline"
        size="sm"
        :to="{ name: 'alerts', params: { projectId } }"
      >
        View alerts
      </UButton>
    </template>
  </UAlert>
</template>
