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
import { defineComponent, h, reactive } from 'vue'
import { http } from 'msw'
import { useToast } from '@nuxt/ui/composables/useToast'
import type { AdminLocation } from '@/api/types'
import { button, settle } from '@/features/volumes/testkit'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import LocationDetailPage from './LocationDetailPage.vue'
import MoveServerModal from './MoveServerModal.vue'
import NodePage from './NodePage.vue'
import type { MoveCheck, MoveTarget, NodeServer } from './moveQueries'

let unmount: () => void
let moveOk: boolean
let servers: NodeServer[]
let checks: MoveCheck[]
let checked: number
let sent: unknown[]
let answers: (() => Response)[]
let listed: number
let nodeCount: number
let ended: unknown
let onPve2: NodeServer[]

const target = (o: Partial<MoveTarget> = {}): MoveTarget => ({
  name: 'pve2',
  ok: true,
  needs_override: false,
  how: 'live',
  reason: '',
  restart_reason: '',
  pause: 'short',
  notes: [],
  ...o,
})
const check = (o: Partial<MoveCheck> = {}): MoveCheck => ({
  how: 'live',
  reason: '',
  restart_reason: '',
  firewall: false,
  pause: 'short',
  node: 'pve2',
  targets: [target()],
  notes: [],
  ...o,
})
const row = (o: Partial<NodeServer> = {}): NodeServer => ({
  id: 3,
  name: 'web-3',
  project: { id: 7, name: 'Shop' },
  status: 'running',
  memory_mb: 2048,
  disk_gb: 20,
  placement_group: null,
  move: null,
  ...o,
})
const move = (
  o: Partial<NonNullable<NodeServer['move']>> = {},
): NonNullable<NodeServer['move']> => ({
  id: 1,
  action_id: 9,
  status: 'running',
  from: 'pve1',
  to: 'pve2',
  started: '2026-12-27T08:00:00Z',
  finished: null,
  note: '',
  ...o,
})

const location = () =>
  ({
    id: 1,
    name: 'home',
    move_ok: moveOk,
    password_reset_ok: true,
    volume_storage_ok: true,
    volume_storage: '',
    disk_storage: 'local-lvm',
    backup_storage: '',
    backups_on_other_storage: 0,
    backup_window: { start: '01:00', end: '05:00' },
    sdn_zone: null,
    vnet_prefix: 'nb',
    private_networks: { state: 'not_set_up', zone: null, unusable: [], degraded: [] },
    placement_strategy: 'spread',
    pve: { url: 'https://pve:8006' },
    nodes: [1, 2, 3].slice(0, nodeCount).map((n) => ({
      id: n,
      name: `pve${n}`,
      enabled: true,
      status: 'online',
      max_cpu: 8,
      mem: 1024 ** 3,
      max_mem: 8 * 1024 ** 3,
      disk_storage_override: '',
      memory_limit_percent: 100,
    })),
  }) as unknown as AdminLocation

const accepted = () => json(201, { action: { id: 9, command: 'move_server', status: 'running' } })
const refused = (status: number, code: string, message: string) => () =>
  json(status, { error: { code, message } })

beforeEach(() => {
  moveOk = true
  servers = [row()]
  checks = [check()]
  checked = 0
  sent = []
  answers = []
  listed = 0
  nodeCount = 2
  ended = null
  onPve2 = []
  server.use(
    http.get('*/v1/admin/locations', () => json(200, { locations: [location()] })),
    http.get('*/v1/admin/location_enrollments', () => json(200, { enrollments: [] })),
    http.get('*/v1/admin/locations/1/nodes/1/servers', () => {
      listed++
      return json(200, {
        servers,
        meta: { pagination: { page: 1, per_page: 25, total_entries: servers.length } },
      })
    }),
    http.get('*/v1/admin/locations/1/nodes/:node/servers', ({ request, params }) => {
      const p = Number(new URL(request.url).searchParams.get('page'))
      const all = params.node === '2' ? onPve2 : []
      return json(200, {
        servers: all.slice((p - 1) * 50, p * 50),
        meta: { pagination: { page: p, per_page: 50, total_entries: all.length } },
      })
    }),
    http.get('*/v1/admin/locations/1/nodes/:node/empty/run', () => json(200, { run: null })),
    http.get('*/v1/admin/actions/9', () => json(200, ended)),
    http.get('*/v1/admin/servers/3/move', () => {
      const next = checks[Math.min(checked++, checks.length - 1)]!
      return json(200, next)
    }),
    http.post('*/v1/admin/servers/3/move', async ({ request }) => {
      sent.push(await request.json())
      return (answers.shift() ?? accepted)()
    }),
  )
})

