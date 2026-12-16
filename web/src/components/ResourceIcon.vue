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
import UIcon from '@nuxt/ui/components/Icon.vue'
defineProps<{ name: string }>()
</script>

<template>
  <span
    aria-hidden="true"
    class="inline-grid size-9 shrink-0 place-items-center rounded-xl bg-(--nb-soft) text-toned"
  >
    <UIcon role="presentation" :name="name" class="size-[18px]" />
  </span>
</template>
