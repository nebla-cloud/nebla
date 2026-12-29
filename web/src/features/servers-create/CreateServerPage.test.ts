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
import { flushPromises } from '@vue/test-utils'
import { RouterView, createMemoryHistory } from 'vue-router'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { createAppRouter } from '@/router'
import type { Action, PrimaryIp } from '@/api/types'
import { makeServer } from '@/features/servers/fixtures'
import { makePlacementGroup, serveGroups } from '@/features/placement-groups/fixtures'
import { makePrimaryIP } from '@/features/primary-ips/fixtures'
import serverRoutes from '@/features/servers/routes'
import { useToast } from '@nuxt/ui/composables/useToast'
import { useSession } from '@/lib/session'
import type { UiManifest } from '@/api/types'
import { button } from '../volumes/testkit'
import { useCurrentCrumbs } from '@/lib/crumbs'
import CreateServerPage from './CreateServerPage.vue'

const meta = (n: number) => ({ pagination: { page: 1, per_page: 50, total_entries: n } })
const ED = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFake laptop@home'

const locations = [
  {
    id: 1,
    name: 'home',
    description: '',
    networks: { ipv4: true, ipv6: true },
    volumes_available: false,
    backups_available: true,
    private_networks_available: true,
    snapshots_available: true,
  },
  {
    id: 2,
    name: 'rack-2',
    description: '',
    networks: { ipv4: false, ipv6: true },
    volumes_available: false,
    backups_available: false,
    private_networks_available: false,
    snapshots_available: true,
  },
]
const images = [
  {
    id: 3,
    name: 'Debian 13',
    description: '',
    os_flavor: 'debian',
    os_version: '13',
    locations: [1],
  },
  {
    id: 4,
    name: 'Ubuntu 24.04',
    description: '',
    os_flavor: 'ubuntu',
    os_version: '24.04',
    locations: [1, 2],
  },
]
const type = (id: number, name: string, cores: number) => ({
  id,
  name,
  description: '',
  cores,
  memory_mb: cores * 2048,
  disk_gb: cores * 20,
  locations: [],
  deprecated: false,
})
const types = [type(1, 'tiny-1', 1), type(2, 'small-2', 2)]
const snap = (
  id: number,
  name: string,
  size: number,
  location = 1,
  over: Record<string, unknown> = {},
) => ({
  id,
  name,
  description: '',
  labels: {},
  size,
  location: { id: location, name: location === 1 ? 'home' : 'rack-2', description: '' },
  server: 5,
  server_name: 'web1',
  image: null,
  os_flavor: 'debian',
  os_version: '13',
  status: 'available',
  restore_keeps_identity: true,
  created: '2026-11-18T10:00:00Z',
  ...over,
})
let snapshots: ReturnType<typeof snap>[] = []
const demo = {
  key: 'demo',
  name: 'Demo',
  summary: 'A demo app',
  website: 'https://example.com',
  os: [{ flavor: 'ubuntu', version: '24.04' }],
  min_memory_mb: 4096,
  min_disk_gb: 10,
  port: 443,
  username: 'admin',
}
let apps: (typeof demo)[] = []
let firewalls: {
  id: number
  name: string
  labels: object
  rules: []
  applied_to: []
  created: string
}[]
let privateNets: {
  id: number
  name: string
  location: { id: number; name: string; description: string }
}[]
let primaryIps: PrimaryIp[] = []
let keys: { id: number; name: string; public_key: string; fingerprint: string; created: string }[]

function key(id: number, name: string) {
  return { id, name, public_key: ED, fingerprint: `aa:bb:${id}`, created: '2026-11-01T10:00:00Z' }
}

function action(over: Partial<Action> = {}): Action {
  return {
    id: 7,
    command: 'create_server',
    status: 'running',
    progress: 10,
    resources: [{ id: 42, type: 'server' }],
    error: null,
    started: '2026-11-20T10:00:00Z',
    finished: null,
    ...over,
  }
}

