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

import type { VueWrapper } from '@vue/test-utils'
import { http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { resetSession } from '@/lib/session'
import { mountApp } from '@/test/mount'
import { json, server } from '@/test/server'
import SsoPanel from './SsoPanel.vue'

const off = {
  configured: false,
  name: '',
  issuer: '',
  client_id: '',
  secret_set: false,
  needs_secret: false,
  create_accounts: true,
  trust_email: false,
  only: false,
  tested: false,
  callback_url: 'https://panel.example.com/v1/auth/sso/callback',
}
const on = {
  ...off,
  configured: true,
  name: 'Authentik',
  issuer: 'https://auth.example.com/',
  client_id: 'nebla',
  secret_set: true,
  tested: true,
}
let wrapper: VueWrapper
let puts: Record<string, unknown>[]
let saved: Record<string, unknown>

async function open(settings: Record<string, unknown>) {
  saved = settings
  wrapper = mountApp(SsoPanel).wrapper
  await vi.waitFor(() => expect(wrapper.find('form').exists()).toBe(true))
}
const input = (name: string) => wrapper.find(`input[name="${name}"]`)
const only = () => wrapper.findAll('button[role="switch"]')[2]!

beforeEach(() => {
  resetSession()
  puts = []
  server.use(
    http.get('*/v1/ui/manifest', () => json(200, { setup_required: false })),
    http.get('*/v1/me', () => json(200, { id: 1 })),
    http.get('*/v1/admin/settings/sso', () => json(200, saved)),
    http.put('*/v1/admin/settings/sso', async ({ request }) => {
      const { client_secret, ...rest } = (await request.json()) as Record<string, unknown>
      puts.push({ ...rest, client_secret })
      saved = { ...saved, ...rest, configured: true, secret_set: true }
      return json(200, saved)
    }),
  )
})
afterEach(() => wrapper.unmount())

describe('SsoPanel', () => {
  it('sets it up, with only-SSO locked until someone has logged in with it', async () => {
    await open(off)
    expect((wrapper.find('input[readonly]').element as HTMLInputElement).value).toBe(
      off.callback_url,
    )
    expect(only().attributes('disabled')).toBeDefined()
    await input('sso_name').setValue('Authentik')
    await input('sso_issuer').setValue('https://auth.example.com')
    await input('sso_client_id').setValue('nebla')
    await input('sso_client_secret').setValue('s3cret')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]).toEqual({
      name: 'Authentik',
      issuer: 'https://auth.example.com',
      client_id: 'nebla',
      client_secret: 's3cret',
      create_accounts: true,
      trust_email: false,
      only: false,
    })
    await vi.waitFor(() =>
      expect((input('sso_client_secret').element as HTMLInputElement).value).toBe(''),
    )
  })

  it('turns on only-SSO with a warning and keeps the secret', async () => {
    await open(on)
    await only().trigger('click')
    expect(wrapper.text()).toContain('will be signed out')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0]).toMatchObject({ only: true, client_secret: undefined })
  })

  it('switches only-SSO off when the provider changes', async () => {
    await open({ ...on, only: true })
    await input('sso_issuer').setValue('https://auth.example.com')
    expect(only().attributes('aria-checked')).toBe('true')
    await input('sso_issuer').setValue('https://other.example.com')
    expect(only().attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).toContain('connect their accounts again')
    await wrapper.find('form').trigger('submit')
    await vi.waitFor(() => expect(puts[0]).toMatchObject({ only: false }))
  })

  it('shows server errors by the field or above the form', async () => {
    await open(on)
    for (const code of ['secret_required', 'sso_provider_failed']) {
      server.use(
        http.put('*/v1/admin/settings/sso', () =>
          json(422, { error: { code, message: `message for ${code}` } }),
        ),
      )
      await input('sso_name').setValue(code)
      await wrapper.find('form').trigger('submit')
      await vi.waitFor(() => expect(wrapper.text()).toContain(`message for ${code}`))
    }
    expect(wrapper.text()).not.toContain('message for secret_required')
  })
})
