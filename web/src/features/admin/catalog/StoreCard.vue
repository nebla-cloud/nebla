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
import { computed, useId } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import OsBadge from '@/features/servers/OsBadge.vue'
import { hasVersion } from './queries'
import { eolNote, supportEnded, versionLabel, type StoreSystem } from './store'

const props = defineProps<{ system: StoreSystem }>()
const emit = defineEmits<{ add: [] }>()

const heading = useId()
const installed = computed(() =>
  props.system.versions.filter((v) => v.locations.some(hasVersion)).map(versionLabel),
)
const added = computed(() =>
  props.system.versions.every((v) => v.locations.length > 0 && v.locations.every(hasVersion)),
)
// Only support that is over is worth a line here; the dialog also says what ends soon.
const ended = computed(() => {
  const now = new Date()
  return props.system.versions
    .filter((v) => supportEnded(v.eol, now))
    .map((v) => `${versionLabel(v)}: ${eolNote(v.eol, now)}`)
})
</script>

<template>
  <!-- Focusable so focus has somewhere to go when the button turns into a disabled one. -->
  <article
    :data-system="system.system"
    :aria-labelledby="heading"
    tabindex="-1"
    class="flex h-full flex-col gap-3 rounded-(--nb-radius-panel) border border-default bg-elevated p-[1.125rem]"
  >
    <div class="flex items-center gap-2">
      <OsBadge :name="system.flavor" size="lg" />
      <h3 :id="heading" class="nb-h2 min-w-0 break-words text-highlighted">{{ system.system }}</h3>
    </div>
    <div class="flex flex-col gap-1 text-sm break-words">
      <p v-if="system.summary" class="text-muted">{{ system.summary }}</p>
      <p class="font-medium text-highlighted">
        <span class="sr-only">Versions: </span>{{ system.versions.map(versionLabel).join(', ') }}
      </p>
      <p v-if="installed.length" class="text-muted">Installed: {{ installed.join(', ') }}</p>
      <p v-for="note in ended" :key="note" class="text-muted">{{ note }}</p>
    </div>
    <div class="mt-auto flex justify-end">
      <UButton
        color="neutral"
        variant="subtle"
        :disabled="added"
        :aria-label="`${added ? 'Added' : 'Add'} ${system.system}`"
        @click="emit('add')"
      >
        {{ added ? 'Added' : 'Add' }}
      </UButton>
    </div>
  </article>
</template>
