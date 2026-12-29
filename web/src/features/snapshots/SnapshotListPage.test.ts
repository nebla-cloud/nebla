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

import { afterEach, describe, expect, it } from 'vitest'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { makeServer } from '@/features/servers/fixtures'
import { mountApp, testRouter } from '@/test/mount'
import SnapshotListPage from './SnapshotListPage.vue'
import { makeLocation, makeSnapshot } from './fixtures'
import { resetUploads, seedUpload } from './uploads'
import { button, fill, runningAction, serveLists, settle } from './testkit'

let unmount: () => void
afterEach(() => {
  unmount()
  resetUploads()
  document.body.innerHTML = ''
})

async function mountPage() {
  const router = testRouter([
    { path: '/p/:projectId/snapshots', name: 'snapshots', component: SnapshotListPage },
    { path: '/p/:projectId/snapshots/:snapshotId', name: 'snapshot', component: SnapshotListPage },
    { path: '/p/:projectId/servers/:serverId', name: 'server', component: SnapshotListPage },
    { path: '/p/:projectId/servers/new', name: 'server-new', component: SnapshotListPage },
  ])
  await router.push('/p/7/snapshots')
  const m = mountApp(SnapshotListPage, { router })
  unmount = () => m.wrapper.unmount()
  await settle()
  return m
}

