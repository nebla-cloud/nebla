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

/// <reference lib="dom" />
import { AxeBuilder } from '@axe-core/playwright'
import { expect, test, type Locator, type Page } from '@playwright/test'
import { adminState, serverHeader } from './helpers'
import { fakeConsole } from './rfb'

test.describe.configure({ mode: 'serial' })
test.use({
  // eslint-disable-next-line no-empty-pattern -- Playwright fixtures must destructure their first argument.
  storageState: async ({}, use) => use(adminState()),
  viewport: { width: 360, height: 740 },
  isMobile: true,
  hasTouch: true,
})

let serverPath = ''
const name = 'phone-made-server-with-a-long-name'

// Visits paths a few at a time, each in a tab of its own.
async function visit(
  page: Page,
  paths: string[],
  check: (tab: Page, path: string) => Promise<void>,
) {
  const queue = [...paths]
  const work = async () => {
    const tab = await page.context().newPage()
    for (let path = queue.shift(); path; path = queue.shift()) {
      await tab.goto(path)
      await expect(tab.getByRole('heading').first()).toBeVisible()
      await tab.waitForLoadState('networkidle')
      await check(tab, path)
    }
    await tab.close()
  }
  await Promise.all(Array.from({ length: 4 }, work))
}

async function openMenu(page: Page, label: string): Promise<Locator> {
  await page.getByRole('button', { name: 'Open menu' }).tap()
  const menu = page.getByRole('dialog', { name: label })
  await expect(menu).toBeVisible()
  return menu
}

async function menuPaths(page: Page, label: string): Promise<string[]> {
  const menu = await openMenu(page, label)
  const links = await menu.getByRole('navigation').getByRole('link').all()
  return Promise.all(links.map(async (l) => (await l.getAttribute('href'))!))
}

// Sideways scrolling, controls too small to tap, and fields small enough that iOS zooms in on them.
async function layoutProblems(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const out: string[] = []
    const { scrollWidth, clientWidth } = document.documentElement
    if (scrollWidth > clientWidth) out.push(`page is ${scrollWidth}px wide`)
    const shown = (e: Element) => {
      const { width, height } = e.getBoundingClientRect()
      return width > 1 && height > 1 && getComputedStyle(e).visibility !== 'hidden'
    }
    const label = (e: Element) =>
      (e.getAttribute('aria-label') || e.textContent || e.getAttribute('name') || '').trim()
    for (const e of document.querySelectorAll('button:not([role=switch], [role=checkbox])')) {
      const { width, height } = e.getBoundingClientRect()
      if (shown(e) && (width < 30 || height < 30))
        out.push(`"${label(e)}" is ${Math.round(width)}x${Math.round(height)}`)
    }
    const fields = 'input:not([type=checkbox], [type=radio], [type=file]), select, textarea'
    for (const e of document.querySelectorAll(fields)) {
      const size = parseFloat(getComputedStyle(e).fontSize)
      if (shown(e) && size < 16) out.push(`field "${label(e)}" has ${size}px text`)
    }
    return out
  })
}

async function expectAccessible(page: Page) {
  const { violations } = await new AxeBuilder({ page }).analyze()
  const major = violations.filter(({ impact }) => impact === 'serious' || impact === 'critical')
  expect(major.map(({ id, nodes }) => [id, nodes.map(({ target }) => target)])).toEqual([])
}

async function expectSheet(page: Page, dialog: Locator) {
  await expect
    .poll(async () => {
      const box = (await dialog.boundingBox())!
      return [box.x, box.width, Math.round(box.y + box.height)]
    })
    .toEqual([0, 360, 740])
  // The sheet clips what doesn't fit, so the page itself never gets wider.
  const wide = await dialog.evaluate((e) =>
    [e, ...e.querySelectorAll('*')]
      .filter((x) => x.clientWidth > 1 && x.scrollWidth > x.clientWidth + 1)
      .filter((x) => getComputedStyle(x).textOverflow !== 'ellipsis')
      .map((x) => x.textContent),
  )
  expect(wide).toEqual([])
  expect(await layoutProblems(page)).toEqual([])
}

