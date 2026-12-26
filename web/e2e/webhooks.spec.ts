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

import { createHmac } from 'node:crypto'
import { createServer as listen, type IncomingHttpHeaders } from 'node:http'
import type { AddressInfo } from 'node:net'
import { expect, test } from '@playwright/test'
import { adminPage, createServer } from './helpers'

interface Message {
  headers: IncomingHttpHeaders
  body: string
}

// What a receiver does: https://github.com/standard-webhooks/standard-webhooks
function signed({ headers, body }: Message, secret: string): boolean {
  const key = Buffer.from(secret.replace(/^whsec_/, ''), 'base64')
  const mac = createHmac('sha256', key)
    .update(`${headers['webhook-id']}.${headers['webhook-timestamp']}.${body}`)
    .digest('base64')
  return headers['webhook-signature'] === `v1,${mac}`
}

test('webhooks: a local tool gets signed events, and a failed one can be sent again', async ({
  browser,
}) => {
  const got: Message[] = []
  let answer = 204
  const tool = listen((req, res) => {
    let body = ''
    req.on('data', (d) => (body += d))
    req.on('end', () => {
      got.push({ headers: req.headers, body })
      res.writeHead(answer).end()
    })
  })
  await new Promise<void>((ok) => tool.listen(0, '127.0.0.1', ok))
  const url = `http://127.0.0.1:${(tool.address() as AddressInfo).port}/nebla?key=in-the-address`
  const page = await adminPage(browser)
  try {
    await page.goto('/projects')
    await page.getByRole('link', { name: /^Home lab/ }).click()
    const name = await createServer(page)
    const [, projectId, serverId] = /\/p\/(\d+)\/servers\/(\d+)$/.exec(page.url())!

    // A project can't reach the panel's own network.
    await page.getByRole('navigation').getByRole('link', { name: 'Webhooks' }).click()
    await page.getByRole('button', { name: 'Add webhook' }).click()
    await page.getByLabel('Name').fill('Inside')
    await page.getByLabel('URL').fill('https://127.0.0.1/x')
    await page.getByRole('dialog').getByRole('button', { name: 'Add webhook' }).click()
    await expect(page.getByText(/^The URL can't be used/)).toBeVisible()

    await page.goto('/admin/webhooks')
    await page.getByRole('button', { name: 'Add webhook' }).first().click()
    await page.getByLabel('Name').fill('Local tool')
    await page.getByLabel('URL').fill(url)
    await page.getByLabel('Only these').check()
    await page.getByLabel('Servers', { exact: true }).check()
    await page.getByRole('dialog').getByRole('button', { name: 'Add webhook' }).click()
    const secret = await page.getByLabel('Your signing secret').inputValue()
    expect(secret).toMatch(/^whsec_/)
    await page.getByRole('button', { name: 'Done' }).click()
    await page.getByRole('button', { name: 'Close anyway' }).click()
    await expect(page.getByText('Local tool', { exact: true })).toBeVisible()
    expect(await page.content()).not.toContain(secret)
    expect(await page.content()).not.toContain('in-the-address')

    const deleted = await page.request.delete(`/v1/servers/${serverId}`, {
      headers: { 'Project-ID': projectId! },
    })
    expect(deleted.ok()).toBe(true)
    const done = () =>
      got.find((m) => {
        const e = JSON.parse(m.body)
        return e.type === 'server.delete' && e.outcome === 'succeeded'
      })
    await expect.poll(done, { timeout: 60_000 }).toBeTruthy()
    const event = JSON.parse(done()!.body)
    expect(event.id).toBe(done()!.headers['webhook-id'])
    expect(event.resources).toContainEqual({ type: 'server', id: Number(serverId), name })
    expect(event.project.id).toBe(Number(projectId))
    expect(got.every((m) => signed(m, secret))).toBe(true)
    expect(signed(done()!, 'whsec_' + Buffer.from('another').toString('base64'))).toBe(false)

    answer = 500
    await page.getByRole('button', { name: 'More actions for Local tool' }).click()
    await page.getByRole('menuitem', { name: 'Send test' }).click()
    const row = page
      .getByRole('list', { name: 'Deliveries of Local tool' })
      .getByRole('listitem')
      .filter({ hasText: 'webhook.test' })
    await expect(row).toContainText('Waiting to retry at')
    await expect(row).toContainText('Answered with 500.')
    answer = 204
    await row.getByRole('button', { name: 'Resend webhook.test' }).click()
    await expect(row).toContainText('Delivered (204)')
    const tests = got.filter((m) => JSON.parse(m.body).type === 'webhook.test')
    expect(tests).toHaveLength(2)
    expect(tests[1]!.headers['webhook-id']).toBe(tests[0]!.headers['webhook-id'])
    expect(tests[1]!.body).toBe(tests[0]!.body)
    expect(tests.every((m) => signed(m, secret))).toBe(true)

    await page.getByRole('button', { name: 'More actions for Local tool' }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('button', { name: 'Delete webhook' }).click()
    await expect(page.getByText('No webhooks yet')).toBeVisible()
    await page.goto('/admin/audit-log?type=webhooks')
    await expect(page.getByText('Deleted webhook Local tool')).toBeVisible()
    expect(await page.content()).not.toContain('in-the-address')
  } finally {
    await page.context().close()
    tool.closeAllConnections()
    tool.close()
  }
})
