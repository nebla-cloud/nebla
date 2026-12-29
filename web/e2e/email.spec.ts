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
import { adminPage } from './helpers'
import { plainText, resetLink, startSmtpCatcher } from './smtp'

const PASSWORD = 'correct-horse-battery'
const NEW_PASSWORD = 'a-brand-new-passphrase'

test('email: save settings, test mail, reset a password, remove settings', async ({ browser }) => {
  // First, so a catcher that can't start leaves no contexts open.
  const catcher = await startSmtpCatcher()
  const admin = await adminPage(browser)
  const ctx = await browser.newContext()
  const email = 'forgetful@example.test'
  try {
    // Created before email is set up, so verification never applies to this user.
    const made = await admin.request.post('/v1/admin/users', {
      data: { email, password: PASSWORD, name: 'Forgetful' },
    })
    expect(made.status()).toBe(201)

    await admin.goto('/admin/settings/email')
    await expect(admin.getByText("Email isn't set up", { exact: false })).toBeVisible()
    await admin.locator('input[name=host]').fill('127.0.0.1')
    await admin.locator('select[name=security]').selectOption({ label: 'None' })
    await admin.locator('input[name=port]').fill(String(catcher.port))
    await admin.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(admin.getByText('Email settings saved', { exact: true })).toBeVisible()
    await expect(admin.getByText('Using the settings saved here.')).toBeVisible()

    await admin.getByRole('button', { name: 'Send test email' }).click()
    await expect(
      admin.getByText('Test email sent to admin@example.test', { exact: true }),
    ).toBeVisible()
    await expect.poll(() => catcher.messages.some((m) => m.to === 'admin@example.test')).toBe(true)

    // With email set up, a keyless server's root password is mailed, not shown.
    await admin.goto('/projects')
    await admin.getByRole('link', { name: /^Home lab/ }).click()
    await admin.getByRole('link', { name: 'Create server' }).first().click()
    await expect(admin.getByText('you will receive the root password via email.')).toBeVisible()
    await admin.getByRole('button', { name: 'Create server' }).click()
    await expect(admin).toHaveURL(/\/p\/\d+\/servers\/\d+$/)
    await expect(
      admin.getByText("We'll email the root password when the server is ready", { exact: true }),
    ).toBeVisible()
    await expect(admin.getByRole('dialog')).toHaveCount(0)
    const name = (await admin.getByRole('heading', { level: 1 }).textContent())!.trim()
    const ready = () =>
      catcher.messages
        .map((m) => plainText(m.data))
        .find((text) => text.includes(`Your server ${name} is ready`))
    await expect.poll(ready, { timeout: 90_000 }).toMatch(/Password:?\s+\S{8,}/)
    await admin.goto('/admin/settings/email')

    const page = await ctx.newPage()
    await page.goto('/login')
    await page.getByRole('link', { name: 'Forgot password?' }).click()
    await expect(page.getByRole('heading', { name: 'Forgot your password?' })).toBeVisible()
    await page.locator('input[name=email]').fill(email)
    await page.getByRole('button', { name: 'Send reset link' }).click()
    await expect(page.getByText("If that email has an account, we've sent a link.")).toBeVisible()

    await expect.poll(() => resetLink(catcher, email)).toBeTruthy()
    await page.goto(resetLink(catcher, email)!)
    await expect(page.getByRole('heading', { name: 'Choose a new password' })).toBeVisible()
    await page.locator('input[name=password]').fill(NEW_PASSWORD)
    await page.getByRole('button', { name: 'Change password' }).click()
    await expect(page).toHaveURL(/\/login/)
    await expect(
      page.getByText('Password changed. Log in with your new password.', { exact: true }),
    ).toBeVisible()

    // The link works once.
    await page.goto(resetLink(catcher, email)!)
    await page.locator('input[name=password]').fill(`${NEW_PASSWORD}-again`)
    await page.getByRole('button', { name: 'Change password' }).click()
    await expect(page.getByText('This link has expired or was already used.')).toBeVisible()

    await page.goto('/login')
    await page.locator('input[name=email]').fill(email)
    await page.locator('input[name=password]').fill(NEW_PASSWORD)
    await page.getByRole('button', { name: 'Log in', exact: true }).click()
    await expect(page).not.toHaveURL(/\/login/)

    await admin.getByRole('button', { name: 'Remove email settings' }).click()
    await admin.getByRole('dialog').getByRole('button', { name: 'Remove email settings' }).click()
    await expect(admin.getByText('Email settings removed', { exact: true })).toBeVisible()
    await expect(admin.getByText("Email isn't set up", { exact: false })).toBeVisible()

    // With no email, the login page offers no reset.
    await page.context().clearCookies()
    await page.goto('/login')
    await expect(page.getByRole('button', { name: 'Log in', exact: true })).toBeVisible()
    await expect(page.getByRole('link', { name: 'Forgot password?' })).toHaveCount(0)
  } finally {
    // Saved settings also turn verification on, so never leave them behind for other projects.
    const removed = await admin.request.delete('/v1/admin/settings/email')
    expect(removed.ok()).toBeTruthy()
    await ctx.close()
    await admin.context().close()
    await catcher.close()
  }
})
