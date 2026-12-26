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
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import type { Action } from '@/api/types'
import Panel from '@/components/Panel.vue'
import * as ui from '@/lib/ui'
import ActionsProgress from './ActionsProgress.vue'
import { useSetRules, type Firewall } from './queries'
import {
  PROTOCOLS,
  blankRow,
  hasPort,
  rowError,
  toRows,
  toRule,
  type Direction,
  type RuleRow,
} from './rules'

const props = defineProps<{ firewall: Firewall; writable: boolean }>()

const toast = useToast()
const setRules = useSetRules()
const rows = ref<Record<Direction, RuleRow[]>>({ in: [], out: [] })
const saved = ref('')
const showErrors = ref(false)
const saveError = ref<string | null>(null)
const actions = ref<Action[]>([])

function reset() {
  rows.value = { in: toRows(props.firewall.rules, 'in'), out: toRows(props.firewall.rules, 'out') }
  saved.value = JSON.stringify(rows.value)
  showErrors.value = false
}
watch(() => props.firewall.rules, reset, { immediate: true })

const dirty = computed(() => JSON.stringify(rows.value) !== saved.value)
const sections = [
  { dir: 'in' as const, title: 'Inbound', ips: 'Sources' },
  { dir: 'out' as const, title: 'Outbound', ips: 'Destinations' },
]

function add(d: Direction) {
  rows.value[d].push(blankRow())
}
function remove(d: Direction, i: number) {
  rows.value[d].splice(i, 1)
}
const err = (d: Direction, i: number) => (showErrors.value ? rowError(rows.value[d][i]!) : {})

async function save() {
  saveError.value = null
  const all = [...rows.value.in, ...rows.value.out]
  if (all.some((r) => Object.keys(rowError(r)).length)) {
    showErrors.value = true
    return
  }
  const rules = [
    ...rows.value.in.map((r) => toRule(r, 'in')),
    ...rows.value.out.map((r) => toRule(r, 'out')),
  ]
  try {
    actions.value = await setRules.mutateAsync({ id: props.firewall.id, rules })
    saved.value = JSON.stringify(rows.value)
    showErrors.value = false
    toast.add({ title: 'Rules saved', color: 'success' })
  } catch (e) {
    saveError.value = errorMessage(e)
  }
}

const phoneLabel = 'mb-1 block text-xs text-muted sm:hidden'
</script>

