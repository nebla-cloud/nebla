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
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useScroll } from '@vueuse/core'
import { RouterLink, useRoute, type RouteLocationRaw } from 'vue-router'

const props = defineProps<{
  label: string
  tabs: { key: string; label: string; to: RouteLocationRaw }[]
}>()

const route = useRoute()
const nav = ref<HTMLElement | null>(null)
const { arrivedState, measure } = useScroll(nav)
// Fades the side that has more tabs.
const fade = computed(() => {
  const { left, right } = arrivedState
  if (left && right) return ''
  if (left) return 'mask-r-from-85%'
  return right ? 'mask-l-from-85%' : 'mask-x-from-90%'
})

async function showCurrent() {
  await nextTick()
  const el = nav.value
  const tab = el?.querySelector<HTMLElement>('[aria-current="page"]')
  if (el && tab) {
    const box = el.getBoundingClientRect()
    const at = tab.getBoundingClientRect()
    el.scrollLeft += at.left - box.left - (box.width - at.width) / 2
  }
  measure()
}
onMounted(showCurrent)
// Some tabs only appear once their data loads, which moves the others.
watch([() => route.fullPath, () => props.tabs.length], showCurrent)
</script>

<template>
  <nav ref="nav" :aria-label="label" class="overflow-x-auto overflow-y-hidden" :class="fade">
    <!-- The base line is an inset shadow so the active tab's underline paints over it. -->
    <ul class="flex min-w-max gap-1 shadow-[inset_0_-1px_0_var(--ui-border)]">
      <li v-for="t in tabs" :key="t.key">
        <RouterLink
          :to="t.to"
          class="inline-block px-3 pt-2 pb-2.5 text-sm pointer-coarse:pt-3 pointer-coarse:pb-3 font-medium text-muted hover:text-highlighted focus-visible:outline-2 focus-visible:[--nb-focus-offset:-2px] focus-visible:outline-primary aria-[current=page]:font-semibold aria-[current=page]:shadow-[inset_0_-2px_0_var(--ui-border-inverted)] aria-[current=page]:text-highlighted"
        >
          {{ t.label }}
        </RouterLink>
      </li>
    </ul>
  </nav>
</template>
