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

import { it, expect } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { http } from 'msw'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import VerifyEmailPage from './VerifyEmailPage.vue'

async function openLink() {
  const router = testRouter([{ path: '/verify-email', component: VerifyEmailPage }])
  await router.push('/verify-email#token=example&email=user%40example.test')
  return mountApp(VerifyEmailPage, { router }).wrapper
}

it('requires an explicit action and confirms the address on screen', async () => {
  const requests: unknown[] = []
  server.use(
    http.post('*/v1/auth/verify-email', async ({ request }) => {
      requests.push(await request.json())
      return new Response(null, { status: 204 })
    }),
  )
  const wrapper = await openLink()
  await flushPromises()
  expect(requests).toHaveLength(0)
  expect(wrapper.text()).toContain('user@example.test')
  await wrapper.get('button').trigger('click')
  await flushPromises()
  expect(requests).toEqual([{ token: 'example', email: 'user@example.test' }])
  expect(wrapper.text()).toContain('Email verified')
})

it('passes the expired link when asking for a replacement', async () => {
  let sent: unknown
  server.use(
    http.post('*/v1/auth/verify-email', () =>
      json(422, { error: { code: 'invalid_input', message: 'Expired link' } }),
    ),
    http.post('*/v1/auth/request-verification', async ({ request }) => {
      sent = await request.json()
      return new Response(null, { status: 204 })
    }),
  )
  const wrapper = await openLink()
  await wrapper.get('button').trigger('click')
  await flushPromises()
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(sent).toEqual({ email: 'user@example.test', previous_token: 'example', pending: true })
})
