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
import type { CatalogEntry, CatalogLocationState } from './queries'
import StorePage from './StorePage.vue'

const stub = { render: () => null }

const state = (
  location_id: number,
  s = 'off',
  over: Partial<CatalogLocationState> = {},
): CatalogLocationState => ({
  location_id,
  available: true,
  reason: '',
  state: s,
  nodes: [],
  update_available: false,
  ...over,
})

const entry = (
  system: string,
  version: string,
  locations: CatalogLocationState[],
  over: Partial<CatalogEntry> = {},
): CatalogEntry => ({
  key: `${system.toLowerCase()}-${version}`,
  system,
  summary: `${system} summary`,
  eol: null,
  description: `${system} ${version}`,
  os_flavor: system.toLowerCase(),
  os_version: version,
  retired: false,
  locations,
  ...over,
})

const off = () => [state(1), state(2)]

interface Served {
  entries: CatalogEntry[]
  locations?: string[]
  // Answers enable; a string is a 409 with that message.
  enable?: (key: string, locationId: number) => string | undefined | Promise<string | undefined>
}

function serve({ entries, locations = ['home', 'rack-2'], enable }: Served) {
  const posts: string[] = []
  let list = entries
  server.use(
    http.get('*/v1/admin/locations', () =>
      json(200, { locations: locations.map((name, i) => ({ id: i + 1, name })), meta: {} }),
    ),
    http.get('*/v1/admin/catalog', () => json(200, { catalog: list, source: { checking: false } })),
    http.get('*/v1/admin/images', () => json(200, { images: [], meta: {} })),
    http.post('*/v1/admin/catalog/:key/locations/:id/enable', async ({ params }) => {
      const key = String(params.key)
      const id = Number(params.id)
      posts.push(`${key}@${id}`)
      const message = await enable?.(key, id)
      if (message) return json(409, { error: { code: 'conflict', message } })
      const location = state(id, 'building')
      list = list.map((e) =>
        e.key !== key
          ? e
          : { ...e, locations: e.locations.map((l) => (l.location_id === id ? location : l)) },
      )
      return json(202, { location })
    }),
  )
  return posts
}

let mounted: ReturnType<typeof mountApp> | undefined

async function open(opts: Served) {
  const posts = serve(opts)
  const router = testRouter([
    { path: '/admin/os-images', name: 'admin-catalog', component: stub },
    { path: '/admin/os-images/store', name: 'admin-catalog-store', component: StorePage },
    { path: '/admin/locations', name: 'admin-locations', component: stub },
  ])
  await router.push('/admin/os-images/store')
  mounted = mountApp(RouterView, { router })
  await vi.waitFor(() => expect(text()).not.toContain('Loading OS images'))
  return { ...mounted, posts }
}

const text = () => document.body.textContent ?? ''
const all = <T extends Element = HTMLElement>(sel: string, within: ParentNode = document.body) =>
  Array.from(within.querySelectorAll<T>(sel))
const card = (system: string) => document.querySelector<HTMLElement>(`[data-system="${system}"]`)!
const cardButton = (system: string) => card(system).querySelector('button')!
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')
const addButton = () =>
  all<HTMLButtonElement>('button', dialog()!).find((b) => b.textContent?.trim() === 'Add')!
// A radio or checkbox of the dialog by its label, with everything said about it.
function choice(label: string) {
  const l = all('label', dialog()!).find((x) => x.textContent?.trim() === label)!
  const control = document.getElementById(l.getAttribute('for')!) as HTMLButtonElement
  return { control, row: control.closest('[data-location]')! }
}
const checked = (label: string) => choice(label).control.getAttribute('aria-checked') === 'true'

async function openDialog(system: string) {
  cardButton(system).click()
  await vi.waitFor(() => expect(dialog()).not.toBeNull())
  await flushPromises()
}

async function click(el: HTMLElement) {
  el.click()
  await flushPromises()
}

async function closeDialog() {
  await click(document.querySelector<HTMLElement>('button[aria-label="Close"]')!)
  await vi.waitFor(() => expect(dialog()).toBeNull())
}

afterEach(() => {
  mounted?.wrapper.unmount()
  mounted = undefined
  useToast().clear()
  document.body.innerHTML = ''
})

