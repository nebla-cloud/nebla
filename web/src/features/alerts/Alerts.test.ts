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
import { makeServer } from '@/features/servers/fixtures'
import { useSession } from '@/lib/session'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { makeAlert, makeIncident } from './fixtures'
import ProjectAlertsPage from './ProjectAlertsPage.vue'
import type { Alert, AlertIncident } from './queries'

let wrapper: VueWrapper | null = null
let alerts: Alert[]
let active: AlertIncident[]
let past: (before: string | null) => { incidents: AlertIncident[]; next_before: number | null }
let role: string
let reads: number
let calls: { method: string; path: string; body: unknown }[]
let refuse: { code: string; message: string } | null

const MEMBERS = [
  { user_id: 7, name: 'Jo', email: 'jo@example.com', role: 'owner' },
  { user_id: 8, name: 'Sam', email: 'sam@example.com', role: 'member' },
]

const text = () => document.body.textContent ?? ''
const shows = (s: string) => vi.waitFor(() => expect(text()).toContain(s), { timeout: 3000 })
const gone = (s: string) => vi.waitFor(() => expect(text()).not.toContain(s), { timeout: 3000 })
const all = <T extends HTMLElement>(css: string) => [...document.body.querySelectorAll<T>(css)]
const nameOf = (b: HTMLElement) => (b.getAttribute('aria-label') ?? b.textContent)?.trim()
const named = (name: string) =>
  all<HTMLButtonElement>('button,[role="menuitem"]').filter((b) => nameOf(b) === name)

async function press(name: string) {
  await vi.waitFor(
    () => {
      expect(named(name).length).toBeGreaterThan(0)
      expect(named(name).at(-1)!.disabled).not.toBe(true)
    },
    { timeout: 3000 },
  )
  named(name).at(-1)!.click()
  await flushPromises()
}
async function menu(name = 'High CPU') {
  named(`More actions for ${name}`)[0]!.dispatchEvent(
    new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }),
  )
  await vi.waitFor(() => expect(all('[role="menuitem"]').length).toBeGreaterThan(0), {
    timeout: 3000,
  })
}
const field = <T extends HTMLInputElement | HTMLSelectElement = HTMLInputElement>(name: string) =>
  document.body.querySelector<T>(`#alert-form [name="${name}"]`)!
async function type(name: string, value: string) {
  field(name).value = value
  field(name).dispatchEvent(new Event('input', { bubbles: true }))
  field(name).dispatchEvent(new Event('change', { bubbles: true }))
  await flushPromises()
}
async function choose(name: string, value: string) {
  document.body
    .querySelector<HTMLInputElement>(`#alert-form [name="${name}"][value="${value}"]`)!
    .click()
  await flushPromises()
}
async function submit() {
  await vi.waitFor(() => expect(text()).not.toContain('Loading people'), { timeout: 3000 })
  document.body.querySelector<HTMLFormElement>('#alert-form')!.requestSubmit()
  await flushPromises()
}
const sent = (method: string) => calls.filter((c) => c.method === method)
const section = (label: string) =>
  document.body.querySelector<HTMLElement>(`section[aria-label="${label}"]`)!

async function open() {
  const router = testRouter([
    { path: '/p/:projectId/alerts', component: { render: () => null } },
    {
      path: '/p/:projectId/servers/:serverId',
      name: 'server',
      component: { render: () => null },
    },
  ])
  await router.push('/p/1/alerts')
  wrapper = mountApp(ProjectAlertsPage, { router }).wrapper
  await gone('Loading alerts')
  await flushPromises()
}
async function add() {
  await open()
  await press('Add alert')
  await shows('jo@example.com')
}