afterEach(() => {
  // Toasts outlive the page, and some stay until they are closed.
  useToast().clear()
  unmount()
  document.body.innerHTML = ''
})

async function open(path = '/admin/locations/1/nodes/1', page = NodePage) {
  const router = testRouter([
    { path: '/admin/locations/:locationId', name: 'admin-location', component: LocationDetailPage },
    { path: '/admin/locations/:locationId/nodes/:nodeId', name: 'admin-node', component: NodePage },
    { path: '/admin/locations', name: 'admin-locations', component: NodePage },
  ])
  await router.push(path)
  const m = mountApp(page, { router })
  unmount = () => m.wrapper.unmount()
  await settle()
}

const text = () => document.body.textContent!
const dialog = () => document.body.querySelector('[role="dialog"]') as HTMLElement
const inDialog = () => dialog().textContent!
const moveButton = () =>
  document.body.querySelector<HTMLButtonElement>('button[aria-label="Move web-3"]')!
const radio = (name: string, value: string) =>
  dialog().querySelector<HTMLInputElement>(`input[type="radio"][name="${name}"][value="${value}"]`)!
const box = () => dialog().querySelector<HTMLInputElement>('input[type="checkbox"]')!
const submit = () => dialog().querySelector<HTMLButtonElement>('button[data-testid="move-submit"]')
const click = async (el: HTMLElement) => {
  el.click()
  await settle()
}
const openDialog = async () => {
  await open()
  await click(moveButton())
}

