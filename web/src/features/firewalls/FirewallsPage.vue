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
import ResourceIcon from '@/components/ResourceIcon.vue'
import { errorMessage } from '@/api/errors'
import EmptyState from '@/components/EmptyState.vue'
import LabelChip from '@/components/LabelChip.vue'
import ListGroup from '@/components/ListGroup.vue'
import ListRow from '@/components/ListRow.vue'
import PageHeader from '@/components/PageHeader.vue'
import { useCurrentProject } from '@/lib/project'
import { canWrite } from '@/lib/roles'
import CreateFirewallModal from './CreateFirewallModal.vue'
import { appliedServerCount, ruleCounts, useFirewalls } from './queries'

const { projectId, project } = useCurrentProject()
const writable = computed(() => canWrite(project.value?.role))
const { data: firewalls, isPending, error } = useFirewalls()
const creating = ref(false)

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`
</script>

<template>
  <div class="flex flex-col gap-6">
    <PageHeader title="Firewalls" description="Rules for the traffic your servers accept and send.">
      <template v-if="writable && firewalls?.length" #actions>
        <UButton icon="i-lucide-plus" @click="creating = true">Create firewall</UButton>
      </template>
    </PageHeader>

    <UAlert v-if="error" color="error" variant="subtle" :description="errorMessage(error)" />
    <p v-else-if="isPending" class="text-muted">Loading firewalls…</p>
    <EmptyState
      v-else-if="!firewalls?.length"
      title="No firewalls yet"
      body="A firewall holds Inbound and Outbound rules. Apply it to servers directly or by label."
    >
      <UButton v-if="writable" icon="i-lucide-plus" @click="creating = true">
        Create firewall
      </UButton>
    </EmptyState>
    <ListGroup v-else label="Firewalls">
      <ListRow
        v-for="f in firewalls"
        :key="f.id"
        :to="{ name: 'firewall', params: { projectId, firewallId: f.id } }"
      >
        <template #leading><ResourceIcon name="i-lucide-shield" /></template>
        <span class="flex min-w-0 flex-col gap-1">
          <span class="truncate">{{ f.name }}</span>
          <span class="whitespace-normal text-sm font-normal text-muted">
            {{ ruleCounts(f).inbound }} inbound · {{ ruleCounts(f).outbound }} outbound · Applied to
            {{ plural(appliedServerCount(f), 'server') }}
          </span>
          <span v-if="Object.keys(f.labels).length" class="hidden flex-wrap gap-1 sm:flex">
            <LabelChip v-for="(v, k) in f.labels" :key="k" :k="String(k)" :v="v" />
          </span>
        </span>
        <template v-if="f.rules.length" #below>
          <details class="px-4 pb-4 text-sm sm:ps-16">
            <summary class="w-fit cursor-pointer font-medium text-toned hover:text-highlighted">
              View rules<span class="sr-only"> for {{ f.name }}</span>
            </summary>
            <div class="mt-3 divide-y divide-default rounded-xl bg-muted px-3">
              <div
                v-for="(rule, index) in f.rules"
                :key="index"
                class="grid gap-x-3 py-2 sm:grid-cols-[6rem_8rem_1fr]"
              >
                <span>{{ rule.direction === 'in' ? 'Inbound' : 'Outbound' }}</span>
                <span class="font-medium">{{ rule.protocol.toUpperCase() }} {{ rule.port }}</span>
                <span class="nb-mono wrap-anywhere">{{
                  (rule.direction === 'in' ? rule.source_ips : rule.destination_ips)?.join(', ')
                }}</span>
                <span v-if="rule.description" class="wrap-anywhere text-muted sm:col-span-3">{{
                  rule.description
                }}</span>
              </div>
            </div>
          </details>
        </template>
      </ListRow>
    </ListGroup>

    <CreateFirewallModal v-model:open="creating" />
  </div>
</template>