describe('SnapshotListPage', () => {
  it('filters by source and shows the imported file in place of a deleted server', async () => {
    serveLists({ locations: [makeLocation()] })
    const sources: (string | null)[] = []
    server.use(
      http.get('*/v1/snapshots', ({ request }) => {
        const source = new URL(request.url).searchParams.get('source')
        sources.push(source)
        const snapshots =
          source === 'import'
            ? [
                makeSnapshot({
                  source: 'import',
                  server: null,
                  server_name: '',
                  image: null,
                  import: { file: 'disk.img', format: 'raw', checksum: '' },
                }),
              ]
            : []
        return json(200, { snapshots, meta: { pagination: { total_entries: snapshots.length } } })
      }),
    )
    const { wrapper } = await mountPage()
    button('Imported').click()
    await settle()
    expect(sources).toContain('import')
    expect(wrapper.get('li').text()).toContain('Imported')
    expect(wrapper.get('li').text()).toContain('disk.img')
    expect(wrapper.get('li').text()).not.toContain('(deleted)')
    button('Server').click()
    await settle()
    expect(sources.at(-1)).toBe('server')
    button('All').click()
    await settle()
    expect(sources.at(-1)).toBeNull()
  })

  it('opens the dialog and tracks the import download', async () => {
    serveLists({ locations: [makeLocation({ image_import: { available: true, reason: '' } })] })
    const action = runningAction('import_snapshot')
    server.use(
      http.post('*/v1/snapshots', () =>
        json(201, { snapshot: makeSnapshot({ status: 'creating', source: 'import' }), action }),
      ),
      http.get('*/v1/actions/50', () => json(200, { ...action, progress: 34 })),
    )
    await mountPage()
    button('Import image').click()
    await settle()
    await fill('input[name=url]', 'https://example.org/cloud.img')
    document.querySelector<HTMLButtonElement>('[role=dialog] button[type=submit]')!.click()
    await settle()
    expect(document.body.textContent).toContain('Downloading 34%')
    expect(document.querySelector('[role=progressbar]')).toBeTruthy()
  })

  it('shows an empty state', async () => {
    serveLists({ locations: [makeLocation()], snapshots: [] })
    await mountPage()
    expect(document.body.textContent).toContain('No snapshots yet')
  })

  it('explains when no location offers snapshots', async () => {
    serveLists({ locations: [makeLocation({ snapshots_available: false })], snapshots: [] })
    await mountPage()
    expect(document.body.textContent).toContain("Snapshots aren't available here yet")
  })

  it('lists rows with size, source server, location and status', async () => {
    serveLists({
      locations: [makeLocation()],
      servers: [makeServer({ id: 5, name: 'web1' })],
      snapshots: [
        makeSnapshot({ id: 1, name: 'live', size: 20, server: 5 }),
        makeSnapshot({ id: 2, name: 'orphan', size: 40, server: null, server_name: 'old1' }),
      ],
    })
    const { wrapper } = await mountPage()
    const rows = wrapper.findAll('li')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.text()).toContain('live')
    expect(rows[0]!.text()).toContain('20 GB')
    expect(rows[0]!.text()).toContain('web1')
    expect(rows[0]!.text()).toContain('home')
    expect(rows[0]!.find('[role="img"]').attributes('aria-label')).toBe('Available')
    expect(rows[0]!.find('a').attributes('href')).toBe('/p/7/snapshots/1')
    expect(rows[1]!.text()).toContain('old1 (deleted)')
  })

  it('offers restore only while the source server exists', async () => {
    serveLists({
      locations: [makeLocation()],
      servers: [makeServer({ id: 5, name: 'web1' })],
      snapshots: [
        makeSnapshot({ id: 1, name: 'live', server: 5 }),
        makeSnapshot({ id: 2, name: 'orphan', server: null }),
      ],
    })
    const { wrapper } = await mountPage()
    const rows = wrapper.findAll('li')
    expect(rows[0]!.find('button[aria-label="Restore live"]').exists()).toBe(true)
    expect(rows[1]!.find('button[aria-label="Restore orphan"]').exists()).toBe(false)
  })

  it('marks protected rows with a lock', async () => {
    serveLists({
      locations: [makeLocation()],
      snapshots: [
        makeSnapshot({ id: 1, name: 'safe', protection: { delete: true } }),
        makeSnapshot({ id: 2, name: 'open' }),
      ],
    })
    const { wrapper } = await mountPage()
    const rows = wrapper.findAll('li')
    expect(rows[0]!.find('[aria-label="Protected"]').exists()).toBe(true)
    expect(rows[1]!.find('[aria-label="Protected"]').exists()).toBe(false)
  })

  it('keeps Restore enabled for a rebuild-protected server', async () => {
    serveLists({
      locations: [makeLocation()],
      servers: [makeServer({ id: 5, name: 'web1', protection: { delete: false, rebuild: true } })],
      snapshots: [makeSnapshot({ id: 1, name: 'live', server: 5 })],
    })
    await mountPage()
    const restore = document.body.querySelector(
      'button[aria-label="Restore live"]',
    ) as HTMLButtonElement
    expect(restore.disabled).toBe(false)
  })

  it('disables Delete in the compact menu with a hint while protected', async () => {
    serveLists({
      locations: [makeLocation()],
      snapshots: [makeSnapshot({ id: 1, name: 'safe', protection: { delete: true } })],
    })
    await mountPage()
    ;(
      document.body.querySelector('button[aria-label="More actions for safe"]') as HTMLElement
    ).dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await settle()
    const item = Array.from(document.body.querySelectorAll('[role="menuitem"]')).find((i) =>
      i.textContent?.includes('Delete'),
    ) as HTMLElement
    expect(item.getAttribute('aria-disabled') ?? item.getAttribute('data-disabled')).not.toBeNull()
    expect(item.textContent).toContain('Turn off delete protection first.')
  })

  it('labels a row Uploading N% while this tab sends its file', async () => {
    serveLists({
      locations: [makeLocation()],
      snapshots: [makeSnapshot({ id: 9, status: 'creating', source: 'import', server: null })],
    })
    seedUpload({
      id: 9,
      fileName: 'a.raw',
      sent: 34,
      size: 100,
      bytesPerSec: 1,
      state: 'uploading',
    })
    await mountPage()
    expect(document.body.textContent).toContain('Uploading 34%')
  })

  const dialogRestore = () =>
    (
      Array.from(document.body.querySelectorAll('[role="dialog"] button')).find(
        (b) => b.textContent?.trim() === 'Restore',
      ) as HTMLButtonElement
    ).click()
  const passwordField = () =>
    document.body.querySelector<HTMLInputElement>('input[aria-label="Root password"]')

  async function restoreWithPassword(answer = Promise.resolve()) {
    const live = makeSnapshot({ id: 1, name: 'live', server: 5 })
    serveLists({ locations: [makeLocation()], servers: [makeServer({ id: 5, name: 'web1' })] })
    const list = { status: 200, snapshots: [live] }
    server.use(
      http.get('*/v1/snapshots', () =>
        list.status === 200
          ? json(200, {
              snapshots: list.snapshots,
              meta: { pagination: { total_entries: list.snapshots.length } },
            })
          : json(list.status, { error: { code: 'internal', message: 'Broken.' } }),
      ),
      http.post('*/v1/servers/5/actions/rebuild', async () => {
        await answer
        return json(201, {
          action: runningAction('rebuild_server'),
          root_password: 'Abcd-Efgh-Jklm',
          root_password_emailed: false,
        })
      }),
    )
    const m = await mountPage()
    ;(document.body.querySelector('button[aria-label="Restore live"]') as HTMLElement).click()
    await settle()
    dialogRestore()
    await settle()
    return { ...m, list }
  }

  it('goes to the restored server only once its new password is saved', async () => {
    const { router } = await restoreWithPassword()
    expect(router.currentRoute.value.name).toBe('snapshots')
    button('Done').click()
    await settle()
    expect(router.currentRoute.value.name).toBe('server')
    expect(passwordField()).toBeNull()
  })

  it.each([
    ['the list fails to refetch', { status: 500, snapshots: [] }],
    ['the snapshot vanishes', { status: 200, snapshots: [] }],
  ])('keeps the password on screen when %s', async (_, after) => {
    const { router, list, queryClient } = await restoreWithPassword()
    Object.assign(list, after)
    await queryClient.invalidateQueries({ queryKey: ['snapshots'] })
    await settle()
    expect(document.body.querySelector('button[aria-label="Restore live"]')).toBeNull()
    expect(passwordField()?.value).toBe('Abcd-Efgh-Jklm')
    button('Done').click()
    await settle()
    expect(router.currentRoute.value.name).toBe('server')
  })

  it('keeps the password when the row goes before the restore answers', async () => {
    let answer = () => {}
    const { list, queryClient } = await restoreWithPassword(new Promise((r) => (answer = r)))
    list.snapshots = []
    await queryClient.invalidateQueries({ queryKey: ['snapshots'] })
    await settle()
    answer()
    await settle()
    expect(passwordField()?.value).toBe('Abcd-Efgh-Jklm')
  })
})