beforeEach(() => {
  alerts = [makeAlert()]
  active = []
  past = () => ({ incidents: [], next_before: null })
  role = 'owner'
  reads = 0
  calls = []
  refuse = null
  useSession().me.value = { id: 7, name: 'Jo', email: 'jo@example.com' } as User
  useSession().manifest.value = { password_reset_enabled: true } as UiManifest
  server.use(
    http.get('*/v1/projects/1', () => json(200, { id: 1, name: 'shop', role })),
    http.get('*/v1/projects/1/members', () => json(200, { members: MEMBERS })),
    http.get('*/v1/servers', ({ request }) => {
      const q = new URL(request.url).searchParams.get('label_selector')
      if (q === 'bad=')
        return json(422, { error: { code: 'invalid_input', message: 'invalid label selector' } })
      const list = [
        makeServer({ id: 12, name: 'web-1' }),
        ...(q ? [] : [makeServer({ id: 13, name: 'db-1' })]),
      ]
      const servers = q === 'env=none' ? [] : list
      return json(200, {
        servers,
        meta: { pagination: { page: 1, per_page: 50, total_entries: servers.length } },
      })
    }),
    http.get('*/v1/alert_incidents', ({ request }) => {
      const q = new URL(request.url).searchParams
      if (q.get('active') === 'true') {
        reads++
        return json(200, { incidents: active, next_before: null })
      }
      return json(200, past(q.get('before')))
    }),
    http.all(/\/v1\/alerts(\/\d+)?$/, async ({ request }) => {
      const path = new URL(request.url).pathname.replace(/^.*\/v1/, '')
      const id = Number(path.split('/')[2])
      if (request.method === 'GET')
        return json(200, id ? alerts.find((a) => a.id === id) : { alerts })
      const raw = await request.text()
      const body = raw ? JSON.parse(raw) : null
      calls.push({ method: request.method, path, body })
      if (refuse) return json(422, { error: refuse })
      if (request.method === 'DELETE') {
        alerts = alerts.filter((a) => a.id !== id)
        return new Response(null, { status: 204 })
      }
      const saved = { ...makeAlert({ id: id || 2 }), ...body, recipients: [] }
      alerts = id ? alerts.map((a) => (a.id === id ? saved : a)) : [...alerts, saved]
      return json(id ? 200 : 201, saved)
    }),
  )
})

afterEach(() => {
  // Toasts are shared, so one test's would show in the next.
  wrapper?.vm.$.appContext.app.runWithContext(() => useToast().clear())
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
  useSession().me.value = undefined
  useSession().manifest.value = undefined
  vi.useRealTimers()
})

