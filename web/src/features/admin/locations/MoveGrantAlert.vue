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
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import TerminalBlock from '@/components/TerminalBlock.vue'
import { useCopy } from '@/lib/useCopy'

const moveGrant = 'pveum role modify Nebla --privs VM.Migrate --append 1'
const moveCopy = useCopy()
</script>

<template>
  <UAlert
    data-testid="move-grant"
    color="warning"
    variant="subtle"
    title="Moving servers needs one more permission"
  >
    <template #description>
      <p>Re-run the setup command, or run:</p>
      <TerminalBlock as="pre" class="mt-2">{{ moveGrant }}</TerminalBlock>
      <UButton
        class="mt-2"
        color="neutral"
        variant="outline"
        size="xs"
        @click="moveCopy.copy(moveGrant)"
      >
        {{ moveCopy.copied.value ? 'Copied' : 'Copy' }}
      </UButton>
    </template>
  </UAlert>
</template>
