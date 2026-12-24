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
import { resetSession, useSession } from '@/lib/session'
import SignupPage from './SignupPage.vue'

const user = { id: 2, email: 'new@example.com', name: 'New', is_admin: false, totp_enabled: false }

beforeEach(() => {
  resetSession()
  document.body.innerHTML = ''
})

async function fill(wrapper: ReturnType<typeof mountApp>['wrapper'], password: string) {
  await wrapper.find('input[name="name"]').setValue('New')
  await wrapper.find('input[name="email"]').setValue('new@example.com')
  await wrapper.find('input[name="password"]').setValue(password)
  await wrapper.find('form').trigger('submit')
  await flushPromises()
  await flushPromises()
}

function setup() {
  const router = testRouter([
    { path: '/login', name: 'login', component: SignupPage },
    { path: '/signup', name: 'signup', component: SignupPage },
  ])
  return mountApp(SignupPage, { router })
}

describe('SignupPage', () => {
  it('creates account and goes home', async () => {
    let body: unknown
    server.use(
      http.post('*/v1/signup', async ({ request }) => {
        body = await request.json()
        return json(201, user)
      }),
    )
    const { wrapper, router } = setup()
    await router.push('/signup')
    await fill(wrapper, 'long-enough-pw')
    expect(body).toEqual({ name: 'New', email: 'new@example.com', password: 'long-enough-pw' })
    expect(useSession().me.value).toMatchObject({ email: 'new@example.com' })
    expect(router.currentRoute.value.fullPath).toBe('/')
  })

  it('short password blocked locally', async () => {
    let called = false
    server.use(
      http.post('*/v1/signup', () => {
        called = true
        return json(201, user)
      }),
    )
    const { wrapper } = setup()
    await fill(wrapper, 'short')
    expect(called).toBe(false)
    expect(wrapper.text()).toContain('at least 10 characters')
  })

  it('email_taken links to login', async () => {
    server.use(
      http.post('*/v1/signup', () =>
        json(409, { error: { code: 'email_taken', message: 'That email is already registered.' } }),
      ),
    )
    const { wrapper } = setup()
    await fill(wrapper, 'long-enough-pw')
    expect(wrapper.text()).toContain('already registered')
    expect(wrapper.find('a[href="/login"]').exists()).toBe(true)
  })
})

async function requireVerification() {
  server.use(
    http.get('*/v1/ui/manifest', () =>
      json(200, {
        email_verification: true,
        signup_enabled: true,
        branding: { product_name: 'Nebla' },
      }),
    ),
    http.get('*/v1/me', () => json(401, {})),
  )
  await useSession().refresh()
}

it('asks for an email before credentials and can resend', async () => {
  await requireVerification()
  const requests: unknown[] = []
  server.use(
    http.post('*/v1/auth/request-verification', async ({ request }) => {
      requests.push(await request.json())
      return new Response(null, { status: 204 })
    }),
  )
  const { wrapper, router } = setup()
  await router.push('/signup')
  expect(wrapper.find('[name="password"]').exists()).toBe(false)
  await wrapper.get('[name="email"]').setValue(user.email)
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(wrapper.text()).toContain('Check your inbox')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(requests).toEqual([{ email: user.email }, { email: user.email }])
  expect(useSession().me.value).toBeNull()
})

it('submits the proof from the verification link with the chosen password', async () => {
  await requireVerification()
  let sent: unknown
  server.use(
    http.post('*/v1/signup', async ({ request }) => {
      sent = await request.json()
      return json(201, user)
    }),
  )
  const { wrapper, router } = setup()
  await router.push('/signup#token=proof&email=new%2Btag%40example.com')
  await wrapper.get('[name="name"]').setValue('New')
  await wrapper.get('[name="password"]').setValue('new-password')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(sent).toEqual({
    email: 'new+tag@example.com',
    name: 'New',
    password: 'new-password',
    verification_token: 'proof',
  })
})

it('another link pasted into the tab starts over', async () => {
  await requireVerification()
  server.use(
    http.post('*/v1/signup', () =>
      json(409, { error: { code: 'email_taken', message: 'That email is already registered.' } }),
    ),
  )
  const { wrapper, router } = setup()
  await router.push('/signup#token=one&email=one%40example.com')
  await wrapper.get('[name="name"]').setValue('New')
  await wrapper.get('[name="password"]').setValue('new-password')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  expect(wrapper.text()).toContain('already registered')
  await router.push('/signup#token=two&email=two%40example.com')
  await flushPromises()
  expect(wrapper.text()).not.toContain('already registered')
  expect(wrapper.get<HTMLInputElement>('[name="password"]').element.value).toBe('')
  expect(wrapper.get<HTMLInputElement>('[name="email"]').element.value).toBe('two@example.com')
})