test('create a server from the menu', async ({ page }) => {
  await page.goto('/projects')
  await page.getByRole('link', { name: /^Home lab/ }).tap()
  await expect(page).toHaveURL(/\/p\/\d+\/servers$/)
  const menu = await openMenu(page, 'Project menu')
  await menu.getByRole('link', { name: 'Servers' }).tap()
  await expect(menu).toBeHidden()

  await page.getByRole('link', { name: 'Create server' }).first().tap()
  const bar = page.getByRole('complementary', { name: 'Summary' })
  const more = bar.locator('[aria-controls="create-summary-details"]')
  const field = bar.locator('input[name=name]')
  await expect(field).toBeHidden()
  await more.tap()
  await expect(bar.getByRole('heading', { name: 'Summary' })).toBeVisible()
  await field.fill(name)
  await expectAccessible(page)
  expect(await layoutProblems(page)).toEqual([])
  await more.tap()
  await expect(field).toBeHidden()
  await expect(more).toContainText(name)

  // The bar never covers the end of the form.
  await page.evaluate(() => scrollTo(0, document.body.scrollHeight))
  const last = (await page.getByRole('button', { name: 'Add user data' }).boundingBox())!
  expect(last.y + last.height).toBeLessThanOrEqual((await bar.boundingBox())!.y)

  await bar.getByRole('button', { name: 'Create server' }).tap()
  await expect(page).toHaveURL(/\/p\/\d+\/servers\/\d+$/)
  serverPath = new URL(page.url()).pathname
  await expect(serverHeader(page).getByText('Running', { exact: true })).toBeVisible({
    timeout: 60_000,
  })
})

test('every page fits a phone', async ({ page }) => {
  await page.goto(serverPath)
  const tabs = page.getByRole('navigation', { name: 'Server sections' }).getByRole('link')
  await expect(tabs.first()).toBeVisible()
  const paths = await Promise.all(
    (await tabs.all()).map(async (t) => (await t.getAttribute('href'))!),
  )
  paths.push(...(await menuPaths(page, 'Project menu')), `${serverPath.replace(/\d+$/, '')}new`)
  await page.goto('/admin/users')
  paths.push(...(await menuPaths(page, 'Admin menu')), '/projects', '/account')
  paths.push('/admin/os-images/store') // A tab, so no menu links to it.

  // Every list row's own page, as far as one exists.
  const lists = paths.filter((p) => /^\/(p\/\d+|admin)\/[a-z-]+$/.test(p))
  const details = new Set<string>()
  await visit(page, lists, async (tab, list) => {
    const hrefs = await tab
      .locator('main a')
      .evaluateAll((links) => links.map((a) => a.getAttribute('href') ?? ''))
    const row = hrefs.find((href) => href.startsWith(`${list}/`) && /\/\d+$/.test(href))
    if (row && !paths.includes(row)) details.add(row)
    expect.soft(await layoutProblems(tab), list).toEqual([])
  })
  const rest = paths.filter((p) => !lists.includes(p)).concat([...details])
  await visit(page, rest, async (tab, path) => {
    expect.soft(await layoutProblems(tab), path).toEqual([])
  })
  // Guards against the menus or rows not being found, which would leave nothing to check.
  expect(lists.length).toBeGreaterThan(20)
})

test('server tabs, power and dialogs', async ({ page }) => {
  await page.goto(serverPath)
  await page.getByRole('button', { name: 'Reboot' }).tap()
  await expect(page.getByText(`${name} rebooted`, { exact: true })).toBeVisible({ timeout: 60_000 })

  // The current tab is scrolled into view.
  await page.goto(`${serverPath}/activity`)
  await expect(page.getByRole('link', { name: 'Activity', exact: true })).toBeInViewport({
    ratio: 0.9,
  })

  await page.getByRole('button', { name: 'Protection' }).tap()
  const dialog = page.getByRole('dialog')
  await expectSheet(page, dialog)
  await expectAccessible(page)
  await dialog.getByRole('button', { name: 'Cancel' }).tap()
  await expect(dialog).toBeHidden()
})

