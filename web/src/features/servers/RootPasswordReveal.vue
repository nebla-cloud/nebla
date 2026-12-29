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
import CopyField from '@/components/CopyField.vue'

import type { AppLogin } from './app'

defineProps<{ password: string; app?: AppLogin | null }>()
</script>

<template>
  <div class="flex flex-col gap-4">
    <CopyField v-if="password" :value="password" label="Root password" mono />
    <CopyField
      v-if="app"
      :value="app.password"
      :label="`${app.name} password for ${app.username}`"
      mono
    />
    <p class="text-sm text-warning">
      {{
        password && app
          ? 'These are shown only once. Save them now.'
          : 'This is shown only once. Save it now.'
      }}
    </p>
  </div>
</template>
