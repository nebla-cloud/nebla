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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from 'msw'
import type { VueWrapper } from '@vue/test-utils'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import AuditLog from './AuditLog.vue'
import type { AuditEntry } from './queries'
import { makeEntry as entry } from './fixtures'

let asked: URL[] = []
let wrappers: VueWrapper[] = []

type Reply = { entries: AuditEntry[]; next_before: number | null }

function serve(reply: (u: URL) => Reply | Response) {
  const answer = ({ request }: { request: Request }) => {
    const u = new URL(request.url)
    asked.push(u)
    const r = reply(u)
    return r instanceof Response ? r : json(200, r)
  }
  server.use(
    http.get('*/v1/projects/1/audit_log', answer),
    http.get('*/v1/admin/audit_log', answer),
    http.get('*/v1/projects/1', () => json(200, { id: 1, name: 'shop', role: 'owner' })),
    http.get('*/v1/projects/1/members', () =>
      json(200, {
        members: [{ user_id: 5, email: 'jo@example.com', name: 'Jo', role: 'member' }],
      }),
    ),
    http.get('*/v1/projects/1/tokens', () => json(200, { tokens: [{ id: 3, name: 'ci' }] })),
    http.get('*/v1/admin/users', ({ request }) => {
      const page = Number(new URL(request.url).searchParams.get('page'))
      const all = [...Array(120).keys()].map((i) => ({ id: i + 100, email: `u${i}@example.com` }))
      return json(200, {
        users: all.slice((page - 1) * 50, page * 50),
        meta: { pagination: { page, per_page: 50, total_entries: all.length } },
      })
    }),
  )
}

async function open(url: string, scope: 'project' | 'admin' = 'project') {
  const router = testRouter([
    { path: '/p/:projectId/audit-log', name: 'audit-log', component: { render: () => null } },
    { path: '/admin/audit-log', name: 'admin-audit-log', component: { render: () => null } },
    {
      path: '/admin/projects/:projectId',
      name: 'admin-project',
      component: { render: () => null },
    },
  ])
  await router.push(url)
  const m = mountApp(AuditLog, { router, props: { scope } })
  wrappers.push(m.wrapper)
  return m
}

const log = '/p/1/audit-log'
const settled = (w: VueWrapper, text: string) =>
  vi.waitFor(() => expect(w.text()).toContain(text), { timeout: 3000 })
const last = () => asked.at(-1)!.searchParams
const daysAsked = () => (Date.now() - new Date(last().get('since')!).getTime()) / 86_400_000

beforeEach(() => {
  asked = []
  vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 25, 15, 0) })
})

afterEach(() => {
  wrappers.forEach((w) => w.unmount())
  wrappers = []
  document.body.innerHTML = ''
  vi.useRealTimers()
})

