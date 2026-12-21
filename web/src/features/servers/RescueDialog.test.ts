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
import { mountApp, testRouter } from '@/test/mount'
import { button, settle } from '../volumes/testkit'
import { makeServer } from './fixtures'
import RescueDialog from './RescueDialog.vue'
let unmount: () => void
afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})
describe('RescueDialog', () => {
  it('sends selected keys and forgets the console password on dismissal', async () => {
    let body
    server.use(
      http.get('*/v1/ssh_keys', () => json(200, { ssh_keys: [{ id: 7, name: 'Laptop' }] })),
      http.post('*/v1/servers/1/actions/enter_rescue', async ({ request }) => {
        body = await request.json()
        return json(201, { action: { id: 2 }, rescue_password: 'Only-once' })
      }),
    )
    const router = testRouter([{ path: '/p/:projectId', component: RescueDialog }])
    await router.push('/p/7')
    const { wrapper } = mountApp(RescueDialog, { router, props: { server: makeServer({ id: 1 }) } })
    unmount = () => wrapper.unmount()
    await wrapper.get('button').trigger('click')
    await settle()
    document.querySelector<HTMLInputElement>('fieldset input')!.click()
    const confirm = Array.from(document.body.querySelectorAll('button'))
      .filter((b) => b.textContent?.trim() === 'Enter rescue mode')
      .at(-1)!
    confirm.click()
    await settle()
    expect(body).toEqual({ ssh_keys: [7], force_stop: false })
    const password = () =>
      document.querySelector<HTMLInputElement>('input[aria-label="Root password"]')
    expect(password()?.value).toBe('Only-once')
    button('I’ve saved the password').click()
    await settle()
    expect(password()).toBeNull()
  })
})
