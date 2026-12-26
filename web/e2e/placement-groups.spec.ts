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
import { adminState, expectNoLeaks, serverHeader } from './helpers'

// eslint-disable-next-line no-empty-pattern -- Playwright fixtures must destructure their first argument.
test.use({ storageState: async ({}, use) => use(adminState()) })

test('fill a placement group, get refused, leave it and delete it', async ({ page }) => {
  test.setTimeout(300_000)
  const nav = page.getByRole('complementary', { name: 'Project menu' })
  await page.goto('/projects')
  await page.getByRole('link', { name: /^Home lab/ }).click()
  await nav.getByRole('link', { name: 'Placement groups', exact: true }).click()
  await expect(page.getByText('No placement groups yet')).toBeVisible()

  await page.getByRole('button', { name: 'Create group' }).click()
  const form = page.getByRole('dialog')
  await form.locator('input[name=name]').fill('db')
  await form.getByRole('button', { name: 'Create group' }).click()
  await expect(page).toHaveURL(/\/p\/\d+\/placement-groups\/\d+$/)
  const groupPath = new URL(page.url()).pathname
  await expect(page.getByText('No servers in this group yet.')).toBeVisible()
  const serversPath = groupPath.replace(/placement-groups.*/, 'servers')

  async function create(name: string) {
    await page.goto(`${serversPath}/new`)
    await page.locator('select[name=placement_group]').selectOption({ label: 'db' })
    await page
      .getByRole('complementary', { name: 'Summary' })
      .locator('input[name=name]')
      .fill(name)
    await page.getByRole('button', { name: 'Create server' }).click()
  }

  // The fake cluster has two hosts, so the group holds two servers.
  const made: string[] = []
  for (const name of ['db-1', 'db-2']) {
    await create(name)
    await expect(page).toHaveURL(/\/servers\/\d+$/)
    await expect(serverHeader(page).getByText('Running', { exact: true })).toBeVisible({
      timeout: 60_000,
    })
    made.push(new URL(page.url()).pathname)
  }
  await create('db-3')
  const full = 'Every host with room already has a server from this placement group.'
  await expect(page.getByRole('alert').filter({ hasText: full }).first()).toBeVisible()
  await expectNoLeaks(page)

  await page.goto(groupPath)
  await expect(page.getByRole('link', { name: 'db-1' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'db-2' })).toBeVisible()
  await expect(page.getByText('Servers in this group never share a host.')).toBeVisible()
  await expectNoLeaks(page)

  await page.goto(made[0]!)
  await page.getByRole('button', { name: 'Change group' }).click()
  await page.locator('select[name=placement_group]').selectOption({ label: 'None' })
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.locator('dt:text-is("Placement group") + dd')).toContainText('None')

  await page.goto(groupPath)
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete group' }).click()
  await expect(page.getByText('No placement groups yet')).toBeVisible()

  for (const path of made) {
    await page.goto(path)
    const name = (await page.getByRole('heading', { level: 1 }).textContent())!.trim()
    await page.getByRole('button', { name: 'Delete server' }).click()
    const confirm = page.getByRole('dialog')
    await confirm.locator('input[name=confirm_name]').fill(name)
    await confirm.getByRole('button', { name: 'Delete server' }).click()
    await expect(page).toHaveURL(/\/p\/\d+\/servers$/, { timeout: 60_000 })
  }
})
