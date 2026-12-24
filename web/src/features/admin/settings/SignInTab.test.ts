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
import { http } from 'msw'
import type { VueWrapper } from '@vue/test-utils'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { mountApp as mountRaw } from '@/test/mount'
import { resetSession, setMe } from '@/lib/session'
import SignInTab from './SignInTab.vue'

let puts: unknown[] = []
let saved: Record<string, unknown> = {}
let me: Record<string, unknown> = {}
let manifestCalls = 0
let wrappers: VueWrapper[] = []

function mountApp(c: typeof SignInTab) {
  const m = mountRaw(c)
  wrappers.push(m.wrapper)
  return m
}

function serve(selfSignup: boolean, putStatus = 200, manifestStatus = 200) {
  server.use(
    http.get('*/v1/admin/settings', () => json(200, { ...saved, self_signup: selfSignup })),
    http.put('*/v1/admin/settings', async ({ request }) => {
      const body = await request.json()
      puts.push(body)
      return putStatus === 200
        ? json(200, { ...saved, ...(body as object) })
        : json(500, { error: { code: 'internal', message: 'Could not save the setting.' } })
    }),
    http.get('*/v1/ui/manifest', () => {
      manifestCalls++
      if (manifestStatus !== 200) {
        return json(manifestStatus, { error: { code: 'internal', message: 'Down.' } })
      }
      return json(200, {
        setup_required: false,
        signup_enabled: true,
        branding: { product_name: 'Nebla', logo_url: '', primary_color: '' },
        admin_sections: [],
      })
    }),
    http.get('*/v1/me', () => json(200, me)),
  )
}

async function ready(w: VueWrapper) {
  await vi.waitFor(() => expect(w.find('button[role="switch"]').exists()).toBe(true))
}

const toggle = (w: VueWrapper) => w.find('button[role="switch"]')

afterEach(() => {
  wrappers.forEach((w) => w.unmount())
  wrappers = []
  useToast().clear()
  document.body.innerHTML = ''
})

beforeEach(() => {
  puts = []
  saved = { image_imports: 'public', require_two_factor: 'off', signup_domains: ['example.com'] }
  me = { id: 1, name: 'Ada', email: 'ada@example.com', is_admin: true, totp_enabled: false }
  manifestCalls = 0
  resetSession()
})

describe('SignInTab', () => {
  it('the switch reflects self_signup', async () => {
    serve(true)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    expect(wrapper.text()).toContain('Let anyone create an account')
    expect(toggle(wrapper).attributes('aria-checked')).toBe('true')
  })

  it('a saved setting toasts success even if the manifest reload fails', async () => {
    serve(false, 200, 500)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    await toggle(wrapper).trigger('click')
    await vi.waitFor(() => expect(document.body.textContent).toContain('Sign-ups are on'))
    await vi.waitFor(() => expect(manifestCalls).toBe(1))
    expect(document.body.textContent).not.toContain('Down.')
  })

  it('toggling saves, shows a toast and reloads the manifest', async () => {
    serve(false)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    expect(toggle(wrapper).attributes('aria-checked')).toBe('false')
    await toggle(wrapper).trigger('click')
    await vi.waitFor(() => expect(document.body.textContent).toContain('Sign-ups are on'))
    expect(puts).toEqual([{ self_signup: true }])
    await vi.waitFor(() => expect(manifestCalls).toBe(1))
    expect(toggle(wrapper).attributes('aria-checked')).toBe('true')
  })

  it('a failed save reverts the switch and shows the error', async () => {
    serve(false, 500)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    await toggle(wrapper).trigger('click')
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain('Could not save the setting.'),
    )
    expect(manifestCalls).toBe(0)
    expect(toggle(wrapper).attributes('aria-checked')).toBe('false')
  })

  const save = (w: VueWrapper, label: string) =>
    w.findAll('button').find((b) => b.text() === label)!

  it('adds a domain, saves it and warns while email is off', async () => {
    serve(false)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    expect(wrapper.text()).toContain('example.com')
    expect(wrapper.text()).toContain("addresses aren't verified")
    expect(save(wrapper, 'Save domains').attributes('disabled')).toBeDefined()
    const input = wrapper.find('input[placeholder="example.com"]')
    await input.setValue('example.org')
    await input.trigger('keydown', { key: 'Enter' })
    await save(wrapper, 'Save domains').trigger('submit')
    await vi.waitFor(() =>
      expect(puts).toEqual([
        { self_signup: false, signup_domains: ['example.com', 'example.org'] },
      ]),
    )
  })

  it('a refused domain shows its message by the field', async () => {
    serve(false, 500)
    const { wrapper } = mountApp(SignInTab)
    await ready(wrapper)
    const input = wrapper.find('input[placeholder="example.com"]')
    await input.setValue('nope')
    await input.trigger('keydown', { key: 'Enter' })
    await save(wrapper, 'Save domains').trigger('submit')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Could not save the setting.'))
    expect(wrapper.text()).toContain('nope')
  })

  it('warns before the rule covers you, then opens the setup screen', async () => {
    serve(false)
    setMe(me as never)
    const { wrapper, router } = mountApp(SignInTab)
    router.addRoute({
      path: '/two-factor',
      name: 'two-factor-setup',
      component: { render: () => null },
    })
    await ready(wrapper)
    expect(wrapper.text()).not.toContain("You don't have an authenticator app yet")
    await wrapper.find('input[value="admins"]').setValue(true)
    expect(wrapper.text()).toContain("You don't have an authenticator app yet")
    me = { ...me, two_factor_setup_required: true }
    await save(wrapper, 'Save rule').trigger('submit')
    await vi.waitFor(() => expect(router.currentRoute.value.name).toBe('two-factor-setup'))
    expect(puts).toEqual([{ self_signup: false, require_two_factor: 'admins' }])
  })
})
