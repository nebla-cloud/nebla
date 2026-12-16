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
import Lockup from '@/components/Lockup.vue'
import AuthSky from './AuthSky.vue'

defineProps<{ title: string; description?: string }>()
</script>

<template>
  <main
    class="relative isolate flex min-h-dvh flex-col items-center justify-center gap-6 max-[530px]:justify-start max-[530px]:gap-9 overflow-clip px-4 py-11 sm:gap-7"
  >
    <AuthSky />
    <Lockup :height="34" class="max-w-full" />
    <div
      class="auth-card w-full max-w-[390px] rounded-[22px] border border-transparent px-5 py-6 sm:p-8"
    >
      <header class="mb-6 flex flex-col gap-1.5 text-center">
        <h1 class="nb-h1 text-highlighted wrap-anywhere">{{ title }}</h1>
        <p v-if="description" class="text-sm text-muted">{{ description }}</p>
      </header>
      <slot />
    </div>
    <div v-if="$slots.after" class="text-center text-sm text-toned">
      <slot name="after" />
    </div>
  </main>
</template>

<style scoped>
.auth-card {
  background:
    linear-gradient(var(--ui-bg-elevated), var(--ui-bg-elevated)) padding-box,
    linear-gradient(130deg, var(--color-mint), white 45%, var(--color-rose)) border-box;
  box-shadow:
    0 20px 55px -17px rgb(48 105 154 / 18%),
    0 4px 20px -9px rgb(48 105 154 / 18%);
}

.dark .auth-card {
  background:
    linear-gradient(165deg, var(--color-ink-900), var(--ui-bg-elevated) 70%) padding-box,
    linear-gradient(
        146deg,
        rgb(185 241 220 / 50%),
        rgb(191 221 251 / 15%) 35%,
        rgb(255 210 222 / 32%) 85%,
        rgb(191 221 251 / 10%)
      )
      border-box;
  box-shadow: 0 20px 55px -17px rgb(4 9 18 / 55%);
}

.auth-card h1 {
  font-size: 1.625rem;
}
.auth-card :deep(input) {
  height: 42px;
}
.auth-card :deep(button[type='submit']) {
  min-height: 41px;
}
</style>
