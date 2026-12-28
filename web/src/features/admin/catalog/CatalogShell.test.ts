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
import { flushPromises } from '@vue/test-utils'
import { RouterView } from 'vue-router'
import { http } from 'msw'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import type { CatalogEntry, CatalogSource } from './queries'
import routes from './routes'

const source = (over: Partial<CatalogSource> = {}): CatalogSource => ({
  online: true,
  built_in: false,
  checking: false,
  serial: 1,
  published_at: '2026-11-20T10:00:00Z',
  checked_at: null,
  error: '',
  ...over,
})

const entry = (state: string): CatalogEntry => ({
  key: 'debian-13',
  system: 'Debian',
  summary: '',
  eol: null,
  description: 'Debian 13',
  os_flavor: 'debian',
  os_version: '13',
  retired: false,
  locations: [
    { location_id: 1, available: true, reason: '', state, nodes: [], update_available: false },
  ],
})

const ownImage = {
  id: 2,
  name: 'win-2025',
  description: 'Windows Server 2025',
  catalog_key: null,
  templates: [],
}

interface Served {
  entries?: CatalogEntry[]
  source?: () => CatalogSource
  images?: unknown[]
  catalogStatus?: number
}

function serve(opts: Served = {}) {
  const calls = { catalog: 0 }
  server.use(
    http.get('*/v1/admin/locations', () =>
      json(200, { locations: [{ id: 1, name: 'home' }], meta: {} }),
    ),
    http.get('*/v1/admin/catalog', () => {
      calls.catalog++
      if (opts.catalogStatus) {
        return json(opts.catalogStatus, { error: { code: 'internal', message: 'No list.' } })
      }
      return json(200, {
        catalog: opts.entries ?? [entry('ready')],
        source: opts.source?.() ?? source(),
      })
    }),
    http.get('*/v1/admin/images', () => json(200, { images: opts.images ?? [], meta: {} })),
  )
  return calls
}

let mounted: ReturnType<typeof mountApp> | undefined

async function open(path = '/admin/os-images') {
  const router = testRouter([
    { path: '/admin', component: RouterView, children: routes },
    { path: '/admin/locations', name: 'admin-locations', component: { render: () => null } },
  ])
  await router.push(path)
  mounted = mountApp(RouterView, { router })
  return mounted
}

function button(label: string): HTMLButtonElement | undefined {
  return Array.from(document.body.querySelectorAll('button')).find(
    (b) => b.textContent?.trim() === label,
  )
}

const text = () => document.body.textContent ?? ''

// Text the person can see, leaving out what is hidden while the tab is being decided.
function visibleText(): string {
  const body = document.body.cloneNode(true) as HTMLElement
  body.querySelectorAll('[style*="display: none"]').forEach((e) => e.remove())
  return body.textContent ?? ''
}

afterEach(() => {
  vi.useRealTimers()
  mounted?.wrapper.unmount()
  mounted = undefined
  useToast().clear()
  document.body.innerHTML = ''
})

