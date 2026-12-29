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
import { computed } from 'vue'
import type { Server } from '@/api/types'
import CopyField from '@/components/CopyField.vue'
import Panel from '@/components/Panel.vue'
import { APP_STATUS_COMMAND, appUrl, installNote } from './app'

const props = defineProps<{ server: Server }>()
const app = computed(() => props.server.app)
const url = computed(() => appUrl(props.server))
</script>

<template>
  <Panel v-if="app" :title="app.name">
    <div class="flex flex-col gap-4 text-sm">
      <p class="text-muted">{{ installNote(app.name) }} Nebla can't see when it's done.</p>
      <dl
        v-if="url || app.username"
        class="grid grid-cols-[6rem_minmax(0,1fr)] gap-3 sm:grid-cols-[7.5rem_minmax(0,1fr)]"
      >
        <template v-if="url">
          <dt class="text-muted">Address</dt>
          <dd class="font-medium break-all">
            <a :href="url" target="_blank" rel="noopener noreferrer" class="font-mono underline">{{
              url
            }}</a>
            <p class="mt-1 text-xs font-normal text-muted">
              Your browser warns you the first time, because the server made its own certificate.
            </p>
          </dd>
        </template>
        <template v-if="app.username">
          <dt class="text-muted">Username</dt>
          <dd class="font-mono font-medium">{{ app.username }}</dd>
        </template>
      </dl>
      <CopyField
        :value="APP_STATUS_COMMAND"
        label="Check the install, run on the server as root"
        mono
      />
    </div>
  </Panel>
</template>
