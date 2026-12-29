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
import { button, settle } from '../volumes/testkit'
import RootPasswordDialog from './RootPasswordDialog.vue'

let unmount: () => void
afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

async function mountDialog() {
  const m = mountApp(RootPasswordDialog, { props: { open: true, password: 'Abcd-Efgh-Jklm' } })
  unmount = () => m.wrapper.unmount()
  await settle()
  return m.wrapper.findComponent(RootPasswordDialog)
}

const field = () =>
  document.body.querySelector<HTMLInputElement>('input[aria-label="Root password"]')

describe('RootPasswordDialog', () => {
  it('shows the password once, with a warning', async () => {
    await mountDialog()
    expect(field()!.value).toBe('Abcd-Efgh-Jklm')
    expect(document.body.textContent).toContain('This is shown only once. Save it now.')
  })

  it("can't be closed with Escape or an outside click", async () => {
    const dialog = await mountDialog()
    document.body
      .querySelector('[role="dialog"]')!
      .dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }),
      )
    await settle()
    expect(field()).not.toBeNull()
    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, cancelable: true }))
    document.body.click()
    await settle()
    expect(field()).not.toBeNull()
    expect(dialog.emitted('done')).toBeUndefined()
    expect(document.body.querySelector('button[aria-label="Close"]')).toBeNull()
  })

  it('drops the password from the page after Done', async () => {
    const dialog = await mountDialog()
    button('Done').click()
    await settle()
    expect(dialog.emitted('done')).toHaveLength(1)
    expect(field()).toBeNull()
    expect(document.body.innerHTML).not.toContain('Abcd-Efgh-Jklm')
  })
})
