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
import { addFromStore, adminState } from './helpers'

const harness = JSON.parse(process.env.NEBLA_E2E_HARNESS ?? '{}') as { fail_checksum: string }

// eslint-disable-next-line no-empty-pattern -- Playwright fixtures must destructure their first argument.
test.use({ storageState: async ({}, use) => use(adminState()) })

test('failed build can be retried', async ({ page, request }) => {
  await page.goto('/admin/os-images')
  const cell = (state: string) =>
    page.getByRole('button', { name: `Debian 13 in home: ${state}. Show details` })

  const tab = (name: string) =>
    page.getByRole('navigation', { name: 'OS image sections' }).getByRole('link', { name })

  // The first run left it ready, so remove it to add it afresh.
  await cell('Ready').click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByRole('heading', { name: 'Nothing installed yet' })).toBeVisible({
    timeout: 60_000,
  })
  // Its row is gone, so focus moves to what replaced it.
  await expect(page.getByRole('link', { name: 'Open the store' })).toBeFocused()

  expect((await request.post(harness.fail_checksum)).status()).toBe(204)
  await tab('Store').click()
  await addFromStore(page, 'Debian')
  await tab('Installed').click()
  await expect(cell('Failed')).toBeVisible({ timeout: 60_000 })

  await cell('Failed').click()
  const popover = page.getByRole('dialog')
  await expect(popover.getByText(/could not fetch the image checksum list/)).toBeVisible()
  await popover.getByRole('button', { name: 'Retry' }).click()
  await expect(cell('Ready')).toBeVisible({ timeout: 60_000 })
})
