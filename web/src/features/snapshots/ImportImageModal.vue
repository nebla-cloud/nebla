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
import { computed, nextTick, ref, useTemplateRef, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UFormField from '@nuxt/ui/components/FormField.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { RouterLink } from 'vue-router'
import { ApiError, errorMessage } from '@/api/errors'
import type { Action, Location, Snapshot } from '@/api/types'
import { validateLabels, type LabelRow } from '@/features/servers/labels'
import { FLAVORS } from '@/features/servers/osLabel'
import { useSession } from '@/lib/session'
import { formatBytes } from '@/lib/format'
import { selectFullClass } from '@/lib/ui'
import { takeSnapshot, type SnapshotInput } from './queries'
import { startUpload } from './uploads'

const props = defineProps<{ locations: Location[] }>()
const emit = defineEmits<{ started: [snapshot: Snapshot, action: Action] }>()
const open = defineModel<boolean>('open', { default: false })
const { me } = useSession()

// The project API reports the panel-wide policy as the reason on every location.
const OFF = 'Your admin has turned off image imports.'
const disabledByAdmin = ref(false)
const off = computed(
  () => disabledByAdmin.value || props.locations.some((l) => l.image_import.reason === OFF),
)
const available = computed(() => props.locations.filter((l) => l.image_import.available))
const modes = [
  { value: 'url', label: 'From a URL' },
  { value: 'file', label: 'Upload a file' },
] as const
const formElement = useTemplateRef<HTMLFormElement>('formElement')
const pending = ref(false)
const error = ref('')
const checksumError = ref('')
const labelErrors = ref<Record<number, string>>({})
const mode = ref<'url' | 'file'>('url')
const file = ref<File | null>(null)
const formatError = ref('')
const dragging = ref(false)
const FORMATS: Record<string, 'qcow2' | 'raw' | 'vmdk'> = {
  '.qcow2': 'qcow2',
  '.img': 'raw',
  '.raw': 'raw',
  '.vmdk': 'vmdk',
}
const detectedFormat = computed(() => {
  const name = file.value?.name.toLowerCase() ?? ''
  const dot = name.lastIndexOf('.')
  return dot < 0 ? undefined : FORMATS[name.slice(dot)]
})

function pick(f: File | null | undefined) {
  file.value = f ?? null
  formatError.value = ''
}
function onFileChange(e: Event) {
  pick((e.target as HTMLInputElement).files?.[0])
}
function onDrop(e: DragEvent) {
  dragging.value = false
  pick(e.dataTransfer?.files?.[0])
}

function initialForm() {
  return {
    url: '',
    location: '',
    name: '',
    format: '' as SnapshotInput['format'] | '',
    checksum: '',
    flavor: '',
    other: '',
    version: '',
    labels: [] as LabelRow[],
    protect: false,
  }
}
const form = ref(initialForm())
watch(open, () => {
  form.value = initialForm()
  disabledByAdmin.value = false
  error.value = checksumError.value = formatError.value = ''
  labelErrors.value = {}
  mode.value = 'url'
  file.value = null
})
watch(
  [open, available],
  () => {
    if (!available.value.some((l) => String(l.id) === form.value.location)) {
      form.value.location = available.value.length === 1 ? String(available.value[0]!.id) : ''
    }
  },
  { immediate: true },
)

// Preview the API's UTC default without copying URL credentials or the query string.
const defaultName = computed(() => {
  let name: string
  if (mode.value === 'file') {
    if (!file.value) return 'From the image file name'
    name = file.value.name
  } else {
    try {
      const path = decodeURIComponent(new URL(form.value.url).pathname)
      name = path.split('/').filter(Boolean).at(-1) ?? ''
    } catch {
      return 'From the image file name'
    }
  }
  const base = name
    .toLowerCase()
    .replace(/\.(qcow2|img|raw|vmdk)$/, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-/, '')
    .slice(0, 49)
    .replace(/-$/, '')
  const now = new Date().toISOString()
  return `${base || 'image'}-${now.slice(0, 10).replaceAll('-', '')}-${now.slice(11, 16).replace(':', '')}`
})

function removeLabel(index: number) {
  form.value.labels.splice(index, 1)
  labelErrors.value = {}
}

async function submit() {
  const f = form.value
  if (pending.value || !f.location || off.value) return
  error.value = checksumError.value = formatError.value = ''
  const upload = mode.value === 'file' ? file.value : null
  if (mode.value === 'file') {
    if (!upload) {
      error.value = 'Choose an image file.'
      return
    }
    if (!f.format && !detectedFormat.value) {
      formatError.value = `Choose a format. Nebla can't tell it from ${upload.name}.`
      return
    }
  }
  const checksum = f.checksum.trim()
  if (checksum && !/^(sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128})$/i.test(checksum)) {
    checksumError.value = 'Use sha256:<hex> or sha512:<hex>.'
  }
  const labels = validateLabels(f.labels)
  labelErrors.value = labels.ok ? {} : labels.errors
  if (!labels.ok || checksumError.value) {
    await nextTick()
    formElement.value?.querySelector<HTMLInputElement>('input[aria-invalid="true"]')?.focus()
    return
  }
  const flavor = f.flavor === 'other' ? f.other.trim().toLowerCase() : f.flavor
  pending.value = true
  try {
    const fields = {
      location: f.location,
      ...(f.name.trim() && { name: f.name.trim() }),
      ...(f.format && { format: f.format }),
      ...(checksum && { checksum }),
      ...(flavor && { os_flavor: flavor }),
      ...(f.version.trim() && { os_version: f.version.trim() }),
      ...(Object.keys(labels.labels).length && { labels: labels.labels }),
      ...(f.protect && { protection: { delete: true } }),
    }
    if (upload) {
      await startUpload(upload, {
        ...fields,
        upload: { file_name: upload.name, size: upload.size },
      })
    } else {
      const res = await takeSnapshot({ url: f.url.trim(), ...fields })
      emit('started', res.snapshot, res.action)
    }
    open.value = false
  } catch (e) {
    if (e instanceof ApiError && e.code === 'import_disabled') disabledByAdmin.value = true
    else error.value = errorMessage(e)
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    title="Import image"
    :dismissible="!pending"
    :close="!pending"
    :description="off ? OFF : 'Save a disk image as a snapshot in this project.'"
  >
    <template v-if="!off" #body>
      <form
        id="import-image"
        ref="formElement"
        class="flex flex-col gap-4"
        @submit.prevent="submit"
      >
        <div class="flex gap-2" role="group" aria-label="Image source">
          <UButton
            v-for="m in modes"
            :key="m.value"
            :label="m.label"
            size="sm"
            class="rounded-full"
            :variant="mode === m.value ? 'solid' : 'outline'"
            :aria-pressed="mode === m.value"
            :disabled="pending"
            @click="mode = m.value"
          />
        </div>
        <UFormField
          v-if="mode === 'url'"
          label="URL"
          name="url"
          required
          help="The image needs cloud-init for SSH keys, networking and user data."
        >
          <UInput
            v-model="form.url"
            name="url"
            type="url"
            required
            autocomplete="off"
            :spellcheck="false"
            placeholder="https://example.org/image.qcow2"
            class="w-full"
          />
        </UFormField>
        <UFormField
          v-else
          label="Image file"
          name="file"
          required
          help="The image needs cloud-init for SSH keys, networking and user data. Keep this tab open while it uploads."
        >
          <label
            class="flex cursor-pointer flex-col items-center gap-1 rounded-[8px] border border-dashed border-accented px-4 py-6 text-center text-sm focus-within:outline-2 focus-within:outline-primary"
            :class="dragging ? 'bg-elevated' : ''"
            @dragover.prevent="dragging = true"
            @dragleave="dragging = false"
            @drop.prevent="onDrop"
          >
            <span class="font-medium text-highlighted">{{
              file ? file.name : 'Choose a file or drop it here'
            }}</span>
            <span class="text-muted">{{
              file ? formatBytes(file.size) : '.qcow2, .img, .raw or .vmdk'
            }}</span>
            <input type="file" name="file" class="sr-only" @change="onFileChange" />
          </label>
        </UFormField>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="flex min-w-0 flex-col gap-1 text-sm font-medium text-highlighted">
            Location
            <select v-model="form.location" name="location" required :class="selectFullClass">
              <option disabled value="">Choose a location</option>
              <option
                v-for="l in locations"
                :key="l.id"
                :value="String(l.id)"
                :disabled="!l.image_import.available"
              >
                {{ l.name }}{{ l.image_import.available ? '' : ' — ' + l.image_import.reason }}
              </option>
            </select>
          </label>
          <label class="flex flex-col gap-1 text-sm font-medium text-highlighted">
            Format
            <select v-model="form.format" name="format" :class="selectFullClass">
              <option value="">{{ detectedFormat ? `Auto (${detectedFormat})` : 'Auto' }}</option>
              <option v-for="format in ['qcow2', 'raw', 'vmdk']" :key="format" :value="format">
                {{ format }}
              </option>
            </select>
            <span v-if="formatError" class="text-xs font-normal text-error" role="alert">{{
              formatError
            }}</span>
          </label>
        </div>
        <p v-if="!available.length" class="text-sm text-muted" role="status">
          No locations are available for import.
        </p>
        <UFormField label="Name" name="name">
          <UInput
            v-model="form.name"
            name="name"
            :placeholder="defaultName"
            autocomplete="off"
            class="w-full"
          />
        </UFormField>
        <UFormField
          label="Checksum"
          name="checksum"
          hint="Optional"
          :error="checksumError || undefined"
        >
          <UInput
            v-model="form.checksum"
            name="checksum"
            placeholder="sha256:… or sha512:…"
            autocomplete="off"
            :spellcheck="false"
            class="w-full"
            @input="checksumError = ''"
          />
        </UFormField>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="flex flex-col gap-1 text-sm font-medium text-highlighted">
            OS flavor
            <select v-model="form.flavor" name="os_flavor" :class="selectFullClass">
              <option value="">Unspecified</option>
              <option v-for="(name, key) in FLAVORS" :key="key" :value="key">{{ name }}</option>
              <option value="other">Other</option>
            </select>
          </label>
          <UFormField label="OS version" name="os_version">
            <UInput v-model="form.version" name="os_version" autocomplete="off" class="w-full" />
          </UFormField>
          <UFormField v-if="form.flavor === 'other'" label="Other flavor" name="os_flavor_other">
            <UInput v-model="form.other" name="os_flavor_other" autocomplete="off" class="w-full" />
          </UFormField>
        </div>
        <fieldset class="flex min-w-0 flex-col gap-2">
          <legend class="mb-1 text-sm font-medium text-highlighted">Labels</legend>
          <div v-for="(row, i) in form.labels" :key="i" class="flex items-start gap-2">
            <UFormField :error="labelErrors[i]" class="min-w-0 flex-1">
              <UInput
                v-model="row.key"
                :name="`key-${i}`"
                :aria-label="`Label key ${i + 1}`"
                placeholder="Key"
                autocomplete="off"
                class="w-full"
              />
            </UFormField>
            <UInput
              v-model="row.value"
              :name="`value-${i}`"
              :aria-label="`Label value ${i + 1}`"
              placeholder="Value"
              autocomplete="off"
              class="min-w-0 flex-1"
            />
            <UButton
              color="neutral"
              variant="ghost"
              icon="i-lucide-x"
              :aria-label="`Remove label ${i + 1}`"
              @click="removeLabel(i)"
            />
          </div>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-plus"
            class="self-start"
            @click="form.labels.push({ key: '', value: '' })"
          >
            Add label
          </UButton>
        </fieldset>
        <UCheckbox v-model="form.protect" name="delete_protection" label="Delete protection" />
        <UAlert v-if="error" color="error" variant="subtle" :description="error" />
      </form>
    </template>
    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-end gap-2">
        <RouterLink
          v-if="off && me?.is_admin"
          :to="{ name: 'admin-settings' }"
          class="mr-auto text-sm font-medium text-primary underline underline-offset-2"
        >
          Change in Settings
        </RouterLink>
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="open = false">{{
          off ? 'Close' : 'Cancel'
        }}</UButton>
        <UButton
          v-if="!off"
          type="submit"
          form="import-image"
          :loading="pending"
          :disabled="!form.location"
          >Import image</UButton
        >
      </div>
    </template>
  </UModal>
</template>
