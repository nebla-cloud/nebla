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

// eslint-disable-next-line no-empty-pattern -- Playwright fixtures must destructure their first argument.
test.use({ storageState: async ({}, use) => use(adminState()) })

test('a system is found in the store and added', async ({ page }) => {
  await page.goto('/admin/os-images/store')
  const search = page.getByRole('searchbox', { name: 'Search systems' })
  await search.fill('windows')
  await expect(page.getByText('No systems match "windows".')).toBeVisible()
  await search.fill('ubuntu')
  await expect(page.getByRole('article')).toHaveCount(1)

  await addFromStore(page, 'Ubuntu')
  // Nothing is left to add, so focus goes to the card instead of its disabled button.
  const card = page.getByRole('article', { name: 'Ubuntu' })
  await expect(card.getByRole('button', { name: 'Added Ubuntu' })).toBeDisabled()
  await expect(card).toBeFocused()

  await page.getByRole('link', { name: 'View installed' }).click()
  await expect(
    page.getByRole('button', { name: 'Ubuntu 24.04 in home: Ready. Show details' }),
  ).toBeVisible({ timeout: 60_000 })
})
