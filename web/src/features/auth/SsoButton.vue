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
import UButton from '@nuxt/ui/components/Button.vue'
import { useSession } from '@/lib/session'
import { ssoStart } from './sso'

defineProps<{ next?: string | null; primary?: boolean; disabled?: boolean }>()
const { manifest } = useSession()
</script>

<template>
  <UButton
    v-if="manifest?.sso"
    :to="ssoStart(next)"
    external
    target="_self"
    block
    size="lg"
    :color="primary ? 'primary' : 'neutral'"
    :variant="primary ? 'solid' : 'outline'"
    icon="i-lucide-log-in"
    :disabled="disabled"
    >Continue with {{ manifest.sso.name }}</UButton
  >
</template>