describe('NodePage', () => {
  it('lists the servers on the node with their project, status and memory', async () => {
    await open()
    expect(document.body.querySelector('h1')!.textContent).toContain('pve1')
    expect(text()).toContain('web-3')
    expect(text()).toContain('Shop')
    expect(text()).toContain('Running')
    expect(text()).toContain('2 GB')
    expect(moveButton().disabled).toBe(false)
  })

  it('says when the node has no servers, or does not exist', async () => {
    servers = []
    await open()
    expect(text()).toContain('No servers on this node.')
    unmount()
    document.body.innerHTML = ''
    await open('/admin/locations/1/nodes/9')
    expect(text()).toContain("This node doesn't exist.")
  })

  it('shows the command and disables Move without the permission', async () => {
    moveOk = false
    await open()
    expect(text()).toContain('Moving servers needs one more permission')
    expect(text()).toContain('pveum role modify Nebla --privs VM.Migrate --append 1')
    expect(moveButton().disabled).toBe(true)
  })

  it('shows a running move on its row, disables Move and updates by itself', async () => {
    servers = [row({ move: move() })]
    await open()
    expect(text()).toContain('Moving to pve2')
    expect(moveButton().disabled).toBe(true)
    const before = listed
    servers = [
      row({ move: move({ status: 'error', note: 'The move ended in Proxmox with: copy failed' }) }),
    ]
    await vi.waitFor(() => expect(text()).toContain('copy failed'), { timeout: 5000 })
    expect(listed).toBeGreaterThan(before)
    expect(text()).toContain('The last move failed')
    expect(text()).not.toContain('Moving to pve2')
    expect(moveButton().disabled).toBe(false)
  })

  describe('once a move has ended', { timeout: 15000 }, () => {
    const action = (status: string, error: unknown = null) => ({
      id: 9,
      project_id: 7,
      project_name: 'Shop',
      command: 'move_server',
      status,
      progress: 100,
      resources: [{ id: 3, type: 'server' }],
      error,
      started: '2026-12-27T08:00:00Z',
      finished: '2026-12-27T08:01:00Z',
    })
    const failure = (code: string, detail: string) =>
      action('error', { code, message: 'For members.', detail })
    const follow = async () => {
      servers = [row({ move: move() })]
      await open()
      expect(text()).toContain('Moving to pve2')
    }
    const says = (s: string) => vi.waitFor(() => expect(text()).toContain(s), { timeout: 8000 })

    it('says that the server moved, although it left the list', async () => {
      await follow()
      ended = action('success')
      servers = []
      await says('web-3 moved to pve2')
    })

    it('says what is left to do, wherever the server is listed', async () => {
      await follow()
      ended = action('success')
      servers = []
      onPve2 = [
        ...Array.from({ length: 50 }, (_, i) => row({ id: 100 + i, name: `other-${i}` })),
        row({ move: move({ status: 'success', note: 'Its ISO is not attached yet.' }) }),
      ]
      await says('web-3 moved to pve2')
      expect(text()).toContain('Its ISO is not attached yet.')
    })

    it('says when it moved but is off', async () => {
      await follow()
      ended = failure('move_not_started', "It couldn't be started: no memory")
      servers = []
      await says("web-3 moved but didn't start")
      expect(text()).toContain("It couldn't be started: no memory")
      expect(text()).not.toContain('For members.')
    })

    it('says once when it failed', async () => {
      await follow()
      ended = failure('move_failed', 'copy failed')
      servers = [row({ move: move({ status: 'error', note: 'copy failed' }) })]
      await says("web-3 wasn't moved")
      await new Promise((r) => setTimeout(r, 2500))
      expect(useToast().toasts.value).toHaveLength(1)
    })

    it('waits while the server is only on another page', async () => {
      await follow()
      ended = action('running')
      servers = [row({ id: 4, name: 'web-4' })]
      await says('web-4')
      await new Promise((r) => setTimeout(r, 500))
      expect(text()).not.toContain('web-3')
      ended = action('success')
      await says('web-3 moved to pve2')
    })

    it('asks again when the answer fails', async () => {
      await follow()
      let failures = 1
      server.use(
        http.get('*/v1/admin/actions/9', () =>
          failures-- > 0 ? json(500, { error: { code: 'internal', message: 'no' } }) : undefined,
        ),
      )
      ended = action('success')
      servers = []
      await says('web-3 moved to pve2')
    })

    it('says nothing about a move that had ended before', async () => {
      servers = [row({ move: move({ status: 'error', note: 'copy failed' }) })]
      ended = failure('move_failed', 'copy failed')
      await open()
      await new Promise((r) => setTimeout(r, 300))
      expect(text()).not.toContain("web-3 wasn't moved")
    })
  })

  it('does not ask for the permission where there is nowhere to move to', async () => {
    moveOk = false
    nodeCount = 1
    await open()
    expect(text()).toContain('web-3')
    expect(text()).not.toContain('Moving servers needs one more permission')
    expect(moveButton().disabled).toBe(true)
  })

  it('is linked from the location page by the node name', async () => {
    await open('/admin/locations/1', LocationDetailPage)
    const link = [...document.body.querySelectorAll('a')].find((a) => a.textContent === 'pve1')!
    expect(link.getAttribute('href')).toBe('/admin/locations/1/nodes/1')
    expect([...link.classList]).toContain('pointer-coarse:min-h-11')
  })
})

