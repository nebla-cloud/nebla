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

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { http } from 'msw'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { resetSession, setMe, useSession } from '@/lib/session'
import ResetPasswordPage from './ResetPasswordPage.vue'

const expired = 'This link has expired or was already used.'
const user = { id: 1, email: 'kai@example.com', name: 'Kai', is_admin: false, totp_enabled: false }

beforeEach(() => {
  resetSession()
  document.body.innerHTML = ''
  useToast().clear()
})

async function setup(hash = '#token=abc_DEF-123') {
  const router = testRouter([
    { path: '/login', name: 'login', component: ResetPasswordPage },
    { path: '/forgot-password', name: 'forgot-password', component: ResetPasswordPage },
    { path: '/reset-password', name: 'reset-password', component: ResetPasswordPage },
  ])
  await router.push('/reset-password' + hash)
  return mountApp(ResetPasswordPage, { router })
}

async function submit(wrapper: Awaited<ReturnType<typeof setup>>['wrapper'], pw: string) {
  await wrapper.find('input[name="password"]').setValue(pw)
  await wrapper.find('form').trigger('submit')
  await flushPromises()
  await flushPromises()
}

describe('ResetPasswordPage', () => {
  it('has a labelled new-password field', async () => {
    const { wrapper } = await setup()
    const input = wrapper.get('input[name="password"]')
    expect(input.attributes('type')).toBe('password')
    expect(input.attributes('autocomplete')).toBe('new-password')
    expect(wrapper.find('label').text()).toContain('New password')
  })

  it('sends the fragment token in the body, then goes to login', async () => {
    let body: unknown
    let url = ''
    server.use(
      http.post('*/v1/auth/password/reset', async ({ request }) => {
        body = await request.json()
        url = request.url
        return new Response(null, { status: 204 })
      }),
    )
    const { wrapper, router } = await setup()
    await submit(wrapper, 'a-long-enough-pw')
    expect(body).toEqual({ token: 'abc_DEF-123', password: 'a-long-enough-pw' })
    expect(url).not.toContain('abc_DEF-123')
    expect(router.currentRoute.value.fullPath).toBe('/login')
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain(
        'Password changed. Log in with your new password.',
      ),
    )
  })

  it('clears a still-logged-in session and ends on login', async () => {
    setMe(user)
    server.use(http.post('*/v1/auth/password/reset', () => new Response(null, { status: 204 })))
    const { wrapper, router } = await setup()
    await submit(wrapper, 'a-long-enough-pw')
    expect(useSession().me.value).toBeNull()
    expect(router.currentRoute.value.fullPath).toBe('/login')
  })

  it('a short password is blocked locally, on the field', async () => {
    let called = false
    server.use(
      http.post('*/v1/auth/password/reset', () => {
        called = true
        return new Response(null, { status: 204 })
      }),
    )
    const { wrapper } = await setup()
    await submit(wrapper, '123456789')
    expect(called).toBe(false)
    expect(wrapper.text()).toContain('Use at least 10 characters for the password.')
    expect(wrapper.get('input[name="password"]').attributes('aria-invalid')).toBe('true')
  })

  it('a missing token shows the expired state and sends nothing', async () => {
    let called = false
    server.use(
      http.post('*/v1/auth/password/reset', () => {
        called = true
        return new Response(null, { status: 204 })
      }),
    )
    const { wrapper, router } = await setup('')
    expect(called).toBe(false)
    expect(wrapper.find('form').exists()).toBe(false)
    expect(wrapper.text()).toContain(expired)
    const again = wrapper.findAll('button, a').find((b) => b.text() === 'Request another link')!
    await again.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/forgot-password')
  })

  it('invalid_reset_token shows the expired state', async () => {
    server.use(
      http.post('*/v1/auth/password/reset', () =>
        json(422, { error: { code: 'invalid_reset_token', message: 'bad token' } }),
      ),
    )
    const { wrapper } = await setup()
    await submit(wrapper, 'a-long-enough-pw')
    expect(wrapper.text()).toContain(expired)
    expect(wrapper.text()).not.toContain('bad token')
    expect(wrapper.find('form').exists()).toBe(false)
    expect(wrapper.text()).toContain('Request another link')
  })

  it('a 429 shows its error and keeps the form', async () => {
    server.use(
      http.post('*/v1/auth/password/reset', () =>
        json(429, { error: { code: 'rate_limited', message: 'Too many requests. Try later.' } }),
      ),
    )
    const { wrapper } = await setup()
    await submit(wrapper, 'a-long-enough-pw')
    expect(wrapper.text()).toContain('Too many requests. Try later.')
    expect(wrapper.find('form').exists()).toBe(true)
  })

  it('a new link pasted into the same tab replaces the token and clears the form', async () => {
    const tokens: string[] = []
    server.use(
      http.post('*/v1/auth/password/reset', async ({ request }) => {
        const { token } = (await request.json()) as { token: string }
        tokens.push(token)
        return token === 'old'
          ? json(422, { error: { code: 'invalid_reset_token', message: 'bad token' } })
          : new Response(null, { status: 204 })
      }),
    )
    const { wrapper, router } = await setup('#token=old')
    await submit(wrapper, 'a-long-enough-pw')
    expect(wrapper.text()).toContain(expired)
    await router.push('/reset-password#token=new')
    await flushPromises()
    expect(wrapper.text()).not.toContain(expired)
    expect(wrapper.get<HTMLInputElement>('input[name="password"]').element.value).toBe('')
    await submit(wrapper, 'a-long-enough-pw')
    expect(tokens).toEqual(['old', 'new'])
    expect(router.currentRoute.value.fullPath).toBe('/login')
  })

  it('a new link clears field errors', async () => {
    const { wrapper, router } = await setup('#token=old')
    await submit(wrapper, 'short')
    expect(wrapper.text()).toContain('Use at least 10 characters for the password.')
    await router.push('/reset-password#token=new')
    await flushPromises()
    expect(wrapper.text()).not.toContain('Use at least 10 characters for the password.')
  })

  it('a late answer about the old link leaves the new one alone', async () => {
    let answer!: () => void
    const held = new Promise<void>((resolve) => (answer = resolve))
    let asked = false
    server.use(
      http.post('*/v1/auth/password/reset', async () => {
        asked = true
        await held
        return json(422, { error: { code: 'invalid_reset_token', message: 'bad token' } })
      }),
    )
    const { wrapper, router } = await setup('#token=old')
    await submit(wrapper, 'a-long-enough-pw')
    await vi.waitFor(() => expect(asked).toBe(true))
    await router.push('/reset-password#token=new')
    answer()
    await vi.waitFor(() =>
      expect(wrapper.get('button[type=submit]').attributes('disabled')).toBeUndefined(),
    )
    expect(wrapper.find('form').exists()).toBe(true)
    expect(wrapper.text()).not.toContain(expired)
  })

  // The route changes before the page unmounts, so the fragment is briefly gone.
  it('does not show the expired state while leaving after success', async () => {
    server.use(http.post('*/v1/auth/password/reset', () => new Response(null, { status: 204 })))
    const { wrapper, router } = await setup()
    await submit(wrapper, 'a-long-enough-pw')
    expect(router.currentRoute.value.fullPath).toBe('/login')
    expect(wrapper.text()).not.toContain(expired)
  })
})
