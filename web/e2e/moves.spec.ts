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
import { adminPage, createServer, expectNoLeaks, serverHeader } from './helpers'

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

test('empty a node: a running and an off server leave it, one that is blocked stays', async ({
  browser,
}) => {
  test.setTimeout(420_000)
  const page = await adminPage(browser)
  try {
    const harness = JSON.parse(process.env.NEBLA_E2E_HARNESS!) as { manage_ha: string }
    await page.goto('/projects')
    await page.getByRole('link', { name: /^Home lab/ }).click()
    const ids: number[] = []
    const names: string[] = []
    let project = ''
    for (let i = 0; i < 3; i++) {
      names.push(await createServer(page))
      const [, p, id] = /\/p\/(\d+)\/servers\/(\d+)$/.exec(page.url())!
      project = p!
      ids.push(Number(id))
      if (i === 1) {
        await page.getByRole('button', { name: 'Shut down' }).click()
        await expect(serverHeader(page).getByText('Off', { exact: true })).toBeVisible({
          timeout: 60_000,
        })
      }
      // A server's page has a second link to the list.
      await page.goto(`/p/${project}/servers`)
    }
    const [running, off, blocked] = names as [string, string, string]

    type Location = { id: number; nodes: { id: number; name: string }[] }
    const { locations } = (await (await page.request.get('/v1/admin/locations')).json()) as {
      locations: Location[]
    }
    const home = locations.find((l) => l.nodes.some((n) => n.name === 'pve1'))!
    const pve1 = home.nodes.find((n) => n.name === 'pve1')!
    const listed = async () => {
      const res = await page.request.get(
        `/v1/admin/locations/${home.id}/nodes/${pve1.id}/servers?per_page=50`,
      )
      const { servers } = (await res.json()) as { servers: { id: number }[] }
      return ids.filter((id) => servers.some((s) => s.id === id))
    }
    // All three start on pve1, wherever they were placed.
    for (const id of ids) {
      if ((await listed()).includes(id)) continue
      const moved = await page.request.post(`/v1/admin/servers/${id}/move`, {
        data: { node: 'pve1' },
      })
      expect(moved.status()).toBe(201)
      await expect.poll(listed, { timeout: 60_000 }).toContain(id)
    }
    const ha = await page.request.post(harness.manage_ha, {
      data: { server_id: ids[2], managed: true },
    })
    expect(ha.status()).toBe(204)

    await page.goto(`/admin/locations/${home.id}/nodes/${pve1.id}`)
    await page.getByRole('button', { name: 'Empty node' }).click()
    const dialog = page.getByRole('dialog', { name: 'Empty pve1' })
    await expect(dialog.getByText('Servers go to pve2')).toBeVisible()
    await expect(dialog.getByText('Proxmox HA manages it.')).toContainText(blocked)
    await expect(
      dialog.getByText('pve1 takes no new servers until you switch it on again.'),
    ).toBeVisible()
    await dialog.getByRole('button', { name: /^Move \d+ servers$/ }).click()
    await expect(dialog).toBeHidden()

    const card = page.getByTestId('empty-run')
    await expect(card.getByText('Emptying pve1')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Empty node' })).toBeDisabled()
    await expect(card.getByText(/still on pve1$/)).toBeVisible({ timeout: 300_000 })
    await expect(card.getByText(`${blocked}: Proxmox HA manages it.`)).toBeVisible()
    await expect(card.getByRole('button', { name: 'Try again' })).toBeVisible()
    await expect(page.getByRole('button', { name: `Move ${running}` })).toHaveCount(0)
    await expect(page.getByRole('button', { name: `Move ${off}` })).toHaveCount(0)
    await expect(page.getByRole('button', { name: `Move ${blocked}` })).toBeVisible()

    await card.getByRole('button', { name: 'Switch on for new servers' }).click()
    await expect(card).toHaveCount(0)

    for (const id of ids) {
      const gone = await page.request.delete(`/v1/servers/${id}`, {
        headers: { 'Project-ID': project },
      })
      expect(gone.ok()).toBeTruthy()
    }
  } finally {
    await page.context().close()
  }
})
