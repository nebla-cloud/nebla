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

import { describe, expect, it } from 'vitest'
import { defineComponent, h } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createAppRouter } from '@/router'
import { navItems } from './nav'

const Stub = defineComponent({ render: () => h('div') })
const router = createRouter({
  history: createMemoryHistory(),
  routes: [
    {
      path: '/a',
      name: 'a',
      component: Stub,
      meta: { side: 'project', nav: { label: 'A', order: 1 } },
    },
    {
      path: '/b',
      name: 'b',
      component: Stub,
      meta: { side: 'project', nav: { label: 'B', order: 2 }, roles: ['owner', 'admin'] },
    },
  ],
})

describe('navItems', () => {
  it('lists a role-gated route for an allowed role', () => {
    expect(navItems(router, 'project', 'admin').filter((i) => !i.soon).map((i) => i.name)).toEqual(['a', 'b'])
  })
  it('hides it for another role', () => {
    expect(navItems(router, 'project', 'member').filter((i) => !i.soon).map((i) => i.name)).toEqual(['a'])
  })
  it('hides it when the role is unknown', () => {
    expect(navItems(router, 'project', undefined).filter((i) => !i.soon).map((i) => i.name)).toEqual(['a'])
  })
})

describe('navItems groups and soon entries', () => {
  const app = () => createAppRouter(createMemoryHistory())

  it('links to Firewalls on the project side', () => {
    const fw = navItems(app(), 'project', 'owner').find((i) => i.label === 'Firewalls')
    expect(fw).toMatchObject({ name: 'firewalls', icon: 'i-lucide-shield' })
    expect(fw?.soon).toBeUndefined()
  })
  it('drops the Volumes soon entry even while the real one is hidden', () => {
    expect(navItems(app(), 'project', 'owner').filter((i) => i.label === 'Volumes')).toEqual([])
  })
  it('drops the soon entry when a real item has the same label', () => {
    const r = createRouter({
      history: createMemoryHistory(),
      routes: [
        {
          path: '/volumes',
          name: 'volumes',
          component: Stub,
          meta: { side: 'project', nav: { label: 'Volumes', order: 12 } },
        },
      ],
    })
    const items = navItems(r, 'project').filter((i) => i.label === 'Volumes')
    expect(items).toHaveLength(1)
    expect(items[0]!.soon).toBeUndefined()
    expect(items[0]!.icon).toBe('i-lucide-circle-dot')
  })
  it('excludes API tokens for members', () => {
    expect(navItems(app(), 'project', 'member').map((i) => i.label)).not.toContain('API tokens')
  })
  it('shows the audit log only to project owners, and to panel admins', () => {
    const labels = (role: 'owner' | 'admin' | 'member' | 'read_only') =>
      navItems(app(), 'project', role).map((i) => i.label)
    expect(labels('owner')).toContain('Audit log')
    for (const role of ['admin', 'member', 'read_only'] as const)
      expect(labels(role)).not.toContain('Audit log')
    expect(navItems(app(), 'admin').map((i) => i.label)).toContain('Audit log')
  })
  it('puts webhooks after the audit log, for project owners and panel admins only', () => {
    const labels = (role: 'owner' | 'admin' | 'member' | 'read_only') =>
      navItems(app(), 'project', role).map((i) => i.label)
    const after = (l: string[]) => l[l.indexOf('Audit log') + 1]
    expect(after(labels('owner'))).toBe('Webhooks')
    for (const role of ['admin', 'member', 'read_only'] as const)
      expect(labels(role)).not.toContain('Webhooks')
    expect(after(navItems(app(), 'admin').map((i) => i.label))).toBe('Webhooks')
  })
  it('shows alerts to every project role', () => {
    for (const role of ['owner', 'admin', 'member', 'read_only'] as const)
      expect(navItems(app(), 'project', role).map((i) => i.label)).toContain('Alerts')
  })
  it('orders project groups Servers, Access, Project', () => {
    const items = navItems(app(), 'project', 'owner')
    const labels = items.map((i) => i.label)
    expect(labels.indexOf('Servers')).toBeLessThan(labels.indexOf('SSH keys'))
    expect(labels.indexOf('Members')).toBeLessThan(labels.indexOf('Activity'))
    expect(items.find((i) => i.label === 'SSH keys')!.group).toBe('Access')
    expect(items.find((i) => i.label === 'Settings')!.group).toBe('Project')
    expect(items.find((i) => i.label === 'Servers')!.group).toBeNull()
  })
  it('groups the admin side', () => {
    const items = navItems(app(), 'admin')
    expect(items.find((i) => i.label === 'Users')!.group).toBe('People')
    expect(items.find((i) => i.label === 'Settings')!.group).toBe('System')
    expect(items.find((i) => i.label === 'IP pools')!.icon).toBe('i-lucide-network')
  })
})
