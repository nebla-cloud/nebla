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
import { useToast } from '@nuxt/ui/composables/useToast'
import { button, settle } from '@/features/volumes/testkit'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import NodePage from './NodePage.vue'
import type { EmptyCheck, EmptyItem, EmptyRun, EmptyServer } from './moveQueries'

let unmount: () => void
let enabled: boolean
let moveOk: boolean
let checks: (EmptyCheck | (() => Response))[]
let checked: number
let run: EmptyRun | null
let sent: unknown[]
let answers: (() => Response)[]
let stops: number
let nodeBodies: unknown[]
let moving: boolean
let gone: boolean

const srv = (name: string, o: Partial<EmptyServer> = {}): EmptyServer => ({
  id: 3,
  name,
  project: { id: 7, name: 'Shop' },
  memory_mb: 2048,
  how: 'live',
  firewall: false,
  wait: false,
  node: 'pve2',
  reason: '',
  notes: [],
  ...o,
})
const check = (servers: EmptyServer[], o: Partial<EmptyCheck> = {}): EmptyCheck => ({
  servers,
  targets: ['pve2', 'pve3'],
  snapshots: 0,
  volumes: 0,
  templates: 0,
  other_guests: 0,
  reason: '',
  ...o,
})
const live = srv('web-1')
const off = srv('off-1', { how: 'off' })
const fw = (name: string) => srv(name, { firewall: true })
const restart = (name: string, reason = 'different CPU model') =>
  srv(name, { how: 'restart', reason })
const blocked = srv('files-1', { how: 'blocked', node: '', reason: 'It is in rescue mode' })
const waits = srv('busy-1', {
  how: 'blocked',
  node: '',
  wait: true,
  reason: 'Another action is running',
})
const item = (name: string, state: EmptyItem['state'], o: Partial<EmptyItem> = {}): EmptyItem => ({
  server_id: 3,
  name,
  project: 'Shop',
  state,
  reason: '',
  since: null,
  to: '',
  ...o,
})
const aRun = (
  status: EmptyRun['status'],
  items: EmptyItem[],
  o: Partial<EmptyRun> = {},
): EmptyRun => ({
  id: 1,
  node: 'pve1',
  status,
  reason: '',
  restart: false,
  firewall: '',
  started_by: 'ops@example.com',
  started: '2026-12-27T08:00:00Z',
  finished: status === 'running' || status === 'stopping' ? null : '2026-12-27T09:00:00Z',
  items,
  ...o,
})
const refused = (status: number, code: string, message: string) => () =>
  json(status, { error: { code, message } })

beforeEach(() => {
  enabled = true
  moveOk = true
  checks = [check([live])]
  checked = 0
  run = null
  sent = []
  answers = []
  stops = 0
  nodeBodies = []
  moving = false
  gone = false
  const nodes = () =>
    ['pve1', 'pve2'].map((name, i) => ({
      id: i + 1,
      name,
      enabled: i ? true : enabled,
      status: 'online',
      disk_storage_override: '',
      memory_limit_percent: 0,
    }))
  const one = '*/v1/admin/locations/1/nodes/1'
  server.use(
    http.get('*/v1/admin/locations', () =>
      json(200, { locations: [{ id: 1, name: 'home', move_ok: moveOk, nodes: nodes() }] }),
    ),
    http.get(`${one}/servers`, () =>
      json(200, {
        servers: [
          {
            id: 3,
            name: 'web-1',
            project: { id: 7, name: 'Shop' },
            status: 'running',
            memory_mb: 2048,
            disk_gb: 20,
            placement_group: null,
            move: moving
              ? {
                  id: 1,
                  action_id: 9,
                  status: 'running',
                  from: 'pve1',
                  to: 'pve2',
                  started: '2026-12-27T08:00:00Z',
                  finished: null,
                  note: '',
                }
              : null,
          },
        ].slice(gone ? 1 : 0),
        meta: { pagination: { page: 1, per_page: 25, total_entries: gone ? 0 : 1 } },
      }),
    ),
    http.get(`${one}/empty`, () => {
      const c = checks[Math.min(checked++, checks.length - 1)]!
      return typeof c === 'function' ? c() : json(200, c)
    }),
    http.get(`${one}/empty/run`, () => json(200, { run })),
    http.post(`${one}/empty`, async ({ request }) => {
      sent.push(await request.json())
      const refusal = answers.shift()
      if (refusal) return refusal()
      enabled = false
      run = aRun('running', [item('web-1', 'queued')])
      return json(201, { run })
    }),
    http.post(`${one}/empty/stop`, () => {
      stops++
      run = { ...run!, status: 'stopping' }
      return json(200, { run })
    }),
    http.put(one, async ({ request }) => {
      nodeBodies.push(await request.json())
      enabled = true
      return json(200, nodes()[0])
    }),
  )
})

