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
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { resetSession, setMe, useSession } from '@/lib/session'
import TwoFactorSetupPage from './TwoFactorSetupPage.vue'

const user = {
  id: 1,
  email: 'kai@example.com',
  name: 'Kai',
  is_admin: false,
  totp_enabled: false,
  two_factor_setup_required: true,
}
const Stub = { render: () => null }
let wrapper: VueWrapper | null = null

async function mountPage(next?: string) {
  setMe({ ...user })
  const router = testRouter([
    { path: '/', name: 'root', component: Stub },
    { path: '/login', name: 'login', component: Stub },
    { path: '/two-factor', name: 'two-factor-setup', component: TwoFactorSetupPage },
    { path: '/p/1/servers', component: Stub },
  ])
  await router.push({ path: '/two-factor', query: next ? { next } : {} })
  const m = mountApp(TwoFactorSetupPage, { router })
  wrapper = m.wrapper
  return { w: m.wrapper, router }
}

const enrollOk = http.post('*/v1/auth/totp/enroll', () =>
  json(200, {
    secret: 'JBSWY3DPEHPK3PXP',
    otpauth_url: 'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP',
  }),
)

async function finish(w: VueWrapper) {
  await w.find('input[name="password"]').setValue('hunter2hunter2')
  await w.find('form').trigger('submit')
  await vi.waitFor(() => expect(w.find('input[name="code"]').exists()).toBe(true))
  await w.find('input[name="code"]').setValue('123456')
  await w.find('form').trigger('submit')
}

beforeEach(() => resetSession())
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

describe('TwoFactorSetupPage', () => {
  it('sets up an app, then continues to where the person was going', async () => {
    server.use(
      enrollOk,
      http.post('*/v1/auth/totp/verify', () => new Response(null, { status: 204 })),
    )
    const { w, router } = await mountPage('/p/1/servers')
    await finish(w)
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/p/1/servers'))
    const me = useSession().me.value
    expect(me?.totp_enabled).toBe(true)
    expect(me?.two_factor_setup_required).toBeUndefined()
  })

  it('ignores a next that leaves the panel', async () => {
    server.use(
      enrollOk,
      http.post('*/v1/auth/totp/verify', () => new Response(null, { status: 204 })),
    )
    const { w, router } = await mountPage('//evil.example')
    await finish(w)
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/'))
  })

  it('a wrong code shows the error and stays', async () => {
    server.use(
      enrollOk,
      http.post('*/v1/auth/totp/verify', () =>
        json(401, { error: { code: 'invalid_code', message: 'invalid verification code' } }),
      ),
    )
    const { w, router } = await mountPage()
    await finish(w)
    await vi.waitFor(() => expect(w.text()).toContain('invalid verification code'))
    expect(router.currentRoute.value.path).toBe('/two-factor')
  })

  it('logs out to the login page, keeping next', async () => {
    server.use(http.post('*/v1/auth/logout', () => new Response(null, { status: 204 })))
    const { w, router } = await mountPage('/p/1/servers')
    await w
      .findAll('button')
      .find((b) => b.text() === 'Log out')!
      .trigger('click')
    await flushPromises()
    await vi.waitFor(() =>
      expect(router.currentRoute.value.fullPath).toBe('/login?next=/p/1/servers'),
    )
    expect(useSession().me.value).toBeNull()
  })
})
