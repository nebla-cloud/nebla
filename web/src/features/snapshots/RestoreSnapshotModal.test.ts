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
import { defineComponent, h } from 'vue'
import { http } from 'msw'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { makeServer } from '@/features/servers/fixtures'
import { useSession } from '@/lib/session'
import type { UiManifest } from '@/api/types'
import { mountApp, testRouter } from '@/test/mount'
import RestoreSnapshotModal from './RestoreSnapshotModal.vue'
import RootPasswordDialog from '@/features/servers/RootPasswordDialog.vue'
import { useRootPasswordHost } from '@/features/servers/rootPasswordHost'
import { makeSnapshot } from './fixtures'
import { button, runningAction, settle } from './testkit'

const EMAILED = "We'll email the root password when the server is ready"
const toastTitles = () => useToast().toasts.value.map((t) => t.title)

let unmount: () => void
afterEach(() => {
  unmount()
  useToast().clear()
  document.body.innerHTML = ''
})

async function mountModal(keeps: boolean | null, keyless = false) {
  useSession().manifest.value = { password_reset_enabled: false } as UiManifest
  server.use(
    http.get('*/v1/servers/5', () =>
      json(200, makeServer({ id: 5, rebuild_sets_root_password: keyless })),
    ),
  )
  const router = testRouter([{ path: '/p/:projectId', component: { render: () => null } }])
  await router.push('/p/1')
  // Stands in for the page, which holds the password dialog.
  const Host = defineComponent({
    setup() {
      const { password, done } = useRootPasswordHost()
      return () => [
        h(RestoreSnapshotModal, {
          snapshot: makeSnapshot({ restore_keeps_identity: keeps }),
          serverName: 'web1',
          open: true,
        }),
        h(RootPasswordDialog, {
          open: password.value !== '',
          password: password.value,
          onDone: done,
        }),
      ]
    },
  })
  const m = mountApp(Host, { router })
  unmount = () => m.wrapper.unmount()
  await settle()
  return m
}

describe('RestoreSnapshotModal', () => {
  it('explains what is lost and what stays', async () => {
    await mountModal(true)
    const text = document.body.textContent ?? ''
    expect(text).toContain('Restore web1 to before-upgrade?')
    expect(text).toContain('Changes since 18 Nov 2026 are lost. Volumes stay attached.')
    expect(text).not.toContain('SSH host keys')
  })

  it('warns about the identity when the network changed', async () => {
    await mountModal(false)
    expect(document.body.textContent).toContain(
      "web1's network changed since this snapshot, so it will come back with new SSH host keys and run its user data again.",
    )
  })

  it('rebuilds the source server from the snapshot', async () => {
    let body: unknown
    server.use(
      http.post('*/v1/servers/5/actions/rebuild', async ({ request }) => {
        body = await request.json()
        return json(201, { action: runningAction('rebuild_server') })
      }),
    )
    const m = await mountModal(true)
    button('Restore').click()
    await settle()
    expect(body).toEqual({ snapshot: '1' })
    expect(m.wrapper.findComponent(RestoreSnapshotModal).emitted('started')).toBeTruthy()
  })

  const NOTICE =
    'This server has no SSH key. A new root password is shown once after you start the restore.'

  it.each([
    [false, true, true],
    [null, true, true],
    [true, true, false],
    [false, false, false],
  ])('keeps identity %j, keyless %j: notice %j', async (keeps, keyless, shown) => {
    await mountModal(keeps, keyless)
    expect(document.body.textContent!.includes(NOTICE)).toBe(shown)
  })

  it('shows a returned password until Done', async () => {
    server.use(
      http.post('*/v1/servers/5/actions/rebuild', () =>
        json(201, {
          action: runningAction('rebuild_server'),
          root_password: 'Abcd-Efgh-Jklm',
          root_password_emailed: false,
        }),
      ),
    )
    const m = await mountModal(true)
    button('Restore').click()
    await settle()
    const modal = m.wrapper.findComponent(RestoreSnapshotModal)
    const [action, dismissed] = modal.emitted('started')![0] as [unknown, Promise<void>]
    expect(action).toMatchObject({ id: 50 })
    let done = false
    void dismissed.then(() => (done = true))
    const field = () =>
      document.body.querySelector<HTMLInputElement>('input[aria-label="Root password"]')
    expect(field()!.value).toBe('Abcd-Efgh-Jklm')
    expect(done).toBe(false)
    button('Done').click()
    await settle()
    expect(done).toBe(true)
    expect(field()).toBeNull()
  })

  it.each([
    [null, true, true],
    ['Abcd-Efgh-Jklm', false, false],
    [null, false, false],
  ])('password %j, emailed %j: toast %j', async (root_password, root_password_emailed, shown) => {
    server.use(
      http.post('*/v1/servers/5/actions/rebuild', () =>
        json(201, {
          action: runningAction('rebuild_server'),
          root_password,
          root_password_emailed,
        }),
      ),
    )
    await mountModal(true)
    button('Restore').click()
    await settle()
    expect(toastTitles().includes(EMAILED)).toBe(shown)
  })

  it("can't be cancelled or dismissed while the restore is pending", async () => {
    server.use(http.post('*/v1/servers/5/actions/rebuild', () => new Promise<never>(() => {})))
    await mountModal(true)
    button('Restore').click()
    await settle()
    expect(button('Cancel').disabled).toBe(true)
    expect(document.body.querySelector('button[aria-label="Close"]')).toBeNull()
    document.body
      .querySelector('[role="dialog"]')!
      .dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }),
      )
    await settle()
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull()
  })
})