<template>
  <div class="flex flex-col gap-4">
    <Panel v-for="s in sections" :key="s.dir" :title="s.title">
      <template v-if="writable" #header-actions>
        <UButton
          color="neutral"
          variant="outline"
          size="sm"
          icon="i-lucide-plus"
          :aria-label="`Add ${s.title.toLowerCase()} rule`"
          @click="add(s.dir)"
        >
          Add {{ s.title.toLowerCase() }} rule
        </UButton>
      </template>
      <p v-if="!rows[s.dir].length" class="text-sm text-muted">
        {{ s.dir === 'in' ? 'No inbound traffic is allowed.' : 'No outbound traffic is allowed.' }}
      </p>
      <div v-else :class="ui.tableWrap">
        <div class="overflow-x-auto">
          <table :class="ui.table">
            <thead :class="ui.thead">
              <tr>
                <th :class="ui.th">Protocol</th>
                <th :class="ui.th">Port</th>
                <th :class="ui.th">{{ s.ips }}</th>
                <th :class="ui.th">Description</th>
                <th v-if="writable" :class="ui.th"><span class="sr-only">Remove</span></th>
              </tr>
            </thead>
            <tbody :class="ui.tbody">
              <tr
                v-for="(r, i) in rows[s.dir]"
                :key="i"
                :class="[ui.tr, writable && 'max-sm:gap-x-2 max-sm:gap-y-3']"
              >
                <template v-if="writable">
                  <td :class="[ui.td, 'max-sm:w-22']">
                    <span :class="phoneLabel" aria-hidden="true">Protocol</span>
                    <select
                      v-model="r.protocol"
                      :name="`${s.dir}-${i}-protocol`"
                      :aria-label="`Protocol, ${s.title} rule ${i + 1}`"
                      :class="ui.selectClass"
                    >
                      <option v-for="p in PROTOCOLS" :key="p" :value="p">{{ p }}</option>
                    </select>
                  </td>
                  <td :class="[ui.td, 'max-sm:min-w-0 max-sm:flex-1']">
                    <span :class="phoneLabel" aria-hidden="true">Port</span>
                    <UInput
                      v-if="hasPort(r.protocol)"
                      v-model="r.port"
                      :name="`${s.dir}-${i}-port`"
                      :aria-label="`Port, ${s.title} rule ${i + 1}`"
                      :color="err(s.dir, i).port ? 'error' : undefined"
                      :highlight="!!err(s.dir, i).port"
                      placeholder="22"
                      class="w-28 font-mono max-sm:w-full"
                    />
                    <span
                      v-else
                      class="text-muted max-sm:flex max-sm:h-9 max-sm:items-center max-sm:pointer-coarse:h-11"
                      >Any</span
                    >
                    <p v-if="err(s.dir, i).port" class="mt-1 text-xs text-error">
                      {{ err(s.dir, i).port }}
                    </p>
                  </td>
                  <td :class="[ui.td, 'max-sm:order-1 max-sm:basis-full']">
                    <span :class="phoneLabel" aria-hidden="true">{{ s.ips }}</span>
                    <UInput
                      v-model="r.ips"
                      :name="`${s.dir}-${i}-ips`"
                      :aria-label="`${s.ips}, ${s.title} rule ${i + 1}`"
                      :highlight="!!err(s.dir, i).ips"
                      :color="err(s.dir, i).ips ? 'error' : undefined"
                      class="w-full min-w-40 font-mono"
                    />
                    <p v-if="err(s.dir, i).ips" class="mt-1 text-xs text-error">
                      {{ err(s.dir, i).ips }}
                    </p>
                  </td>
                  <td :class="[ui.td, 'max-sm:order-1 max-sm:basis-full']">
                    <span :class="phoneLabel" aria-hidden="true">Description</span>
                    <UInput
                      v-model="r.description"
                      :name="`${s.dir}-${i}-description`"
                      :aria-label="`Description, ${s.title} rule ${i + 1}`"
                      class="w-full"
                    />
                    <p v-if="err(s.dir, i).description" class="mt-1 text-xs text-error">
                      {{ err(s.dir, i).description }}
                    </p>
                  </td>
                  <td :class="[ui.td, 'max-sm:self-end']">
                    <UButton
                      color="neutral"
                      variant="ghost"
                      size="sm"
                      icon="i-lucide-x"
                      :aria-label="`Remove ${s.title.toLowerCase()} rule ${i + 1}`"
                      @click="remove(s.dir, i)"
                    />
                  </td>
                </template>
                <template v-else>
                  <td :class="ui.td" class="font-mono">{{ r.protocol }}</td>
                  <td :class="ui.td" class="font-mono">
                    {{ hasPort(r.protocol) ? r.port : 'Any' }}
                  </td>
                  <td :class="ui.td" class="wrap-anywhere font-mono">{{ r.ips }}</td>
                  <td :class="ui.td" class="wrap-anywhere text-muted">{{ r.description }}</td>
                </template>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </Panel>

    <UAlert v-if="saveError" color="error" variant="subtle" :description="saveError" />
    <div v-if="writable" class="flex justify-end gap-2">
      <UButton v-if="dirty" color="neutral" variant="ghost" @click="reset">Discard</UButton>
      <UButton :disabled="!dirty" :loading="setRules.isPending.value" @click="save">
        Save rules
      </UButton>
    </div>
    <ActionsProgress :actions="actions" />
  </div>
</template>