afterEach(() => {
  useToast().clear()
  unmount()
  document.body.innerHTML = ''
})

async function open() {
  const router = testRouter([
    { path: '/admin/locations/:locationId/nodes/:nodeId', name: 'admin-node', component: NodePage },
    { path: '/admin/locations/:locationId', name: 'admin-location', component: NodePage },
    { path: '/admin/locations', name: 'admin-locations', component: NodePage },
    { path: '/p/:projectId/servers/:serverId', name: 'server', component: NodePage },
  ])
  await router.push('/admin/locations/1/nodes/1')
  const m = mountApp(NodePage, { router })
  unmount = () => m.wrapper.unmount()
  await settle()
}
const text = () => document.body.textContent!.replace(/\s+/g, ' ')
const dialog = () => document.body.querySelector('[role="dialog"]') as HTMLElement
const inDialog = () => dialog().textContent!.replace(/\s+/g, ' ')
const card = () => document.body.querySelector('[data-testid="empty-run"]') as HTMLElement | null
const inCard = () => card()!.textContent!.replace(/\s+/g, ' ')
const submit = () => dialog().querySelector<HTMLButtonElement>('button[data-testid="empty-submit"]')
const box = () => dialog().querySelector<HTMLInputElement>('input[type="checkbox"]')
const radio = (v: string) =>
  dialog().querySelector<HTMLInputElement>(`input[type="radio"][value="${v}"]`)!
const click = async (el: HTMLElement) => {
  el.click()
  await settle()
}
const openDialog = async (...servers: EmptyServer[]) => {
  if (servers.length) checks = [check(servers)]
  await open()
  await click(button('Empty node'))
}

