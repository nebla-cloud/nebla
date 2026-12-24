// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

import type { RouteLocationNormalized, RouteLocationRaw, Router } from 'vue-router'
import { ApiError } from '@/api/errors'
import type { Project, User } from '@/api/types'
import { panelReady } from '@/features/admin/getready/checklist'
import { projectQuery, projectsQuery } from '@/features/projects/queries'
import { nextPath } from '@/lib/nextPath'
import { parseProjectId, readLastProject } from '@/lib/project'
import { queryClient } from '@/lib/queryClient'
import { ensureSession, useSession } from '@/lib/session'

export function safeNext(v: unknown): string | null {
  if (typeof v !== 'string' || !v.startsWith('/')) return null
  if (v.startsWith('//') || v.startsWith('/\\')) return null
  return v
}

// Renders the not-found page while keeping the address the user typed.
export function notFound(to: RouteLocationNormalized): RouteLocationRaw {
  return {
    name: 'not-found',
    params: { pathMatch: to.path.split('/').slice(1) },
    query: to.query,
    hash: to.hash,
  }
}

export async function resolveRoot(me: User): Promise<RouteLocationRaw> {
  if (me.is_admin && (await panelReady(queryClient)) === false) return { name: 'admin-get-ready' }
  const projects = await queryClient.fetchQuery(projectsQuery())
  const last = readLastProject()
  const pick = projects.find((p) => p.id === last) ?? projects[0]
  return pick ? { path: `/p/${pick.id}/servers` } : { name: 'projects' }
}

async function projectFor(id: number): Promise<Project | null> {
  try {
    return await queryClient.fetchQuery({ ...projectQuery(id), staleTime: 30_000 })
  } catch (e) {
    if (e instanceof ApiError && (e.status === 404 || e.status === 403)) return null
    throw e
  }
}

export function installGuards(router: Router): void {
  router.beforeEach(async (to) => {
    await ensureSession()
    const { manifest, me } = useSession()

    if (manifest.value?.setup_required) return to.name === 'setup' ? true : { name: 'setup' }
    if (to.name === 'setup') return { name: 'root' }

    // Held until two-factor is set up; links from emails still open.
    const held = me.value?.two_factor_setup_required === true
    if (to.name === 'two-factor-setup' && me.value && !held)
      return safeNext(to.query.next) ?? { name: 'root' }
    if (held && to.name !== 'two-factor-setup') {
      if (to.name === 'login')
        return { name: 'two-factor-setup', query: { next: safeNext(to.query.next) ?? undefined } }
      if (!to.meta.public || to.meta.guestOnly || to.name === 'invite')
        return { name: 'two-factor-setup', query: { next: nextPath(to) } }
    }

    if (to.meta.guestOnly && me.value) return { name: 'root' }

    if (to.meta.public) {
      if (to.name === 'login' && me.value) return safeNext(to.query.next) ?? { name: 'root' }
      return true
    }
    if (!me.value) return { name: 'login', query: { next: nextPath(to) } }

    if (to.meta.side === 'admin' && !me.value.is_admin) return notFound(to)
    if (to.name === 'root') return resolveRoot(me.value)

    if ('projectId' in to.params) {
      const id = parseProjectId(to.params.projectId)
      const project = id === null ? null : await projectFor(id)
      if (!project) return notFound(to)
      if (to.meta.roles && !to.meta.roles.includes(project.role)) return notFound(to)
    }
    return true
  })
}
