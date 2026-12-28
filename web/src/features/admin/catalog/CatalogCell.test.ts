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

import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { http } from 'msw'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { mountApp } from '@/test/mount'
import {
  catalogKey,
  useCatalog,
  type CatalogData,
  type CatalogEntry,
  type CatalogLocationState,
  type CatalogNode,
} from './queries'
import CatalogCell from './CatalogCell.vue'

const node = (n: string, status: string, error = ''): CatalogNode => ({
  node: n,
  status,
  vmid: status === 'ready' ? 9000 : null,
  file: 'debian-13-genericcloud-amd64.qcow2',
  built_at: status === 'ready' ? '2026-11-18T10:00:00Z' : null,
  error,
})

const loc = (state: string, nodes: CatalogNode[] = []): CatalogLocationState => ({
  location_id: 1,
  available: true,
  reason: '',
  state,
  nodes,
  update_available: false,
})

let retired = false

const entry = (l: CatalogLocationState): CatalogEntry => ({
  key: 'debian-13',
  system: 'Debian',
  summary: '',
  eol: null,
  description: 'Debian 13',
  os_flavor: 'debian',
  os_version: '13',
  retired,
  locations: [l],
})

// Renders the cell from the live catalog query, like the page does.
const Harness = defineComponent({
  setup() {
    const { data } = useCatalog()
    return () => {
      const e = data.value?.catalog[0]
      return e ? h(CatalogCell, { entry: e, loc: e.locations[0]!, locationName: 'rack-2' }) : null
    }
  },
})

function serveCatalog(...states: CatalogLocationState[]) {
  let calls = 0
  server.use(
    http.get('*/v1/admin/catalog', () => {
      const s = states[Math.min(calls, states.length - 1)]!
      calls++
      return json(200, { catalog: [entry(s)], source: { checking: false } })
    }),
  )
}

function button(label: string): HTMLButtonElement {
  const b = Array.from(document.body.querySelectorAll('button')).find(
    (x) => x.textContent?.trim() === label,
  )
  if (!b) throw new Error(`button ${label} not found`)
  return b as HTMLButtonElement
}

function buttons(label: string): HTMLButtonElement[] {
  return Array.from(document.body.querySelectorAll('button')).filter(
    (x) => x.textContent?.trim() === label,
  ) as HTMLButtonElement[]
}

async function openPopover() {
  const trigger = document.body.querySelector('[data-cell-trigger]') as HTMLButtonElement
  trigger.click()
  await flushPromises()
}

let mounted: ReturnType<typeof mountApp> | undefined

async function mountCell() {
  mounted = mountApp(Harness)
  await vi.waitFor(() => expect(document.body.querySelector('[data-cell-trigger]')).not.toBe(null))
}

afterEach(() => {
  // Unmount first: wiping the DOM under a live app lets a late patch hit a detached parent.
  mounted?.wrapper.unmount()
  mounted = undefined
  useToast().clear()
  retired = false
  document.body.innerHTML = ''
})

