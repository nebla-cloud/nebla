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
import type { RouteLocationRaw } from 'vue-router'
import { RouterLink } from 'vue-router'

defineProps<{
  label: string
  tabs: { key: string; label: string; to: RouteLocationRaw }[]
}>()
</script>

<template>
  <nav :aria-label="label" class="overflow-x-auto overflow-y-hidden">
    <!-- The base line is an inset shadow so the active tab's underline paints over it. -->
    <ul class="flex min-w-max gap-1 shadow-[inset_0_-1px_0_var(--ui-border)]">
      <li v-for="t in tabs" :key="t.key">
        <RouterLink
          :to="t.to"
          class="inline-block px-3 pt-2 pb-2.5 text-sm font-medium text-muted hover:text-highlighted focus-visible:outline-2 focus-visible:[--nb-focus-offset:-2px] focus-visible:outline-primary aria-[current=page]:font-semibold aria-[current=page]:shadow-[inset_0_-2px_0_var(--ui-border-inverted)] aria-[current=page]:text-highlighted"
        >
          {{ t.label }}
        </RouterLink>
      </li>
    </ul>
  </nav>
</template>
