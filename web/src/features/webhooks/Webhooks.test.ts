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
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import AdminWebhooksPage from '@/features/admin/webhooks/AdminWebhooksPage.vue'
import { makeDelivery, makeWebhook } from './fixtures'
import ProjectWebhooksPage from './ProjectWebhooksPage.vue'
import type { Webhook, WebhookDelivery } from './queries'

let wrapper: VueWrapper | null = null
let hooks: Webhook[]
let deliveries: (before: string | null) => {
  deliveries: WebhookDelivery[]
  next_before: number | null
}
let deliveryReads: number
let calls: { method: string; path: string; body: unknown }[]
let refuse: { code: string; message: string } | null

const text = () => document.body.textContent ?? ''
const shows = (s: string) => vi.waitFor(() => expect(text()).toContain(s), { timeout: 3000 })
const gone = (s: string) => vi.waitFor(() => expect(text()).not.toContain(s), { timeout: 3000 })
const all = <T extends HTMLElement>(css: string) => [...document.body.querySelectorAll<T>(css)]

function find(name: string, css = 'button,[role="menuitem"]') {
  const hit = all<HTMLButtonElement>(css).filter(
    (b) => (b.getAttribute('aria-label') ?? b.textContent)?.trim() === name,
  )
  if (!hit.length) throw new Error(`no ${name}`)
  return hit.at(-1)!
}
const off = (el: HTMLElement) =>
  (el as HTMLButtonElement).disabled === true || el.hasAttribute('data-disabled')

async function press(name: string) {
  await vi.waitFor(() => expect(off(find(name))).toBe(false), { timeout: 3000 })
  find(name).click()
  await flushPromises()
}
async function menu(name = 'Deploy bot') {
  const b = find(`More actions for ${name}`)
  b.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
  await vi.waitFor(() => expect(all('[role="menuitem"]').length).toBeGreaterThan(0), {
    timeout: 3000,
  })
}
async function type(field: string, value: string) {
  const el = document.body.querySelector<HTMLInputElement>(`input[name="${field}"]`)!
  el.value = value
  el.dispatchEvent(new Event('input'))
  await flushPromises()
}
const labels = () => all('fieldset label').map((l) => l.textContent!.trim())
const box = (label: string) =>
  all('fieldset label')
    .find((l) => l.textContent!.trim() === label)!
    .querySelector('input')!
async function submit() {
  document.body.querySelector<HTMLFormElement>('#webhook-form')!.requestSubmit()
  await flushPromises()
}
const sent = (method: string) => calls.filter((c) => c.method === method)

async function open(scope: 'project' | 'admin' = 'project') {
  const router = testRouter([
    { path: '/p/:projectId/webhooks', component: { render: () => null } },
    { path: '/admin/webhooks', component: { render: () => null } },
  ])
  await router.push(scope === 'admin' ? '/admin/webhooks' : '/p/1/webhooks')
  wrapper = mountApp(scope === 'admin' ? AdminWebhooksPage : ProjectWebhooksPage, {
    router,
  }).wrapper
  await gone('Loading webhooks')
}