describe('CatalogCell', () => {
  it('retry calls the enable endpoint', async () => {
    const failed = loc('failed', [node('pve1', 'failed', 'checksum mismatch')])
    serveCatalog(failed, loc('building', [node('pve1', 'building')]))
    const posts: string[] = []
    server.use(
      http.post('*/v1/admin/catalog/:key/locations/:id/:action', ({ request }) => {
        posts.push(new URL(request.url).pathname)
        return json(200, { location: loc('building', [node('pve1', 'building')]) })
      }),
    )
    await mountCell()
    button('Retry').click()
    await vi.waitFor(() =>
      expect(posts).toEqual(['/v1/admin/catalog/debian-13/locations/1/enable']),
    )
    await vi.waitFor(() => expect(document.body.textContent).toContain('Building'))
  })

  it('409 on add while building is silent', async () => {
    serveCatalog(loc('off'), loc('building', [node('pve1', 'building')]))
    server.use(
      http.post('*/v1/admin/catalog/debian-13/locations/1/enable', () =>
        json(409, { error: { code: 'conflict', message: 'a build is already running' } }),
      ),
    )
    await mountCell()
    button('Add').click()
    await flushPromises()
    await vi.waitFor(() => expect(document.body.textContent).toContain('Building'))
    expect(document.body.textContent).not.toContain('a build is already running')
    expect(document.body.textContent).not.toContain("Couldn't")
  })

  it('409 that is not a running build shows a toast', async () => {
    serveCatalog(loc('off'))
    server.use(
      http.post('*/v1/admin/catalog/debian-13/locations/1/enable', () =>
        json(409, {
          error: { code: 'conflict', message: 'an image named "debian-13" already exists' },
        }),
      ),
    )
    await mountCell()
    button('Add').click()
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain("Couldn't add Debian 13 in rack-2"),
    )
    expect(document.body.textContent).toContain('an image named "debian-13" already exists')
  })

  it('retired entries offer no add where nothing is built', async () => {
    retired = true
    serveCatalog(loc('off'))
    await mountCell()
    expect(document.body.textContent).toContain('Not built')
    await openPopover()
    expect(buttons('Add')).toHaveLength(0)
    expect(buttons('Remove')).toHaveLength(0)
  })

  it('retired entries with builds only offer remove', async () => {
    retired = true
    serveCatalog(loc('retired', [node('pve1', 'ready')]))
    await mountCell()
    await openPopover()
    expect(buttons('Remove')).toHaveLength(1)
    expect([...buttons('Update'), ...buttons('Retry'), ...buttons('Add')]).toHaveLength(0)
  })

  it('other add errors show a toast', async () => {
    serveCatalog(loc('off'))
    server.use(
      http.post('*/v1/admin/catalog/debian-13/locations/1/enable', () =>
        json(422, { error: { code: 'invalid', message: 'no import storage' } }),
      ),
    )
    await mountCell()
    button('Add').click()
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain("Couldn't add Debian 13 in rack-2"),
    )
    expect(document.body.textContent).toContain('no import storage')
  })

  it('remove is in the popover and confirms', async () => {
    serveCatalog(loc('ready', [node('pve1', 'ready')]), loc('off'))
    const posts: string[] = []
    server.use(
      http.post('*/v1/admin/catalog/:key/locations/:id/:action', ({ request }) => {
        posts.push(new URL(request.url).pathname)
        return json(200, { location: loc('off') })
      }),
    )
    await mountCell()
    expect(buttons('Remove')).toHaveLength(0)
    await openPopover()
    button('Remove').click()
    await flushPromises()
    expect(posts).toEqual([])
    const confirm = buttons('Remove').at(-1)!
    confirm.click()
    await vi.waitFor(() =>
      expect(posts).toEqual(['/v1/admin/catalog/debian-13/locations/1/disable']),
    )
    await vi.waitFor(() => expect(document.body.textContent).toContain('Not added'))
  })

  it('an image with a newer version offers Update', async () => {
    serveCatalog({ ...loc('ready', [node('pve1', 'ready')]), update_available: true })
    const posts: string[] = []
    server.use(
      http.post('*/v1/admin/catalog/:key/locations/:id/:action', ({ request }) => {
        posts.push(new URL(request.url).pathname)
        return json(200, { location: loc('building', [node('pve1', 'building')]) })
      }),
    )
    await mountCell()
    expect(document.body.textContent).toContain('Update available')
    await openPopover()
    expect(document.body.textContent).toContain(
      'This template is out of date. Updating changes new servers only.',
    )
    buttons('Update')[0]!.click()
    await vi.waitFor(() =>
      expect(posts).toEqual(['/v1/admin/catalog/debian-13/locations/1/refresh']),
    )
  })

  it('a current image keeps Update in the popover only', async () => {
    serveCatalog(loc('ready', [node('pve1', 'ready')]))
    await mountCell()
    expect(buttons('Update')).toHaveLength(0)
    await openPopover()
    expect(buttons('Update')).toHaveLength(1)
  })

  it('writes the new state into the cached list and keeps its source', async () => {
    let calls = 0
    server.use(
      // Only the first load answers, so what the cache holds afterwards comes from the action.
      http.get('*/v1/admin/catalog', async () => {
        if (calls++) await new Promise(() => {})
        return json(200, { catalog: [entry(loc('off'))], source: { serial: 7, checking: false } })
      }),
      http.post('*/v1/admin/catalog/debian-13/locations/1/enable', () =>
        json(200, { location: loc('building', [node('pve1', 'building')]) }),
      ),
    )
    await mountCell()
    button('Add').click()
    await vi.waitFor(() => expect(document.body.textContent).toContain('Building'))
    const cached = mounted!.queryClient.getQueryData<CatalogData>(catalogKey)
    expect(cached?.source.serial).toBe(7)
    expect(cached?.catalog[0]!.locations[0]!.state).toBe('building')
  })

  it('popover lists per-node errors', async () => {
    serveCatalog(
      loc('partial', [
        node('pve1', 'ready'),
        node('pve2', 'ready'),
        node('pve3', 'failed', 'checksum mismatch'),
      ]),
    )
    await mountCell()
    expect(document.body.textContent).toContain('2 of 3 nodes')
    await openPopover()
    const pop = document.body.textContent ?? ''
    expect(pop).toContain('Debian 13 in rack-2')
    expect(pop).toContain('pve3')
    expect(pop).toContain('checksum mismatch')
  })
})
