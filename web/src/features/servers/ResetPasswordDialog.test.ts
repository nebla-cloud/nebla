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
import UModal from '@nuxt/ui/components/Modal.vue'
import { json, server } from '@/test/server'
import { mountApp } from '@/test/mount'
import { button, settle } from '../volumes/testkit'
import { makeServer } from './fixtures'
import ResetPasswordDialog from './ResetPasswordDialog.vue'

let unmount: () => void
afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

const action = {
  id: 9,
  command: 'reset_password',
  status: 'success',
  progress: 100,
  resources: [{ id: 1, type: 'server' }],
  error: null,
  started: '2026-11-20T10:00:00Z',
  finished: '2026-11-20T10:00:01Z',
}

async function mountDialog(props: Record<string, unknown> = {}) {
  const m = mountApp(ResetPasswordDialog, {
    props: { server: makeServer({ id: 1, name: 'web1' }), open: true, ...props },
  })
  unmount = () => m.wrapper.unmount()
  await settle()
  return m
}

const text = () => document.body.textContent ?? ''

function serveReset() {
  server.use(
    http.post('*/v1/servers/1/actions/reset_password', () =>
      json(201, { action, root_password: 'Abcd-Efgh-Jklm' }),
    ),
  )
}

describe('ResetPasswordDialog', () => {
  it('confirms, then reveals the password', async () => {
    serveReset()
    await mountDialog()
    expect(text()).toContain('Reset root password')
    expect(text()).toContain('Sets a new random root password on web1')
    button('Reset password').click()
    await settle()
    expect(text()).toContain('New root password')
    const input = document.body.querySelector(
      'input[aria-label="Root password"]',
    ) as HTMLInputElement
    expect(input.value).toBe('Abcd-Efgh-Jklm')
    expect(text()).toContain('This is shown only once. Save it now.')
  })

  it('shows errors inline and stays on confirm', async () => {
    server.use(
      http.post('*/v1/servers/1/actions/reset_password', () =>
        json(409, { error: { code: 'agent_disabled', message: 'The guest agent is off.' } }),
      ),
    )
    await mountDialog()
    button('Reset password').click()
    await settle()
    expect(text()).toContain('The guest agent is off.')
    expect(text()).toContain('Sets a new random root password')
    expect(document.body.querySelector('input[aria-label="Root password"]')).toBeNull()
  })

  it('clears the password when closed', async () => {
    serveReset()
    await mountDialog()
    button('Reset password').click()
    await settle()
    button('Done').click()
    await settle()
    expect(text()).not.toContain('Abcd-Efgh-Jklm')
    expect(document.body.querySelector('input')?.value ?? '').not.toBe('Abcd-Efgh-Jklm')
  })

  it('reopens on the confirm step with no password', async () => {
    serveReset()
    const m = await mountDialog()
    button('Reset password').click()
    await settle()
    button('Done').click()
    await settle()
    m.wrapper.findComponent(UModal).vm.$emit('update:open', true)
    await settle()
    expect(text()).toContain('Reset password')
    expect(text()).not.toContain('Abcd-Efgh-Jklm')
  })

  it('is not dismissible on the reveal step', async () => {
    serveReset()
    const m = await mountDialog()
    const modal = m.wrapper.findComponent(UModal)
    expect(modal.props('dismissible')).toBe(true)
    button('Reset password').click()
    await settle()
    expect(modal.props('dismissible')).toBe(false)
  })

  it('hides Open console when told to', async () => {
    serveReset()
    await mountDialog({ showOpenConsole: false })
    button('Reset password').click()
    await settle()
    expect(text()).not.toContain('Open console')
    unmount()
    document.body.innerHTML = ''
    await mountDialog()
    button('Reset password').click()
    await settle()
    expect(text()).toContain('Open console')
  })
})
