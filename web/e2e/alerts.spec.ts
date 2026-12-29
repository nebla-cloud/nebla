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
import { plainText, startSmtpCatcher } from './smtp'
import { signed, startReceiver } from './webhook'

test('alerts: a busy server is emailed about, shown, and cleared when it recovers', async ({
  browser,
}) => {
  const { check_alerts } = JSON.parse(process.env.NEBLA_E2E_HARNESS!) as { check_alerts: string }
  const catcher = await startSmtpCatcher()
  const tool = await startReceiver()
  const page = await adminPage(browser)
  let hook: number | undefined
  let server: { id: number; project: string } | undefined
  try {
    const saved = await page.request.put('/v1/admin/settings/email', {
      data: { host: '127.0.0.1', port: catcher.port, security: 'none', username: '', from: '' },
    })
    expect(saved.ok()).toBe(true)
    const added = await page.request.post('/v1/admin/webhooks', {
      data: { name: 'Alert tool', url: tool.url, topics: ['alert'] },
    })
    expect(added.ok()).toBe(true)
    const { webhook, secret } = await added.json()
    hook = webhook.id
    const events = (type: string) => tool.got.filter((m) => JSON.parse(m.body).type === type)
    await page.goto('/projects')
    await page.getByRole('link', { name: /^Home lab/ }).click()
    const name = await createServer(page)
    const [, project, serverId] = /\/p\/(\d+)\/servers\/(\d+)$/.exec(page.url())!
    server = { id: Number(serverId), project: project! }
    const usage = async (cpu: number, minutes: number) => {
      const r = await page.request.post(check_alerts, {
        data: { server_id: server!.id, cpu, minutes },
      })
      expect(r.status()).toBe(204)
    }
    // The keyless server's root password is mailed here too.
    const alertMails = () =>
      catcher.messages.filter((m) => !plainText(m.data).includes('root password'))
    const mails = () => alertMails().map((m) => plainText(m.data))

    await page.getByRole('navigation').getByRole('link', { name: 'Alerts', exact: true }).click()
    await expect(page.getByText('No alerts yet')).toBeVisible()
    await page.getByRole('button', { name: 'Add alert' }).click()
    const form = page.getByRole('dialog')
    await expect(form.getByLabel('Name')).toHaveValue('High CPU')
    await form.getByLabel('For at least').selectOption('5 minutes')
    await form.getByLabel('Choose', { exact: true }).check()
    await form.getByLabel(name, { exact: true }).check()
    await expect(form.getByText('admin@example.test')).toBeVisible()
    await form.getByRole('button', { name: 'Add alert' }).click()
    const row = page.getByRole('list', { name: 'All alerts' }).getByRole('listitem')
    await expect(row).toContainText('CPU above 90% for 5 minutes')
    await expect(row).toContainText('1 chosen server')

    // Not yet: it has to last.
    await usage(0.97, 3)
    await page.reload()
    await expect(page.getByText('Nothing is over its limit.')).toBeVisible()
    expect(mails()).toHaveLength(0)

    await usage(0.97, 4)
    await page.reload()
    const active = page.getByRole('list', { name: 'Active now' }).getByRole('listitem')
    await expect(active).toContainText('CPU 97%, limit 90%')
    await expect(row).toContainText('Active on 1 server')
    await expect.poll(mails).toHaveLength(1)
    expect(alertMails()[0]!.to).toBe('admin@example.test')
    expect(mails()[0]).toContain(name)
    expect(mails()[0]).toContain('97%')
    await expect.poll(() => events('alert.triggered')).toHaveLength(1)
    const triggered = events('alert.triggered')[0]!
    expect(signed(triggered, secret)).toBe(true)
    expect(JSON.parse(triggered.body)).toMatchObject({
      id: triggered.headers['webhook-id'],
      project: { id: Number(server.project) },
      alert: { name: 'High CPU', metric: 'server_cpu', limit: 90, unit: '%', for_minutes: 5 },
      resource: { type: 'server', id: server.id, name },
      value: 97,
      ended_at: null,
    })
    await expectNoLeaks(page)

    await active.getByRole('link', { name }).click()
    await expect(page.getByText(/^CPU 97%, limit 90%, since/)).toBeVisible()
    await page.getByRole('link', { name: 'View alerts' }).click()

    await usage(0.05, 10)
    await page.reload()
    await expect(page.getByText('Nothing is over its limit.')).toBeVisible()
    const past = page.getByRole('list', { name: 'History' }).getByRole('listitem')
    await expect(past).toContainText(name)
    await expect(past).toContainText('highest 97%')
    await expect.poll(mails).toHaveLength(2)
    expect(mails()[1]).toContain(name)
    await expect.poll(() => events('alert.recovered')).toHaveLength(1)
    expect(signed(events('alert.recovered')[0]!, secret)).toBe(true)
    expect(events('alert.triggered')).toHaveLength(1)

    await page.getByRole('button', { name: 'More actions for High CPU' }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('button', { name: 'Delete alert' }).click()
    await expect(page.getByText('No alerts yet')).toBeVisible()
    await expect(past).toContainText(name)
  } finally {
    if (server)
      await page.request.delete(`/v1/servers/${server.id}`, {
        headers: { 'Project-ID': server.project },
      })
    if (hook) await page.request.delete(`/v1/admin/webhooks/${hook}`)
    // Saved settings also turn verification on, so never leave them behind for other projects.
    expect((await page.request.delete('/v1/admin/settings/email')).ok()).toBe(true)
    await page.context().close()
    await catcher.close()
    tool.close()
  }
})
