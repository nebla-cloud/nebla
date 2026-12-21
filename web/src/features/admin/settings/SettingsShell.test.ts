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
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { http } from 'msw'
import { RouterView } from 'vue-router'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { isActive, navItems } from '@/router/nav'
import routes from './routes'

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
})

async function open(path: string) {
  server.use(
    http.get('*/v1/admin/settings', () =>
      json(200, { self_signup: true, image_imports: 'public' }),
    ),
  )
  const router = testRouter([{ path: '/admin', meta: { side: 'admin' }, children: routes }])
  const m = mountApp(RouterView, { router })
  wrapper = m.wrapper
  await router.push(path)
  await flushPromises()
  return { router, wrapper: m.wrapper }
}

describe('SettingsShell', () => {
  it('sends /admin/settings to General', async () => {
    const { router } = await open('/admin/settings')
    expect(router.currentRoute.value.fullPath).toBe('/admin/settings/general')
    expect(router.currentRoute.value.name).toBe('admin-settings-general')
  })

  it('has a one-line explainer', async () => {
    const { wrapper } = await open('/admin/settings/general')
    expect(wrapper.text()).toContain('Panel-wide options that apply to everyone.')
  })

  it('shows three tabs and marks the current one', async () => {
    const { wrapper } = await open('/admin/settings/sign-in')
    const links = wrapper.findAll('nav[aria-label="Settings sections"] a')
    expect(links.map((a) => a.text())).toEqual(['General', 'Sign-in', 'Email'])
    expect(links.map((a) => a.attributes('aria-current'))).toEqual([undefined, 'page', undefined])
  })

  it('keeps the Settings nav item active on every tab', async () => {
    const { router } = await open('/admin/settings/general')
    const items = navItems(router, 'admin').filter((i) => i.label === 'Settings')
    expect(items).toHaveLength(1)
    expect(items[0]!.name).toBe('admin-settings')
    for (const p of ['general', 'sign-in', 'email']) {
      await router.push(`/admin/settings/${p}`)
      expect(isActive(router, router.currentRoute.value, items[0]!)).toBe(true)
    }
  })
})
