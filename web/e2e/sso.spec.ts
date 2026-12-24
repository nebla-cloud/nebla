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

import { expect, test, type Page } from '@playwright/test'
import { adminPage, login } from './helpers'

const PASSWORD = 'correct-horse-battery'
const harness = () =>
  JSON.parse(process.env.NEBLA_E2E_HARNESS!) as {
    sso: { issuer: string; client_id: string; secret: string }
    sso_user: string
  }

async function signInAs(page: Page, sub: string, email: string, name: string) {
  const res = await page.request.post(harness().sso_user, {
    data: { sub, email, name, email_verified: true },
  })
  expect(res.status()).toBe(204)
}

test('single sign-on: set it up, new and existing accounts, only SSO', async ({ browser }) => {
  const admin = await adminPage(browser)
  const newcomer = await (await browser.newContext()).newPage()
  const member = await (await browser.newContext()).newPage()
  const button = (page: Page) => page.getByRole('link', { name: 'Continue with Test ID' })
  try {
    const made = await admin.request.post('/v1/admin/users', {
      data: { email: 'sso-member@example.test', password: PASSWORD, name: 'Sso Member' },
    })
    expect(made.status()).toBe(201)

    await admin.goto('/admin/settings/sign-in')
    const { issuer, client_id, secret } = harness().sso
    await admin.getByLabel('Button name').fill('Test ID')
    await admin.getByLabel('Provider address').fill(issuer)
    await admin.getByLabel('Client ID').fill(client_id)
    await admin.getByLabel('Client secret').fill(secret)
    await expect(admin.getByRole('switch', { name: 'Only allow single sign-on' })).toBeDisabled()
    await admin.getByRole('button', { name: 'Save single sign-on' }).click()
    await expect(admin.getByText('Single sign-on saved', { exact: true })).toBeVisible()

    // Someone new gets an account and lands where they were going.
    await signInAs(newcomer, 'new-1', 'sso-new@example.test', 'Sso New')
    await newcomer.goto('/account')
    await button(newcomer).click()
    await expect(newcomer).toHaveURL(/\/account$/)
    await expect(newcomer.getByRole('main').getByText('sso-new@example.test')).toBeVisible()
    await newcomer.getByRole('button', { name: 'Password', exact: true }).click()
    await expect(newcomer.getByRole('heading', { name: 'No password yet' })).toBeVisible()

    // Someone with an account confirms it once.
    await signInAs(member, 'member-1', 'sso-member@example.test', 'Sso Member')
    await member.goto('/login')
    await button(member).click()
    await expect(member.getByRole('heading', { name: 'Connect your account' })).toBeVisible()
    await member.getByLabel('Nebla password').fill(PASSWORD)
    await member.getByRole('button', { name: 'Connect and continue' }).click()
    await expect(member).toHaveURL(/\/projects/)
    await member.context().clearCookies()
    await member.goto('/login')
    await button(member).click()
    await expect(member).toHaveURL(/\/projects/)

    await admin.reload()
    await admin.getByRole('switch', { name: 'Only allow single sign-on' }).click()
    await admin.getByRole('button', { name: 'Save single sign-on' }).click()
    await expect(admin.getByText('Single sign-on saved', { exact: true })).toBeVisible()
    await member.context().clearCookies()
    await member.goto('/login')
    await expect(button(member)).toBeVisible()
    await expect(member.locator('input[name=password]')).toHaveCount(0)
    await member.getByRole('button', { name: 'Admin sign-in' }).click()
    await member.locator('input[name=email]').fill('sso-member@example.test')
    await member.locator('input[name=password]').fill(PASSWORD)
    await member.getByRole('button', { name: 'Log in', exact: true }).click()
    await expect(member.getByText('This panel only allows single sign-on.')).toBeVisible()
  } finally {
    expect((await admin.request.delete('/v1/admin/settings/sso')).status()).toBe(204)
    for (const p of [newcomer, member, admin]) await p.context().close()
  }
  const after = await (await browser.newContext()).newPage()
  await login(after, 'sso-member@example.test')
  await after.context().close()
})
