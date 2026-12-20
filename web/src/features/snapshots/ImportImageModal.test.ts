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
import { http } from 'msw'
import { resetSession, setMe } from '@/lib/session'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import ImportImageModal from './ImportImageModal.vue'
import { makeLocation, makeSnapshot } from './fixtures'
import { button, fill, runningAction, settle } from './testkit'
import { resetUploads } from './uploads'

const available = makeLocation({ id: 4, image_import: { available: true, reason: '' } })
const url = 'https://images.example.org/a/Base%20OS_13.qcow2?token=abc'
const disabled = 'Your admin has turned off image imports.'
let unmount: () => void
afterEach(() => {
  unmount?.()
  resetUploads()
  resetSession()
  document.body.innerHTML = ''
})

async function mountModal(locations = [available]) {
  const router = testRouter([
    { path: '/admin/settings', name: 'admin-settings', component: ImportImageModal },
  ])
  const posts: unknown[] = []
  const onStarted = vi.fn()
  const snapshot = makeSnapshot({ status: 'creating', source: 'import', server: null })
  const action = runningAction('import_snapshot')
  server.use(
    http.post('*/v1/snapshots', async ({ request }) => {
      posts.push(await request.json())
      return json(201, { snapshot, action })
    }),
  )
  const { wrapper } = mountApp(ImportImageModal, {
    router,
    props: { open: true, locations, onStarted },
  })
  unmount = () => wrapper.unmount()
  await settle()
  return { posts, onStarted, snapshot, action }
}

