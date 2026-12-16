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
import UIcon from '@nuxt/ui/components/Icon.vue'
import { roleLabel } from '@/lib/roles'
import ProjectActivity from './ProjectActivity.vue'
import { RouterLink, useRoute } from 'vue-router'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import { errorMessage } from '@/api/errors'
import AccountMenu from '@/components/AccountMenu.vue'
import EmptyState from '@/components/EmptyState.vue'
import Lockup from '@/components/Lockup.vue'
import PageHeader from '@/components/PageHeader.vue'
import Panel from '@/components/Panel.vue'
import TopBar from '@/layouts/TopBar.vue'
import { useSession } from '@/lib/session'
import NewProjectForm from './NewProjectForm.vue'
import { useProjects } from './queries'

const route = useRoute()
const { me } = useSession()
const { data: projects, isPending, error: loadError } = useProjects()

const focusNew = computed(() => route.query.new !== undefined)

function plural(n: number, word: string) {
  return `${n} ${word}${n === 1 ? '' : 's'}`
}
</script>

<template>
  <div class="min-h-dvh">
    <TopBar>
      <template #leading>
        <span class="flex min-w-0 px-2 lg:px-0"><Lockup :height="22" /></span>
      </template>
      <template #actions>
        <UButton v-if="me?.is_admin" to="/admin" color="neutral" variant="ghost">Admin</UButton>
        <div class="w-44 sm:w-56"><AccountMenu /></div>
      </template>
    </TopBar>

    <main class="mx-auto flex w-full max-w-4xl flex-col gap-5 px-4 py-10 sm:px-8">
      <PageHeader :title="focusNew && projects?.length ? 'New project' : 'Projects'">
        <template v-if="projects?.length && !focusNew" #actions>
          <UButton icon="i-lucide-plus" to="/projects?new">New project</UButton>
        </template>
      </PageHeader>

      <UAlert
        v-if="loadError"
        color="error"
        variant="subtle"
        :description="errorMessage(loadError)"
      />
      <p v-else-if="isPending" class="text-muted">Loading projects…</p>

      <template v-else>
        <template v-if="projects?.length">
          <Panel v-if="focusNew" title="Group your servers, resources and members">
            <template #header-actions>
              <UButton color="neutral" variant="ghost" to="/projects" replace>Cancel</UButton>
            </template>
            <NewProjectForm autofocus />
          </Panel>
          <div v-else class="grid gap-3 sm:grid-cols-2 md:grid-cols-3">
            <RouterLink
              v-for="p in projects"
              :key="p.id"
              :to="`/p/${p.id}/servers`"
              class="group flex min-w-0 flex-col gap-2 rounded-(--nb-radius-panel) border border-default bg-elevated p-5 transition-colors hover:border-(--nb-focus) focus-visible:outline-2 focus-visible:outline-primary"
            >
              <span class="flex items-center justify-between gap-3">
                <span class="nb-h2 truncate text-highlighted">{{ p.name }}</span>
                <UIcon
                  name="i-lucide-arrow-up-right"
                  class="size-4 shrink-0 text-muted group-hover:text-highlighted"
                />
              </span>
              <span class="text-sm text-muted"
                >{{ roleLabel(p.role) }} · {{ plural(p.usage.servers, 'server') }}</span
              >
            </RouterLink>
          </div>
          <ProjectActivity v-if="!focusNew" :projects="projects" />
        </template>
        <EmptyState
          v-else
          title="Create your first project"
          body="A project holds your servers and SSH keys. Name it after what it runs, like Home lab."
        >
          <NewProjectForm autofocus />
        </EmptyState>
      </template>
    </main>
  </div>
</template>