describe('AuditLog', () => {
  it('groups entries by day and says who did what from where', async () => {
    serve(() => ({
      entries: [
        entry({ id: 4, created_at: new Date(2026, 11, 25, 14, 2).toISOString() }),
        entry({
          id: 3,
          created_at: new Date(2026, 11, 25, 13, 55).toISOString(),
          event: 'firewall.set_rules',
          actor: { kind: 'token', id: 3, name: 'ci' },
          ip: null,
          resources: [{ type: 'firewall', id: 2, name: 'web' }],
          changes: [{ field: 'rules', old: ['a'], new: ['a', 'b'] }],
        }),
        entry({
          id: 2,
          created_at: new Date(2026, 11, 24, 3, 0).toISOString(),
          event: 'backup.create',
          outcome: 'failed',
          error_code: 'timed_out',
          actor: { kind: 'system', id: null, name: 'Nebla' },
        }),
        entry({ id: 1, created_at: new Date(2026, 11, 20, 3, 0).toISOString() }),
      ],
      next_before: null,
    }))
    const { wrapper } = await open(log)
    await settled(wrapper, 'Deleted server web-1')
    expect(wrapper.findAll('h2').map((h) => h.text())).toEqual([
      'Today',
      'Yesterday',
      '20 Dec 2026',
    ])
    const rows = wrapper.findAll('li').map((l) => l.text())
    expect(rows[0]).toContain('14:02')
    expect(rows[0]).toContain('jo@example.com')
    expect(rows[0]).toContain('10.1.2.3')
    expect(rows[1]).toContain('API token')
    expect(rows[1]).toContain('Rules: added b')
    expect(rows[2]).toContain('Backing up server web-1 failed')
    expect(rows[2]).toContain('It took too long.')
    expect(wrapper.text()).not.toContain('Load more')
  })

  it('asks for the last 30 days, and keeps each filter in the address', async () => {
    serve(() => ({ entries: [entry()], next_before: null }))
    const { wrapper, router } = await open(log)
    await settled(wrapper, 'Deleted server web-1')
    expect(daysAsked()).toBeCloseTo(30, 2)
    expect(last().getAll('event')).toEqual([])

    await wrapper.get('select[aria-label="Filter by event"]').setValue('volumes')
    await vi.waitFor(() => expect(last().getAll('event')).toContain('volume.attach'))
    expect(
      last()
        .getAll('event')
        .every((e) => e.startsWith('volume.')),
    ).toBe(true)
    await vi.waitFor(() => expect(wrapper.text()).toContain('jo@example.com'))
    await wrapper.get('select[aria-label="Filter by person"]').setValue('user:5')
    await vi.waitFor(() => expect(last().get('actor_id')).toBe('5'))
    expect(last().get('actor_kind')).toBe('user')
    await wrapper.get('select[aria-label="Filter by date"]').setValue('all')
    await vi.waitFor(() => expect(last().has('since')).toBe(false))
    expect(router.currentRoute.value.query).toEqual({
      type: 'volumes',
      actor: 'user:5',
      days: 'all',
    })
  })

  it('opens with the filters in the address and ignores nonsense', async () => {
    serve(() => ({ entries: [], next_before: null }))
    const { wrapper } = await open(`${log}?type=backups&actor=system&days=7`)
    await settled(wrapper, 'Nothing matches these filters.')
    expect(last().getAll('event')).toEqual(['backup.create', 'backup.restore', 'backup.delete'])
    expect(last().get('actor_kind')).toBe('system')
    expect(last().has('actor_id')).toBe(false)
    expect(daysAsked()).toBeCloseTo(7, 2)

    asked = []
    const other = await open(`${log}?type=nope&actor=user:x&days=-1`)
    await settled(other.wrapper, 'Nothing in the last 30 days.')
    expect([...last().keys()]).toEqual(['since'])
  })

  it('offers everyone who can appear, even someone who has left', async () => {
    serve(() => ({
      entries: [entry({ actor: { kind: 'user', id: 44, name: 'gone@example.com' } })],
      next_before: null,
    }))
    const { wrapper } = await open(log)
    const options = () =>
      wrapper
        .get('select[aria-label="Filter by person"]')
        .findAll('option')
        .map((o) => [o.attributes('value'), o.text()])
    await vi.waitFor(() => {
      expect(options()).toContainEqual(['user:44', 'gone@example.com'])
      expect(options()).toContainEqual(['user:5', 'jo@example.com'])
      expect(options()).toContainEqual(['token:3', 'ci (API token)'])
      expect(options()).toContainEqual(['system', 'Nebla'])
    })
  })

  it('loads older entries, and keeps the list when that fails', async () => {
    let broken = true
    serve((u) => {
      if (!u.searchParams.get('before')) return { entries: [entry({ id: 60 })], next_before: 60 }
      if (broken) return json(500, { error: { code: 'internal', message: 'Boom.' } })
      return {
        entries: [entry({ id: 59, resources: [{ type: 'server', id: 1, name: 'old-1' }] })],
        next_before: null,
      }
    })
    const { wrapper } = await open(log)
    await settled(wrapper, 'Load more')
    const more = () => wrapper.findAll('button').find((b) => b.text() === 'Load more')
    await more()!.trigger('click')
    await settled(wrapper, 'Boom.')
    expect(wrapper.text()).toContain('Deleted server web-1')
    broken = false
    await more()!.trigger('click')
    await settled(wrapper, 'Deleted server old-1')
    expect(last().get('before')).toBe('60')
    expect(wrapper.text()).toContain('Deleted server web-1')
    expect(more()).toBeUndefined()
  })

  it('shows loading, then an error it can recover from', async () => {
    serve(() => json(500, { error: { code: 'internal', message: 'Boom.' } }))
    const { wrapper } = await open(log)
    expect(wrapper.text()).toContain('Loading the audit log')
    await vi.waitFor(() => expect(wrapper.get('[role=alert]').text()).toContain('Boom.'))
  })

  it('exports with the filters on the page', async () => {
    serve(() => ({ entries: [entry()], next_before: null }))
    const { wrapper } = await open(`${log}?type=project&actor=token:3&days=all`)
    await settled(wrapper, 'Deleted server web-1')
    const button = wrapper.findAll('button').find((b) => b.text() === 'Export')!
    await button.trigger('click')
    const links = await vi.waitFor(() => {
      const l = [...document.querySelectorAll<HTMLAnchorElement>('a[download]')]
      expect(l).toHaveLength(2)
      return l
    })
    const urls = links.map((l) => new URL(l.href))
    expect(urls.map((u) => u.searchParams.get('format'))).toEqual(['csv', 'jsonl'])
    for (const u of urls) {
      expect(u.pathname).toBe('/v1/projects/1/audit_log/export')
      expect(u.searchParams.getAll('event')).toContain('project.quota_update')
      expect(u.searchParams.get('actor_kind')).toBe('token')
      expect(u.searchParams.get('actor_id')).toBe('3')
      expect(u.searchParams.has('since')).toBe(false)
    }
  })

  it('shows the project and panel-only events to panel admins', async () => {
    serve(() => ({ entries: [entry({ panel_admin: true })], next_before: null }))
    const admin = await open('/admin/audit-log?type=sign-ins', 'admin')
    await settled(admin.wrapper, 'Deleted server web-1')
    expect(asked.at(-1)!.pathname).toBe('/v1/admin/audit_log')
    expect(last().getAll('event')).toEqual(['session.login', 'session.logout'])
    expect(admin.wrapper.get('a[href="/admin/projects/1"]').text()).toBe('shop')
    expect(admin.wrapper.text()).toContain('Panel admin')
    // Everyone can be picked, not only the first page of users.
    await vi.waitFor(() => {
      expect(admin.wrapper.find('option[value="user:100"]').exists()).toBe(true)
      expect(admin.wrapper.find('option[value="user:219"]').exists()).toBe(true)
    })

    // The panel-only group isn't offered in a project.
    asked = []
    const project = await open(`${log}?type=sign-ins`)
    await settled(project.wrapper, 'Deleted server web-1')
    expect(last().getAll('event')).toEqual([])
    expect(project.wrapper.text()).not.toContain('Sign-ins')
  })
})