beforeEach(() => {
  hooks = [makeWebhook()]
  deliveries = () => ({ deliveries: [], next_before: null })
  deliveryReads = 0
  calls = []
  refuse = null
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText: vi.fn().mockResolvedValue(undefined) },
    configurable: true,
  })
  server.use(
    http.get('*/v1/projects/1', () => json(200, { id: 1, name: 'shop', role: 'owner' })),
    http.all(/\/v1\/(projects\/1|admin)\/webhooks.*/, async ({ request }) => {
      const url = new URL(request.url)
      const path = url.pathname.replace(/^.*\/v1/, '')
      const [, id, what] = /\/webhooks(?:\/(\d+)(?:\/(.+))?)?$/.exec(path)!
      if (request.method === 'GET') {
        if (what === 'deliveries') {
          deliveryReads++
          return json(200, deliveries(url.searchParams.get('before')))
        }
        return json(200, { webhooks: hooks })
      }
      const raw = await request.text()
      const body = raw ? JSON.parse(raw) : null
      calls.push({ method: request.method, path, body })
      if (refuse) return json(422, { error: refuse })
      const i = hooks.findIndex((h) => h.id === Number(id))
      if (!id) {
        const webhook = makeWebhook({ id: 2, ...body })
        hooks = [...hooks, webhook]
        return json(201, { webhook, secret: 'whsec_first' })
      }
      if (request.method === 'DELETE') {
        hooks = hooks.filter((h) => h.id !== Number(id))
        return new Response(null, { status: 204 })
      }
      if (what === 'secret') return json(200, { secret: 'whsec_second' })
      if (what === 'test' || what?.endsWith('/resend')) return json(202, makeDelivery())
      hooks[i] = {
        ...hooks[i]!,
        ...body,
        ...(what === 'pause' ? { status: 'paused', paused_reason: 'manual' } : {}),
        ...(what === 'resume' ? { status: 'active', paused_reason: null } : {}),
      }
      return json(200, hooks[i])
    }),
  )
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
})

describe('webhook list', () => {
  it('shows the host but not the rest of the address', async () => {
    hooks = [makeWebhook({ topics: ['server', 'action', 'volume'], last_delivery: makeDelivery() })]
    await open()
    await shows('Deploy bot')
    expect(text()).toContain('hooks.example.com')
    expect(document.body.innerHTML).not.toContain('path-secret')
    expect(text()).toContain('Servers, Volumes')
    expect(text()).toContain('Active')
    expect(text()).toMatch(/Last delivery.*25 Dec 2026/)
  })

  it('names every status', async () => {
    hooks = [
      makeWebhook({ id: 1, name: 'a' }),
      makeWebhook({ id: 2, name: 'b', status: 'paused', paused_reason: 'manual' }),
      makeWebhook({ id: 3, name: 'c', status: 'paused', paused_reason: 'failing' }),
      makeWebhook({ id: 4, name: 'd', needs_secret: true }),
    ]
    await open()
    await shows('Needs a new secret')
    expect(all('[data-status]').map((s) => s.textContent!.trim())).toEqual([
      'Active',
      'Paused',
      'Paused after 3 days of failures',
      'Needs a new secret',
    ])
  })

  it('explains itself when empty', async () => {
    hooks = []
    await open()
    await shows('No webhooks yet')
    expect(find('Add webhook')).toBeTruthy()
  })

  it('stops at 10 and says why', async () => {
    hooks = [...Array(10).keys()].map((i) => makeWebhook({ id: i + 1, name: `h${i}` }))
    await open()
    await shows('h9')
    expect(off(find('Add webhook'))).toBe(true)
    expect(text()).toContain('There can be at most 10 webhooks.')
  })

  it('pauses, resumes and deletes', async () => {
    await open()
    await menu()
    await press('Pause')
    await shows('Paused')
    expect(sent('POST').at(-1)!.path).toBe('/projects/1/webhooks/1/pause')
    await menu()
    expect(off(find('Send test'))).toBe(true)
    await press('Resume')
    await vi.waitFor(() => expect(sent('POST').at(-1)!.path).toBe('/projects/1/webhooks/1/resume'))
    await shows('Active')
    await menu()
    await press('Delete')
    await shows('Delete Deploy bot?')
    expect(sent('DELETE')).toHaveLength(0)
    await press('Delete webhook')
    await shows('No webhooks yet')
    expect(sent('DELETE')[0]!.path).toBe('/projects/1/webhooks/1')
  })
})

