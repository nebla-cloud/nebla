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

withDefaults(
  defineProps<{
    type: 'radio' | 'checkbox'
    name: string
    value: string
    disabled?: boolean
    variant?: 'default' | 'arch'
  }>(),
  { disabled: false, variant: 'default' },
)
const model = defineModel<unknown>()
</script>

<template>
  <label
    :data-variant="variant"
    class="nb-choice relative isolate flex flex-col border bg-elevated px-3.5 text-default has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-(--nb-focus)"
    :class="[
      variant === 'arch'
        ? 'gap-1.5 rounded-t-[28px] rounded-b-[12px] pt-4 pb-3'
        : 'gap-0.5 rounded-[12px] py-3',
      disabled
        ? 'cursor-not-allowed border-dashed border-default bg-muted'
        : 'cursor-pointer border-default',
    ]"
  >
    <input
      v-model="model"
      class="peer absolute inset-0 z-10 m-0 cursor-[inherit] appearance-none rounded-[inherit] opacity-0"
      :type="type"
      :name="name"
      :value="value"
      :disabled="disabled"
    />
    <span class="pe-4 text-sm font-bold text-highlighted"><slot /></span>
    <span v-if="$slots.meta" class="pe-4 text-[12.5px] text-muted"><slot name="meta" /></span>
    <UIcon
      v-if="!disabled"
      name="i-lucide-check"
      class="absolute end-3 top-1/2 -translate-y-1/2 hidden size-4 text-highlighted peer-checked:block"
    />
  </label>
</template>

<style scoped>
/* Blur a separate layer so the one-pixel gradient edge stays crisp at fractional zoom. */
.nb-choice:has(:checked:enabled) {
  border-color: transparent;
  background: var(--nb-gradient) border-box;
}
.nb-choice:has(:checked:enabled)::before,
.nb-choice:has(:checked:enabled)::after {
  content: '';
  position: absolute;
  pointer-events: none;
}
.nb-choice:has(:checked:enabled)::before {
  inset: -1px;
  z-index: -2;
  border-radius: inherit;
  background: var(--nb-gradient);
  opacity: 0.36;
  filter: blur(4px);
}
.dark .nb-choice:has(:checked:enabled)::before {
  opacity: 0.43;
}
.nb-choice:has(:checked:enabled)::after {
  inset: 0;
  z-index: -1;
  border-radius: 11px;
  background: var(--ui-bg-elevated);
}
.nb-choice[data-variant='arch']:has(:checked:enabled)::after {
  border-top-left-radius: 27px;
  border-top-right-radius: 27px;
}
</style>