function serveCatalog(locs = locations, maxBackups = 35) {
  server.use(
    http.get('*/v1/projects/1', () =>
      json(200, {
        id: 1,
        name: 'Home lab',
        role: 'owner',
        quota: {
          max_servers: 10,
          max_vcpu: 32,
          max_memory_mb: 65536,
          max_disk_gb: 1000,
          max_ips: 10,
          max_backups: maxBackups,
        },
        usage: {
          servers: 3,
          vcpu: 6,
          memory_mb: 12288,
          disk_gb: 120,
          ips: 3,
          backups: 0,
          backups_reserved: 0,
        },
        created: '2026-11-01T00:00:00Z',
      }),
    ),
    http.get('*/v1/locations', () => json(200, { locations: locs, meta: meta(locs.length) })),
    http.get('*/v1/images', () => json(200, { images, meta: meta(images.length) })),
    http.get('*/v1/apps', () => json(200, { apps })),
    http.get('*/v1/server_types', () =>
      json(200, { server_types: types, meta: meta(types.length) }),
    ),
    http.get('*/v1/ssh_keys', () => json(200, { ssh_keys: keys, meta: meta(keys.length) })),
    http.get('*/v1/servers', () => json(200, { servers: [], meta: meta(0) })),
    http.get('*/v1/snapshots', () => json(200, { snapshots, meta: meta(snapshots.length) })),
    http.get('*/v1/firewalls', () => json(200, { firewalls, meta: meta(firewalls.length) })),
    http.get('*/v1/networks', () =>
      json(200, {
        networks: privateNets.map((n) => ({
          ...n,
          labels: {},
          ip_range: '10.0.0.0/16',
          servers: [],
          created: '2026-11-20T10:00:00Z',
        })),
        meta: meta(privateNets.length),
      }),
    ),
    http.get('*/v1/primary_ips', () =>
      json(200, { primary_ips: primaryIps, meta: meta(primaryIps.length) }),
    ),
  )
}

async function settle() {
  for (let i = 0; i < 5; i++) {
    await new Promise((r) => setTimeout(r, 10))
    await flushPromises()
  }
}

async function mountCreate(path = '/p/1/servers/new') {
  const router = testRouter([
    {
      path: '/p/:projectId',
      component: RouterView,
      children: [
        { path: 'servers/new', name: 'server-new', component: CreateServerPage },
        { path: 'primary-ips/:primaryIpId', name: 'primary-ip', component: RouterView },
        ...serverRoutes,
      ],
    },
  ])
  await router.push(path)
  const res = mountApp(RouterView, { router })
  await settle()
  return { ...res, router }
}

const $ = <T extends Element = HTMLInputElement>(sel: string) =>
  document.body.querySelector(sel) as T
const summary = () => $<HTMLElement>('aside[aria-label="Summary"]')
const createButton = () =>
  Array.from(document.body.querySelectorAll('button')).find(
    (b) => b.textContent?.trim() === 'Create server',
  ) as HTMLButtonElement

const stepFieldset = (title: string) =>
  Array.from(document.body.querySelectorAll('li[data-step]'))
    .find((li) => li.querySelector('h2')?.textContent?.trim() === title)
    ?.querySelector('fieldset')

async function pick(sel: string) {
  $(sel).click()
  await flushPromises()
}

async function type_(sel: string, value: string) {
  const el = $<HTMLInputElement | HTMLTextAreaElement>(sel)
  el.value = value
  el.dispatchEvent(new Event('input'))
  await flushPromises()
}

beforeEach(() => {
  document.body.innerHTML = ''
  keys = [key(5, 'laptop')]
  firewalls = []
  privateNets = []
  primaryIps = []
  snapshots = []
  apps = []
  serveGroups([])
})
afterEach(() => {
  document.body.innerHTML = ''
})