describe('CatalogShell', () => {
  it('has Installed and Store tabs and says when the list was published', async () => {
    serve({ source: () => source({ checked_at: '2026-11-21T08:30:00Z' }) })
    const { router } = await open()
    await vi.waitFor(() => expect(text()).toContain('List updated 20 Nov 2026'))
    const tabs = document.querySelectorAll('nav[aria-label="OS image sections"] a')
    expect([...tabs].map((a) => a.textContent?.trim())).toEqual(['Installed', 'Store'])
    expect(text()).toContain('Last checked 21 Nov 2026')
    expect(text()).toContain('Official cloud images Nebla builds for each location.')
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it('opens the store once when nothing is installed', async () => {
    serve({ entries: [entry('off')] })
    const { router } = await open()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('admin-catalog-store'))
    await router.push({ name: 'admin-catalog' })
    await flushPromises()
    await vi.waitFor(() => expect(text()).toContain('Nothing installed yet'))
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it('replaces the history entry when it redirects', async () => {
    serve({ entries: [entry('off')] })
    const { router } = await open()
    const replace = vi.spyOn(router, 'replace')
    const push = vi.spyOn(router, 'push')
    await vi.waitFor(() => expect(replace).toHaveBeenCalledWith({ name: 'admin-catalog-store' }))
    expect(push).not.toHaveBeenCalled()
  })

  it.each([
    ['something is installed', { entries: [entry('failed')] }],
    ['there is an own image', { entries: [entry('off')], images: [ownImage] }],
  ])('stays on Installed when %s', async (_name, opts) => {
    serve(opts)
    const { router } = await open()
    await vi.waitFor(() => expect(document.querySelector('[data-own-images]')).not.toBeNull())
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it('stays put when the catalog fails to load', async () => {
    serve({ catalogStatus: 500 })
    const { router } = await open()
    await vi.waitFor(() => expect(text()).toContain('No list.'))
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  // Holds back one request until release() so the decision can be watched while it is open.
  function hold(path: string, body: () => unknown, status = 200) {
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    server.use(
      http.get(path, async () => {
        await gate
        return json(status, body())
      }),
    )
    return release
  }
  async function settled(queryClient: ReturnType<typeof mountApp>['queryClient']) {
    await vi.waitFor(() =>
      expect(queryClient.getQueryState(['admin', 'images'])?.status).toBe('success'),
    )
    await flushPromises()
  }
  const noImages = () => ({ images: [], meta: {} })
  const listError = () => ({ error: { code: 'internal', message: 'No images.' } })

  it('shows Installed when the store cannot be loaded', async () => {
    serve({ entries: [entry('off')] })
    const release = hold('*/v1/admin/images', noImages)
    const { router } = await open()
    const replace = vi.spyOn(router, 'replace').mockRejectedValue(new Error('chunk failed'))
    release()
    await vi.waitFor(() => expect(replace).toHaveBeenCalled())
    await vi.waitFor(() => expect(visibleText()).toContain('Nothing installed yet'))
  })

  it('keeps loading, not the empty state, until both lists have settled', async () => {
    const calls = serve({ entries: [entry('off')] })
    const release = hold('*/v1/admin/images', noImages)
    const { router } = await open()
    await vi.waitFor(() => expect(calls.catalog).toBe(1))
    await flushPromises()
    expect(visibleText()).toContain('Loading OS images')
    expect(visibleText()).not.toContain('Nothing installed yet')
    release()
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('admin-catalog-store'))
  })

  it('stays on Installed when images fail, also after a later successful refetch', async () => {
    serve({ entries: [entry('off')] })
    let fail = true
    server.use(
      http.get('*/v1/admin/images', () => (fail ? json(500, listError()) : json(200, noImages()))),
    )
    const { router, queryClient } = await open()
    await vi.waitFor(() => expect(visibleText()).toContain('Nothing installed yet'))
    fail = false
    await queryClient.refetchQueries({ queryKey: ['admin', 'images'] })
    await flushPromises()
    expect(queryClient.getQueryState(['admin', 'images'])?.status).toBe('success')
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it('shows Installed as soon as something is installed, without waiting for images', async () => {
    serve({ entries: [entry('ready')] })
    const release = hold('*/v1/admin/images', noImages)
    await open()
    await vi.waitFor(() => expect(visibleText()).toContain('Debian 13'))
    expect(visibleText()).not.toContain('Loading OS images')
    release()
  })

  it('decides as soon as the catalog fails, without waiting for images', async () => {
    serve({ catalogStatus: 500 })
    const release = hold('*/v1/admin/images', noImages)
    await open()
    await vi.waitFor(() => expect(visibleText()).toContain('No list.'))
    release()
  })

  it('does not redirect after a tab switch', async () => {
    serve({ entries: [entry('off')] })
    const release = hold('*/v1/admin/images', noImages)
    const { router, queryClient } = await open()
    await router.push({ name: 'admin-catalog-store' })
    await router.push({ name: 'admin-catalog' })
    const replace = vi.spyOn(router, 'replace')
    release()
    await settled(queryClient)
    expect(visibleText()).toContain('Nothing installed yet')
    expect(replace).not.toHaveBeenCalled()
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it.each(['pointerdown', 'keydown'])('does not redirect after a %s on the page', async (event) => {
    serve({ entries: [entry('off')] })
    const release = hold('*/v1/admin/images', noImages)
    const { router, queryClient } = await open()
    await vi.waitFor(() => expect(button('Check now')).toBeDefined())
    button('Check now')!.dispatchEvent(new Event(event, { bubbles: true }))
    const replace = vi.spyOn(router, 'replace')
    release()
    await settled(queryClient)
    expect(visibleText()).toContain('Nothing installed yet')
    expect(replace).not.toHaveBeenCalled()
  })

  it('does not redirect later in a visit that began on the store', async () => {
    serve({ entries: [entry('off')] })
    const { router } = await open('/admin/os-images/store')
    await vi.waitFor(() => expect(document.querySelector('[data-system="Debian"]')).not.toBeNull())
    await router.push({ name: 'admin-catalog' })
    await vi.waitFor(() => expect(text()).toContain('Nothing installed yet'))
    expect(router.currentRoute.value.name).toBe('admin-catalog')
  })

  it('the store lists what can be added', async () => {
    serve({ entries: [entry('off')] })
    await open('/admin/os-images/store')
    await vi.waitFor(() =>
      expect(document.querySelector('button[aria-label="Add Debian"]')).not.toBeNull(),
    )
  })

  it('Check now posts, stays busy while checking and settles', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let checking = false
    let posts = 0
    const calls = serve({ source: () => source({ checking }) })
    server.use(
      http.post('*/v1/admin/catalog/check', () => {
        posts++
        checking = true
        return new Response(null, { status: 202 })
      }),
    )
    await open()
    await vi.waitFor(() => expect(button('Check now')).toBeDefined())
    expect(button('Check now')!.disabled).toBe(false)
    button('Check now')!.click()
    await vi.waitFor(() => expect(posts).toBe(1))
    await vi.waitFor(() => expect(calls.catalog).toBe(2))
    await vi.waitFor(() => expect(button('Check now')!.disabled).toBe(true))
    checking = false
    await vi.advanceTimersByTimeAsync(3000)
    await vi.waitFor(() => expect(button('Check now')!.disabled).toBe(false))
    const settled = calls.catalog
    await vi.advanceTimersByTimeAsync(9000)
    expect(calls.catalog).toBe(settled)
  })

  it('a check that cannot start shows a toast', async () => {
    serve()
    server.use(
      http.post('*/v1/admin/catalog/check', () =>
        json(500, { error: { code: 'internal', message: 'Queue is down.' } }),
      ),
    )
    await open()
    await vi.waitFor(() => expect(button('Check now')).toBeDefined())
    button('Check now')!.click()
    await vi.waitFor(() => expect(text()).toContain("Couldn't check the OS list"))
    expect(text()).toContain('Queue is down.')
  })

  it('shows the last check problem as a line, not an alert', async () => {
    serve({ source: () => source({ error: 'signature does not match' }) })
    await open()
    await vi.waitFor(() =>
      expect(text()).toContain(
        'The last check had a problem: signature does not match. Installed images keep working.',
      ),
    )
    expect(document.querySelector('[role="alert"]')).toBeNull()
    expect(text()).not.toContain('Using the list built into')
  })

  it('says when the built-in list is used because checks are off', async () => {
    serve({ source: () => source({ online: false, built_in: true }) })
    await open()
    await vi.waitFor(() =>
      expect(text()).toContain('Using the list built into this version of Nebla.'),
    )
    expect(text()).not.toContain('The last check had a problem')
  })
})
