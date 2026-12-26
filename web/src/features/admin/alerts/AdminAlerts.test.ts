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
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@nuxt/ui/composables/useToast'
import type { UiManifest, User } from '@/api/types'
import { makeAlert, makeIncident } from '@/features/alerts/fixtures'
import type { Alert, AlertIncident } from '@/features/alerts/queries'
import { useSession } from '@/lib/session'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import AdminAlertsPage from './AdminAlertsPage.vue'

let wrapper: VueWrapper | null = null
let alerts: Alert[]
let active: AlertIncident[]
let past: AlertIncident[]
let unreachable: string[]
let sent: { method: string; path: string; body: Record<string, unknown> }[]

const user = (id: number, email: string, is_admin: boolean) => ({
  ...{ id, email, name: '', is_admin, totp_enabled: false, passkey_count: 0 },
})
const USERS = [
  user(7, 'boss@example.com', true),
  user(8, 'second@example.com', true),
  user(9, 'plain@example.com', false),
]
const TARGETS = [
  { target: 'node:1/pve1', kind: 'node', name: 'pve1', location: 'eu-1' },
  { target: 'node:2/pve1', kind: 'node', name: 'pve1', location: 'eu-2' },
  { target: 'storage:1/ceph', kind: 'storage', name: 'ceph', location: 'eu-1' },
]

const text = () => document.body.textContent ?? ''
const shows = (s: string) => vi.waitFor(() => expect(text()).toContain(s), { timeout: 3000 })
const form = () => document.body.querySelector<HTMLFormElement>('#alert-form')!
const field = (name: string) => form().querySelector<HTMLInputElement>(`[name="${name}"]`)!
async function choose(name: string, value: string) {
  await vi.waitFor(() =>
    expect(form().querySelector(`[name="${name}"][value="${value}"]`)).not.toBeNull(),
  )
  form().querySelector<HTMLInputElement>(`[name="${name}"][value="${value}"]`)!.click()
  await flushPromises()
}
async function press(name: string) {
  const found = () =>
    [...document.body.querySelectorAll<HTMLButtonElement>('button,[role="menuitem"]')].filter(
      (b) => (b.getAttribute('aria-label') ?? b.textContent)?.trim() === name && !b.disabled,
    )
  await vi.waitFor(() => expect(found().length).toBeGreaterThan(0), { timeout: 3000 })
  found().at(-1)!.click()
  await flushPromises()
}
async function submit() {
  form().requestSubmit()
  await flushPromises()
}
async function open() {
  const router = testRouter([{ path: '/admin/alerts', component: { render: () => null } }])
  await router.push('/admin/alerts')
  wrapper = mountApp(AdminAlertsPage, { router }).wrapper
  await vi.waitFor(() => expect(text()).not.toContain('Loading'), { timeout: 3000 })
}
async function add() {
  await open()
  await press('Add alert')
  await shows('boss@example.com')
}

beforeEach(() => {
  alerts = []
  active = []
  past = []
  unreachable = []
  sent = []
  useSession().me.value = { id: 7, name: '', email: 'boss@example.com', is_admin: true } as User
  useSession().manifest.value = { password_reset_enabled: true } as UiManifest
  server.use(
    http.get('*/v1/admin/users', () =>
      json(200, {
        users: USERS,
        meta: { pagination: { page: 1, per_page: 50, total_entries: USERS.length } },
      }),
    ),
    http.get('*/v1/admin/alert_targets', () => json(200, { targets: TARGETS, unreachable })),
    http.get('*/v1/admin/alert_incidents', ({ request }) =>
      json(200, {
        incidents: new URL(request.url).searchParams.get('active') === 'true' ? active : past,
        next_before: null,
      }),
    ),
    http.all(/\/v1\/admin\/alerts(\/\d+)?$/, async ({ request }) => {
      if (request.method === 'GET') return json(200, { alerts, unreachable })
      const body = (await request.json()) as Record<string, unknown>
      const path = new URL(request.url).pathname.replace(/^.*\/v1/, '')
      sent.push({ method: request.method, path, body })
      alerts = [{ ...makeAlert(), ...body, recipients: [] }]
      return json(request.method === 'POST' ? 201 : 200, alerts[0])
    }),
  )
})

afterEach(() => {
  wrapper?.vm.$.appContext.app.runWithContext(() => useToast().clear())
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
  useSession().me.value = undefined
  useSession().manifest.value = undefined
})