describe('alerts page', () => {
  it('has an empty state for each section', async () => {
    alerts = []
    await open()
    await shows('No alerts yet')
    expect(section('Active now').textContent).toContain('Nothing is over its limit')
    expect(section('History').textContent).toContain('No alerts in the last 30 days')
  })

  it('lists what is active, with its value, limit and server', async () => {
    active = [makeIncident()]
    await open()
    await shows('web-1')
    const row = section('Active now')
    expect(row.textContent).toContain('CPU 97.4%, limit 90%')
    expect(row.textContent).toMatch(/since 25 Dec 2026/)
    expect(row.querySelector('a')!.getAttribute('href')).toBe('/p/1/servers/12')
  })

  it('reads what is active again every 30 seconds', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] })
    await open()
    await vi.waitFor(() => expect(reads).toBe(1))
    active = [makeIncident()]
    await vi.advanceTimersByTimeAsync(29_000)
    expect(reads).toBe(1)
    await vi.advanceTimersByTimeAsync(2_000)
    await vi.waitFor(() => expect(reads).toBe(2))
    await shows('web-1')
  })

  it('says what each alert watches and who hears about it', async () => {
    alerts = [
      makeAlert({ id: 1, name: 'a' }),
      makeAlert({
        id: 2,
        name: 'b',
        scope: 'label',
        selector: 'env=prod',
        covered: 1,
        recipients: [],
        active_count: 1,
      }),
      makeAlert({ id: 3, name: 'c', scope: 'label', selector: 'env=x', covered: 0 }),
      makeAlert({ id: 4, name: 'd', enabled: false }),
    ]
    await open()
    const [a, b, c, d] = all('section[aria-label="Alerts"] li').map((l) => l.textContent!)
    expect(a).toContain('CPU above 90% for 10 minutes')
    expect(a).toContain('All servers (3)')
    expect(a).toContain('Emails 1 person')
    expect(a).toContain('OK')
    expect(b).toContain('env=prod (1 server)')
    expect(b).toContain('Only shown here')
    expect(b).toContain('Active on 1 server')
    expect(c).toContain('No servers match')
    expect(c).toContain('Not watching')
    expect(c).not.toContain('OK')
    expect(d).toContain('Paused')
  })

  it('lists the servers whose disks it cannot read, with what to do for each reason', async () => {
    const disk = { metric: 'server_disk_full', limit: 85, for_minutes: 0 } as const
    const unread = (server_id: number, reason: Alert['unreadable'][number]['reason']) => ({
      ...{ server_id, name: `s${server_id}`, reason },
    })
    alerts = [
      makeAlert({
        ...{ ...disk, id: 1, name: 'some', covered: 9 },
        unreadable: [unread(1, 'agent_off'), unread(2, 'agent_off'), unread(3, 'not_allowed')],
      }),
      makeAlert({
        ...{ ...disk, id: 2, name: 'none', covered: 1 },
        unreadable: [unread(4, 'agent_not_answering')],
      }),
    ]
    await open()
    const [some, none] = all('section[aria-label="Alerts"] li').map((l) => l.textContent!)
    expect(some).toContain('Disk usage above 85%')
    expect(some).toContain("Can't read 3 servers")
    expect(some).toContain('s1, s2: the guest agent option is off')
    expect(some).toContain("s3: Nebla isn't allowed to ask the guest agent")
    expect(some).toContain('VM.GuestAgent.Audit')
    expect(some).toContain('OK')
    expect(none).toContain("s4: the guest agent doesn't answer")
    expect(none).toContain('Not watching')
    expect(none).not.toContain('OK')
  })

  it('shows how long something lasted, why it ended, and loads older ones', async () => {
    past = (before) =>
      before
        ? {
            incidents: [
              makeIncident({
                id: 3,
                target_name: 'old-1',
                ended_at: '2026-12-25T11:09:00Z',
                end_reason: 'deleted',
              }),
            ],
            next_before: null,
          }
        : {
            incidents: [
              makeIncident({
                id: 5,
                target_name: 'web-3',
                detail: '/',
                peak_detail: '/var',
                ended_at: '2026-12-25T11:26:00Z',
                end_reason: 'recovered',
              }),
            ],
            next_before: 5,
          }
    await open()
    await shows('web-3')
    expect(section('History').textContent).toContain('for 22 minutes')
    expect(section('History').textContent).toContain('highest 99% (/var)')
    await press('Load more')
    await shows('old-1')
    expect(section('History').textContent).toContain('Server deleted')
  })

  it('pauses, resumes and deletes', async () => {
    await open()
    await menu()
    await press('Pause')
    await shows('Paused')
    expect(sent('PUT')[0]).toMatchObject({
      path: '/alerts/1',
      body: { name: 'High CPU', limit: 90, scope: 'all', recipients: [7], enabled: false },
    })
    await menu()
    await press('Resume')
    await vi.waitFor(() => expect(sent('PUT')).toHaveLength(2))
    expect(sent('PUT')[1]!.body).toMatchObject({ enabled: true })
    await vi.waitFor(() => expect(all('[role="menuitem"]')).toHaveLength(0), { timeout: 3000 })
    await menu()
    await press('Delete')
    await shows('Delete High CPU?')
    await press('Delete alert')
    await shows('No alerts yet')
    expect(sent('DELETE')[0]!.path).toBe('/alerts/1')
  })

  it("keeps a colleague's edit when pausing", async () => {
    await open()
    alerts = [makeAlert({ limit: 75 })]
    await menu()
    await press('Pause')
    await vi.waitFor(() => expect(sent('PUT')).toHaveLength(1))
    expect(sent('PUT')[0]!.body).toMatchObject({ limit: 75, enabled: false })
  })

  it('moves what recovered to the history by itself', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] })
    active = [makeIncident()]
    await open()
    await vi.waitFor(() => expect(section('Active now').textContent).toContain('web-1'))
    active = []
    past = () => ({
      incidents: [makeIncident({ ended_at: '2026-12-25T11:26:00Z', end_reason: 'recovered' })],
      next_before: null,
    })
    await vi.advanceTimersByTimeAsync(31_000)
    await vi.waitFor(() => expect(section('History').textContent).toContain('web-1'))
    expect(section('Active now').textContent).toContain('Nothing is over its limit')
  })

  it('says when there is more over its limit than it shows', async () => {
    active = [...Array(100).keys()].map((i) => makeIncident({ id: i + 1 }))
    await open()
    await shows('Showing the newest 100.')
  })

  it('is only for looking at with read-only access', async () => {
    role = 'read_only'
    await open()
    await shows('High CPU')
    expect(named('Add alert')).toHaveLength(0)
    expect(named('More actions for High CPU')).toHaveLength(0)
    alerts = []
    wrapper!.unmount()
    await open()
    await shows('No alerts yet')
    expect(named('Add alert')).toHaveLength(0)
  })

  it('stops at 20 and says why', async () => {
    alerts = [...Array(20).keys()].map((i) => makeAlert({ id: i + 1, name: `a${i}` }))
    await open()
    await shows('a19')
    expect(named('Add alert')[0]!.disabled).toBe(true)
    expect(text()).toContain('There can be at most 20 alerts.')
  })
})