describe('webhook form', () => {
  it('sends everything by default and shows the secret once', async () => {
    hooks = []
    await open()
    await press('Add webhook')
    await type('name', '  Deploy bot ')
    await type('url', ' https://hooks.example.com/x ')
    await submit()
    await vi.waitFor(() => expect(sent('POST')).toHaveLength(1))
    expect(sent('POST')[0]).toEqual({
      method: 'POST',
      path: '/projects/1/webhooks',
      body: { name: 'Deploy bot', url: 'https://hooks.example.com/x', topics: [] },
    })
    await shows("You won't see it again.")
    const secret = () => all<HTMLInputElement>('input[readonly]').map((i) => i.value)
    expect(secret()).toEqual(['whsec_first'])
    await press('Done')
    await shows('Close without copying?')
    await press('Cancel')
    await press('Copy')
    await press('Done')
    await vi.waitFor(() => expect(secret()).toEqual([]), { timeout: 3000 })
    expect(document.body.innerHTML).not.toContain('whsec_first')
  })

  it('saves chosen groups as topics and needs at least one', async () => {
    await open()
    await press('Add webhook')
    await type('name', 'x')
    await type('url', 'https://hooks.example.com/x')
    box('Only these').click()
    await flushPromises()
    await submit()
    await shows('Choose at least one.')
    expect(sent('POST')).toHaveLength(0)
    box('IP addresses').click()
    box('Backups').click()
    await flushPromises()
    await submit()
    await vi.waitFor(() => expect(sent('POST')).toHaveLength(1))
    expect((sent('POST')[0]!.body as { topics: string[] }).topics.sort()).toEqual([
      'backup',
      'floating_ip',
      'primary_ip',
    ])
  })

  it('says that Alerts covers both kinds of event', async () => {
    await open()
    await press('Add webhook')
    const note = 'Alerts covers alerts that trigger or recover, and changes to alerts.'
    expect(document.body.textContent).not.toContain(note)
    box('Only these').click()
    await flushPromises()
    expect(document.body.textContent).toContain(note)
    const described = box('Alerts').getAttribute('aria-describedby')!
    expect(document.getElementById(described)!.textContent!.trim()).toBe(note)
    expect(box('Servers').hasAttribute('aria-describedby')).toBe(false)
  })

  it('offers panel events only to the panel', async () => {
    await open()
    await press('Add webhook')
    box('Only these').click()
    await flushPromises()
    expect(labels()).toContain('Servers')
    expect(labels()).not.toContain('Sign-ins')
    wrapper!.unmount()
    document.body.innerHTML = ''
    await open('admin')
    await press('Add webhook')
    box('Only these').click()
    await flushPromises()
    expect(labels()).toContain('Sign-ins')
    await type('name', 'x')
    await type('url', 'http://10.0.0.5/x')
    box('Sign-ins').click()
    await submit()
    await vi.waitFor(() => expect(sent('POST')).toHaveLength(1))
    expect(sent('POST')[0]).toMatchObject({
      path: '/admin/webhooks',
      body: { topics: ['session'] },
    })
  })

  it('puts a refused address next to the URL', async () => {
    refuse = { code: 'webhook_url_invalid', message: 'the URL must start with https://' }
    await open()
    await press('Add webhook')
    await submit()
    await shows('Enter a name.')
    expect(text()).toContain('Enter a URL.')
    expect(calls).toHaveLength(0)
    await type('name', 'x')
    await type('url', 'http://hooks.example.com')
    await submit()
    await shows('The URL must start with https://')
    const input = document.body.querySelector('input[name="url"]')!
    const about = input.getAttribute('aria-describedby') ?? ''
    expect(
      about.split(' ').some((id) => document.getElementById(id)?.textContent?.includes('https://')),
    ).toBe(true)
  })

  it('edits without touching topics that only cover part of a group', async () => {
    hooks = [makeWebhook({ topics: ['floating_ip', 'server', 'action'] })]
    await open()
    await menu()
    await press('Edit')
    await shows('Edit Deploy bot')
    expect(document.body.querySelector<HTMLInputElement>('input[name="url"]')!.value).toBe(
      hooks[0]!.url,
    )
    expect(box('Servers').checked).toBe(true)
    expect(box('IP addresses').indeterminate).toBe(true)
    box('Servers').click()
    await flushPromises()
    await submit()
    await vi.waitFor(() => expect(sent('PUT')).toHaveLength(1))
    expect(sent('PUT')[0]).toMatchObject({
      path: '/projects/1/webhooks/1',
      body: { topics: ['floating_ip'] },
    })
    await gone('Edit Deploy bot')
  })
})