describe('MoveServerModal', () => {
  it('moves a running server without a firewall, with Nebla choosing', async () => {
    checks = [check({ targets: [target(), target({ name: 'pve3' })] })]
    await openDialog()
    expect(inDialog()).toContain('Move web-3')
    expect(inDialog()).toContain('Now on pve1')
    expect(radio('target', '').checked).toBe(true)
    expect(inDialog()).toContain('Choose for me: pve2')
    expect(radio('target', 'pve3').closest('label')!.classList).toContain('nb-choice')
    expect(radio('target', 'pve2')).toBeNull()
    expect(inDialog()).toContain('It moves while it runs, with a short pause.')
    expect(submit()!.textContent!.trim()).toBe('Move server')
    await click(submit()!)
    expect(sent).toEqual([{}])
    await vi.waitFor(() => expect(dialog()).toBeNull())
    expect(text()).toContain('Moving web-3')
  })

  it('names the node the admin picks', async () => {
    checks = [check({ targets: [target(), target({ name: 'pve3', pause: 'seconds' })] })]
    await openDialog()
    await click(radio('target', 'pve3'))
    expect(inDialog()).toContain('with a pause of a few seconds.')
    await click(submit()!)
    expect(sent).toEqual([{ node: 'pve3' }])
  })

  it('says an off server has no downtime', async () => {
    checks = [check({ how: 'off', pause: '', targets: [target({ how: 'off', pause: '' })] })]
    await openDialog()
    expect(inDialog()).toContain('It is off, so there is no downtime.')
    await click(submit()!)
    expect(sent).toEqual([{}])
  })

  it('has a server with a firewall restarted unless the admin picks otherwise', async () => {
    checks = [check({ firewall: true })]
    await openDialog()
    expect(inDialog()).toContain('This server has a firewall.')
    expect(radio('running', 'restart').checked).toBe(true)
    expect(inDialog()).toContain('Ports the firewall blocks can be reached for up to 10 seconds')
    expect(submit()!.textContent!.trim()).toBe('Shut down and move')
    await click(radio('running', 'live'))
    expect(submit()!.textContent!.trim()).toBe('Move server')
    await click(submit()!)
    expect(sent).toEqual([{ running: 'live' }])
  })

  it('sends the restart of a server with a firewall', async () => {
    checks = [check({ firewall: true })]
    await openDialog()
    await click(submit()!)
    expect(sent).toEqual([{ running: 'restart' }])
  })

  it('wants a tick before a restart, and takes it back when the target changes', async () => {
    const restart = (name: string) =>
      target({ name, how: 'restart', restart_reason: 'different CPU model', pause: '' })
    checks = [
      check({
        how: 'restart',
        restart_reason: 'different CPU model',
        pause: '',
        firewall: true,
        targets: [restart('pve2'), restart('pve3'), target({ name: 'pve4' })],
      }),
    ]
    await openDialog()
    expect(inDialog()).toContain("It can't move while it runs. Different CPU model.")
    expect(inDialog()).toContain('Shut it down, move it and start it again')
    expect(box().checked).toBe(false)
    expect(submit()!.disabled).toBe(true)
    await click(box())
    expect(submit()!.disabled).toBe(false)
    expect(submit()!.textContent!.trim()).toBe('Shut down and move')
    await click(radio('target', 'pve3'))
    expect(box().checked).toBe(false)
    expect(submit()!.disabled).toBe(true)
    // Another node takes it while it runs, so only the firewall choice is left.
    await click(radio('target', 'pve4'))
    expect(box()).toBeNull()
    expect(radio('running', 'restart').checked).toBe(true)
    await click(radio('target', ''))
    await click(box())
    await click(submit()!)
    expect(sent).toEqual([{ running: 'restart' }])
  })

  it('lists what each node lacks, and what stays behind', async () => {
    checks = [
      check({
        notes: ['Its backup stays on pve1.'],
        targets: [
          target({ notes: ['Its backup stays on pve1.'] }),
          target({ name: 'pve4', ok: false, how: 'blocked', reason: 'not enough disk' }),
          target({ name: 'pve5', notes: ['Its image has no template on pve5.'] }),
        ],
      }),
    ]
    await openDialog()
    expect(radio('target', 'pve4').disabled).toBe(true)
    expect(inDialog()).toContain('Not enough disk')
    expect(inDialog()).toContain('Its backup stays on pve1.')
    await click(radio('target', 'pve5'))
    expect(inDialog()).toContain('Its image has no template on pve5.')
    expect(inDialog()).not.toContain('Its backup stays on pve1.')
  })

  it('shows why a server cannot move, with no Move button', async () => {
    checks = [
      check({
        how: 'blocked',
        reason: 'It has a volume on this node’s own storage: data',
        node: '',
        pause: '',
        targets: [],
      }),
    ]
    await openDialog()
    expect(inDialog()).toContain('It has a volume on this node’s own storage: data')
    expect(submit()).toBeNull()
  })

  it('has the admin choose a node that needs an override, with the warning first', async () => {
    const reason =
      'Every other node is switched off for new servers. An admin can still choose pve2'
    checks = [
      check({
        how: 'blocked',
        reason,
        node: '',
        pause: '',
        targets: [
          target({ ok: false, needs_override: true, reason: 'switched off for new servers' }),
        ],
      }),
    ]
    await openDialog()
    expect(inDialog()).toContain(reason)
    expect(inDialog()).not.toContain('Choose for me')
    expect(submit()!.disabled).toBe(true)
    await click(radio('target', 'pve2'))
    expect(inDialog()).toContain('pve2 is switched off for new servers')
    expect(inDialog()).toContain('Moving there overrides that.')
    expect(inDialog().indexOf('overrides that')).toBeLessThan(inDialog().indexOf('Move to'))
    await click(submit()!)
    expect(sent).toEqual([{ node: 'pve2', override: true }])
  })

  it('reloads the check and says what changed', async () => {
    checks = [check(), check({ firewall: true })]
    answers = [refused(409, 'move_choice_needed', 'Choose live or restart.')]
    await openDialog()
    await click(submit()!)
    expect(checked).toBe(2)
    expect(inDialog()).toContain('It now has a firewall.')
    expect(radio('running', 'restart').checked).toBe(true)
  })

  it('says when a move now needs a restart', async () => {
    const restart = target({ how: 'restart', restart_reason: 'different CPU model', pause: '' })
    checks = [check(), check({ how: 'restart', pause: '', targets: [restart] })]
    answers = [refused(409, 'move_choice_needed', 'The server has to restart to move to pve2')]
    await openDialog()
    await click(submit()!)
    expect(inDialog()).toContain('It now has to restart to move.')
    expect(box().checked).toBe(false)
  })

  it.each([
    [409, 'move_blocked', 'It is in rescue mode'],
    [409, 'locked', 'Another action is running'],
  ])('shows the message of %i %s and reloads', async (status, code, message) => {
    answers = [refused(status, code, message)]
    await openDialog()
    await click(submit()!)
    expect(inDialog()).toContain(message)
    expect(checked).toBe(2)
  })

  it('offers a retry when Proxmox cannot be reached', async () => {
    answers = [refused(503, 'pve_unreachable', 'Proxmox couldn’t be read')]
    await openDialog()
    await click(submit()!)
    expect(inDialog()).toContain("Proxmox didn't respond")
    await click(button('Try again'))
    expect(checked).toBe(2)
    expect(inDialog()).not.toContain("Proxmox didn't respond")
  })

  it('offers a retry when the check itself fails', async () => {
    server.use(
      http.get(
        '*/v1/admin/servers/3/move',
        refused(503, 'pve_unreachable', 'Proxmox couldn’t be read'),
        { once: true },
      ),
    )
    await openDialog()
    expect(inDialog()).toContain("Proxmox didn't respond")
    expect(submit()).toBeNull()
    await click(button('Try again'))
    expect(inDialog()).toContain('Choose for me: pve2')
  })
})

