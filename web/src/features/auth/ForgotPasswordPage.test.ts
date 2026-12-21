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

import { beforeEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import { resetSession } from '@/lib/session'
import ForgotPasswordPage from './ForgotPasswordPage.vue'

const sent = "If that email has an account, we've sent a link. It works for one hour."

beforeEach(() => {
  resetSession()
  document.body.innerHTML = ''
})

function setup() {
  const router = testRouter([
    { path: '/login', name: 'login', component: ForgotPasswordPage },
    { path: '/forgot-password', name: 'forgot-password', component: ForgotPasswordPage },
  ])
  return mountApp(ForgotPasswordPage, { router })
}

async function submit(wrapper: ReturnType<typeof setup>['wrapper'], email = 'kai@example.com') {
  await wrapper.find('input[name="email"]').setValue(email)
  await wrapper.find('form').trigger('submit')
  await flushPromises()
  await flushPromises()
}

describe('ForgotPasswordPage', () => {
  it('has a labelled email field with the right autocomplete', () => {
    const { wrapper } = setup()
    const input = wrapper.get('input[name="email"]')
    expect(input.attributes('type')).toBe('email')
    expect(input.attributes('autocomplete')).toBe('username')
    expect(wrapper.find('label').text()).toContain('Email')
  })

  it('replaces the form with the neutral copy after submitting', async () => {
    let body: unknown
    server.use(
      http.post('*/v1/auth/password/forgot', async ({ request }) => {
        body = await request.json()
        return new Response(null, { status: 204 })
      }),
    )
    const { wrapper } = setup()
    await submit(wrapper, ' kai@example.com ')
    expect(body).toEqual({ email: 'kai@example.com' })
    expect(wrapper.text()).toContain(sent)
    expect(wrapper.find('form').exists()).toBe(false)
  })

  it('a 429 shows its error and keeps the form', async () => {
    server.use(
      http.post('*/v1/auth/password/forgot', () =>
        json(429, { error: { code: 'rate_limited', message: 'Too many requests. Try later.' } }),
      ),
    )
    const { wrapper } = setup()
    await submit(wrapper)
    expect(wrapper.text()).toContain('Too many requests. Try later.')
    expect(wrapper.text()).not.toContain(sent)
    expect(wrapper.find('form').exists()).toBe(true)
  })

  it('a malformed address shows on the email field', async () => {
    server.use(
      http.post('*/v1/auth/password/forgot', () =>
        json(422, { error: { code: 'invalid_request', message: 'Enter a valid email address.' } }),
      ),
    )
    const { wrapper } = setup()
    await submit(wrapper, 'nope')
    const input = wrapper.get('input[name="email"]')
    expect(wrapper.text()).toContain('Enter a valid email address.')
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(input.attributes('aria-describedby')).toBeTruthy()
  })
})
