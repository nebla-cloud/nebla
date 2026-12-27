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
const serverId = computed(() => (open.value && props.server ? props.server.id : 0))
const { data: check, error: checkError, isFetching, refetch } = useMoveCheck(serverId)

// '' leaves the node to Nebla.
const selected = ref('')
const running = ref<'restart' | 'live'>('restart')
const ticked = ref(false)
const failure = ref<{ title: string; message: string; retry?: boolean } | null>(null)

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
watch(serverId, () => {
  selected.value = ''
  failure.value = null
})
watch(check, (c) => {
  if (c && selected.value && !c.targets.some((t) => t.name === selected.value && usable(t)))
    selected.value = ''
})

function sentence(s: string): string {
  const up = s.charAt(0).toUpperCase() + s.slice(1)
  return up.endsWith('.') ? up : `${up}.`
}

function cardNote(t: MoveTarget): string {
  if (t.needs_override) return `${sentence(t.reason)} Needs an override.`
  if (!t.ok) return sentence(t.reason)
  return t.how === 'restart' ? 'Needs a restart.' : ''
}

async function reload() {
  failure.value = null
  await refetch()
}

function whatChanged(before: MoveCheck, after: MoveCheck): string {
  if (!after.targets.some(usable)) return "It can't be moved any more."
  const name = selected.value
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
  if (!before.firewall && after.firewall) out.push('It now has a firewall.')
  return out.join(' ')
}

async function submit() {
  const s = props.server
  const before = check.value
  const t = chosen.value
  if (!s || !before || !t || !ready.value || start.isPending.value) return
  failure.value = null
  const body: MoveInput = {}
  if (selected.value) body.node = selected.value
  if (t.how === 'restart') body.running = 'restart'
  else if (firewalled.value) body.running = running.value
  if (t.needs_override) body.override = true
  try {
    await start.mutateAsync({ serverId: s.id, body })
    toast.add({ title: `Moving ${s.name}`, color: 'success' })
    open.value = false
  } catch (e) {
    const code = e instanceof ApiError ? e.code : ''
    if (code === 'pve_unreachable') {
      failure.value = {
        title: "Proxmox didn't respond",
        message: (e as ApiError).message,
        retry: true,
      }
      return
    }
    const message = errorMessage(e)
    const status = e instanceof ApiError ? e.status : 0
    if (status !== 409 && status !== 422) {
      failure.value = { title: "Couldn't move it", message }
      return
    }
    const { data } = await refetch()
    failure.value =
      code === 'move_choice_needed' && data
        ? { title: 'Check the move again', message: whatChanged(before, data) || message }
        : { title: "Couldn't move it", message }
  }
}
</script>

<template>
  <UModal v-model:open="open" :title="`Move ${server?.name ?? ''}`" :description="`Now on ${node}`">
    <template #body>
      <form id="move-server" class="flex flex-col gap-4" @submit.prevent="submit">
        <div v-if="failure" role="alert">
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

        <template v-if="check && !checkError">
          <UAlert
            v-if="chosen?.needs_override"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            :title="`${chosen.name} is ${chosen.reason}`"
            description="Moving there overrides that."
          />
          <UAlert
            v-else-if="!check.node && check.reason"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            :description="sentence(check.reason)"
          />

          <template v-if="movable">
            <fieldset class="flex flex-col gap-2.5">
              <legend class="mb-2.5 text-sm font-medium text-highlighted">Move to</legend>
              <ChoiceCard v-if="check.node" v-model="selected" type="radio" name="target" value="">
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
                  It can't move while it runs. {{ sentence(chosen.reason) }}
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
      </form>
    </template>
    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton color="neutral" variant="ghost" @click="open = false">
          {{ check && !movable ? 'Close' : 'Cancel' }}
        </UButton>
        <UButton
          v-if="movable && !checkError"
          type="submit"
          form="move-server"
          data-testid="move-submit"
          :disabled="!ready || isFetching"
          :loading="start.isPending.value"
        >
          {{ shutsDown ? 'Shut down and move' : 'Move server' }}
        </UButton>
      </div>
    </template>
  </UModal>
</template>