describe('alert form', () => {
  it('has a preset for a full disk, which triggers at once and needs the guest agent', async () => {
    await add()
    await choose('preset', 'Disk almost full')
    expect(field('metric').value).toBe('server_disk_full')
    expect(field('for_minutes')).toBeNull()
    expect(text()).toContain('guest agent')
    await submit()
    await shows('Added Disk almost full')
    expect(sent('POST')[0]!.body).toMatchObject({
      ...{ metric: 'server_disk_full', limit: 85, for_minutes: 0, scope: 'all' },
    })
  })

  it('starts from high CPU and emails whoever adds it', async () => {
    await add()
    expect(field('name').value).toBe('High CPU')
    expect(field('metric').value).toBe('server_cpu')
    expect(field('limit').value).toBe('90')
    expect(field('for_minutes').value).toBe('10')
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toEqual({
      name: 'High CPU',
      metric: 'server_cpu',
      limit: 90,
      for_minutes: 10,
      scope: 'all',
      remind: 'never',
      recipients: [7],
      enabled: true,
    })
  })

  it('starts empty with Custom, and says what is missing', async () => {
    await add()
    await choose('preset', 'custom')
    expect(field('name').value).toBe('')
    expect(field('limit').value).toBe('')
    await submit()
    await shows('Enter a name.')
    expect(text()).toContain('Enter a whole number from 1 to 100.')
    expect(sent('POST')).toHaveLength(0)
  })

  it('warns that memory counts file cache', async () => {
    await add()
    const note = 'This counts file cache, so a healthy server can sit near 90%.'
    expect(text()).not.toContain(note)
    await type('metric', 'server_memory')
    expect(text()).toContain(note)
  })

  it('shows the unit of a rate and allows more than 100', async () => {
    await add()
    await type('metric', 'server_network_out')
    expect(document.body.querySelector('#alert-form')!.textContent).toContain('Mbit/s')
    await type('limit', '500')
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toMatchObject({ metric: 'server_network_out', limit: 500 })
  })

  it('adds and removes people, and says when nobody gets an email', async () => {
    await add()
    expect(text()).not.toContain("won't be emailed to anyone")
    await type('person', '8')
    await shows('sam@example.com')
    expect(named('Remove Sam')).toHaveLength(1)
    await press('Remove Jo')
    await press('Remove Sam')
    expect(text()).toContain("It only shows here and won't be emailed to anyone.")
    await type('person', '8')
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toMatchObject({ recipients: [8] })
  })

  it('says when email is not set up, and still saves', async () => {
    useSession().manifest.value = { password_reset_enabled: false } as UiManifest
    await add()
    expect(text()).toContain("Email isn't set up on this panel yet")
    await submit()
    await shows('Added High CPU')
  })

  it('does not add someone who only looks after the panel', async () => {
    useSession().me.value = { id: 99, name: 'Root', email: 'root@example.com' } as User
    await open()
    await press('Add alert')
    await shows("won't be emailed to anyone")
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toMatchObject({ recipients: [] })
  })

  it('counts the servers a label matches now', async () => {
    await add()
    await choose('scope', 'label')
    await submit()
    await shows('Enter a label, such as env=prod.')
    await type('selector', 'env=prod')
    await shows('Matches 1 server now')
    await type('selector', 'env=none')
    await shows('No servers match')
    await type('selector', 'env=prod')
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toMatchObject({ scope: 'label', selector: 'env=prod' })
  })

  it('watches only the chosen servers', async () => {
    await add()
    await choose('scope', 'chosen')
    await shows('db-1')
    await submit()
    await shows('Choose at least one server.')
    await choose('targets', 'server:13')
    await submit()
    await shows('Added High CPU')
    expect(sent('POST')[0]!.body).toMatchObject({ scope: 'chosen', targets: ['server:13'] })
  })

  it('keeps what an alert has when it is edited, even a deleted server', async () => {
    alerts = [
      makeAlert({
        name: 'Busy',
        limit: 80,
        scope: 'chosen',
        targets: ['server:12', 'server:99'],
        remind: 'daily',
        enabled: false,
      }),
    ]
    await open()
    await menu('Busy')
    await press('Edit')
    await shows('Edit Busy')
    expect(document.body.querySelector('[name="preset"]')).toBeNull()
    await shows('Server 99 (deleted)')
    await type('limit', '70')
    await submit()
    await shows('Saved Busy')
    expect(sent('PUT')[0]!.body).toMatchObject({
      limit: 70,
      targets: ['server:12', 'server:99'],
      remind: 'daily',
      recipients: [7],
      enabled: false,
    })
  })

  it('keeps everyone an alert emails when the people of the project cannot be read', async () => {
    server.use(
      http.get('*/v1/projects/1/members', () =>
        json(500, { error: { code: 'internal', message: 'the panel broke' } }),
      ),
    )
    await open()
    await menu()
    await press('Edit')
    await shows('the panel broke')
    expect(text()).toContain('jo@example.com')
    await type('limit', '70')
    await submit()
    await shows('Saved High CPU')
    expect(sent('PUT')[0]!.body).toMatchObject({ limit: 70, recipients: [7] })
  })

  it('does not add an alert before it knows who can be emailed', async () => {
    server.use(
      http.get('*/v1/projects/1/members', () =>
        json(500, { error: { code: 'internal', message: 'the panel broke' } }),
      ),
    )
    await open()
    await press('Add alert')
    await shows('the panel broke')
    expect(text()).not.toContain("won't be emailed to anyone")
    expect(named('Add alert').at(-1)!.disabled).toBe(true)
    await submit()
    await new Promise((r) => setTimeout(r, 50))
    expect(sent('POST')).toHaveLength(0)
  })

  it('shows why the panel refused it and stays open', async () => {
    refuse = { code: 'alert_limit', message: 'there can be at most 20 alerts' }
    await add()
    await submit()
    await shows('There can be at most 20 alerts')
    expect(document.body.querySelector('#alert-form')).toBeTruthy()
  })
})