describe('EmptyNodeModal', () => {
  it('counts each kind of server and says where they go', async () => {
    checks = [
      check([off, live, srv('web-2'), fw('fw-1'), restart('db-1'), waits, blocked], {
        snapshots: 2,
        templates: 1,
        other_guests: 1,
      }),
    ]
    await openDialog()
    const t = inDialog()
    expect(t).toContain('Servers go to pve2, pve3')
    expect(t).toContain('2 move while they run')
    expect(t).toContain('1 has a firewall')
    expect(t).toContain('1 moves while off')
    expect(t).toContain('1 needs a restart')
    expect(t).toContain('db-1: Different CPU model')
    expect(t).toContain('1 has to wait')
    expect(t).toContain('busy-1: Another action is running')
    expect(t).toContain("1 can't move")
    expect(t).toContain('files-1: It is in rescue mode')
    expect(t).toContain(
      "Staying here: 2 snapshots, 1 image template, 1 guest Nebla doesn't manage.",
    )
    expect(t).toContain('pve1 takes no new servers until you switch it on again.')
  })

  it('leaves out what there is none of', async () => {
    await openDialog(live)
    const t = inDialog()
    expect(t).toContain('1 moves while it runs')
    for (const s of ['firewall', 'while off', 'restart', 'wait', "can't move", 'Staying here'])
      expect(t).not.toContain(s)
    expect(box()).toBeNull()
  })

  it('puts servers with the same reason together', async () => {
    await openDialog(restart('db-1'), restart('db-2'), restart('db-3', 'different CPU vendor'))
    expect(inDialog()).toContain('3 need a restart')
    expect(inDialog()).toContain('db-1, db-2: Different CPU model')
    expect(inDialog()).toContain('db-3: Different CPU vendor')
  })

  it('counts on the button what will move, and sends the choices', async () => {
    await openDialog(off, live, fw('fw-1'), restart('db-1'), restart('db-2'))
    expect(submit()!.textContent).toContain('Move 3 servers')
    expect(box()!.checked).toBe(false)
    expect(radio('restart').checked).toBe(true)
    await click(box()!)
    expect(submit()!.textContent).toContain('Move 5 servers')
    await click(radio('live'))
    expect(submit()!.textContent).toContain('Move 5 servers')
    await click(submit()!)
    expect(sent).toEqual([{ restart: true, firewall: 'live' }])
    expect(dialog()).toBeNull()
    expect(inCard()).toContain('0 of 1 moved')
  })

  it('sends no choice that nobody was asked for', async () => {
    await openDialog(live)
    await click(submit()!)
    expect(sent).toEqual([{}])
  })

  it('cannot start while nothing would move', async () => {
    await openDialog(restart('db-1'), blocked)
    expect(submit()!.disabled).toBe(true)
    await click(box()!)
    expect(submit()!.disabled).toBe(false)
    expect(submit()!.textContent).toContain('Move 1 server')
  })

  it('can start when servers only have to wait', async () => {
    await openDialog(waits)
    expect(submit()!.disabled).toBe(false)
    expect(submit()!.textContent).toContain('Start')
  })

  it('says why nothing can start', async () => {
    checks = [check([], { targets: [], reason: 'No other node is online' })]
    await openDialog()
    expect(inDialog()).toContain('No other node is online.')
    expect(submit()).toBeNull()
  })

  it('lists what does not follow the servers', async () => {
    await openDialog(srv('web-1', { notes: ['Its snapshot stays on pve1.'] }), live)
    expect(inDialog()).toContain("Some things don't follow 1 server")
    expect(inDialog()).toContain('web-1: Its snapshot stays on pve1.')
  })

  it('checks again when a choice is missing by now', async () => {
    checks = [check([live]), check([fw('web-1')])]
    answers = [refused(409, 'move_choice_needed', 'Choose live or restart.')]
    await openDialog()
    await click(submit()!)
    expect(inDialog()).toContain('Check this again')
    expect(radio('restart').checked).toBe(true)
    await click(submit()!)
    expect(sent).toEqual([{}, { firewall: 'restart' }])
  })

  it('shows a refusal, and offers a retry when Proxmox cannot be read', async () => {
    answers = [refused(409, 'empty_running', 'Nebla is already emptying pve2')]
    await openDialog(live)
    await click(submit()!)
    expect(inDialog()).toContain('Nebla is already emptying pve2')
    unmount()
    document.body.innerHTML = ''
    checks = [refused(503, 'pve_unreachable', "Proxmox couldn't be read"), check([live])]
    checked = 0
    await openDialog()
    expect(inDialog()).toContain("Proxmox didn't respond")
    expect(submit()).toBeNull()
    await click(button('Try again'))
    expect(submit()).not.toBeNull()
  })

  it('is off without the permission', async () => {
    moveOk = false
    await open()
    expect(button('Empty node').disabled).toBe(true)
  })
})

describe('servers that have to wait', () => {
  const waits = (o: Partial<EmptyServer> = {}) =>
    srv('busy', { how: 'blocked', wait: true, node: '', reason: 'Another action is running', ...o })

  it('asks about their firewall', async () => {
    await openDialog(waits({ firewall: true }))
    expect(inDialog()).toContain('1 has a firewall')
    await click(radio('live'))
    await click(submit()!)
    expect(sent).toEqual([{ firewall: 'live' }])
  })

  it('asks whether they may restart', async () => {
    await openDialog(live, waits())
    expect(inDialog()).toContain(
      "Shut it down, move and start again if it can't move while running",
    )
    await click(box()!)
    await click(submit()!)
    expect(sent).toEqual([{ restart: true }])
  })
})

