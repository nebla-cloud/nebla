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
import { mountApp } from '@/test/mount'
import { settle } from './testkit'
import UploadsTray from './UploadsTray.vue'
import { resetUploads, seedUpload } from './uploads'

afterEach(() => {
  resetUploads()
  document.body.innerHTML = ''
})

describe('UploadsTray', () => {
  it('shows nothing without uploads', async () => {
    const { wrapper } = mountApp(UploadsTray)
    await settle()
    expect(document.body.textContent).not.toContain('Uploading')
    wrapper.unmount()
  })

  it('shows name, percent, speed, time left and a Cancel button', async () => {
    seedUpload({
      id: 9,
      fileName: 'ubuntu.qcow2',
      sent: 250 * 2 ** 20,
      size: 1000 * 2 ** 20,
      bytesPerSec: 10 * 2 ** 20,
      state: 'uploading',
    })
    const { wrapper } = mountApp(UploadsTray)
    await settle()
    const text = document.body.textContent ?? ''
    expect(text).toContain('ubuntu.qcow2')
    expect(text).toContain('25%')
    expect(text).toContain('10 MB/s')
    expect(text).toContain('1 min 15 s left')
    expect(
      Array.from(document.body.querySelectorAll('button')).map((b) => b.textContent?.trim()),
    ).toContain('Cancel')
    wrapper.unmount()
  })

  it('says a finished upload is being processed and a failed one why', async () => {
    seedUpload({ id: 1, fileName: 'a.raw', sent: 5, size: 5, bytesPerSec: 0, state: 'processing' })
    seedUpload({
      id: 2,
      fileName: 'b.raw',
      sent: 1,
      size: 5,
      bytesPerSec: 0,
      state: 'failed',
      error: 'Image is not valid.',
    })
    const { wrapper } = mountApp(UploadsTray)
    await settle()
    const text = document.body.textContent ?? ''
    expect(text).toContain('Processing')
    expect(text).toContain('Image is not valid.')
    wrapper.unmount()
  })
})