describe('CreateServerPage', () => {
  it('server-new resolves before the server detail route', () => {
    const router = createAppRouter(createMemoryHistory())
    expect(router.resolve('/p/1/servers/new').name).toBe('server-new')
    expect(router.resolve('/p/1/servers/42').name).toBe('server')
  })

  it('lays the form out as numbered steps with state', async () => {
    serveCatalog()
    await mountCreate()
    const steps = Array.from(document.body.querySelectorAll<HTMLElement>('form ol > li[data-step]'))
    expect(steps.map((s) => [s.dataset.step, s.querySelector('h2')?.textContent?.trim()])).toEqual([
      ['1', 'Location'],
      ['2', 'Image'],
      ['3', 'Type'],
      ['4', 'Networking'],
      ['5', 'SSH keys'],
      ['6', 'Cloud-init'],
    ])
    // Defaults fill location, image, type and IPv4; no key is picked yet.
    expect(steps.map((s) => s.dataset.state)).toEqual([
      'done',
      'done',
      'done',
      'done',
      'current',
      'todo',
    ])
    for (const s of steps.slice(0, 5)) expect(s.querySelector('fieldset')).toBeTruthy()
    await pick('input[name="ssh_key"][value="5"]')
    expect(steps[4]!.dataset.state).toBe('done')
    expect(steps[5]!.dataset.state).toBe('current')
  })

  it('uses top bar crumbs, choice cards and an add-key card', async () => {
    serveCatalog()
    await mountCreate()
    expect(useCurrentCrumbs().value).toEqual([
      { label: 'Servers', to: { name: 'servers', params: { projectId: 1 } } },
      { label: 'Create server' },
    ])
    expect(document.body.querySelector('main nav, form nav, nav a[href="/p/1/servers"]')).toBeNull()
    expect(document.body.querySelector('h1')?.textContent?.trim()).toBe('Create server')
    const imageCard = $('input[name="image"][value="3"]').closest('label')!
    expect(imageCard.classList).toContain('nb-choice')
    expect(imageCard.textContent).toContain('D')
    expect(imageCard.textContent).toMatch(/Debian\s+13/)
    expect(imageCard.title).toBe('Debian 13')
    const typeCard = $('input[name="server_type"][value="2"]').closest('label')!
    expect(typeCard.dataset.variant).toBe('arch')
    expect(typeCard.textContent).toContain('2 vCPU')
    expect(typeCard.textContent).toContain('4 GB')
    expect(typeCard.textContent).toContain('40 GB')
    const addKey = Array.from(document.body.querySelectorAll('button')).find(
      (b) => b.textContent?.trim() === 'Add key',
    )!
    expect(addKey.className).toContain('border-dashed')
    expect(document.body.querySelectorAll('aside [role="meter"]').length).toBe(5)
  })

  it('installs an app on an image and type that can run it', async () => {
    apps = [demo, { ...demo, key: 'far', name: 'Far', os: [{ flavor: 'fedora', version: '45' }] }]
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(201, {
          server: makeServer({
            id: 42,
            app: {
              key: 'demo',
              name: 'Demo',
              website: 'https://example.com',
              port: 443,
              username: 'admin',
            },
          }),
          action: action(),
          next_actions: [],
          root_password: null,
          root_password_emailed: false,
          app_password: 'app-secret',
        })
      }),
    )
    const { router } = await mountCreate()
    expect($('input[name="app"][value="far"]').disabled).toBe(true)
    expect($('input[name="image"][value="3"]').checked).toBe(true)
    await pick('input[name="app"][value="demo"]')
    expect($('input[name="image"][value="4"]').checked).toBe(true)
    expect($('input[name="image"][value="3"]').disabled).toBe(true)
    expect($('input[name="server_type"][value="1"]').disabled).toBe(true)
    expect(document.body.textContent).toContain('Demo needs 4 GB of memory')
    expect(summary().textContent).toContain('Demo')
    await pick('input[name="server_type"][value="2"]')
    await pick('input[name="ssh_key"][value="5"]')
    createButton().click()
    await settle()
    expect(bodies[0]).toMatchObject({ app: 'demo', image: '4', server_type: '2' })
    expect(document.body.textContent).toContain('New Demo password')
    expect($('input[aria-label="Demo password for admin"]').value).toBe('app-secret')
    expect(document.body.querySelector('input[aria-label="Root password"]')).toBeNull()
    expect(router.currentRoute.value.name).toBe('server-new')
    button('Done').click()
    await settle()
    expect(router.currentRoute.value.params.serverId).toBe('42')
  })

  it('leaves the app step out when there are no apps', async () => {
    serveCatalog()
    await mountCreate()
    expect($('input[name="app"]')).toBeNull()
  })

  it('submits the full ServerInput', async () => {
    serveCatalog()
    const bodies: unknown[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push(await request.json())
        return json(201, {
          server: makeServer({ id: 42, name: 'debian-13-small-2-1', status: 'initializing' }),
          action: action(),
          next_actions: [],
        })
      }),
      http.get('*/v1/servers/42', () =>
        json(200, makeServer({ id: 42, name: 'debian-13-small-2-1', status: 'initializing' })),
      ),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { router, wrapper } = await mountCreate()
    await pick('input[name="location"][value="1"]')
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    await pick('input[name="ssh_key"][value="5"]')
    expect($('input[name="ipv4"]').checked).toBe(true)
    expect($('input[name="name"]').value).toBe('debian-13-small-2-1')
    expect(summary().textContent).toContain('Servers: 3 of 10, 4 after this')
    expect(createButton().disabled).toBe(false)
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(bodies).toEqual([
      {
        name: 'debian-13-small-2-1',
        location: '1',
        image: '3',
        server_type: '2',
        ssh_keys: ['5'],
        public_net: { ipv4: true, ipv6: false },
      },
    ])
    expect(router.currentRoute.value.params.serverId).toBe('42')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Creating'))
  })

  it('sends the firewalls field', async () => {
    firewalls = [
      {
        id: 8,
        name: 'web',
        labels: {},
        rules: [],
        applied_to: [],
        created: '2026-11-20T10:00:00Z',
      },
    ]
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(201, { server: makeServer({ id: 42 }), action: action(), next_actions: [] })
      }),
      http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { router } = await mountCreate()
    await pick('input[name="firewall"][value="8"]')
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(bodies[0]!.firewalls).toEqual([{ firewall: 8 }])
  })

  it('sends the picked private networks, at most three', async () => {
    const home = { id: 1, name: 'home', description: '' }
    privateNets = [1, 2, 3, 4].map((id) => ({ id, name: `net${id}`, location: home }))
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(201, { server: makeServer({ id: 42 }), action: action(), next_actions: [] })
      }),
      http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { router } = await mountCreate()
    for (const id of [1, 2, 3]) await pick(`input[name="network"][value="${id}"]`)
    expect($('input[name="network"][value="4"]').disabled).toBe(true)
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(bodies[0]!.networks).toEqual([{ network: '1' }, { network: '2' }, { network: '3' }])
  })

  it('hides the network picker where private networks are unavailable', async () => {
    privateNets = [{ id: 9, name: 'far', location: { id: 2, name: 'rack-2', description: '' } }]
    serveCatalog()
    const { wrapper } = await mountCreate()
    expect($('input[name="network"]')).toBeNull()
    await pick('input[name="location"][value="2"]')
    expect($('input[name="network"]')).toBeNull()
    expect(wrapper.findAll('[data-step] h2').map((h) => h.text())).not.toContain('Private networks')
  })

  it('sends the picked placement group, and nothing for None', async () => {
    serveCatalog()
    serveGroups([makePlacementGroup({ id: 6, name: 'db' })])
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(422, {
          error: { code: 'placement_group_full', message: 'Every host already has one.' },
        })
      }),
    )
    await mountCreate()
    const group = () => $<HTMLSelectElement>('select[name="placement_group"]')
    expect(Array.from(group().options).map((o) => o.text)).toEqual(['None', 'db'])
    createButton().click()
    await settle()
    expect(bodies[0]).not.toHaveProperty('placement_group')

    group().value = '6'
    group().dispatchEvent(new Event('change'))
    await flushPromises()
    expect(summary().textContent).toContain('db')
    createButton().click()
    await settle()
    expect(bodies[1]!.placement_group).toBe('6')
    const step = group().closest('li')!
    expect(step.querySelector('[role="alert"]')!.textContent).toContain(
      'Every host already has one.',
    )
    expect(group().getAttribute('aria-invalid')).toBe('true')
    expect(summary().textContent).toContain('Every host already has one.')
  })

  it('drops a picked placement group that was deleted meanwhile, and says so', async () => {
    serveCatalog()
    serveGroups([makePlacementGroup({ id: 6, name: 'db' })])
    const { queryClient } = await mountCreate()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(422, { error: { code: 'x', message: 'x' } })
      }),
    )
    const group = $<HTMLSelectElement>('select[name="placement_group"]')
    group.value = '6'
    group.dispatchEvent(new Event('change'))
    serveGroups([])
    await queryClient.invalidateQueries({ queryKey: ['placement-groups'] })
    await settle()
    expect(document.body.textContent).toContain('The placement group you picked was deleted.')
    createButton().click()
    await settle()
    expect(bodies[0]).not.toHaveProperty('placement_group')
  })

  it('says when the placement groups could not be loaded, and tries again', async () => {
    serveCatalog()
    server.use(
      http.get('*/v1/placement_groups', () =>
        json(500, { error: { code: 'internal_error', message: 'It broke' } }),
      ),
    )
    await mountCreate()
    expect(document.body.textContent).toContain("Couldn't load placement groups.")
    serveGroups([makePlacementGroup({ id: 6, name: 'db' })])
    Array.from(document.body.querySelectorAll('button'))
      .find((b) => b.textContent?.trim() === 'Try again')!
      .click()
    await settle()
    expect($('select[name="placement_group"]')).not.toBeNull()
  })

  it('hides the placement group picker when the project has none', async () => {
    serveCatalog()
    await mountCreate()
    expect($('select[name="placement_group"]')).toBeNull()
  })

  it('hides the firewall picker when the project has none', async () => {
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(201, { server: makeServer({ id: 42 }), action: action(), next_actions: [] })
      }),
      http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { router, wrapper } = await mountCreate()
    expect($('input[name="firewall"]')).toBeNull()
    expect(wrapper.findAll('[data-step] h2').map((heading) => heading.text())).not.toContain(
      'Firewalls',
    )
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(bodies[0]).not.toHaveProperty('firewalls')
  })

  it('sends user_data only when filled in', async () => {
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(422, { error: { code: 'invalid_input', message: 'nope' } })
      }),
    )
    await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    createButton().click()
    await vi.waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).not.toHaveProperty('user_data')
    await type_('textarea[name="user_data"]', '#cloud-config\n')
    createButton().click()
    await vi.waitFor(() => expect(bodies).toHaveLength(2))
    expect(bodies[1]!.user_data).toBe('#cloud-config\n')
  })

  it('name stays user-edited', async () => {
    serveCatalog()
    await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    expect($('input[name="name"]').value).toBe('debian-13-small-2-1')
    await pick('input[name="server_type"][value="1"]')
    expect($('input[name="name"]').value).toBe('debian-13-tiny-1-1')
    await type_('input[name="name"]', 'my-box')
    await pick('input[name="server_type"][value="2"]')
    expect($('input[name="name"]').value).toBe('my-box')
  })

  it('switching location clears unavailable picks and disables Create', async () => {
    serveCatalog()
    await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    expect(createButton().disabled).toBe(false)
    await pick('input[name="location"][value="2"]')
    expect($('input[name="image"][value="3"]').disabled).toBe(true)
    expect($('input[name="image"][value="3"]').checked).toBe(false)
    expect($('input[name="ipv4"]').disabled).toBe(true)
    expect($('input[name="ipv4"]').checked).toBe(false)
    expect($('input[name="ipv6"]').checked).toBe(true)
    expect(document.body.textContent).toContain('No free IPv4 addresses in rack-2')
    expect(createButton().disabled).toBe(true)
  })

  it('blocks Create when the location has no free addresses', async () => {
    serveCatalog([
      {
        id: 1,
        name: 'home',
        description: '',
        networks: { ipv4: false, ipv6: false },
        volumes_available: false,
        backups_available: false,
        private_networks_available: false,
        snapshots_available: false,
      },
    ])
    await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    const msg = 'No free addresses in home. Ask your Nebla admin to add an IP pool.'
    expect(stepFieldset('Networking')?.textContent).toContain(msg)
    expect(summary().textContent).toContain(msg)
    expect(document.body.textContent).not.toContain('No free IPv4 addresses in home')
    expect(createButton().disabled).toBe(true)
  })

  it('blocks Create when both address families are off', async () => {
    serveCatalog()
    await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    expect(createButton().disabled).toBe(false)
    await pick('input[name="ipv4"]')
    const msg = 'Pick IPv4 or IPv6 so the server can be reached.'
    expect(summary().textContent).toContain(msg)
    expect(document.body.textContent).not.toContain("won't have a public address")
    expect(createButton().disabled).toBe(true)
    await pick('input[name="ipv6"]')
    expect(createButton().disabled).toBe(false)
  })

  it('inline add key selects it', async () => {
    serveCatalog()
    server.use(
      http.post('*/v1/ssh_keys', () => {
        const k = key(9, 'desk')
        keys = [...keys, k]
        return json(201, k)
      }),
    )
    await mountCreate()
    const open = Array.from(document.body.querySelectorAll('button')).find(
      (b) => b.textContent?.trim() === 'Add key',
    )!
    open.click()
    await settle()
    await type_('textarea[name="public_key"]', ED)
    $<HTMLButtonElement>('button[type="submit"][form="add-ssh-key"]').click()
    await settle()
    await vi.waitFor(() => expect($('input[name="ssh_key"][value="9"]')?.checked).toBe(true))
    expect($('input[name="ssh_key"][value="5"]').checked).toBe(false)
  })

  it('409 ip_pool_exhausted shows in summary', async () => {
    serveCatalog()
    server.use(
      http.post('*/v1/servers', () =>
        json(409, {
          error: { code: 'ip_pool_exhausted', message: 'no free ipv4 address in this location' },
        }),
      ),
    )
    const { router } = await mountCreate()
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    createButton().click()
    await vi.waitFor(() =>
      expect(summary().textContent).toContain('no free ipv4 address in this location'),
    )
    expect(router.currentRoute.value.name).toBe('server-new')
  })

  it('marks imported snapshots and shows their file', async () => {
    snapshots = [
      snap(9, 'base', 20, 1, {
        source: 'import',
        server: null,
        server_name: '',
        import: { file: 'cloud.img', format: 'raw', checksum: '' },
      }),
    ]
    serveCatalog()
    await mountCreate()
    const card = $('input[name="snapshot"][value="9"]').closest('label')!
    expect(card.textContent).toContain('Imported')
    expect(card.textContent).toContain('cloud.img')
  })

  it('a picked snapshot locks the location and greys out small types', async () => {
    snapshots = [snap(9, 'golden', 30), snap(10, 'elsewhere', 20, 2)]
    serveCatalog()
    let body: Record<string, unknown> = {}
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>
        return json(201, {
          action: action(),
          server: makeServer({ id: 42, name: 'golden-1' }),
        })
      }),
    )
    await mountCreate()
    expect($('input[name="snapshot"][value="10"]')).toBeNull()
    await pick('input[name="snapshot"][value="9"]')
    expect($('input[name="location"][value="2"]').disabled).toBe(true)
    expect($('input[name="location"][value="1"]').disabled).toBe(false)
    expect($('input[name="server_type"][value="1"]').disabled).toBe(true)
    expect(stepFieldset('Type')!.textContent).toContain(
      'This snapshot needs a server type with at least 30 GB of disk',
    )
    expect($('input[name="server_type"][value="2"]').disabled).toBe(false)
    expect(summary().textContent).toContain('golden')
    await pick('input[name="server_type"][value="2"]')
    createButton().click()
    await vi.waitFor(() => expect(body.snapshot).toBe('9'))
    expect(body.image).toBeUndefined()
  })

  it('opens with the snapshot named in the link picked, in its location', async () => {
    snapshots = [snap(10, 'elsewhere', 20, 2)]
    serveCatalog()
    await mountCreate('/p/1/servers/new?snapshot=10')
    expect($('input[name="snapshot"][value="10"]').checked).toBe(true)
    expect($('input[name="location"][value="2"]').checked).toBe(true)
    expect($('input[name="location"][value="1"]').disabled).toBe(true)
  })

  it('picking an image drops the snapshot', async () => {
    snapshots = [snap(9, 'golden', 30)]
    serveCatalog()
    await mountCreate()
    await pick('input[name="snapshot"][value="9"]')
    await pick('input[name="image"][value="3"]')
    expect($('input[name="snapshot"][value="9"]').checked).toBe(false)
    expect($('input[name="location"][value="2"]').disabled).toBe(false)
  })

  it('no locations shows an empty state', async () => {
    serveCatalog([])
    const { wrapper } = await mountCreate()
    expect(wrapper.text()).toContain('No locations yet. Ask your Nebla admin to connect one.')
    expect(createButton()).toBeUndefined()
  })

  describe('daily backups', () => {
    const box = () => document.body.querySelector('button[role=checkbox]') as HTMLElement | null

    it('offers a checkbox with the slot count where the location has backups', async () => {
      serveCatalog()
      await mountCreate()
      expect(document.body.textContent).toContain('Enable daily backups (keep 7)')
      expect(document.body.textContent).toContain('Uses 7 of your 35 backup slots')
      expect(box()).toBeTruthy()
    })

    it('leaves the limit out when the project has none', async () => {
      serveCatalog(locations, 0)
      await mountCreate()
      expect(document.body.textContent).toContain('Uses 7 backup slots')
      expect(document.body.textContent).not.toContain('unlimited')
    })

    it('hides it where the location has no backups', async () => {
      serveCatalog()
      await mountCreate()
      await pick('input[name=location][value="2"]')
      expect(document.body.textContent).not.toContain('Enable daily backups')
    })

    it('blocks Create when the reserved slots would pass the backup limit', async () => {
      serveCatalog(locations, 5)
      await mountCreate()
      expect(createButton().disabled).toBe(false)
      box()!.click()
      await settle()
      expect(createButton().disabled).toBe(true)
      expect(document.body.textContent).toContain(
        "Daily backups don't fit in the project's backup quota.",
      )
    })

    it('sends backups only when ticked', async () => {
      serveCatalog()
      let body: Record<string, unknown> = {}
      server.use(
        http.post('*/v1/servers', async ({ request }) => {
          body = (await request.json()) as Record<string, unknown>
          return json(201, { server: makeServer({ id: 42 }), action: action() })
        }),
        http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
        http.get('*/v1/actions/7', () => json(200, action())),
      )
      await mountCreate()
      box()!.click()
      await settle()
      createButton().click()
      await settle()
      expect(body.backups).toEqual({ enabled: true, keep: 7 })
    })
  })

  it('offers only unassigned IPs of the family in the location, and counts only new ones', async () => {
    primaryIps = [
      makePrimaryIP({ id: 1, name: 'spare-v4', ip: '203.0.113.60' }),
      makePrimaryIP({ id: 2, name: 'taken-v4', ip: '203.0.113.61', server: { id: 9, name: 'x' } }),
      makePrimaryIP({
        id: 3,
        name: 'far-v4',
        ip: '203.0.113.62',
        location: { id: 2, name: 'rack-2', description: '' },
      }),
      makePrimaryIP({ id: 4, name: 'spare-v6', ip: '2001:db8::4', type: 'ipv6' }),
      makePrimaryIP({ id: 5, name: 'going-v4', ip: '203.0.113.63', status: 'releasing' }),
    ]
    serveCatalog()
    const bodies: Record<string, unknown>[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>)
        return json(201, { server: makeServer({ id: 42 }), action: action(), next_actions: [] })
      }),
      http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    const { router } = await mountCreate()
    await pick('input[name="location"][value="1"]')
    await pick('input[name="image"][value="3"]')
    await pick('input[name="server_type"][value="2"]')
    await pick('input[name="ssh_key"][value="5"]')
    const options = Array.from(
      document.body.querySelectorAll<HTMLOptionElement>('select[name="ipv4_source"] option'),
    ).map((o) => o.textContent!.trim())
    expect(options).toEqual(['New address', 'Use an existing IP: spare-v4 (203.0.113.60)'])
    // IPv6 isn't ticked, so its picker is hidden.
    expect($('select[name="ipv6_source"]')).toBeNull()
    await pick('input[name="ipv6"]')
    expect(
      Array.from(
        document.body.querySelectorAll<HTMLOptionElement>('select[name="ipv6_source"] option'),
      ).map((o) => o.textContent!.trim()),
    ).toEqual(['New address', 'Use an existing IP: spare-v6 (2001:db8::4)'])
    await pick('input[name="ipv6"]')
    expect(summary().textContent).toContain('IPs: 3 of 10, 4 after this')

    const sel = $<HTMLSelectElement>('select[name="ipv4_source"]')
    sel.value = '1'
    sel.dispatchEvent(new Event('change'))
    await settle()
    expect(summary().textContent).toContain('IPv4 (spare-v4)')
    expect(summary().textContent).toContain('IPs: 3 of 10, 3 after this')
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(bodies[0]!.public_net).toEqual({ ipv4: '1', ipv6: false })
  })

  const notice = () =>
    Array.from(document.body.querySelectorAll('form [data-slot="root"]')).find((el) =>
      el.textContent?.includes('No SSH key selected.'),
    )?.textContent
  const manifest = (email: boolean) =>
    (useSession().manifest.value = { password_reset_enabled: email } as UiManifest)

  it('warns while no key is picked', async () => {
    manifest(true)
    serveCatalog()
    await mountCreate()
    expect(notice()).toContain('you will receive the root password via email.')
    expect(summary().textContent).toContain('None, password by email')
    await pick('input[name="ssh_key"][value="5"]')
    expect(notice()).toBeUndefined()
    await pick('input[name="ssh_key"][value="5"]')
    expect(notice()).toContain('you will receive the root password via email.')
    manifest(false)
    await flushPromises()
    expect(notice()).toContain('the root password is shown once after you create the server.')
    expect(summary().textContent).toContain('None, password shown once')
    await type_('textarea[name="user_data"]', '#cloud-config\nusers: []\n')
    expect(notice()).toContain('Your user data sets up its own login')
  })

  function serveCreate(root_password: string | null, root_password_emailed: boolean) {
    const bodies: unknown[] = []
    server.use(
      http.post('*/v1/servers', async ({ request }) => {
        bodies.push(await request.json())
        return json(201, {
          server: makeServer({ id: 42 }),
          action: action(),
          next_actions: [],
          root_password,
          root_password_emailed,
        })
      }),
      http.get('*/v1/servers/42', () => json(200, makeServer({ id: 42 }))),
      http.get('*/v1/actions/7', () => json(200, action())),
    )
    return bodies
  }

  it('shows a returned password, and navigates only after Done', async () => {
    useToast().clear()
    serveCatalog()
    const bodies = serveCreate('Abcd-Efgh-Jklm', false)
    const { router, queryClient } = await mountCreate()
    createButton().click()
    await settle()
    const field = () => $('input[aria-label="Root password"]')
    expect(field().value).toBe('Abcd-Efgh-Jklm')
    expect(emailToasts()).toBe(0)
    expect(router.currentRoute.value.name).toBe('server-new')
    document.body
      .querySelector('form')!
      .dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    await settle()
    expect(bodies).toHaveLength(1)
    const cached = queryClient
      .getQueryCache()
      .getAll()
      .map((q) => q.state.data)
    expect(JSON.stringify(cached)).not.toContain('Abcd-Efgh-Jklm')

    // A blocked navigation keeps the password on screen.
    const unblock = router.beforeEach((to) => to.name !== 'server')
    button('Done').click()
    await settle()
    expect(field().value).toBe('Abcd-Efgh-Jklm')
    unblock()
    const fail = router.beforeEach(() => {
      throw new Error('offline')
    })
    button('Done').click()
    await settle()
    expect(field().value).toBe('Abcd-Efgh-Jklm')
    fail()

    button('Done').click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect(router.currentRoute.value.params.serverId).toBe('42')
    expect(JSON.stringify(router.options.history.state)).not.toContain('Abcd-Efgh-Jklm')
  })

  const emailToasts = () =>
    useToast().toasts.value.filter(
      (t) => t.title === "We'll email the root password when the server is ready",
    ).length

  it.each([
    [true, 1],
    [false, 0],
  ])('navigates at once without a password; emailed %j: %d toast', async (emailed, toasts) => {
    useToast().clear()
    serveCatalog()
    serveCreate(null, emailed)
    const { router } = await mountCreate()
    createButton().click()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('server'))
    expect($('input[aria-label="Root password"]')).toBeNull()
    expect(emailToasts()).toBe(toasts)
  })
})