describe('StorePage', () => {
  it('shows a card per system with its versions and what is installed', async () => {
    await open({
      entries: [
        entry('Debian', '12', off(), { eol: '2020-06-30' }),
        entry('Debian', '13', [state(1, 'ready'), state(2)]),
        entry('Alpine', '3.25', off(), { eol: '2099-01-01' }),
      ],
    })
    expect(all('[data-system]').map((c) => c.dataset.system)).toEqual(['Debian', 'Alpine'])
    const debian = card('Debian').textContent!
    expect(debian).toContain('Debian summary')
    expect(debian).toContain('13, 12')
    expect(debian).toContain('Installed: 13')
    expect(debian).toContain('12: Support ended 30 Jun 2020')
    expect(card('Alpine').textContent).not.toContain('Installed')
    expect(card('Alpine').textContent).not.toContain('Support')
    expect(cardButton('Debian').textContent?.trim()).toBe('Add')
    expect(cardButton('Debian').getAttribute('aria-label')).toBe('Add Debian')
  })

  it('does not call a failed build installed', async () => {
    await open({ entries: [entry('Debian', '13', [state(1, 'failed'), state(2)])] })
    expect(card('Debian').textContent).not.toContain('Installed')
  })

  it('has a disabled Added button once every version is in every location', async () => {
    const everywhere = () => [state(1, 'ready'), state(2, 'partial')]
    await open({
      entries: [
        entry('Debian', '13', everywhere()),
        entry('Debian', '12', everywhere()),
        entry('Alpine', '3.25', [state(1, 'ready'), state(2, 'failed')]),
      ],
    })
    expect(cardButton('Debian').textContent?.trim()).toBe('Added')
    expect(cardButton('Debian').disabled).toBe(true)
    expect(cardButton('Alpine').disabled).toBe(false)
  })

  it('asks for a location first when there are none', async () => {
    await open({ entries: [entry('Debian', '13', [])], locations: [] })
    expect(text()).toContain('Connect a location first')
    expect(document.querySelector('a[href="/admin/locations"]')).not.toBeNull()
    expect(document.querySelector('[data-system]')).toBeNull()
  })

  it('focuses the card of a system whose name has a quote, once nothing is left to add', async () => {
    // The key stays a plain slug, as the list's keys are.
    const name = 'Bob\'s "Linux"'
    await open({ entries: [entry(name, '1', [state(1)], { key: 'bob-1' })], locations: ['home'] })
    const added = all('[data-system]')[0]!
    added.querySelector('button')!.click()
    await vi.waitFor(() => expect(dialog()).not.toBeNull())
    await flushPromises()
    await click(addButton())
    await vi.waitFor(() => expect(document.activeElement).toBe(added))
  })

  it('keeps the cards under the error when a later fetch fails', async () => {
    const { queryClient } = await open({ entries: [entry('Debian', '13', off())] })
    server.use(
      http.get('*/v1/admin/catalog', () =>
        json(500, { error: { code: 'internal', message: 'No list.' } }),
      ),
    )
    await queryClient.refetchQueries({ queryKey: ['admin', 'catalog'] })
    await vi.waitFor(() => expect(text()).toContain('No list.'))
    expect(card('Debian')).not.toBeNull()
  })

  it('searches, and says when nothing matches', async () => {
    const { wrapper } = await open({
      entries: [entry('Debian', '13', off()), entry('Alpine', '3.25', off())],
    })
    const search = wrapper.find('input[aria-label="Search systems"]')
    await search.setValue('alp')
    expect(all('[data-system]').map((c) => c.dataset.system)).toEqual(['Alpine'])
    await search.setValue('windows')
    expect(document.querySelector('[data-system]')).toBeNull()
    expect(document.querySelector('[role="status"]')?.textContent?.trim()).toBe(
      'No systems match "windows".',
    )
  })
})

