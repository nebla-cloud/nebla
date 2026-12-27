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
import { computed, nextTick, ref, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { ApiError, errorMessage } from '@/api/errors'
import ChoiceCard from '@/components/ChoiceCard.vue'
import { checkboxClass } from '@/lib/ui'
import {
  useMoveCheck,
  useStartMove,
  type MoveCheck,
  type MoveInput,
  type MoveTarget,
  type NodeServer,
} from './moveQueries'

const props = defineProps<{ server: NodeServer | null; node: string }>()
const open = defineModel<boolean>('open', { default: false })

const toast = useToast()
const start = useStartMove()
// Kept while the dialog closes, so that it doesn't go blank on the way out.
const serverId = ref(0)
const { data: check, error: checkError, isFetching, refetch } = useMoveCheck(serverId)

// '' leaves the node to Nebla.
const selected = ref('')
const running = ref<'restart' | 'live'>('restart')
const ticked = ref(false)
type Failure = { title: string; message: string; retry?: boolean }
const failure = ref<Failure | null>(null)
const failureAlert = ref<HTMLElement>()
// The server a move is being sent for.
const sending = ref(0)
const pending = computed(() => sending.value !== 0 && sending.value === serverId.value)

const usable = (t: MoveTarget) => t.ok || t.needs_override
const movable = computed(() => !!check.value?.targets.some(usable))
const targetOf = (c: MoveCheck, name: string) => c.targets.find((t) => t.name === (name || c.node))
const chosen = computed(() => check.value && targetOf(check.value, selected.value))
// Nebla's own pick is offered as "Choose for me".
const others = computed(
  () => check.value?.targets.filter((t) => t.name !== check.value!.node) ?? [],
)
const firewalled = computed(() => chosen.value?.how === 'live' && check.value!.firewall)
const shutsDown = computed(
  () => chosen.value?.how === 'restart' || (firewalled.value && running.value === 'restart'),
)
const ready = computed(
  () => !!chosen.value && usable(chosen.value) && (chosen.value.how !== 'restart' || ticked.value),
)
const notes = computed(() => chosen.value?.notes ?? check.value?.notes ?? [])

// A tick or a choice made for one target says nothing about the next.
watch(
  () => `${chosen.value?.name} ${chosen.value?.how}`,
  () => {
    ticked.value = false
    running.value = 'restart'
  },
)
watch(
  () => (open.value ? (props.server?.id ?? 0) : null),
  (id) => {
    if (id === null) return
    selected.value = ''
    running.value = 'restart'
    ticked.value = false
    failure.value = null
    // Opened again before it had left: its preview is old.
    if (id === serverId.value) void refetch()
    else serverId.value = id
  },
  { immediate: true },
)
function left() {
  if (!open.value) serverId.value = 0
}
// Nebla's pick has no entry of its own, so a choice of it becomes "Choose for me".
watch(check, (c) => {
  const name = selected.value
  if (c && name && (name === c.node || !c.targets.some((t) => t.name === name && usable(t))))
    selected.value = ''
})

function sentence(s: string): string {
  const up = s.charAt(0).toUpperCase() + s.slice(1)
  return up.endsWith('.') ? up : `${up}.`
}

function cardNote(t: MoveTarget): string {
  const restart = t.how === 'restart'
  if (t.needs_override)
    return `${sentence(t.reason)} Needs an override${restart ? ' and a restart' : ''}.`
  if (!t.ok) return sentence(t.reason)
  return restart ? 'Needs a restart.' : ''
}

async function reload() {
  failure.value = null
  await refetch()
}

// name is what the admin had picked before the check was read again.
function whatChanged(before: MoveCheck, after: MoveCheck, name: string): string {
  if (!after.targets.some(usable)) return "It can't be moved any more."
  const now = targetOf(after, name)
  if (name && !(now && usable(now))) return `${name} can't take it any more.`
  const was = targetOf(before, name)
  const out: string[] = []
  if (!name && before.node !== after.node)
    out.push(after.node ? `Nebla now chooses ${after.node}.` : 'Nebla now chooses no node.')
  if (was && now && was.how !== now.how)
    out.push(
      now.how === 'restart'
        ? 'It now has to restart to move.'
        : now.how === 'off'
          ? 'It is now off.'
          : 'It is running now.',
    )
  // An off server's check says nothing about its firewall.
  if (!before.firewall && after.firewall && (was?.how ?? before.how) !== 'off')
    out.push('It now has a firewall.')
  return out.join(' ')
}

// Focus brings it into view, also on a phone.
async function fail(f: Failure) {
  failure.value = f
  await nextTick()
  failureAlert.value?.focus()
}

async function submit() {
  const s = props.server
  const before = check.value
  const t = chosen.value
  // The button still takes clicks while the dialog fades out.
  if (!open.value || !s || !before || !t || !ready.value || pending.value) return
  failure.value = null
  const name = selected.value
  const body: MoveInput = {}
  if (name) body.node = name
  if (t.how === 'restart') body.running = 'restart'
  else if (firewalled.value) body.running = running.value
  if (t.needs_override) body.override = true

  // The dialog may show another server by the time the answer is here.
  const still = () => open.value && props.server?.id === s.id
  const elsewhere = (message: string) =>
    toast.add({ title: `Couldn't move ${s.name}`, description: message, color: 'error' })
  sending.value = s.id
  try {
    await start.mutateAsync({ serverId: s.id, body })
    toast.add({ title: `Moving ${s.name}`, color: 'success' })
    if (still()) open.value = false
  } catch (e) {
    const code = e instanceof ApiError ? e.code : ''
    const status = e instanceof ApiError ? e.status : 0
    const message = errorMessage(e)
    if (!still()) return elsewhere(message)
    if (code === 'pve_unreachable')
      return void fail({
        title: "Proxmox didn't respond",
        message: (e as ApiError).message,
        retry: true,
      })
    if (status !== 409 && status !== 422) return void fail({ title: "Couldn't move it", message })
    const { data } = await refetch()
    if (!still()) return elsewhere(message)
    void fail(
      code === 'move_choice_needed' && data
        ? { title: 'Check the move again', message: whatChanged(before, data, name) || message }
        : { title: "Couldn't move it", message },
    )
  } finally {
    if (sending.value === s.id) sending.value = 0
  }
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="`Move ${server?.name ?? ''}`"
    :description="`Now on ${node}`"
    :dismissible="!pending"
    :close="!pending"
    @after:leave="left"
  >
    <template #body>
      <form id="move-server" class="flex flex-col gap-4" @submit.prevent="submit">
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
                  : 'Couldn\'t check the move'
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
            Checking where it can go…
          </p>

          <!-- Always there, so that a warning put into it is announced. -->
          <div role="status" class="empty:sr-only">
            <UAlert
              v-if="check && !checkError && chosen?.needs_override"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :title="`${chosen.name} is ${chosen.reason}`"
              description="Moving there overrides that."
            />
            <UAlert
              v-else-if="check && !checkError && !check.node && check.reason"
              color="warning"
              variant="subtle"
              icon="i-lucide-triangle-alert"
              :description="sentence(check.reason)"
            />
          </div>

          <template v-if="check && !checkError">
            <template v-if="movable">
              <fieldset class="flex flex-col gap-2.5">
                <legend class="mb-2.5 text-sm font-medium text-highlighted">Move to</legend>
                <ChoiceCard
                  v-if="check.node"
                  v-model="selected"
                  type="radio"
                  name="target"
                  value=""
                >
                  Choose for me: {{ check.node }}
                </ChoiceCard>
                <ChoiceCard
                  v-for="t in others"
                  :key="t.name"
                  v-model="selected"
                  type="radio"
                  name="target"
                  :value="t.name"
                  :disabled="!usable(t)"
                >
                  {{ t.name }}
                  <template v-if="cardNote(t)" #meta>{{ cardNote(t) }}</template>
                </ChoiceCard>
              </fieldset>

              <template v-if="chosen">
                <p v-if="chosen.how === 'off'" class="text-sm text-default">
                  It is off, so there is no downtime.
                </p>
                <fieldset v-else-if="firewalled" class="flex flex-col gap-2.5">
                  <legend class="mb-2.5 text-sm font-medium text-highlighted">
                    This server has a firewall.
                  </legend>
                  <ChoiceCard v-model="running" type="radio" name="running" value="restart">
                    Shut down, move and start it
                    <template #meta>Blocked ports stay blocked.</template>
                  </ChoiceCard>
                  <ChoiceCard v-model="running" type="radio" name="running" value="live">
                    Move it while it runs
                    <template #meta>
                      Ports the firewall blocks can be reached for up to 10 seconds after the move.
                    </template>
                  </ChoiceCard>
                </fieldset>
                <p v-else-if="chosen.how === 'live'" class="text-sm text-default">
                  {{
                    chosen.pause === 'seconds'
                      ? 'It moves while it runs, with a pause of a few seconds.'
                      : 'It moves while it runs, with a short pause.'
                  }}
                </p>
                <div v-else-if="chosen.how === 'restart'" class="flex flex-col gap-2">
                  <p class="text-sm text-default">
                    It can't move while it runs. {{ sentence(chosen.restart_reason) }}
                  </p>
                  <label
                    class="flex min-h-8 items-center gap-2.5 text-sm font-medium text-highlighted pointer-coarse:min-h-11"
                  >
                    <input v-model="ticked" type="checkbox" :class="checkboxClass" />
                    Shut it down, move it and start it again
                  </label>
                </div>
              </template>
            </template>

            <ul v-if="notes.length" class="flex flex-col gap-1 text-sm text-muted">
              <li v-for="n in notes" :key="n">{{ n }}</li>
            </ul>
          </template>
        </fieldset>
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" :disabled="pending" @click="open = false">
          {{ check && !movable ? 'Close' : 'Cancel' }}
        </UButton>
        <UButton
          v-if="movable && !checkError"
          type="submit"
          form="move-server"
          data-testid="move-submit"
          :disabled="!ready || isFetching"
          :loading="pending"
        >
          {{ shutsDown ? 'Shut down and move' : 'Move server' }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
