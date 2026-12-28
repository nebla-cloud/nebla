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
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { errorMessage } from '@/api/errors'
import EmptyState from '@/components/EmptyState.vue'
import { useAdminLocations } from '@/lib/adminQueries'
import AddSystemModal from './AddSystemModal.vue'
import { useCatalog } from './queries'
import { groupSystems, searchSystems } from './store'
import StoreCard from './StoreCard.vue'

const locations = useAdminLocations()
const catalog = useCatalog()

const query = ref('')
const systems = computed(() => groupSystems(catalog.data.value?.catalog ?? []))
const found = computed(() => searchSystems(systems.value, query.value))
const loadError = computed(() => locations.error.value ?? catalog.error.value)
// A failed background poll keeps what was fetched, so the page stays under the error.
const loaded = computed(() => !!locations.data.value && !!catalog.data.value)

// Kept by name, so the dialog follows the list as it refetches.
const picked = ref('')
const system = computed(() => systems.value.find((s) => s.system === picked.value))
const adding = ref(false)
const cards = ref<HTMLElement | null>(null)

function add(name: string) {
  picked.value = name
  adding.value = true
}

// Back to the card's button, or to the card once there is nothing left to add.
function refocus(event: Event) {
  // Compared, not put in a selector: a system's name may hold a quote.
  const card = [...(cards.value?.querySelectorAll<HTMLElement>('[data-system]') ?? [])].find(
    (c) => c.dataset.system === picked.value,
  )
  if (!card) return
  event.preventDefault()
  const button = card.querySelector<HTMLButtonElement>('button:not(:disabled)')
  ;(button ?? card).focus()
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h2 class="nb-h2 text-highlighted">Store</h2>
      <UInput
        v-if="systems.length && locations.data.value?.length"
        v-model="query"
        type="search"
        icon="i-lucide-search"
        placeholder="Search systems..."
        aria-label="Search systems"
        class="w-full sm:w-64"
      />
    </div>
    <UAlert
      v-if="loadError"
      color="error"
      variant="subtle"
      :description="errorMessage(loadError)"
    />
    <template v-if="loaded">
      <EmptyState
        v-if="!locations.data.value!.length"
        title="Connect a location first"
        body="Nebla builds OS images inside a location. Add one, then come back here to add images."
      >
        <UButton :to="{ name: 'admin-locations' }" color="neutral">Add a location</UButton>
      </EmptyState>
      <p v-else-if="!systems.length" class="text-muted">There are no systems in the list.</p>
      <template v-else>
        <!-- Always present, so a screen reader hears the count change while typing. -->
        <p role="status" :class="found.length ? 'sr-only' : 'break-words text-muted'">
          {{
            found.length
              ? `${found.length} ${found.length === 1 ? 'system' : 'systems'}`
              : `No systems match "${query.trim()}".`
          }}
        </p>
        <ul v-if="found.length" ref="cards" class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <li v-for="s in found" :key="s.system" class="min-w-0">
            <StoreCard :system="s" @add="add(s.system)" />
          </li>
        </ul>
      </template>
    </template>
    <p v-else-if="!loadError" class="text-muted">Loading OS images…</p>

    <AddSystemModal
      v-model:open="adding"
      :system="system"
      :locations="locations.data.value ?? []"
      @close-auto-focus="refocus"
    />
  </div>
</template>
