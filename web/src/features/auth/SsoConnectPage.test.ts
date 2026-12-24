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

import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetSession, useSession } from '@/lib/session'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import SsoConnectPage from './SsoConnectPage.vue'

const user = { id: 1, email: 'ada@example.com', name: 'Ada', is_admin: false, totp_enabled: false }
const pending = { email: user.email, has_password: true, has_passkeys: false, next: '/p/1/servers' }
const fail = (status: number, code: string) =>
  json(status, { error: { code, message: `message for ${code}` } })
let wrapper: VueWrapper

async function open(over: object = {}) {
  useSession().manifest.value = {
    branding: { product_name: 'Nebla', logo_url: '', primary_color: '' },
    sso: { name: 'Authentik', only: false },
  } as never
  server.use(http.get('*/v1/auth/sso/connect', () => json(200, { ...pending, ...over })))
  const router = testRouter()
  await router.push('/sso/connect')
  wrapper = mountApp(SsoConnectPage, { router }).wrapper
  await vi.waitFor(() => expect(wrapper.text()).toContain('ada@example.com'))
  return router
}

beforeEach(() => resetSession())
afterEach(() => wrapper?.unmount())

describe('SsoConnectPage', () => {
  it('asks for the password, then the code, and continues', async () => {
    const sent: unknown[] = []
    server.use(
      http.post('*/v1/auth/sso/connect', async ({ request }) => {
        const body = (await request.json()) as { totp_code?: string }
        sent.push(body)
        return body.totp_code
          ? json(200, { ...user, sso_connected: true })
          : fail(401, 'totp_required')
      }),
    )
    const router = await open()
    await wrapper.find('input[name="password"]').setValue('hunter2hunter2')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(wrapper.find('input[name="totp_code"]').exists()).toBe(true))
    await wrapper.find('input[name="totp_code"]').setValue('123456')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/p/1/servers'))
    expect(sent).toEqual([
      { password: 'hunter2hunter2' },
      { password: 'hunter2hunter2', totp_code: '123456' },
    ])
    expect(useSession().me.value?.sso_connected).toBe(true)
  })

  it('says when the password is wrong', async () => {
    server.use(http.post('*/v1/auth/sso/connect', () => fail(401, 'invalid_credentials')))
    const router = await open()
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Wrong password.'))
    expect(router.currentRoute.value.path).toBe('/sso/connect')
  })

  it('explains an account with nothing to confirm with', async () => {
    await open({ has_password: false })
    expect(wrapper.find('form').exists()).toBe(false)
    expect(wrapper.text()).toContain('no password or passkey')
  })

  it('offers a new start when the confirmation expired', async () => {
    server.use(http.get('*/v1/auth/sso/connect', () => fail(422, 'sso_expired')))
    wrapper = mountApp(SsoConnectPage).wrapper
    await flushPromises()
    await vi.waitFor(() => expect(wrapper.text()).toContain('message for sso_expired'))
    expect(wrapper.text()).toContain('Start again')
  })
})