test('console keyboard', async ({ page }) => {
  const { keys } = await fakeConsole(page)
  await page.goto(`${serverPath}/console`)
  await expect(page.getByText('Connected', { exact: true })).toBeVisible()
  await expectAccessible(page)

  const keyboard = page.getByRole('button', { name: 'Keyboard' })
  const field = page.getByLabel('Type into the console')
  await keyboard.tap()
  await expect(field).toBeFocused()
  await expect(keyboard).toHaveAttribute('aria-pressed', 'true')
  keys.length = 0
  await page.keyboard.insertText('ls')
  await page.keyboard.press('Backspace')
  await page.getByRole('button', { name: 'Tab', exact: true }).tap()
  const ctrl = page.getByRole('button', { name: 'Ctrl', exact: true })
  await ctrl.tap()
  await expect(ctrl).toHaveAttribute('aria-pressed', 'true')
  await page.keyboard.insertText('c')
  await expect(ctrl).toHaveAttribute('aria-pressed', 'false')
  // Tapping the extra keys leaves the phone's keyboard open.
  await expect(field).toBeFocused()

  const tap = (keysym: number): [number, boolean][] => [
    [keysym, true],
    [keysym, false],
  ]
  await expect
    .poll(() => keys)
    .toEqual([
      ...tap(0x6c),
      ...tap(0x73),
      ...tap(0xff08),
      ...tap(0xff09),
      [0xffe3, true],
      ...tap(0x63),
      [0xffe3, false],
    ])
  expect(await layoutProblems(page)).toEqual([])
  await keyboard.tap()
  await expect(field).not.toBeFocused()
})

test('edit firewall rules', async ({ page }) => {
  await page.goto(`${serverPath.replace(/servers\/\d+$/, '')}firewalls`)
  await page.getByRole('button', { name: 'Create firewall' }).first().tap()
  const dialog = page.getByRole('dialog')
  await expectSheet(page, dialog)
  await dialog.locator('input[name=name]').fill('phone-firewall')
  await dialog.getByRole('button', { name: 'Create firewall' }).tap()
  await expect(page).toHaveURL(/\/firewalls\/\d+$/)

  await page.getByRole('button', { name: 'Add inbound rule' }).tap()
  const n = (await page.getByLabel(/^Protocol, Inbound rule/).count()) - 1
  await page.locator(`input[name=in-${n}-port]`).fill('8000-9000')
  await page.locator(`input[name=in-${n}-ips]`).fill('203.0.113.0/24')
  await expect(page.getByText('Port', { exact: true }).last()).toBeVisible()
  expect(await layoutProblems(page)).toEqual([])
  await expectAccessible(page)
  await page.getByRole('button', { name: 'Save rules' }).tap()
  await expect(page.getByText('Rules saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(page.locator(`input[name=in-${n}-port]`)).toHaveValue('8000-9000')

  await page.getByRole('button', { name: 'Delete' }).tap()
  await page.getByRole('dialog').getByRole('textbox').fill('phone-firewall')
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /Delete/ })
    .tap()
  await expect(page).toHaveURL(/\/firewalls$/)
})

test('search', async ({ page }) => {
  await page.goto(serverPath.replace(/\/\d+$/, ''))
  await page.getByRole('button', { name: 'Search' }).tap()
  const dialog = page.getByRole('dialog', { name: 'Search' })
  await dialog.locator('input').fill('phone-made')
  await expect(dialog.getByRole('option', { name })).toBeVisible()
  expect(await layoutProblems(page)).toEqual([])
  // Results stay above the phone's keyboard.
  expect((await dialog.boundingBox())!.y).toBeLessThan(20)
  await dialog.getByRole('option', { name }).tap()
  await expect(page).toHaveURL(new RegExp(`${serverPath}$`))
})

test('delete the server', async ({ page }) => {
  await page.goto(serverPath)
  await page.getByRole('button', { name: 'Delete server' }).tap()
  const confirm = page.getByRole('dialog')
  await expectSheet(page, confirm)
  await confirm.locator('input[name=confirm_name]').fill(name)
  await confirm.getByRole('button', { name: 'Delete server' }).tap()
  await expect(page).toHaveURL(/\/p\/\d+\/servers$/, { timeout: 60_000 })
})
