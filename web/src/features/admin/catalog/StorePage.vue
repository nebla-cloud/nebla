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
import { errorMessage } from '@/api/errors'
import { useAdminLocations } from '@/lib/adminQueries'
import CatalogCell from './CatalogCell.vue'
import { isInstalled, useCatalog, type CatalogLocationState } from './queries'

const locations = useAdminLocations()
const catalog = useCatalog()

const entries = computed(() =>
  (catalog.data.value?.catalog ?? []).filter((e) => !e.retired && !isInstalled(e)),
)
const loadError = computed(() => locations.error.value ?? catalog.error.value)

function locationName(loc: CatalogLocationState): string {
  return (
    locations.data.value?.find((l) => l.id === loc.location_id)?.name ??
    `Location ${loc.location_id}`
  )
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <h2 class="nb-h2 text-highlighted">Add a system</h2>
    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <p v-else-if="locations.isPending.value || catalog.isPending.value" class="text-muted">
      Loading OS images…
    </p>
    <p v-else-if="!entries.length" class="text-muted">Everything in the list is installed.</p>
    <ul v-else class="divide-y divide-default">
      <li v-for="e in entries" :key="e.key" class="flex flex-col gap-2 py-3">
        <span class="font-semibold text-highlighted">{{ e.description }}</span>
        <p v-if="!e.locations.length" class="text-sm text-muted">Connect a location to add it.</p>
        <div v-for="l in e.locations" :key="l.location_id" class="flex flex-wrap gap-x-3 text-sm">
          <span aria-hidden="true" class="text-muted">{{ locationName(l) }}</span>
          <CatalogCell :entry="e" :loc="l" :location-name="locationName(l)" />
        </div>
      </li>
    </ul>
  </div>
</template>