describe('ImportImageModal', () => {
  it('sends only import fields and reports the new snapshot and action', async () => {
    const { posts, onStarted, snapshot, action } = await mountModal([
      available,
      makeLocation({
        id: 7,
        name: 'east',
        image_import: { available: true, reason: '' },
      }),
    ])
    expect(document.body.textContent).toContain(
      'The image needs cloud-init for SSH keys, networking and user data.',
    )
    const checksum = 'sha512:' + 'a'.repeat(128)
    await fill('input[name=url]', url)
    await fill('select[name=location]', '7')
    await fill('input[name=name]', 'base')
    await fill('select[name=format]', 'raw')
    await fill('input[name=checksum]', checksum)
    await fill('select[name=os_flavor]', 'debian')
    await fill('input[name=os_version]', '13')
    button('Add label').click()
    await settle()
    await fill('input[name=key-0]', 'env')
    await fill('input[name=value-0]', 'test')
    document.querySelector<HTMLButtonElement>('button[role=checkbox]')!.click()
    button('Import image').click()
    await settle()
    expect(posts).toEqual([
      {
        url,
        location: '7',
        name: 'base',
        format: 'raw',
        checksum,
        os_flavor: 'debian',
        os_version: '13',
        labels: { env: 'test' },
        protection: { delete: true },
      },
    ])
    expect(onStarted).toHaveBeenCalledWith(snapshot, action)
  })

  it('previews the URL default and leaves Auto and blank optional fields to the API', async () => {
    const { posts } = await mountModal()
    await fill('input[name=url]', url)
    expect(document.querySelector<HTMLInputElement>('input[name=name]')!.placeholder).toMatch(
      /^base-os-13-\d{8}-\d{4}$/,
    )
    button('Import image').click()
    await settle()
    expect(posts).toEqual([{ url, location: '4' }])
  })

  it('sends a custom OS flavor for Other', async () => {
    const { posts } = await mountModal()
    await fill('input[name=url]', url)
    await fill('select[name=os_flavor]', 'other')
    await fill('input[name=os_flavor_other]', 'alpine')
    button('Import image').click()
    await settle()
    expect(posts).toEqual([{ url, location: '4', os_flavor: 'alpine' }])
  })

  it('lower-cases and trims a custom OS flavor', async () => {
    const { posts } = await mountModal()
    await fill('input[name=url]', url)
    await fill('select[name=os_flavor]', 'other')
    await fill('input[name=os_flavor_other]', '  Alpine-Linux ')
    button('Import image').click()
    await settle()
    expect(posts).toEqual([{ url, location: '4', os_flavor: 'alpine-linux' }])
  })

  it('rejects an unsupported checksum before submitting', async () => {
    const { posts } = await mountModal()
    await fill('input[name=url]', url)
    await fill('input[name=checksum]', 'md5:abcd')
    button('Import image').click()
    await settle()
    expect(document.body.textContent).toContain('Use sha256:<hex> or sha512:<hex>.')
    expect(document.activeElement).toBe(document.querySelector('input[name=checksum]'))
    expect(posts).toEqual([])
  })

  it('disables locations without import storage and shows why', async () => {
    const reason = 'This location has no import storage.'
    await mountModal([makeLocation({ image_import: { available: false, reason } }), available])
    const option = document.querySelector<HTMLOptionElement>(
      'select[name=location] option[value="1"]',
    )!
    expect(option.disabled).toBe(true)
    expect(option.textContent).toContain(reason)
    expect(document.querySelector<HTMLSelectElement>('select[name=location]')!.value).toBe('4')
  })

  it('switches to the off panel if imports are disabled during submission', async () => {
    await mountModal()
    server.use(
      http.post('*/v1/snapshots', () =>
        json(403, {
          error: { code: 'import_disabled', message: disabled },
        }),
      ),
    )
    await fill('input[name=url]', url)
    button('Import image').click()
    await settle()
    expect(document.body.textContent).toContain(disabled)
    expect(document.querySelector('input[name=url]')).toBeNull()
  })

  it.each([true, false])('shows Settings only to admins when off (admin=%s)', async (is_admin) => {
    setMe({ id: 1, name: 'Me', email: 'me@example.com', is_admin, totp_enabled: false })
    await mountModal([makeLocation({ image_import: { available: false, reason: disabled } })])
    expect(document.body.textContent).toContain(disabled)
    expect(document.querySelector('input[name=url]')).toBeNull()
    const link = document.querySelector('a[href="/admin/settings"]')
    if (is_admin) expect(link?.textContent).toContain('Change in Settings')
    else expect(link).toBeNull()
  })

  describe('upload a file', () => {
    async function pick(name: string, size = 6) {
      const input = document.querySelector<HTMLInputElement>('input[type=file]')!
      const file = new File([new Uint8Array(size)], name)
      Object.defineProperty(input, 'files', { value: [file], configurable: true })
      input.dispatchEvent(new Event('change'))
      await settle()
      return file
    }
    function serveUpload(posts: unknown[]) {
      server.use(
        http.post('*/v1/snapshots', async ({ request }) => {
          posts.push(await request.json())
          return json(201, {
            snapshot: makeSnapshot({ id: 9, status: 'creating', source: 'import', server: null }),
            action: runningAction('import_snapshot'),
            upload: { offset: 0, size: 6, chunk_max: 64 },
          })
        }),
        http.put('*/v1/snapshots/9/upload', () =>
          json(200, { offset: 6, size: 6, state: 'processing' }),
        ),
      )
    }

    it('swaps the URL field for a file picker', async () => {
      await mountModal()
      expect(document.querySelector('input[name=url]')).not.toBeNull()
      expect(document.querySelector('input[type=file]')).toBeNull()
      button('Upload a file').click()
      await settle()
      expect(document.querySelector('input[name=url]')).toBeNull()
      expect(document.querySelector('input[type=file]')).not.toBeNull()
      expect(document.body.textContent).toContain(
        'The image needs cloud-init for SSH keys, networking and user data.',
      )
      button('From a URL').click()
      await settle()
      expect(document.querySelector('input[name=url]')).not.toBeNull()
    })

    it('takes the name placeholder and format from the file name', async () => {
      await mountModal()
      button('Upload a file').click()
      await settle()
      await pick('ubuntu-24.04.qcow2')
      expect(document.querySelector<HTMLInputElement>('input[name=name]')!.placeholder).toMatch(
        /^ubuntu-24-04-\d{8}-\d{4}$/,
      )
      expect(document.querySelector('select[name=format] option[value=""]')!.textContent).toBe(
        'Auto (qcow2)',
      )
    })

    it('needs a format when the file name does not give one', async () => {
      const { posts } = await mountModal()
      serveUpload(posts)
      button('Upload a file').click()
      await settle()
      await pick('disk.bin')
      button('Import image').click()
      await settle()
      expect(document.body.textContent).toContain('Choose a format')
      expect(posts).toEqual([])
      await fill('select[name=format]', 'raw')
      button('Import image').click()
      await settle()
      expect(posts).toEqual([
        { upload: { file_name: 'disk.bin', size: 6 }, location: '4', format: 'raw' },
      ])
    })

    it('posts the file name and size, then closes', async () => {
      const { posts, onStarted } = await mountModal()
      serveUpload(posts)
      button('Upload a file').click()
      await settle()
      await pick('ubuntu-24.04.qcow2')
      button('Import image').click()
      await settle()
      expect(posts).toEqual([
        { upload: { file_name: 'ubuntu-24.04.qcow2', size: 6 }, location: '4' },
      ])
      expect(onStarted).not.toHaveBeenCalled()
      expect(document.querySelector('input[type=file]')).toBeNull()
    })
  })
})