// An answer the test gives when it wants to.
function held(answer: () => Response) {
  let release!: () => void
  const gate = new Promise<void>((r) => (release = r))
  server.use(
    http.post(
      '*/v1/admin/servers/3/move',
      async () => {
        await gate
        return answer()
      },
      { once: true },
    ),
  )
  return release
}

// jsdom runs no animations; with a named one the dialog stays until it ends, as in a browser.
function animated() {
  const real = window.getComputedStyle.bind(window)
  return vi.spyOn(window, 'getComputedStyle').mockImplementation((el, pseudo) => {
    const style = real(el, pseudo)
    const state = el.getAttribute('data-state')
    return new Proxy(style, {
      get: (t, k) => {
        if (k === 'animationName') return state ? `dialog-${state}` : 'none'
        const v = Reflect.get(t, k) as unknown
        return typeof v === 'function' ? v.bind(t) : v
      },
    })
  })
}

// The modal on its own, so that its props can change under it.
async function openModal() {
  const props = reactive({ server: row(), node: 'pve1', open: true })
  const Host = defineComponent({
    render: () =>
      h(MoveServerModal, {
        ...props,
        'onUpdate:open': (v: boolean) => (props.open = v),
      }),
  })
  const m = mountApp(Host, { router: testRouter() })
  unmount = () => m.wrapper.unmount()
  await settle()
  return props
}

