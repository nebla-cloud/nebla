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

import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { adminPage, createServer, expectNoLeaks } from './helpers'

const EMAIL = 'audited@example.test'

test('audit log: see who deleted a server, filter by them and export it', async ({ browser }) => {
  const owner = await adminPage(browser)
  const memberCtx = await browser.newContext()
  try {
    await owner.goto('/projects')
    await owner.getByRole('link', { name: /^Home lab/ }).click()
    const name = await createServer(owner)
    const [, projectId, serverId] = /\/p\/(\d+)\/servers\/(\d+)$/.exec(owner.url())!
    const invited = await owner.request.post(`/v1/projects/${projectId}/invites`, {
      data: { email: EMAIL, role: 'member' },
    })
    expect(invited.status()).toBe(201)
    const { invite_url } = (await invited.json()) as { invite_url: string }

    const member = await memberCtx.newPage()
    await member.goto(invite_url)
    await member.locator('input[name=name]').fill('Audited')
    await member.locator('input[name=password]').fill('correct-horse-battery')
    await member.getByRole('button', { name: 'Create account and join' }).click()
    await expect(member).toHaveURL(new RegExp(`/p/${projectId}/servers$`))
    const nav = member.getByRole('navigation')
    await expect(nav.getByRole('link', { name: 'Activity' })).toBeVisible()
    await expect(nav.getByRole('link', { name: 'Audit log' })).toHaveCount(0)
    await member.goto(`/p/${projectId}/audit-log`)
    await expect(member.getByRole('heading', { name: "We can't find that page" })).toBeVisible()
    const deleted = await member.request.delete(`/v1/servers/${serverId}`, {
      headers: { 'Project-ID': projectId! },
    })
    expect(deleted.ok()).toBe(true)

    await owner.getByRole('navigation').getByRole('link', { name: 'Audit log' }).click()
    await owner.getByLabel('Filter by person').selectOption({ label: EMAIL })
    await owner.getByLabel('Filter by event').selectOption({ label: 'Servers' })
    const row = owner.getByRole('listitem').filter({ hasText: `Deleted server ${name}` })
    await expect(async () => {
      await owner.reload()
      await expect(row).toBeVisible({ timeout: 2_000 })
    }).toPass({ timeout: 60_000 })
    await expect(row).toContainText(EMAIL)
    await expect(owner.getByText(`Created server ${name}`)).toHaveCount(0)
    await expectNoLeaks(owner)

    await owner.getByRole('button', { name: 'Export' }).click()
    const download = owner.waitForEvent('download')
    await owner.getByRole('menuitem', { name: 'CSV' }).click()
    const file = await download
    expect(file.suggestedFilename()).toMatch(/^nebla-audit-\d{4}-\d\d-\d\d\.csv$/)
    const csv = readFileSync(await file.path(), 'utf8')
      .trim()
      .split('\n')
    expect(csv[0]).toMatch(/^id,created_at,event,outcome,/)
    expect(csv.slice(1).every((l) => l.includes(EMAIL))).toBe(true)
    expect(csv.some((l) => l.includes('server.delete,succeeded') && l.includes(name))).toBe(true)

    await owner.goto('/admin/audit-log?type=exports')
    await expect(owner.getByText('Exported the audit log').first()).toBeVisible()
  } finally {
    await memberCtx.close()
    await owner.context().close()
  }
})
