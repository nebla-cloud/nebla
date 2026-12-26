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
import { computed, ref } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import { useToast } from '@nuxt/ui/composables/useToast'
import { errorMessage } from '@/api/errors'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import EmptyState from '@/components/EmptyState.vue'
import ListGroup from '@/components/ListGroup.vue'
import PageHeader from '@/components/PageHeader.vue'
import ActiveAlerts from './ActiveAlerts.vue'
import AlertForm from './AlertForm.vue'
import AlertHistory from './AlertHistory.vue'
import { condition, count } from './metrics'
import { ALERT_LIMIT, useAlerts, useDeleteAlert, useUpdateAlert, type Alert } from './queries'

const props = defineProps<{ writable: boolean }>()

const toast = useToast()
const { data: alerts, isPending, error } = useAlerts()
const update = useUpdateAlert()
const remove = useDeleteAlert()

const full = computed(() => (alerts.value?.length ?? 0) >= ALERT_LIMIT)
const formOpen = ref(false)
const deleting = ref(false)
const target = ref<Alert>()

function covers(a: Alert): string {
  if (!a.covered) return 'No servers match'
  if (a.scope === 'all') return `All servers (${a.covered})`
  if (a.scope === 'label') return `${a.selector} (${count(a.covered, 'server')})`
  return count(a.covered, 'chosen server')
}

const tells = (a: Alert) =>
  a.recipients.length
    ? `Emails ${count(a.recipients.length, 'person', 'people')}`
    : 'Only shown here'

function status(a: Alert): { label: string; dot: string; text: string } {
  if (!a.enabled) return { label: 'Paused', dot: 'bg-(--nb-off)', text: 'text-default' }
  if (!a.covered) return { label: 'Not watching', dot: 'bg-(--nb-off)', text: 'text-default' }
  if (a.active_count)
    return {
      label: `Active on ${count(a.active_count, 'server')}`,
      dot: 'bg-(--nb-err)',
      text: 'text-error',
    }
  return { label: 'OK', dot: 'bg-(--nb-run)', text: 'text-default' }
}

async function attempt(what: string, run: () => Promise<unknown>): Promise<boolean> {
  try {
    await run()
    return true
  } catch (e) {
    toast.add({ title: what, description: errorMessage(e), color: 'error' })
    return false
  }
}

function openForm(a?: Alert) {
  target.value = a
  formOpen.value = true
}

async function setEnabled(a: Alert, enabled: boolean) {
  const { name, metric, limit, for_minutes, scope, selector, targets, remind } = a
  const recipients = a.recipients.map((r) => r.id)
  const body = {
    ...{ name, metric, limit, for_minutes, scope, selector, targets, remind },
    recipients,
    enabled,
  }
  const ok = await attempt(`Couldn't ${enabled ? 'resume' : 'pause'} ${name}`, () =>
    update.mutateAsync({ id: a.id, body }),
  )
  if (ok) toast.add({ title: `${enabled ? 'Resumed' : 'Paused'} ${name}`, color: 'success' })
}

async function confirmDelete() {
  const a = target.value
  if (!a) return
  if (await attempt(`Couldn't delete ${a.name}`, () => remove.mutateAsync(a.id)))
    toast.add({ title: `Deleted ${a.name}`, color: 'success' })
  deleting.value = false
}

function menu(a: Alert) {
  return [
    [
      { label: 'Edit', icon: 'i-lucide-pencil', onSelect: () => openForm(a) },
      {
        label: a.enabled ? 'Pause' : 'Resume',
        icon: a.enabled ? 'i-lucide-pause' : 'i-lucide-play',
        onSelect: () => void setEnabled(a, !a.enabled),
      },
    ],
    [
      {
        label: 'Delete',
        icon: 'i-lucide-trash-2',
        color: 'error' as const,
        onSelect: () => {
          target.value = a
          deleting.value = true
        },
      },
    ],
  ]
}
</script>

<template>
  <div class="flex flex-col gap-6">
    <PageHeader title="Alerts" description="Hear about it when a server goes over a limit you set.">
      <template v-if="props.writable && alerts?.length" #actions>
        <p v-if="full" id="alerts-full" class="text-sm text-muted">
          There can be at most {{ ALERT_LIMIT }} alerts.
        </p>
        <UButton
          icon="i-lucide-plus"
          :disabled="full"
          :aria-describedby="full ? 'alerts-full' : undefined"
          @click="openForm()"
          >Add alert</UButton
        >
      </template>
    </PageHeader>

    <ActiveAlerts />

    <section aria-label="Alerts" class="flex flex-col gap-2">
      <p v-if="isPending" class="text-muted">Loading alerts</p>
      <UAlert
        v-else-if="error && !alerts"
        role="alert"
        color="error"
        variant="subtle"
        :description="errorMessage(error)"
      />
      <EmptyState
        v-else-if="!alerts?.length"
        title="No alerts yet"
        body="An alert watches your servers and emails you when one stays over a limit, and again when it recovers."
      >
        <UButton v-if="props.writable" icon="i-lucide-plus" @click="openForm()">Add alert</UButton>
      </EmptyState>
      <template v-else>
        <h2 class="nb-h2 text-highlighted">All alerts</h2>
        <ListGroup label="All alerts">
          <li
            v-for="a in alerts"
            :key="a.id"
            class="relative flex flex-col gap-3 px-4 py-3.5 text-sm sm:flex-row sm:items-center"
          >
            <div class="flex min-w-0 flex-1 flex-col gap-0.5 pr-8 sm:pr-0">
              <span class="font-semibold wrap-anywhere text-highlighted">{{ a.name }}</span>
              <span class="text-muted">{{ condition(a) }}</span>
            </div>
            <div class="flex min-w-0 flex-col gap-0.5 sm:w-56">
              <span class="wrap-anywhere" :class="a.covered ? 'text-default' : 'text-warning'">{{
                covers(a)
              }}</span>
              <span class="text-muted">{{ tells(a) }}</span>
            </div>
            <span class="flex items-center gap-2 sm:w-40" :class="status(a).text">
              <span
                class="size-2 shrink-0 rounded-full"
                :class="status(a).dot"
                aria-hidden="true"
              />{{ status(a).label }}
            </span>
            <UDropdownMenu v-if="props.writable" :items="menu(a)" :content="{ align: 'end' }">
              <UButton
                class="absolute top-2.5 right-2.5 sm:static"
                color="neutral"
                variant="ghost"
                size="sm"
                icon="i-lucide-ellipsis"
                :aria-label="`More actions for ${a.name}`"
              />
            </UDropdownMenu>
          </li>
        </ListGroup>
      </template>
    </section>

    <AlertHistory />

    <AlertForm v-model:open="formOpen" :alert="target" />
    <ConfirmDialog
      v-model:open="deleting"
      :title="`Delete ${target?.name ?? 'alert'}?`"
      body="Nebla stops watching for it. What it found stays in the history for 30 days."
      confirm-label="Delete alert"
      danger
      :loading="remove.isPending.value"
      @confirm="confirmDelete"
    />
  </div>
</template>
