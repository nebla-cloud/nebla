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

import { expect, test } from '@playwright/test'
import { adminPage, createServer, expectNoLeaks } from './helpers'

const EMAIL = 'moved@example.test'

test('move a server to the other node, which its member only sees as another host', async ({
  browser,
}) => {
  test.setTimeout(300_000)
  const admin = await adminPage(browser)
  const memberCtx = await browser.newContext()
  try {
    await admin.goto('/projects')
    await admin.getByRole('link', { name: /^Home lab/ }).click()
    const name = await createServer(admin)
    const [serverPath, projectId] = /\/p\/(\d+)\/servers\/\d+$/.exec(admin.url())!
    const invited = await admin.request.post(`/v1/projects/${projectId}/invites`, {
      data: { email: EMAIL, role: 'member' },
    })
    expect(invited.status()).toBe(201)
    const member = await memberCtx.newPage()
    await member.goto(((await invited.json()) as { invite_url: string }).invite_url)
    await member.locator('input[name=name]').fill('Moved')
    await member.locator('input[name=password]').fill('correct-horse-battery')
    await member.getByRole('button', { name: 'Create account and join' }).click()
    await expect(member).toHaveURL(new RegExp(`/p/${projectId}/servers$`))

    await admin.goto('/admin/locations')
    await admin.getByRole('main').getByRole('link', { name: /^home/ }).first().click()
    await expect(admin.getByRole('heading', { name: 'Nodes' })).toBeVisible()
    const location = new URL(admin.url()).pathname
    const move = admin.getByRole('button', { name: `Move ${name}` })
    const openNode = async (node: string) => {
      await admin.goto(location)
      await admin.getByRole('link', { name: node, exact: true }).click()
      await expect(admin.getByRole('heading', { level: 1, name: node })).toBeVisible()
      await expect(
        admin
          .getByRole('list', { name: 'Servers' })
          .or(admin.getByText('No servers on this node.')),
      ).toBeVisible()
    }
    await openNode('pve1')
    const [from, to] = (await move.count()) ? ['pve1', 'pve2'] : ['pve2', 'pve1']
    await openNode(from)

    // Held, so that both pages can be seen while the move runs.
    const harness = JSON.parse(process.env.NEBLA_E2E_HARNESS!) as {
      hold_moves: string
      release_moves: string
    }
    expect((await admin.request.post(harness.hold_moves)).status()).toBe(204)
    await move.click()
    const dialog = admin.getByRole('dialog', { name: `Move ${name}` })
    await expect(dialog.getByText(`Choose for me: ${to}`)).toBeVisible()
    await expect(dialog.getByText('It moves while it runs, with a short pause.')).toBeVisible()
    await dialog.getByRole('button', { name: 'Move server' }).click()
    await expect(dialog).toBeHidden()
    await expect(admin.getByText(`Moving to ${to}`)).toBeVisible()
    await expect(move).toBeDisabled()

    await member.goto(serverPath)
    await expect(member.getByText('Moving to another host').first()).toBeVisible()
    await expectNoLeaks(member)
    expect((await admin.request.post(harness.release_moves)).status()).toBe(204)
    await expect(member.getByText(`${name} moved to another host`, { exact: true })).toBeVisible({
      timeout: 60_000,
    })
    await expectNoLeaks(member)

    // The node page follows by itself, and the server leaves this node.
    await expect(move).toHaveCount(0, { timeout: 60_000 })
    await openNode(to)
    await expect(move).toBeEnabled()

    await admin.goto(serverPath)
    await admin.getByRole('button', { name: 'Delete server' }).click()
    const confirm = admin.getByRole('dialog')
    await confirm.locator('input[name=confirm_name]').fill(name)
    await confirm.getByRole('button', { name: 'Delete server' }).click()
    await expect(admin).toHaveURL(/\/p\/\d+\/servers$/, { timeout: 60_000 })
  } finally {
    await memberCtx.close()
    await admin.context().close()
  }
})