describe('signing secret', () => {
  it('asks before replacing it', async () => {
    await open()
    await menu()
    await press('New secret')
    await shows('The old secret stops working at once')
    expect(calls).toHaveLength(0)
    await press('Replace secret')
    await vi.waitFor(() =>
      expect(all<HTMLInputElement>('input[readonly]').map((i) => i.value)).toEqual([
        'whsec_second',
      ]),
    )
    expect(calls[0]!.path).toBe('/projects/1/webhooks/1/secret')
  })
})

describe('deliveries', () => {
  const show = () => press('Deliveries of Deploy bot')

  it('explains every result', async () => {
    const errors = {
      timeout: 'No reply within 10 seconds',
      connection_failed: "Couldn't connect",
      tls_failed: "The certificate isn't valid",
      address_not_allowed: "The address isn't allowed",
      redirect: 'redirect',
      bad_status: 'Answered with 503',
      secret_unreadable: "The signing secret can't be read",
    } as const
    const keys = Object.keys(errors) as (keyof typeof errors)[]
    deliveries = () => ({
      deliveries: [
        makeDelivery({ id: 100 }),
        makeDelivery({ id: 99, status: 'cancelled', response_code: null }),
        makeDelivery({
          id: 98,
          status: 'pending',
          attempts: 2,
          error: 'timeout',
          response_code: null,
          next_attempt_at: '2100-01-01T10:00:00Z',
        }),
        ...keys.map((error, i) =>
          makeDelivery({
            id: 50 - i,
            status: 'failed',
            attempts: 8,
            error,
            response_code: error === 'bad_status' ? 503 : null,
          }),
        ),
      ],
      next_before: null,
    })
    await open()
    await show()
    await shows('server.create')
    const rows = all('[data-delivery]').map((r) => r.textContent!)
    expect(rows[0]).toContain('Delivered')
    expect(rows[1]).toContain('Not sent')
    expect(rows[2]).toContain('Waiting to retry')
    expect(rows[2]).toContain('2100')
    keys.forEach((k, i) => {
      expect(rows[3 + i]).toContain('Failed after 8 tries')
      expect(rows[3 + i]).toContain(errors[k])
    })
  })

  it('sends a test and resends, but not while paused', async () => {
    deliveries = () => ({ deliveries: [makeDelivery({ id: 7 })], next_before: null })
    await open()
    await menu()
    await press('Send test')
    // The result is what you want to see next.
    await shows('server.create')
    expect(calls[0]!.path).toBe('/projects/1/webhooks/1/test')
    const before = deliveryReads
    await press('Resend server.create')
    await vi.waitFor(() =>
      expect(calls[1]!.path).toBe('/projects/1/webhooks/1/deliveries/7/resend'),
    )
    await vi.waitFor(() => expect(deliveryReads).toBeGreaterThan(before))
    await menu()
    await press('Pause')
    await vi.waitFor(() => expect(off(find('Resend server.create'))).toBe(true))
  })

  it('refreshes while something is being sent', async () => {
    let done = false
    deliveries = () => ({
      deliveries: [
        done
          ? makeDelivery()
          : makeDelivery({
              status: 'pending',
              attempts: 0,
              response_code: null,
              last_attempt_at: null,
              next_attempt_at: new Date().toISOString(),
            }),
      ],
      next_before: null,
    })
    await open()
    await show()
    await shows('Sending')
    done = true
    await vi.waitFor(() => expect(text()).toContain('Delivered'), { timeout: 5000 })
  }, 10_000)

  it('loads older ones', async () => {
    deliveries = (before) =>
      before === '5'
        ? { deliveries: [makeDelivery({ id: 4, event: 'volume.delete' })], next_before: null }
        : { deliveries: [makeDelivery({ id: 5 })], next_before: 5 }
    await open()
    await show()
    await press('Load more')
    await shows('volume.delete')
    expect(text()).toContain('server.create')
    expect(text()).not.toContain('Load more')
  })

  it('says when there are none', async () => {
    await open()
    await show()
    await shows('Nothing sent yet')
  })
})
