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
import { computed, nextTick, ref, toRef, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { ApiError, errorMessage } from '@/api/errors'
import ChoiceCard from '@/components/ChoiceCard.vue'
import { checkboxClass } from '@/lib/ui'
import { useEmptyCheck, useStartEmpty, type EmptyInput, type EmptyServer } from './moveQueries'
import { count, period, sentence } from './moveText'

const props = defineProps<{ locationId: number; nodeId: number; node: string }>()
const open = defineModel<boolean>('open', { default: false })

const locationId = toRef(props, 'locationId')
const nodeId = toRef(props, 'nodeId')
// Kept while the dialog closes, so that it doesn't go blank on the way out.
const shown = ref(false)
const {
  data: check,
  error: checkError,
  isFetching,
  refetch,
} = useEmptyCheck(locationId, nodeId, shown)
const start = useStartEmpty(locationId, nodeId)
const pending = computed(() => start.isPending.value)

const firewall = ref<'restart' | 'live'>('restart')
const ticked = ref(false)
type Failure = { title: string; message: string; retry?: boolean }
const failure = ref<Failure | null>(null)
const failureAlert = ref<HTMLElement>()

watch(
  open,
  (on) => {
    if (!on) return
    firewall.value = 'restart'
    ticked.value = false
    failure.value = null
    // Opened again before it had left: its preview is old.
    if (shown.value) void refetch()
    else shown.value = true
  },
  { immediate: true },
)
function left() {
  if (!open.value) shown.value = false
}

const pick = (f: (s: EmptyServer) => boolean) =>
  computed(() => check.value?.servers.filter(f) ?? [])
const live = pick((s) => s.how === 'live' && !s.firewall)
const firewalled = pick((s) => s.how === 'live' && s.firewall)
// Servers that have to wait may have one too.
const asked = pick((s) => s.firewall)
const off = pick((s) => s.how === 'off')
const restarts = pick((s) => s.how === 'restart')
const waiting = pick((s) => s.how === 'blocked' && s.wait)
const blocked = pick((s) => s.how === 'blocked' && !s.wait)
const noted = pick((s) => s.notes.length > 0)

const moves = computed(
  () =>
    live.value.length +
    firewalled.value.length +
    off.value.length +
    (ticked.value ? restarts.value.length : 0),
)
const ready = computed(() => moves.value > 0 || waiting.value.length > 0)

// Servers with the same reason share a line.
function byReason(servers: EmptyServer[]) {
  const out = new Map<string, string[]>()
  for (const s of servers) out.set(s.reason, [...(out.get(s.reason) ?? []), s.name])
  return [...out].map(([reason, names]) => ({ reason, names: names.join(', ') }))
}

const staying = computed(() => {
  const c = check.value
  if (!c) return ''
  return [
    c.snapshots && count(c.snapshots, 'snapshot'),
    c.volumes && count(c.volumes, 'unattached volume'),
    c.templates && count(c.templates, 'image template'),
    c.other_guests && `${count(c.other_guests, 'guest')} Nebla doesn't manage`,
  ]
    .filter(Boolean)
    .join(', ')
})

async function reload() {
  failure.value = null
  await refetch()
}

// Focus brings it into view, also on a phone.
async function fail(f: Failure) {
  failure.value = f
  await nextTick()
  failureAlert.value?.focus()
}

async function submit() {
  // The button still takes clicks while the dialog fades out.
  if (!open.value || !ready.value || isFetching.value || pending.value) return
  failure.value = null
  const body: EmptyInput = {}
  if (ticked.value && (restarts.value.length || waiting.value.length)) body.restart = true
  if (asked.value.length) body.firewall = firewall.value
  try {
    await start.mutateAsync(body)
    open.value = false
  } catch (e) {
    const code = e instanceof ApiError ? e.code : ''
    const message = errorMessage(e)
    if (code === 'pve_unreachable')
      return void fail({
        title: "Proxmox didn't respond",
        message: (e as ApiError).message,
        retry: true,
      })
    if (e instanceof ApiError && e.status === 409) await refetch()
    void fail(
      code === 'move_choice_needed'
        ? { title: 'Check this again', message: 'Servers with a firewall were found by now.' }
        : { title: `Couldn't start emptying ${props.node}`, message },
    )
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="`Empty ${node}`"
    :description="
      check?.targets.length
        ? `Servers go to ${check.targets.join(', ')}, one after the other.`
        : 'Moves its servers to other nodes, one after the other.'
    "
    :dismissible="!pending"
    :close="!pending"
    @after:leave="left"
  >
    <template #body>
      <form id="empty-node" class="flex flex-col gap-4" @submit.prevent="submit">
        <fieldset :disabled="pending" class="flex min-w-0 flex-col gap-4">
          <div v-if="failure" ref="failureAlert" role="alert" tabindex="-1">
            <UAlert
              color="error"
              variant="subtle"
              :title="failure.title"
              :description="failure.message"
            />
          </div>
          <div v-if="checkError" role="alert">
            <UAlert
              color="error"
              variant="subtle"
              :title="
                checkError instanceof ApiError && checkError.code === 'pve_unreachable'
                  ? 'Proxmox didn\'t respond'
                  : 'Couldn\'t check the servers'
              "
              :description="
                checkError instanceof ApiError ? checkError.message : errorMessage(checkError)
              "
            />
          </div>
          <UButton
            v-if="checkError || failure?.retry"
            class="self-start"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            :loading="isFetching"
            @click="reload"
          >
            Try again
          </UButton>
          <p v-if="!check && !checkError" class="text-sm text-muted" role="status">
            Checking where the servers can go…
          </p>
          <UAlert
            v-if="check?.reason && !checkError"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            :description="period(check.reason)"
          />

          <template v-if="check && !check.reason && !checkError">
            <ul class="flex flex-col gap-3 text-sm text-default">
              <li v-if="live.length">
                <strong class="text-highlighted">{{ live.length }}</strong>
                {{ live.length === 1 ? 'moves while it runs' : 'move while they run' }}
              </li>
              <li v-if="off.length">
                <strong class="text-highlighted">{{ off.length }}</strong>
                {{ off.length === 1 ? 'moves' : 'move' }} while off
              </li>
              <li v-if="asked.length">
                <fieldset class="flex flex-col gap-2.5">
                  <legend class="mb-2.5">
                    <strong class="text-highlighted">{{ asked.length }}</strong>
                    {{ asked.length === 1 ? 'has a firewall' : 'have a firewall' }}
                  </legend>
                  <ChoiceCard v-model="firewall" type="radio" name="firewall" value="restart">
                    Shut down, move and start
                    <template #meta>Blocked ports stay blocked.</template>
                  </ChoiceCard>
                  <ChoiceCard v-model="firewall" type="radio" name="firewall" value="live">
                    Move while running
                    <template #meta>
                      Ports the firewall blocks can be reached for up to 10 seconds after each move.
                    </template>
                  </ChoiceCard>
                </fieldset>
              </li>
              <li v-if="restarts.length" class="flex flex-col gap-1">
                <span>
                  <strong class="text-highlighted">{{ restarts.length }}</strong>
                  {{ restarts.length === 1 ? 'needs' : 'need' }} a restart
                </span>
                <span
                  v-for="g in byReason(restarts)"
                  :key="g.reason"
                  class="wrap-anywhere text-muted"
                >
                  {{ g.names }}: {{ sentence(g.reason) }}
                </span>
                <label
                  class="flex min-h-8 items-center gap-2.5 font-medium text-highlighted pointer-coarse:min-h-11"
                >
                  <input v-model="ticked" type="checkbox" :class="checkboxClass" />
                  Shut {{ restarts.length === 1 ? 'it' : 'them' }} down, move and start again
                </label>
              </li>
              <li v-if="waiting.length" class="flex flex-col gap-1">
                <span>
                  <strong class="text-highlighted">{{ waiting.length }}</strong>
                  {{ waiting.length === 1 ? 'has' : 'have' }} to wait, for up to an hour
                </span>
                <span
                  v-for="g in byReason(waiting)"
                  :key="g.reason"
                  class="wrap-anywhere text-muted"
                >
                  {{ g.names }}: {{ period(g.reason) }}
                </span>
                <label
                  v-if="!restarts.length"
                  class="flex min-h-8 items-center gap-2.5 font-medium text-highlighted pointer-coarse:min-h-11"
                >
                  <input v-model="ticked" type="checkbox" :class="checkboxClass" />
                  Shut {{ waiting.length === 1 ? 'it' : 'them' }} down, move and start again if
                  {{ waiting.length === 1 ? 'it' : 'they' }} can't move while running
                </label>
              </li>
              <li v-if="blocked.length" class="flex flex-col gap-1">
                <span>
                  <strong class="text-highlighted">{{ blocked.length }}</strong>
                  can't move
                </span>
                <span
                  v-for="g in byReason(blocked)"
                  :key="g.reason"
                  class="wrap-anywhere text-muted"
                >
                  {{ g.names }}: {{ period(g.reason) }}
                </span>
              </li>
            </ul>

            <details v-if="noted.length" class="text-sm text-muted">
              <summary class="cursor-pointer">
                Some things don't follow {{ count(noted.length, 'server') }}
              </summary>
              <ul class="mt-2 flex flex-col gap-1">
                <li v-for="s in noted" :key="s.id" class="wrap-anywhere">
                  {{ s.name }}: {{ s.notes.join(' ') }}
                </li>
              </ul>
            </details>
            <p v-if="staying" class="text-sm text-muted">Staying here: {{ staying }}.</p>
            <p class="text-sm text-default">
              {{ node }} takes no new servers until you switch it on again.
            </p>
          </template>
        </fieldset>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="open = false">
          {{ check?.reason ? 'Close' : 'Cancel' }}
        </UButton>
        <UButton
          v-if="check && !check.reason && !checkError"
          type="submit"
          form="empty-node"
          data-testid="empty-submit"
          :disabled="!ready || isFetching"
          :loading="pending"
        >
          {{ moves || !waiting.length ? `Move ${count(moves, 'server')}` : 'Start' }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
