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
import { computed, ref, watch } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import UButton from '@nuxt/ui/components/Button.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import PageHeader from '@/components/PageHeader.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import { formatDate, formatDateTime } from '@/lib/format'
import { isInstalled, useAdminImages, useCatalog, useCheckCatalog } from './queries'

const tabs = [
  { key: 'installed', label: 'Installed', to: { name: 'admin-catalog' } },
  { key: 'store', label: 'Store', to: { name: 'admin-catalog-store' } },
]

const route = useRoute()
const router = useRouter()
const toast = useToast()
const catalog = useCatalog()
const images = useAdminImages()
const check = useCheckCatalog()

const source = computed(() => catalog.data.value?.source)
const checking = computed(() => check.isPending.value || !!source.value?.checking)
const lastChecked = computed(() => {
  const at = source.value?.checked_at
  return at ? `Last checked ${formatDateTime(at)}` : undefined
})

async function checkNow() {
  try {
    await check.mutateAsync()
  } catch (e) {
    toast.add({ title: "Couldn't check the OS list", description: errorMessage(e), color: 'error' })
  }
}

// An empty Installed tab has nothing to show, so the first load of a visit opens the store instead.
// Once the person has switched tabs or started using the page, it is too late to move them.
const decided = ref(route.name !== 'admin-catalog')
const redirecting = ref(false)
function decide() {
  decided.value = true
}
watch(() => route.name, decide)
watch(
  [
    () => catalog.isSuccess.value && images.isSuccess.value,
    () => catalog.isError.value || images.isError.value,
    // Enough on its own: something installed means Installed, whatever the images are.
    () => !!catalog.data.value?.catalog.some(isInstalled),
  ],
  async ([loaded, failed, installed]) => {
    if (decided.value || (!loaded && !failed && !installed)) return
    decide()
    if (failed || installed) return
    if (images.data.value!.some((i) => !i.catalog_key)) return
    redirecting.value = true
    try {
      await router.replace({ name: 'admin-catalog-store' })
    } catch {
      // The router's error handler reports it; Installed stays on screen.
    } finally {
      redirecting.value = false
    }
  },
  { immediate: true },
)
</script>

<template>
  <div class="flex flex-col gap-6" @pointerdown.capture="decide" @keydown.capture="decide">
    <PageHeader
      title="OS images"
      description="Official cloud images Nebla builds for each location. People only see the ones that are ready."
      stack
    >
      <template v-if="source" #actions>
        <div class="flex flex-col text-sm text-muted sm:text-end">
          <span>List updated {{ formatDate(source.published_at) }}</span>
          <span v-if="lastChecked">{{ lastChecked }}</span>
        </div>
        <UButton color="neutral" variant="outline" :loading="checking" @click="checkNow">
          Check now
        </UButton>
      </template>
    </PageHeader>
    <div v-if="source?.error || source?.online === false" class="flex flex-col gap-1 text-sm">
      <p v-if="source.error" class="break-words text-muted">
        The last check had a problem: {{ source.error }}. Installed images keep working.
      </p>
      <p v-if="!source.online" class="text-muted">
        Using the list built into this version of Nebla.
      </p>
    </div>
    <SectionTabs label="OS image sections" :tabs="tabs" />
    <p v-if="!decided || redirecting" class="text-muted">Loading OS images…</p>
    <!-- Hidden, not removed: mounting the page later would fetch the lists a second time. -->
    <div v-show="decided && !redirecting">
      <RouterView />
    </div>
  </div>
</template>
