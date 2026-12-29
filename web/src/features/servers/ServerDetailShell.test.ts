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
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { defineComponent, h, type Component } from 'vue'
import { RouterView, type HistoryState } from 'vue-router'
import { useToast } from '@nuxt/ui/composables/useToast'
import { mountApp, testRouter } from '@/test/mount'
import TopBar from '@/layouts/TopBar.vue'
import type { Action, Server } from '@/api/types'
import { makeIncident } from '@/features/alerts/fixtures'
import type { AlertIncident } from '@/features/alerts/queries'
import { makeServer } from './fixtures'
import { makeSnapshot } from '@/features/snapshots/fixtures'
import routes, { builtInTabs, withServerTabs } from './routes'

function action(over: Partial<Action> = {}): Action {
  return {
    id: 7,
    command: 'reboot_server',
    status: 'running',
    progress: 40,
    resources: [{ id: 1, type: 'server' }],
    error: null,
    started: '2026-11-20T10:00:00Z',
    finished: null,
    ...over,
  }
}

const emptyList = { servers: [], meta: { pagination: { page: 1, per_page: 50, total_entries: 0 } } }

const locationList = (backups: boolean) => ({
  locations: [
    {
      id: 1,
      name: 'home',
      description: '',
      networks: { ipv4: true, ipv6: false },
      volumes_available: true,
      backups_available: backups,
    },
  ],
  meta: { pagination: { page: 1, per_page: 50, total_entries: 1 } },
})

let runningActions: Action[] = []
let incidents: AlertIncident[] = []

function serve(s: Server, backups = false) {
  runningActions = []
  incidents = []
  server.use(
    http.get('*/v1/servers/:id/actions', ({ request }) => {
      const list = new URL(request.url).searchParams.get('status') ? runningActions : []
      return json(200, {
        actions: list,
        meta: { pagination: { page: 1, per_page: 25, total_entries: list.length } },
      })
    }),
    http.get('*/v1/alert_incidents', ({ request }) => {
      const q = new URL(request.url).searchParams
      const mine = q.get('active') === 'true' && q.get('server_id') === String(s.id)
      return json(200, { incidents: mine ? incidents : [], next_before: null })
    }),
    http.get('*/v1/locations', () => json(200, locationList(backups))),
    http.get('*/v1/projects/1', () =>
      json(200, { id: 1, name: 'Home lab', description: '', created: '2026-11-01T00:00:00Z' }),
    ),
    http.get(`*/v1/servers/${s.id}`, () => json(200, s)),
  )
}

let mounted: VueWrapper | undefined

const WithTopBar = defineComponent({ render: () => h('div', [h(TopBar), h(RouterView)]) })

async function mountDetail(
  path = '/p/1/servers/1',
  state?: HistoryState,
  root: Component = RouterView,
) {
  const router = testRouter([
    {
      path: '/p/:projectId',
      component: RouterView,
      children: [
        { path: 'servers/new', name: 'server-new', component: RouterView },
        { path: 'ssh-keys', name: 'ssh-keys', component: RouterView },
        { path: 'alerts', name: 'alerts', component: RouterView },
        { path: 'snapshots/:snapshotId', name: 'snapshot', component: RouterView },
        ...routes,
      ],
    },
  ])
  await router.push({ path, state })
  const res = mountApp(root, { router })
  mounted = res.wrapper
  await vi.waitFor(() => expect(res.wrapper.text()).not.toContain('Loading server'))
  await flushPromises()
  return { ...res, router }
}

const buttons = () => Array.from(document.body.querySelectorAll('button'))
const byText = (t: string) => buttons().find((b) => b.textContent?.trim() === t)
const toastText = () => document.body.textContent ?? ''

async function openMore() {
  ;(
    document.body.querySelector('button[aria-label="More power actions"]') as HTMLElement
  ).dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
  await vi.waitFor(() => expect(document.body.querySelector('[role="menuitem"]')).toBeTruthy())
}

