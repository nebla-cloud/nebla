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
// stack puts the actions on their own row on phones; use it for long titles or several actions.
defineProps<{ title: string; description?: string; stack?: boolean }>()
</script>

<template>
  <header
    class="flex flex-wrap items-start justify-between gap-x-4 gap-y-3"
    :class="stack ? 'max-sm:flex-col max-sm:items-stretch' : 'max-sm:items-center max-sm:gap-y-2'"
  >
    <div class="flex min-w-0 flex-1 flex-col gap-1" :class="{ 'max-sm:contents': !stack }">
      <div
        class="flex min-w-0 items-center gap-3"
        :class="stack ? 'max-sm:flex-wrap max-sm:gap-y-1.5' : 'max-sm:flex-1'"
      >
        <h1
          class="nb-h1 min-w-0 truncate text-highlighted"
          :class="{ 'max-sm:wrap-anywhere max-sm:whitespace-normal': stack }"
        >
          {{ title }}
        </h1>
        <slot name="meta" />
      </div>
      <p
        v-if="description"
        class="max-w-prose text-sm text-muted"
        :class="{ 'max-sm:order-last max-sm:basis-full': !stack }"
      >
        {{ description }}
      </p>
    </div>
    <div v-if="$slots.actions" class="flex flex-wrap items-center gap-2">
      <slot name="actions" />
    </div>
  </header>
</template>