describe('EmptyRunCard', () => {
  it('shows progress, the move and who waits, and can be stopped', async () => {
    enabled = false
    run = aRun('running', [
      item('a', 'moved', { to: 'pve2' }),
      item('b', 'moving', { to: 'pve3', since: '2026-12-27T08:10:00Z' }),
      item('c', 'waiting', { reason: 'Another action is running', since: '2026-12-27T08:05:00Z' }),
      item('d', 'queued'),
    ])
    await open()
    expect(inCard()).toContain('Emptying pve1')
    expect(inCard()).toContain('1 of 4 moved')
    expect(inCard()).toMatch(/b: moving to pve3 since 27 Dec 2026/)
    expect(inCard()).toMatch(/c: Another action is running\. Waiting since 27 Dec 2026/)
    expect(button('Empty node').disabled).toBe(true)
    await click(button('Stop'))
    expect(stops).toBe(1)
    expect(inCard()).toContain('It stops when b has moved.')
    expect(card()!.textContent).not.toContain('Try again')
  })

  it('takes servers that have left off the list', async () => {
    enabled = false
    run = aRun('running', [item('web-1', 'queued')])
    await open()
    const move = () => document.body.querySelector('[aria-label="Move web-1"]')
    expect(move()).not.toBeNull()
    gone = true
    run = aRun('done', [item('web-1', 'moved')])
    await vi.waitFor(() => expect(inCard()).toContain('All servers have left pve1'), 4000)
    await settle()
    expect(move()).toBeNull()
  })

  it('says that a server moved but is off', async () => {
    enabled = false
    run = aRun('done', [
      item('a', 'moved', { to: 'pve2' }),
      item('b', 'not_started', { to: 'pve2', reason: 'start: no memory' }),
    ])
    await open()
    expect(inCard()).toContain('All servers have left pve1')
    expect(inCard()).toContain('2 of 2 moved')
    expect(inCard()).toContain("b moved to pve2 but didn't start: start: no memory.")
    expect(card()!.textContent).not.toContain('Try again')
  })

  it('says what holds up the run', async () => {
    run = aRun('running', [item('a', 'queued')], { reason: 'pve1 is not online' })
    await open()
    expect(inCard()).toContain('pve1 is not online. Nebla tries again for up to an hour.')
  })

  it('says that the node is empty', async () => {
    enabled = false
    run = aRun('done', [item('a', 'moved'), item('b', 'gone', { reason: 'It was deleted' })])
    await open()
    expect(inCard()).toContain('All servers have left pve1')
    expect(card()!.textContent).not.toContain('Try again')
    await click(button('Switch on for new servers'))
    expect(nodeBodies).toEqual([{ enabled: true }])
    expect(card()).toBeNull()
  })

  it('lists every server that stayed, and tries again', async () => {
    enabled = false
    run = aRun('done', [
      item('a', 'moved'),
      item('b', 'skipped', { reason: 'It is in rescue mode' }),
      item('c', 'failed', { reason: 'copy failed' }),
      item('d', 'moved', { reason: 'Its CD drive is still empty' }),
    ])
    await open()
    expect(inCard()).toContain('2 servers are still on pve1')
    expect(inCard()).toContain('2 of 4 moved')
    expect(inCard()).toContain('b: It is in rescue mode.')
    expect(inCard()).toContain('c failed: copy failed.')
    expect(inCard()).toContain('d: Its CD drive is still empty.')
    await click(button('Try again'))
    expect(dialog()).not.toBeNull()
  })

  it('names a server that was not tried after a stop or three failures', async () => {
    enabled = false
    run = aRun('failed', [item('a', 'queued')], { reason: 'Three moves in a row failed' })
    await open()
    expect(inCard()).toContain('Emptying pve1 was given up')
    expect(inCard()).toContain('Three moves in a row failed.')
    expect(inCard()).toContain('a: Not tried.')
    unmount()
    document.body.innerHTML = ''
    run = aRun('stopped', [item('a', 'queued')])
    await open()
    expect(inCard()).toContain('Emptying pve1 was stopped')
  })

  it('goes away once the node takes servers again', async () => {
    run = aRun('done', [item('a', 'moved')])
    await open()
    expect(card()).toBeNull()
  })

  it('shows no message for each move of the run', async () => {
    enabled = false
    moving = true
    run = aRun('running', [item('web-1', 'moving', { to: 'pve2' })])
    await open()
    moving = false
    await new Promise((r) => setTimeout(r, 2300))
    await settle()
    expect(text()).not.toContain('web-1 moved to')
  })
})