describe('MoveServerModal, after review', () => {
  it('goes back to Choose for me when Nebla comes to pick the chosen node', async () => {
    const targets = [target(), target({ name: 'pve3' })]
    checks = [check({ targets }), check({ node: 'pve3', targets })]
    answers = [refused(409, 'locked', 'Another action is running')]
    await openDialog()
    await click(radio('target', 'pve3'))
    await click(submit()!)
    expect(radio('target', '').checked).toBe(true)
    await click(submit()!)
    expect(sent).toEqual([{ node: 'pve3' }, {}])
  })

  it('says why a node needs override and why it means a restart', async () => {
    checks = [
      check({
        how: 'blocked',
        node: '',
        pause: '',
        targets: [
          target({
            ok: false,
            needs_override: true,
            how: 'restart',
            reason: 'switched off for new servers',
            restart_reason: 'different CPU model',
            pause: '',
          }),
        ],
      }),
    ]
    await openDialog()
    expect(radio('target', 'pve2').closest('label')!.textContent).toContain(
      'Needs an override and a restart.',
    )
    await click(radio('target', 'pve2'))
    expect(inDialog()).toContain('pve2 is switched off for new servers')
    expect(inDialog()).toContain("It can't move while it runs. Different CPU model.")
    expect(inDialog()).not.toContain('it runs. Switched off')
    const warning = [...dialog().querySelectorAll('[role="status"]')]
    expect(warning.map((e) => e.textContent).join()).toContain('overrides that')
  })

  it('cannot be closed or changed while the move is being sent', async () => {
    checks = [check({ firewall: true, targets: [target(), target({ name: 'pve3' })] })]
    await openDialog()
    const release = held(accepted)
    await click(submit()!)
    expect(button('Cancel').disabled).toBe(true)
    expect(dialog().querySelector('button[aria-label="Close"]')).toBeNull()
    for (const input of dialog().querySelectorAll('input'))
      expect(input.matches(':disabled')).toBe(true)
    dialog().dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }),
    )
    await settle()
    expect(dialog()).not.toBeNull()
    release()
    await vi.waitFor(() => expect(dialog()).toBeNull())
  })

  it.each([
    ['refused', refused(409, 'locked', 'Another action is running')],
    ['accepted', accepted],
  ])('does not apply a %s move to another server', async (_, answer) => {
    server.use(http.get('*/v1/admin/servers/4/move', () => json(200, check())))
    const props = await openModal()
    const release = held(answer)
    await click(submit()!)
    props.server = row({ id: 4, name: 'web-4' })
    await settle()
    release()
    await settle()
    expect(props.open).toBe(true)
    expect(inDialog()).toContain('Move web-4')
    expect(inDialog()).not.toContain('Another action is running')
    // What happened to the first one is still said.
    expect(text()).toContain(answer === accepted ? 'Moving web-3' : "Couldn't move web-3")
  })

  it('does not call an old firewall new on a server that was off', async () => {
    const off = target({ how: 'off', pause: '' })
    checks = [check({ how: 'off', pause: '', targets: [off] }), check({ firewall: true })]
    answers = [refused(409, 'move_choice_needed', 'Choose live or restart.')]
    await openDialog()
    await click(submit()!)
    expect(inDialog()).toContain('It is running now.')
    expect(inDialog()).not.toContain('It now has a firewall.')
  })

  it('moves focus to an error, where screen readers and phones find it', async () => {
    answers = [refused(409, 'locked', 'Another action is running')]
    await openDialog()
    await click(submit()!)
    const focused = document.activeElement as HTMLElement
    expect(focused.getAttribute('role')).toBe('alert')
    expect(focused.textContent).toContain('Another action is running')
  })

  it('keeps what it showed while it closes, and checks afresh when opened again', async () => {
    const styles = animated()
    try {
      const props = await openModal()
      await click(button('Cancel'))
      expect(props.open).toBe(false)
      expect(inDialog()).toContain('Choose for me: pve2')
      expect(inDialog()).not.toContain('Checking where it can go')
      props.open = true
      await settle()
      expect(checked).toBe(2)
    } finally {
      styles.mockRestore()
    }
  })

  it('sends nothing more from a dialog that is closing', async () => {
    const styles = animated()
    try {
      const props = await openModal()
      await click(submit()!)
      expect(props.open).toBe(false)
      await click(submit()!)
      expect(sent).toHaveLength(1)
    } finally {
      styles.mockRestore()
    }
  })
})