describe('AddSystemModal', () => {
  const alpine = () => [entry('Alpine', '3.24', off()), entry('Alpine', '3.25', off())]

  it('preselects the newest version, and a location only when there is just one', async () => {
    await open({ entries: alpine() })
    await openDialog('Alpine')
    expect(dialog()!.textContent).toContain('Add Alpine')
    expect(checked('3.25')).toBe(true)
    expect(checked('3.24')).toBe(false)
    expect(checked('home')).toBe(false)
    expect(checked('rack-2')).toBe(false)
    expect(addButton().disabled).toBe(true)
  })

  it("names a version's radio with its end of support", async () => {
    await open({ entries: [entry('Alpine', '3.25', off(), { eol: '2020-05-01' })] })
    await openDialog('Alpine')
    const radio = dialog()!.querySelector('[role="radio"]')!
    const name = document.querySelector(`label[for="${radio.id}"]`)!.textContent
    expect(name).toContain('3.25')
    expect(name).toContain('Support ended 1 May 2020')
  })

  it('preselects the only location', async () => {
    const { posts } = await open({
      entries: [entry('Alpine', '3.25', [state(1)])],
      locations: ['home'],
    })
    await openDialog('Alpine')
    expect(checked('home')).toBe(true)
    await click(addButton())
    await vi.waitFor(() => expect(posts).toEqual(['alpine-3.25@1']))
  })

  it('disables locations that have the version or cannot build it, and picks up a failed one', async () => {
    await open({
      entries: [
        entry(
          'Alpine',
          '3.25',
          [
            state(1, 'partial'),
            state(2, 'unavailable', { available: false, reason: 'no import storage' }),
            state(3, 'failed'),
            state(4, 'off', { available: false, reason: 'host is down' }),
          ],
          { eol: '2020-05-01' },
        ),
      ],
      locations: ['home', 'rack-2', 'lab', 'attic'],
    })
    await openDialog('Alpine')
    expect(dialog()!.textContent).toContain('Support ended 1 May 2020')
    expect(choice('home').control.disabled).toBe(true)
    expect(choice('home').row.textContent).toContain('Already added')
    expect(choice('rack-2').control.disabled).toBe(true)
    expect(choice('rack-2').row.textContent).toContain('Unavailable: no import storage')
    expect(choice('lab').control.disabled).toBe(false)
    expect(choice('lab').row.textContent).toContain('The last build failed')
    const described = (label: string) =>
      (choice(label).control.getAttribute('aria-describedby') ?? '')
        .split(' ')
        .map((id) => document.getElementById(id)?.textContent?.trim())
        .join(' ')
    expect(described('lab')).toContain('The last build failed')
    expect(described('home')).toBe('Already added')
    expect(choice('attic').control.disabled).toBe(true)
    expect(choice('attic').row.textContent).toContain('Unavailable: host is down')
  })

  it('adds to each location, closes and says so with a link to Installed', async () => {
    const { posts } = await open({ entries: alpine() })
    await openDialog('Alpine')
    await click(choice('3.24').control)
    await click(choice('rack-2').control)
    await click(choice('home').control)
    await click(addButton())
    await vi.waitFor(() => expect(dialog()).toBeNull())
    expect(posts).toEqual(['alpine-3.24@1', 'alpine-3.24@2'])
    await vi.waitFor(() => expect(text()).toContain('Alpine 3.24 added'))
    expect(document.querySelector('a[href="/admin/os-images"]')?.textContent).toContain(
      'View installed',
    )
  })

  it('stays open on a failure and retries only what failed', async () => {
    let taken = true
    const message = 'an image named "alpine-3.25" already exists'
    const { posts } = await open({
      entries: alpine(),
      enable: (_key, id) => (taken && id === 2 ? message : undefined),
    })
    await openDialog('Alpine')
    await click(choice('home').control)
    await click(choice('rack-2').control)
    await click(addButton())
    await vi.waitFor(() => expect(choice('rack-2').row.textContent).toContain(message))
    await vi.waitFor(() => expect(choice('home').row.textContent).toContain('Added'))
    await vi.waitFor(() => expect(document.activeElement).toBe(choice('rack-2').control))
    expect(choice('home').row.textContent).not.toContain(message)
    expect(choice('home').control.disabled).toBe(true)
    expect(checked('home')).toBe(true)
    taken = false
    await click(addButton())
    await vi.waitFor(() => expect(dialog()).toBeNull())
    expect(posts).toEqual(['alpine-3.25@1', 'alpine-3.25@2', 'alpine-3.25@2'])
  })

  it('counts a 409 as added when the version turns out to be there already', async () => {
    const entries = [entry('Alpine', '3.25', [state(1)])]
    await open({
      entries,
      locations: ['home'],
      enable: () => {
        // Someone else started the build in the meantime.
        entries[0]!.locations = [state(1, 'building')]
        return 'already building'
      },
    })
    await openDialog('Alpine')
    await click(addButton())
    await vi.waitFor(() => expect(dialog()).toBeNull())
    expect(text()).not.toContain('already building')
  })

  it('forgets choices and errors once closed', async () => {
    await open({ entries: alpine(), enable: () => 'No space left.' })
    await openDialog('Alpine')
    await click(choice('3.24').control)
    await click(choice('home').control)
    await click(addButton())
    await vi.waitFor(() => expect(dialog()!.textContent).toContain('No space left.'))
    await closeDialog()
    await openDialog('Alpine')
    expect(checked('3.25')).toBe(true)
    expect(checked('home')).toBe(false)
    expect(dialog()!.textContent).not.toContain('No space left.')
  })

  it('keeps going when closed while it works, and reports a failure in a toast', async () => {
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    const { posts } = await open({
      entries: alpine(),
      enable: async (_key, id) => {
        await gate
        return id === 2 ? 'No space left.' : undefined
      },
    })
    await openDialog('Alpine')
    await click(choice('home').control)
    await click(choice('rack-2').control)
    await click(addButton())
    await closeDialog()
    await openDialog('Alpine')
    release()
    await vi.waitFor(() => expect(posts).toHaveLength(2))
    await vi.waitFor(() => expect(text()).toContain("Couldn't add Alpine 3.25 in rack-2"))
    expect(text()).toContain('No space left.')
    await flushPromises()
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).not.toContain('No space left.')
    expect(checked('home')).toBe(false)
    expect(checked('rack-2')).toBe(false)
    expect(choice('rack-2').control.disabled).toBe(false)
  })
})
