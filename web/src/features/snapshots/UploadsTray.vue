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
import { onBeforeUnmount } from 'vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UProgress from '@nuxt/ui/components/Progress.vue'
import { useQueryClient } from '@tanstack/vue-query'
import { formatBytes } from '@/lib/format'
import {
  cancelUpload,
  dismissUpload,
  onUploadSettled,
  useUploads,
  type UploadEntry,
} from './uploads'

const uploads = useUploads()
const qc = useQueryClient()
onUploadSettled(() => {
  void qc.invalidateQueries({ queryKey: ['snapshots'] })
  void qc.invalidateQueries({ queryKey: ['snapshot'] })
})
onBeforeUnmount(() => onUploadSettled(null))

const percent = (e: UploadEntry) => (e.size > 0 ? Math.floor((e.sent / e.size) * 100) : 0)

function timeLeft(e: UploadEntry): string {
  if (e.bytesPerSec <= 0) return ''
  const s = Math.ceil((e.size - e.sent) / e.bytesPerSec)
  if (s < 60) return `${s} s left`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} min ${s % 60} s left`
  return `${Math.floor(m / 60)} h ${m % 60} min left`
}

const detail = (e: UploadEntry) =>
  [`${percent(e)}%`, e.bytesPerSec > 0 ? `${formatBytes(e.bytesPerSec)}/s` : '', timeLeft(e)]
    .filter(Boolean)
    .join(' · ')
</script>

<template>
  <section
    v-if="uploads.length"
    aria-label="Uploads"
    class="fixed right-4 bottom-[calc(1rem+var(--nb-bottom-bar))] z-40 flex w-80 max-w-[calc(100vw-2rem)] flex-col gap-2"
  >
    <div
      v-for="e in uploads"
      :key="e.id"
      class="flex flex-col gap-2 rounded-[8px] border border-default bg-default p-3 shadow-lg"
      role="status"
    >
      <div class="flex items-start justify-between gap-2">
        <span class="min-w-0 truncate text-sm font-semibold text-highlighted">{{
          e.fileName
        }}</span>
        <UButton
          v-if="e.state === 'uploading'"
          color="neutral"
          variant="ghost"
          size="xs"
          @click="cancelUpload(e.id)"
          >Cancel</UButton
        >
        <UButton
          v-else-if="e.state !== 'cancelling'"
          color="neutral"
          variant="ghost"
          size="xs"
          icon="i-lucide-x"
          :aria-label="`Dismiss ${e.fileName}`"
          @click="dismissUpload(e.id)"
        />
      </div>
      <template v-if="e.state === 'uploading'">
        <UProgress
          :model-value="percent(e)"
          :max="100"
          size="sm"
          :aria-label="`Uploading ${e.fileName}`"
        />
        <p class="text-xs text-muted tabular-nums">{{ detail(e) }}</p>
        <p class="text-xs text-muted">Leaving stops the upload.</p>
      </template>
      <p v-else-if="e.state === 'cancelling'" class="text-xs text-muted">Cancelling…</p>
      <p v-else-if="e.state === 'processing'" class="text-xs text-muted">
        Processing. Nebla has the whole file and is importing it.
      </p>
      <p v-else-if="e.state === 'cancelled'" class="text-xs text-muted">Cancelled.</p>
      <p v-else class="text-xs text-error">{{ e.error || 'The upload failed.' }}</p>
    </div>
  </section>
</template>