describe('admin alerts', () => {
  it('starts from node memory, for all nodes, and offers no labels', async () => {
    await add()
    expect(field('name').value).toBe('Node memory')
    expect(form().querySelector('[name="scope"][value="label"]')).toBeNull()
    await submit()
    await shows('Added Node memory')
    expect(sent[0]).toEqual({
      method: 'POST',
      path: '/admin/alerts',
      body: {
        ...{ name: 'Node memory', metric: 'node_memory', limit: 90, for_minutes: 10 },
        ...{ scope: 'all', remind: 'never', recipients: [7], enabled: true },
      },
    })
  })

  it('has a preset for storage, which triggers at once', async () => {
    await add()
    await choose('preset', 'Storage almost full')
    expect(form().querySelector('[name="for_minutes"]')).toBeNull()
    await submit()
    await shows('Added Storage almost full')
    expect(sent[0]!.body).toMatchObject({ metric: 'storage_full', limit: 85, for_minutes: 0 })
  })

  it('tells nodes with the same name apart, and forgets them when storage is watched instead', async () => {
    await add()
    await choose('scope', 'chosen')
    await submit()
    await shows('Choose at least one node.')
    await choose('targets', 'node:2/pve1')
    expect(form().textContent).toContain('pve1 (eu-1)')
    expect(form().textContent).toContain('pve1 (eu-2)')
    expect(form().textContent).not.toContain('ceph')
    await choose('preset', 'Storage almost full')
    expect(form().textContent).not.toContain('pve1')
    await submit()
    await shows('Choose at least one storage.')
    await choose('targets', 'storage:1/ceph')
    await submit()
    await shows('Added Storage almost full')
    expect(sent[0]!.body).toMatchObject({ scope: 'chosen', targets: ['storage:1/ceph'] })
  })

  it('says which locations it cannot reach, and keeps what an alert watches there', async () => {
    unreachable = ['eu-3']
    alerts = [
      makeAlert({
        ...{ name: 'Busy', metric: 'node_cpu', scope: 'chosen', targets: ['node:3/pve9'] },
        recipients: [{ id: 7, name: '', email: 'boss@example.com' }],
      }),
    ]
    await open()
    document.body
      .querySelector('[aria-label="More actions for Busy"]')!
      .dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await press('Edit')
    await shows("Can't reach eu-3 now")
    await shows('pve9 (not found)')
    await submit()
    await shows('Saved Busy')
    expect(sent[0]).toMatchObject({ path: '/admin/alerts/1', body: { targets: ['node:3/pve9'] } })
  })

  it('says a location cannot be checked, instead of that an alert watches nothing', async () => {
    unreachable = ['eu-1']
    alerts = [
      makeAlert({ id: 1, name: 'a', metric: 'node_memory', covered: 0, active_count: 1 }),
      makeAlert({ id: 2, name: 'b', metric: 'node_memory', covered: 0 }),
      makeAlert({ id: 3, name: 'c', metric: 'node_memory', covered: 0, enabled: false }),
    ]
    await open()
    await shows("Can't reach eu-1, so its nodes and storage aren't being checked")
    const rows = [...document.body.querySelectorAll('section[aria-label="Alerts"] li')]
    const [a, b, c] = rows.map((l) => l.textContent!)
    expect(a).toContain('Active on 1 node')
    expect(b).toContain("Can't check now")
    expect(c).toContain('Paused')
    expect(text()).not.toContain('No nodes found')
    expect(text()).not.toContain('Not watching')
  })

  it('only offers admins to email', async () => {
    await add()
    const options = [...form().querySelectorAll('[name="person"] option')].map((o) => o.textContent)
    expect(options.join()).toContain('second@example.com')
    expect(options.join()).not.toContain('plain@example.com')
  })

  it('speaks of nodes and storage in its lists', async () => {
    alerts = [
      makeAlert({ id: 1, name: 'a', metric: 'node_memory', covered: 2, active_count: 1 }),
      makeAlert({ id: 2, name: 'b', metric: 'storage_full', for_minutes: 0, covered: 4 }),
      makeAlert({ id: 3, name: 'c', metric: 'storage_full', scope: 'chosen', covered: 0 }),
      makeAlert({ id: 4, name: 'd', metric: 'node_cpu', scope: 'chosen', covered: 1 }),
    ]
    const node = {
      metric: 'node_memory',
      target: 'node:1/pve1',
      target_name: 'pve1 (eu-1)',
    } as const
    active = [makeIncident(node)]
    past = [
      makeIncident({ ...node, id: 2, ended_at: '2026-12-25T11:26:00Z', end_reason: 'deleted' }),
    ]
    await open()
    const rows = [...document.body.querySelectorAll('section[aria-label="Alerts"] li')]
    const [a, b, c, d] = rows.map((l) => l.textContent!)
    expect(a).toContain('All nodes (2)')
    expect(a).toContain('Active on 1 node')
    expect(b).toContain('Storage usage above 90%')
    expect(b).toContain('All storage (4)')
    expect(c).toContain('No storage found')
    expect(d).toContain('1 chosen node')
    await shows('Node removed')
    expect(text()).toContain('Node memory 97.4%, limit 90%')
    expect(text()).not.toContain('erver')
    expect(document.body.querySelector('section a')).toBeNull()
  })
})