beforeEach(() => {
  document.body.innerHTML = ''
})
afterEach(() => {
  // Shared toasts and live polls must not outlive the test.
  mounted?.vm.$.appContext.app.runWithContext(() => useToast().clear())
  mounted?.unmount()
  mounted = undefined
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('ServerDetailShell', () => {
  it('says when the server is over the limit of an alert, and links to alerts', async () => {
    serve(makeServer({ id: 5 }))
    incidents = [makeIncident({ target: 'server:5' })]
    const { wrapper } = await mountDetail('/p/1/servers/5')
    await vi.waitFor(() => expect(wrapper.text()).toContain('CPU 97.4%, limit 90%'))
    expect(wrapper.text()).toContain('High CPU')
    expect(wrapper.find('a[href="/p/1/alerts"]').text()).toBe('View alerts')
  })

  it('shows no alert notice while nothing is over a limit', async () => {
    serve(makeServer({ id: 5 }))
    const { wrapper } = await mountDetail('/p/1/servers/5')
    expect(wrapper.text()).not.toContain('View alerts')
  })

  it('starting a rebuild returns to Overview with progress', async () => {
    serve(makeServer({ id: 5 }))
    server.use(
      http.get('*/v1/images', () =>
        json(200, {
          images: [makeServer().image],
          meta: { pagination: { page: 1, per_page: 50, total_entries: 1 } },
        }),
      ),
      http.post('*/v1/servers/5/actions/rebuild', () =>
        json(201, { action: action({ id: 8, command: 'rebuild_server' }) }),
      ),
      http.get('*/v1/actions/8', () =>
        json(200, action({ id: 8, command: 'rebuild_server', status: 'success', progress: 100 })),
      ),
    )
    const { wrapper, router } = await mountDetail('/p/1/servers/5/rebuild')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Debian 13'))
    const rebuild = () =>
      Array.from(document.body.querySelectorAll('button')).filter(
        (b) => b.textContent?.trim() === 'Rebuild',
      )
    rebuild()[0]!.click()
    await vi.waitFor(() =>
      expect(document.body.querySelector('input[name=confirm_name]')).toBeTruthy(),
    )
    const input = document.body.querySelector('input[name=confirm_name]') as HTMLInputElement
    input.value = 'web1'
    input.dispatchEvent(new Event('input'))
    await vi.waitFor(() => expect(rebuild().at(-1)!.disabled).toBe(false))
    rebuild().at(-1)!.click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'), { timeout: 5000 })
    await vi.waitFor(() => expect(wrapper.text()).toContain('Rebuilding'), { timeout: 5000 })
  })

  it('keeps a rebuild password on screen over Overview until Done', async () => {
    serve(makeServer({ id: 5 }))
    server.use(
      http.get('*/v1/images', () =>
        json(200, {
          images: [makeServer().image],
          meta: { pagination: { page: 1, per_page: 50, total_entries: 1 } },
        }),
      ),
      http.post('*/v1/servers/5/actions/rebuild', () =>
        json(201, {
          action: action({ id: 8, command: 'rebuild_server' }),
          root_password: 'Abcd-Efgh-Jklm',
          root_password_emailed: false,
        }),
      ),
      http.get('*/v1/actions/8', () =>
        json(200, action({ id: 8, command: 'rebuild_server', status: 'success', progress: 100 })),
      ),
    )
    const { wrapper, router } = await mountDetail('/p/1/servers/5/rebuild')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Debian 13'))
    const rebuild = () =>
      Array.from(document.body.querySelectorAll('button')).filter(
        (b) => b.textContent?.trim() === 'Rebuild',
      )
    rebuild()[0]!.click()
    await vi.waitFor(() =>
      expect(document.body.querySelector('input[name=confirm_name]')).toBeTruthy(),
    )
    const input = document.body.querySelector('input[name=confirm_name]') as HTMLInputElement
    input.value = 'web1'
    input.dispatchEvent(new Event('input'))
    await vi.waitFor(() => expect(rebuild().at(-1)!.disabled).toBe(false))
    rebuild().at(-1)!.click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'), { timeout: 5000 })
    await vi.waitFor(() => expect(wrapper.text()).toContain('Rebuilding'), { timeout: 5000 })
    const field = () =>
      document.body.querySelector<HTMLInputElement>('input[aria-label="Root password"]')
    await vi.waitFor(() => expect(field()?.value).toBe('Abcd-Efgh-Jklm'))
    byText('Done')!.click()
    await vi.waitFor(() => expect(field()).toBeNull())
  })

  it('resize form enables once shutdown completes', async () => {
    let off = false
    server.use(
      http.get('*/v1/projects/1', () =>
        json(200, { id: 1, name: 'Home lab', description: '', created: '2026-11-01T00:00:00Z' }),
      ),
      http.get('*/v1/servers/5', () => {
        return json(200, makeServer({ id: 5, status: off ? 'off' : 'running' }))
      }),
      http.get('*/v1/servers', () => json(200, emptyList)),
      http.get('*/v1/server_types', () =>
        json(200, {
          server_types: [
            makeServer().server_type,
            { ...makeServer().server_type, id: 4, name: 'big', cores: 4, disk_gb: 80 },
          ],
          meta: { pagination: { page: 1, per_page: 50, total_entries: 2 } },
        }),
      ),
      http.post('*/v1/servers/5/actions/shutdown', () =>
        json(201, {
          action: action({
            id: 6,
            command: 'shutdown_server',
            resources: [{ id: 5, type: 'server' }],
          }),
        }),
      ),
      http.get('*/v1/actions/6', () => {
        off = true
        return json(
          200,
          action({
            id: 6,
            command: 'shutdown_server',
            resources: [{ id: 5, type: 'server' }],
            status: 'success',
            progress: 100,
            finished: '2026-11-20T10:01:00Z',
          }),
        )
      }),
    )
    const { wrapper } = await mountDetail('/p/1/servers/5/resize')
    await vi.waitFor(() => expect(wrapper.text()).toContain('big'))
    const root = wrapper.element as Element
    const resize = () =>
      Array.from(root.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Resize')!
    expect(resize().disabled).toBe(true)
    Array.from(root.querySelectorAll('button'))
      .find((b) => b.textContent?.trim() === 'Shut down')!
      .click()
    await vi.waitFor(() =>
      expect(wrapper.text()).not.toContain('Shut the server down to resize it'),
    )
    root.querySelectorAll<HTMLInputElement>('input[type=radio]')[1]!.click()
    await vi.waitFor(() => expect(resize().disabled).toBe(false))
  })

  it('child route renders its tab', async () => {
    serve(makeServer({ id: 5 }))
    const { wrapper } = await mountDetail('/p/1/servers/5/rebuild')
    expect(wrapper.text()).toContain('Rebuilding erases the disk')
    const current = wrapper.find('nav[aria-label="Server sections"] a[aria-current="page"]')
    expect(current.text()).toBe('Rebuild')
  })

  it('tab bar links keep the server', async () => {
    serve(makeServer({ id: 5 }))
    const { wrapper } = await mountDetail('/p/1/servers/5')
    const links = wrapper
      .findAll('nav[aria-label="Server sections"] a')
      .map((a) => [a.text(), a.attributes('href')])
    expect(links).toEqual([
      ['Overview', '/p/1/servers/5'],
      ['Graphs', '/p/1/servers/5/graphs'],
      ['Console', '/p/1/servers/5/console'],
      ['Rebuild', '/p/1/servers/5/rebuild'],
      ['Firewalls', '/p/1/servers/5/firewalls'],
      ['Networking', '/p/1/servers/5/networking'],
      ['Resize', '/p/1/servers/5/resize'],
      ['Volumes', '/p/1/servers/5/volumes'],
      ['Snapshots', '/p/1/servers/5/snapshots'],
      ['Activity', '/p/1/servers/5/activity'],
    ])
  })

  it('builds tabs from child routes with serverTab meta, sorted by order', async () => {
    serve(makeServer({ id: 5 }))
    const firewalls = {
      path: 'firewalls',
      name: 'server-firewalls',
      component: RouterView,
      meta: { side: 'project' as const, serverTab: { label: 'Firewalls', order: 45 } },
    }
    const withFirewalls = routes.map((r) =>
      'children' in r
        ? {
            ...r,
            children: withServerTabs(builtInTabs, {
              '../firewalls/serverTabs.ts': { default: [firewalls] },
            }),
          }
        : r,
    )
    const router = testRouter([
      {
        path: '/p/:projectId',
        component: RouterView,
        children: [
          { path: 'servers/new', name: 'server-new', component: RouterView },
          ...withFirewalls,
        ],
      },
    ])
    await router.push('/p/1/servers/5')
    const res = mountApp(RouterView, { router })
    mounted = res.wrapper
    await vi.waitFor(() => expect(res.wrapper.text()).not.toContain('Loading server'))
    const labels = res.wrapper.findAll('nav[aria-label="Server sections"] a').map((a) => a.text())
    expect(labels).toEqual([
      'Overview',
      'Graphs',
      'Console',
      'Rebuild',
      'Firewalls',
      'Resize',
      'Activity',
    ])
  })

  it('shows the Backups tab only where the location offers backups', async () => {
    const labels = (w: VueWrapper) =>
      w.findAll('nav[aria-label="Server sections"] a').map((a) => a.text())
    serve(makeServer({ id: 5 }), false)
    const off = await mountDetail('/p/1/servers/5')
    expect(labels(off.wrapper)).not.toContain('Backups')
    off.wrapper.unmount()
    document.body.innerHTML = ''
    serve(makeServer({ id: 5 }), true)
    const on = await mountDetail('/p/1/servers/5')
    await vi.waitFor(() => expect(labels(on.wrapper)).toContain('Backups'))
    const tabs = labels(on.wrapper)
    expect(tabs.indexOf('Backups')).toBe(tabs.indexOf('Volumes') + 1)
    const link = on.wrapper.findAll('nav a').find((a) => a.text() === 'Backups')!
    expect(link.attributes('href')).toBe('/p/1/servers/5/backups')
  })

  it('keeps the Backups tab while backups exist even if the location stopped offering them', async () => {
    const labels = (w: VueWrapper) =>
      w.findAll('nav[aria-label="Server sections"] a').map((a) => a.text())
    const base = makeServer({ id: 5 })
    serve({ ...base, backups: { ...base.backups, count: 2 } }, false)
    const { wrapper } = await mountDetail('/p/1/servers/5')
    await vi.waitFor(() => expect(labels(wrapper)).toContain('Backups'))
  })

  it('the chip says Restoring after a reload while the restore still runs', async () => {
    serve(makeServer({ id: 5, status: 'rebuilding' }), true)
    runningActions = [
      action({ id: 3, command: 'restore_backup', resources: [{ id: 5, type: 'server' }] }),
    ]
    const { wrapper } = await mountDetail('/p/1/servers/5')
    const header = wrapper.findAll('header').find((h) => h.find('h1').exists())!
    await vi.waitFor(() => expect(header.text()).toContain('Restoring'))
    expect(header.text()).not.toContain('Rebuilding')
  })

  it('the status chip says Restoring while a restore_backup action runs', async () => {
    serve(makeServer({ id: 5 }), true)
    server.use(
      http.get('*/v1/actions/3', () =>
        json(
          200,
          action({ id: 3, command: 'restore_backup', resources: [{ id: 5, type: 'server' }] }),
        ),
      ),
    )
    const { wrapper } = await mountDetail('/p/1/servers/5', { actionId: 3 })
    const header = wrapper.findAll('header').find((h) => h.find('h1').exists())!
    await vi.waitFor(() => expect(header.text()).toContain('Restoring'))
    expect(header.text()).not.toContain('Running')
  })

  it('the tab strip scrolls sideways only', async () => {
    serve(makeServer({ id: 5 }))
    const { wrapper } = await mountDetail('/p/1/servers/5')
    const nav = wrapper.get('nav[aria-label="Server sections"]')
    expect(nav.classes()).toContain('overflow-x-auto')
    expect(nav.classes()).toContain('overflow-y-hidden')
    for (const a of nav.findAll('a')) expect(a.classes()).not.toContain('-mb-px')
  })

  it('header and chips stay across tabs', async () => {
    serve(makeServer({ id: 5 }))
    const { wrapper, router } = await mountDetail('/p/1/servers/5')
    for (const tab of ['', '/graphs', '/console', '/rebuild', '/resize', '/activity']) {
      await router.push(`/p/1/servers/5${tab}`)
      await flushPromises()
      expect(wrapper.find('h1').text()).toBe('web1')
      expect(wrapper.text()).toContain('Running')
      expect(byText('Shut down')).toBeTruthy()
      expect(byText('Reboot')).toBeTruthy()
    }
  })

  it('breadcrumb links back to the server list', async () => {
    serve(makeServer())
    const { wrapper } = await mountDetail('/p/1/servers/1', undefined, WithTopBar)
    const navs = wrapper.findAll('nav[aria-label="Breadcrumb"]')
    expect(navs).toHaveLength(1)
    expect(navs[0]!.element.closest('[data-topbar]')).toBeTruthy()
    const links = navs[0]!.findAll('a')
    expect(links.map((a) => [a.text(), a.attributes('href')])).toEqual([
      ['Servers', '/p/1/servers'],
    ])
    expect(navs[0]!.find('[aria-current="page"]').text()).toBe('web1')
  })

  it('header holds the title, status badge, console link and power actions', async () => {
    serve(makeServer({ labels: { env: 'prod' } }))
    const { wrapper } = await mountDetail()
    const headers = wrapper.findAll('header').filter((h) => h.find('h1').exists())
    expect(headers).toHaveLength(1)
    const header = headers[0]!
    expect(header.find('h1').text()).toBe('web1')
    expect(header.find('svg').exists()).toBe(true)
    expect(header.text()).toContain('Running')
    const console = header.findAll('a').find((a) => a.text() === 'Console')
    expect(console?.attributes('href')).toBe('/p/1/servers/1/console')
    expect(header.findAll('button').map((b) => b.text())).toContain('Reboot')
    expect(wrapper.find('ul[aria-label="Labels"]').text()).toContain('env=prod')
  })

  it('a subtitle names the OS, type, location and created date', async () => {
    serve(makeServer({ image: { ...makeServer().image!, name: 'debian-13' } }))
    const { wrapper } = await mountDetail()
    const header = wrapper.findAll('header').find((h) => h.find('h1').exists())!
    expect(header.find('p').text()).toBe('Debian 13 on small-2 in home, created 18 Nov 2026')
  })

  it('a 63-character name truncates in a one-column header at 390px', async () => {
    window.innerWidth = 390
    const name = 'a'.repeat(63)
    serve(makeServer({ name }))
    const { wrapper } = await mountDetail()
    const h1 = wrapper.find('header h1')
    expect(h1.text()).toBe(name)
    expect(h1.classes()).toContain('truncate')
    expect(h1.classes()).toContain('min-w-0')
    const header = h1.element.closest('header')!
    expect(header.classList.contains('max-sm:flex-col')).toBe(true)
    expect(header.classList.contains('max-sm:items-stretch')).toBe(true)
  })

  // A panel admin starts a move, so the page didn't start it itself.
  it('follows a move that is already running, without naming a node', async () => {
    const s = makeServer()
    serve(s)
    const moving = action({ command: 'move_server', progress: 50 })
    runningActions = [moving]
    let polled = 0
    server.use(
      http.get('*/v1/actions/7', () =>
        json(200, polled++ ? { ...moving, status: 'success', progress: 100 } : moving),
      ),
    )
    const { wrapper } = await mountDetail()
    await vi.waitFor(() => expect(wrapper.text()).toContain('Moving to another host'))
    expect(byText('Reboot')!.disabled).toBe(true)
    await vi.waitFor(() => expect(toastText()).toContain(`${s.name} moved to another host`), {
      timeout: 5000,
    })
  })

  it('drops a followed move on the way to another server', async () => {
    const s = makeServer()
    serve(s)
    runningActions = [action({ command: 'move_server' })]
    let done = false
    server.use(
      http.get('*/v1/actions/7', () =>
        json(200, action({ command: 'move_server', status: done ? 'success' : 'running' })),
      ),
      http.get('*/v1/servers/2', () => json(200, makeServer({ id: 2, name: 'web2' }))),
      http.get('*/v1/servers/2/actions', () =>
        json(200, {
          actions: [],
          meta: { pagination: { page: 1, per_page: 25, total_entries: 0 } },
        }),
      ),
    )
    const { wrapper, router } = await mountDetail()
    await vi.waitFor(() => expect(wrapper.text()).toContain('Moving to another host'))
    await router.push('/p/1/servers/2')
    await vi.waitFor(() => expect(wrapper.text()).toContain('web2'))
    await flushPromises()
    expect(wrapper.text()).not.toContain('Moving to another host')
    expect(byText('Reboot')!.disabled).toBe(false)
    done = true
    await new Promise((r) => setTimeout(r, 2500))
    expect(toastText()).not.toContain('moved to another host')
  })

  // The list of running actions can show the move before the page's own action is seen to end.
  it('follows a move that appears while its own action still counts as running', async () => {
    const s = makeServer()
    serve(s)
    let rebooted = false
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => {
        runningActions = [action({ id: 9, command: 'move_server' })]
        return json(201, { action: action() })
      }),
      http.get('*/v1/actions/7', () =>
        json(200, action(rebooted ? { status: 'success', progress: 100 } : {})),
      ),
      http.get('*/v1/actions/9', () => json(200, action({ id: 9, command: 'move_server' }))),
    )
    const { wrapper } = await mountDetail()
    byText('Reboot')!.click()
    await flushPromises()
    await new Promise((r) => setTimeout(r, 100))
    expect(wrapper.text()).not.toContain('Moving to another host')
    rebooted = true
    await vi.waitFor(() => expect(wrapper.text()).toContain('Moving to another host'), {
      timeout: 5000,
    })
  })

  // The toast waits for refetches, and the page may show something else by then.
  it.each([
    ['another server', '/p/1/servers/2'],
    ['the list', '/p/1/servers/new'],
  ])(
    'names the server the action was for, after leaving for %s',
    async (_, to) => {
      const s = makeServer()
      serve(s)
      let release!: () => void
      const gate = new Promise<void>((r) => (release = r))
      let reads = 0
      let polls = 0
      const deleting = action({ id: 3, command: 'delete_server' })
      server.use(
        http.get('*/v1/servers/1', async () => {
          if (reads++) await gate
          return json(200, s)
        }),
        http.get('*/v1/actions/3', () =>
          json(200, polls++ ? { ...deleting, status: 'success', progress: 100 } : deleting),
        ),
        http.get('*/v1/servers/2', () => json(200, makeServer({ id: 2, name: 'web2' }))),
        http.get('*/v1/servers/2/actions', () =>
          json(200, {
            actions: [],
            meta: { pagination: { page: 1, per_page: 25, total_entries: 0 } },
          }),
        ),
      )
      const { router } = await mountDetail('/p/1/servers/1', { actionId: 3 })
      await vi.waitFor(() => expect(reads).toBe(2), { timeout: 5000 })
      await router.push(to)
      await flushPromises()
      release()
      await vi.waitFor(() => expect(toastText()).toContain(`${s.name} deleted`), { timeout: 5000 })
      expect(toastText()).not.toContain('web2 deleted')
      // Nor is the admin taken off the page they went to.
      expect(router.currentRoute.value.path).toBe(to)
    },
    15_000,
  )

  it('action progress sits in a panel', async () => {
    serve(makeServer())
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => json(201, { action: action() })),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { wrapper } = await mountDetail()
    byText('Reboot')!.click()
    await vi.waitFor(() => expect(wrapper.find('[role="status"]').exists()).toBe(true))
    const panel = wrapper.find('[role="status"]').element.parentElement!
    expect(panel.classList.contains('rounded-(--nb-radius-panel)')).toBe(true)
  })

  it('a root password reset shows no progress bar once it has finished', async () => {
    serve(makeServer())
    server.use(
      http.post('*/v1/servers/1/actions/reset_password', () =>
        json(201, {
          action: action({
            command: 'reset_password',
            status: 'success',
            progress: 100,
            finished: '2026-11-20T10:00:01Z',
          }),
          root_password: 'Abcd-Efgh-Jklm',
        }),
      ),
    )
    const { wrapper } = await mountDetail()
    await openMore()
    ;(
      Array.from(document.body.querySelectorAll('[role="menuitem"]')).find((e) =>
        e.textContent?.includes('Reset root password'),
      ) as HTMLElement
    ).click()
    await vi.waitFor(() => expect(byText('Reset password')).toBeTruthy())
    byText('Reset password')!.click()
    await vi.waitFor(() => expect(toastText()).toContain('New root password'))
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Resetting password')
  })

  it('handoff ignored for another server', async () => {
    serve(makeServer({ id: 5 }))
    let polled = false
    server.use(
      http.get('*/v1/actions/3', () => {
        polled = true
        return json(
          200,
          action({ id: 3, command: 'create_server', resources: [{ id: 9, type: 'server' }] }),
        )
      }),
    )
    const { wrapper, router } = await mountDetail('/p/1/servers/5', { actionId: 3 })
    await flushPromises()
    await new Promise((r) => setTimeout(r, 50))
    expect(polled).toBe(true)
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Creating')
    expect(router.options.history.state.actionId ?? null).toBeNull()
  })

  it('create shows created toast', async () => {
    serve(makeServer({ id: 5, status: 'initializing' }))
    let polls = 0
    server.use(
      http.get('*/v1/actions/3', () => {
        polls++
        const done = polls > 1
        return json(
          200,
          action({
            id: 3,
            command: 'create_server',
            resources: [{ id: 5, type: 'server' }],
            ...(done ? { status: 'success', progress: 100, finished: '2026-11-20T10:01:00Z' } : {}),
          }),
        )
      }),
      http.get('*/v1/servers', () => json(200, emptyList)),
    )
    const { wrapper, router } = await mountDetail('/p/1/servers/5', { actionId: 3 })
    await vi.waitFor(() => expect(wrapper.text()).toContain('Creating'))
    expect(router.options.history.state.actionId ?? null).toBeNull()
    await vi.waitFor(() => expect(toastText()).toContain('web1 created'), { timeout: 4000 })
  })

  it('detail power actions by status', async () => {
    serve(
      makeServer({
        status: 'running',
        public_net: {
          ipv4: { id: 1, ip: '203.0.113.10' },
          ipv6: { id: 2, ip: '2001:db8::10' },
          floating_ips: [],
        },
      }),
    )
    const { wrapper } = await mountDetail()
    expect(wrapper.text()).toContain('2001:db8::10')
    expect(wrapper.text()).toContain('2 vCPU, 4 GB, 40 GB')
    expect(byText('Shut down')).toBeTruthy()
    expect(byText('Reboot')).toBeTruthy()
    expect(byText('Power on')).toBeUndefined()
    expect(byText('Power off')).toBeUndefined()
    await openMore()
    const items = Array.from(document.body.querySelectorAll('[role="menuitem"]')).map((e) =>
      e.textContent?.trim(),
    )
    expect(items).toEqual(['Power off', 'Reset', 'Reset root password'])
  })

  it('off server shows Power on only', async () => {
    serve(makeServer({ status: 'off' }))
    await mountDetail()
    expect(byText('Power on')).toBeTruthy()
    expect(byText('Shut down')).toBeUndefined()
    expect(byText('Reboot')).toBeUndefined()
    expect(document.body.querySelector('button[aria-label="More power actions"]')).toBeNull()
  })

  it('error server offers Power on and Power off', async () => {
    serve(makeServer({ status: 'error' }))
    await mountDetail()
    expect(byText('Power on')!.disabled).toBe(false)
    expect(byText('Power off')!.disabled).toBe(false)
    expect(byText('Shut down')).toBeUndefined()
  })

  it('missing server shows Power on disabled with a reason', async () => {
    serve(makeServer({ status: 'missing' }))
    await mountDetail()
    const on = byText('Power on')!
    expect(on.disabled).toBe(true)
    expect(on.getAttribute('title')).toBe("Nebla can't find this server right now")
    expect(byText('Power off')).toBeUndefined()
  })

  it('transitional status disables every power action', async () => {
    serve(makeServer({ status: 'starting' }))
    await mountDetail()
    expect(byText('Shut down')!.disabled).toBe(true)
    expect(byText('Reboot')!.disabled).toBe(true)
    const more = document.body.querySelector(
      'button[aria-label="More power actions"]',
    ) as HTMLButtonElement
    expect(more.disabled).toBe(true)
  })

  it('reboot shows inline progress then toast', async () => {
    serve(makeServer())
    let polls = 0
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => json(201, { action: action() })),
      http.get('*/v1/actions/7', () => {
        polls++
        return json(
          200,
          action(
            polls > 1 ? { status: 'success', progress: 100, finished: '2026-11-20T10:00:02Z' } : {},
          ),
        )
      }),
    )
    const { wrapper } = await mountDetail()
    byText('Reboot')!.click()
    await vi.waitFor(() => expect(wrapper.text()).toContain('Rebooting'))
    expect(wrapper.find('[role="status"]').exists()).toBe(true)
    await vi.waitFor(() => expect(toastText()).toContain('web1 rebooted'), { timeout: 4000 })
  })

  it('failed action shows its message, stops polling and re-enables buttons', async () => {
    serve(makeServer())
    let polls = 0
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => json(201, { action: action() })),
      http.get('*/v1/actions/7', () => {
        polls++
        return json(
          200,
          action({
            status: 'error',
            error: { code: 'failed', message: 'Proxmox refused to reboot' },
            finished: '2026-11-20T10:00:02Z',
          }),
        )
      }),
    )
    const { wrapper } = await mountDetail()
    byText('Reboot')!.click()
    await vi.waitFor(() => expect(wrapper.text()).toContain('Proxmox refused to reboot'))
    const seen = polls
    vi.useFakeTimers()
    try {
      await vi.advanceTimersByTimeAsync(10_000)
    } finally {
      vi.useRealTimers()
    }
    expect(polls).toBe(seen)
    expect(byText('Shut down')!.disabled).toBe(false)
    expect(byText('Reboot')!.disabled).toBe(false)
  })

  it('server poll pauses while an action runs and resumes after', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let serverCalls = 0
    let actionCalls = 0
    let done = false
    server.use(
      http.get('*/v1/projects/1', () =>
        json(200, { id: 1, name: 'Home lab', description: '', created: '2026-11-01T00:00:00Z' }),
      ),
      http.get('*/v1/servers/1', () => {
        serverCalls++
        return json(200, makeServer({ status: 'starting' }))
      }),
      http.get('*/v1/servers', () => json(200, emptyList)),
      http.get('*/v1/actions/3', () => {
        actionCalls++
        return json(
          200,
          action({
            id: 3,
            ...(done ? { status: 'success', progress: 100, finished: '2026-11-20T10:01:00Z' } : {}),
          }),
        )
      }),
    )
    const { wrapper } = await mountDetail('/p/1/servers/1', { actionId: 3 })
    await vi.waitFor(() => expect(wrapper.text()).toContain('Rebooting'))
    const seen = serverCalls
    const polls = actionCalls
    await vi.advanceTimersByTimeAsync(10_000)
    expect(actionCalls).toBeGreaterThan(polls)
    expect(serverCalls).toBe(seen)
    done = true
    await vi.advanceTimersByTimeAsync(2_500)
    await vi.waitFor(() => expect(serverCalls).toBe(seen + 1))
    await vi.advanceTimersByTimeAsync(3_500)
    expect(serverCalls).toBeGreaterThanOrEqual(seen + 2)
  })

  it('a power action shows on the Activity tab without waiting for a poll', async () => {
    serve(makeServer())
    let started = false
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => {
        started = true
        return json(201, { action: action() })
      }),
      http.get('*/v1/actions/7', () => json(200, action())),
      http.get('*/v1/servers/1/actions', () =>
        json(200, {
          actions: started ? [action()] : [],
          meta: { pagination: { page: 1, per_page: 25, total_entries: started ? 1 : 0 } },
        }),
      ),
    )
    const { wrapper } = await mountDetail('/p/1/servers/1/activity')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Nothing has happened here yet'))
    byText('Reboot')!.click()
    await vi.waitFor(() => expect(wrapper.text()).toContain('Running 40%'), { timeout: 1000 })
  })

  it('power buttons lock as soon as an action starts', async () => {
    serve(makeServer())
    server.use(
      http.post('*/v1/servers/1/actions/reboot', () => json(201, { action: action() })),
      http.get('*/v1/actions/7', () => new Promise<never>(() => {})),
    )
    await mountDetail()
    byText('Reboot')!.click()
    await vi.waitFor(() => expect(byText('Reboot')!.disabled).toBe(true))
    await flushPromises()
    await new Promise((r) => setTimeout(r, 50))
    expect(byText('Reboot')!.disabled).toBe(true)
    expect(byText('Shut down')!.disabled).toBe(true)
  })

  it('delete requires typing the name and returns to list', async () => {
    serve(makeServer())
    server.use(
      http.delete('*/v1/servers/1', () =>
        json(200, {
          action: action({ id: 8, command: 'delete_server', status: 'success', progress: 100 }),
        }),
      ),
      http.get('*/v1/actions/8', () =>
        json(200, action({ id: 8, command: 'delete_server', status: 'success', progress: 100 })),
      ),
      http.get('*/v1/servers', () => json(200, emptyList)),
    )
    const { router } = await mountDetail()
    byText('Delete server')!.click()
    await flushPromises()
    const confirm = () =>
      buttons()
        .filter((b) => b.textContent?.trim() === 'Delete server')
        .at(-1)!
    expect(confirm().disabled).toBe(true)
    const input = document.body.querySelector('input[name="confirm_name"]') as HTMLInputElement
    input.value = 'web1'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    expect(confirm().disabled).toBe(false)
    confirm().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('servers'))
    expect(toastText()).toContain('web1 deleted')
  })

  it('rename sends PUT name and validates pattern locally', async () => {
    serve(makeServer())
    const bodies: unknown[] = []
    server.use(
      http.put('*/v1/servers/1', async ({ request }) => {
        const body = (await request.json()) as { name: string }
        bodies.push(body)
        return json(200, makeServer({ name: body.name }))
      }),
      http.get('*/v1/servers', () => json(200, emptyList)),
    )
    const { wrapper } = await mountDetail()
    byText('Rename')!.click()
    await flushPromises()
    const input = wrapper.find('input[name="name"]')
    await input.setValue('Web_1')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(bodies).toHaveLength(0)
    expect(wrapper.text()).toContain('lowercase letters')
    await input.setValue('web-2')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(bodies).toEqual([{ name: 'web-2' }]))
    await vi.waitFor(() => expect(wrapper.text()).toContain('web-2'))
  })

  it('shows Delete and Rebuild in the Protection dialog and saves only the change', async () => {
    const puts: unknown[] = []
    serve(makeServer())
    server.use(
      http.put('*/v1/servers/1', async ({ request }) => {
        puts.push(await request.json())
        return json(200, makeServer({ protection: { delete: false, rebuild: true } }))
      }),
    )
    await mountDetail()
    byText('Protection')!.click()
    await flushPromises()
    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Change protection')
    expect(dialog.textContent).toContain("Blocks deleting this server until it's turned off.")
    expect(dialog.textContent).toContain('Blocks rebuild and restore from a backup.')
    const rebuild = Array.from(dialog.querySelectorAll('label')).find((l) =>
      l.textContent?.includes('Rebuild'),
    )!
    ;(
      dialog.querySelector(
        `button[role="checkbox"][id="${rebuild.getAttribute('for')}"]`,
      ) as HTMLButtonElement
    ).click()
    await flushPromises()
    Array.from(dialog.querySelectorAll('button'))
      .find((b) => b.textContent?.trim() === 'Save')!
      .click()
    await vi.waitFor(() => expect(puts).toEqual([{ protection: { rebuild: true } }]))
  })

  it('keeps a restore password on screen while the Snapshots tab tracks the action', async () => {
    serve(makeServer({ id: 5 }))
    let broken = false
    server.use(
      http.get('*/v1/snapshots', () =>
        broken
          ? json(500, { error: { code: 'internal', message: 'Broken.' } })
          : json(200, {
              snapshots: [makeSnapshot({ server: 5 })],
              meta: { pagination: { page: 1, per_page: 50, total_entries: 1 } },
            }),
      ),
      http.post('*/v1/servers/5/actions/rebuild', () =>
        json(201, {
          action: action({ id: 8, command: 'rebuild_server' }),
          root_password: 'Abcd-Efgh-Jklm',
          root_password_emailed: false,
        }),
      ),
      http.get('*/v1/actions/8', () => json(200, action({ id: 8, command: 'rebuild_server' }))),
    )
    const { wrapper, queryClient } = await mountDetail('/p/1/servers/5/snapshots')
    const restore = () =>
      document.body.querySelector<HTMLButtonElement>('button[aria-label="Restore before-upgrade"]')
    await vi.waitFor(() => expect(restore()).toBeTruthy())
    restore()!.click()
    await vi.waitFor(() => expect(byText('Restore')).toBeTruthy())
    buttons()
      .filter((b) => b.textContent?.trim() === 'Restore')
      .at(-1)!
      .click()
    const field = () =>
      document.body.querySelector<HTMLInputElement>('input[aria-label="Root password"]')
    await vi.waitFor(() => expect(field()?.value).toBe('Abcd-Efgh-Jklm'))
    await vi.waitFor(() => expect(wrapper.text()).toContain('Rebuilding'), { timeout: 5000 })
    broken = true
    await queryClient.invalidateQueries({ queryKey: ['snapshots'] })
    await vi.waitFor(() => expect(restore()).toBeNull())
    expect(field()?.value).toBe('Abcd-Efgh-Jklm')
    byText('Done')!.click()
    await vi.waitFor(() => expect(field()).toBeNull())
  })
})
