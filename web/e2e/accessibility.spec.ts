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

import { AxeBuilder } from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { adminPage, adminState, createServer } from './helpers'
import { startSmtpCatcher } from './smtp'

async function checkAccessibility(page: Page) {
  const { violations } = await new AxeBuilder({ page }).analyze()
  const major = violations
    .filter(({ impact }) => impact === 'serious' || impact === 'critical')
    .map(({ id, nodes }) => ({ id, targets: nodes.map(({ target }) => target) }))
  expect.soft(major).toEqual([])
  expect(await page.evaluate('document.documentElement.scrollWidth <= innerWidth')).toBe(true)
}

// The page of the node a server is on.
async function nodeOf(admin: Page, serverId: number) {
  const { locations } = (await (await admin.request.get('/v1/admin/locations')).json()) as {
    locations: { id: number; nodes: { id: number; name: string }[] }[]
  }
  for (const location of locations) {
    for (const node of location.nodes) {
      const path = `/admin/locations/${location.id}/nodes/${node.id}`
      const list = (await (await admin.request.get(`/v1${path}/servers`)).json()) as {
        servers: { id: number }[]
      }
      if (list.servers.some((s) => s.id === serverId)) return { path, name: node.name }
    }
  }
  throw new Error('the server is on no node')
}

test('sign-in and password reset pages are accessible on desktop and mobile', async ({
  browser,
}) => {
  // Forgot password only exists once email is set up. Saved settings also turn on verification, so remove them after.
  const admin = await adminPage(browser)
  const catcher = await startSmtpCatcher()
  try {
    const saved = await admin.request.put('/v1/admin/settings/email', {
      data: { host: '127.0.0.1', port: catcher.port, security: 'none', username: '', from: '' },
    })
    expect(saved.ok()).toBeTruthy()
    const pages = [
      { path: '/login', heading: 'Welcome back' },
      { path: '/forgot-password', heading: 'Forgot your password?' },
      { path: '/reset-password#token=not-a-real-token', heading: 'Choose a new password' },
    ]
    for (const colorScheme of ['light', 'dark'] as const) {
      const context = await browser.newContext({ colorScheme })
      try {
        const page = await context.newPage()
        for (const { path, heading } of pages) {
          await page.goto(path)
          await expect(page.getByRole('heading', { name: heading })).toBeVisible()
          for (const width of [1440, 360]) {
            await page.setViewportSize({ width, height: 844 })
            await checkAccessibility(page)
          }
        }
      } finally {
        await context.close()
      }
    }
  } finally {
    const removed = await admin.request.delete('/v1/admin/settings/email')
    expect(removed.ok()).toBeTruthy()
    await admin.context().close()
    await catcher.close()
  }
})

test('core pages have no serious or critical accessibility violations', async ({ browser }) => {
  const seed = await adminPage(browser)
  let serverName: string
  let detail: string
  let groupId: number
  let node: { path: string; name: string }
  try {
    await seed.goto('/projects')
    await seed.getByRole('link', { name: /^Home lab/ }).click()
    serverName = await createServer(seed)
    detail = new URL(seed.url()).pathname
    const hook = await seed.request.post('/v1/admin/webhooks', {
      data: { name: 'Local tool', url: 'http://127.0.0.1:9/x', topics: ['audit_log'] },
    })
    expect(hook.status()).toBe(201)
    const [, project, server] = /\/p\/(\d+)\/servers\/(\d+)$/.exec(detail)!
    const alert = await seed.request.post('/v1/alerts', {
      headers: { 'Project-ID': project! },
      data: {
        name: 'Busy',
        metric: 'server_cpu',
        limit: 90,
        for_minutes: 5,
        scope: 'all',
        remind: 'never',
        recipients: [],
        enabled: true,
      },
    })
    expect(alert.status()).toBe(201)
    const group = await seed.request.post('/v1/placement_groups', {
      headers: { 'Project-ID': project! },
      data: { name: 'web', labels: { env: 'prod' } },
    })
    expect(group.status()).toBe(201)
    groupId = ((await group.json()) as { placement_group: { id: number } }).placement_group.id
    node = await nodeOf(seed, Number(server))
    const { check_alerts } = JSON.parse(process.env.NEBLA_E2E_HARNESS!) as { check_alerts: string }
    const check = { server_id: Number(server), cpu: 0.97, minutes: 7 }
    expect((await seed.request.post(check_alerts, { data: check })).status()).toBe(204)
  } finally {
    await seed.context().close()
  }

  const servers = detail.replace(/\/\d+$/, '')
  const groups = servers.replace(/servers$/, 'placement-groups')
  const pages = [
    { path: '/projects', heading: 'Projects', ready: 'Recent activity' },
    { path: '/account', heading: 'Account settings', ready: 'Password' },
    { path: '/admin/users', heading: 'Users', ready: 'New user' },
    { path: servers, heading: 'Servers', ready: serverName },
    { path: detail, heading: serverName, ready: 'Recent activity' },
    { path: `${servers}/new`, heading: 'Create server', ready: 'Cloud-init' },
    { path: '/admin/locations', heading: 'Locations', ready: 'home' },
    { path: '/admin/os-images', heading: 'OS images', ready: 'Your own images' },
    { path: '/admin/os-images/store', heading: 'OS images', ready: 'Popular, long-term support' },
    { path: servers.replace(/servers$/, 'audit-log'), heading: 'Audit log', ready: 'Today' },
    { path: '/admin/audit-log', heading: 'Audit log', ready: 'Today' },
    {
      path: servers.replace(/servers$/, 'webhooks'),
      heading: 'Webhooks',
      ready: 'No webhooks yet',
    },
    { path: servers.replace(/servers$/, 'alerts'), heading: 'Alerts', ready: 'Active now' },
    { path: '/admin/alerts', heading: 'Alerts', ready: 'Active now' },
    { path: groups, heading: 'Placement groups', ready: 'web' },
    {
      path: `${groups}/${groupId}`,
      heading: 'web',
      ready: 'Servers in this group never share a host.',
    },
    { path: '/admin/webhooks', heading: 'Webhooks', ready: 'Local tool' },
    { path: node.path, heading: node.name, ready: serverName },
    { path: '/admin/settings/general', heading: 'Settings', ready: 'Keep entries for' },
    { path: '/admin/settings/email', heading: 'Settings', ready: 'Host' },
    { path: '/admin/settings/sign-in', heading: 'Settings', ready: 'Allowed email domains' },
  ]

  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      for (const viewport of [
        { width: 1440, height: 1000 },
        { width: 360, height: 844 },
      ]) {
        await page.setViewportSize(viewport)
        for (const { path, heading, ready } of pages) {
          await test.step(`${path} at ${viewport.width} in ${colorScheme}`, async () => {
            await page.goto(path)
            await expect(
              page.getByRole('heading', { name: heading, level: 1, exact: true }),
            ).toBeVisible()
            await expect(page.getByText(ready, { exact: true }).first()).toBeVisible()
            const html = expect(page.locator('html'))
            if (colorScheme === 'dark') await html.toHaveClass(/\bdark\b/)
            else await html.not.toHaveClass(/\bdark\b/)
            await checkAccessibility(page)
          })
        }
      }
    } finally {
      await context.close()
    }
  }
})

test('add system dialog is accessible on desktop and mobile', async ({ browser }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      await page.goto('/admin/os-images/store')
      await page.getByRole('button', { name: 'Add Ubuntu' }).click()
      const dialog = page.getByRole('dialog', { name: 'Add Ubuntu' })
      await expect(dialog.getByRole('radio', { name: '24.04' })).toBeChecked()
      // Contrast is wrong while the dialog still fades in.
      await dialog.evaluate((d) => Promise.all(d.getAnimations().map((a) => a.finished)))
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
    } finally {
      await context.close()
    }
  }
})

test('move dialog is accessible on desktop and mobile', async ({ browser }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      await page.goto('/admin/locations')
      await page.getByRole('main').getByRole('link', { name: /^home/ }).first().click()
      await page.getByRole('link', { name: 'pve1', exact: true }).click()
      await expect(page.getByRole('heading', { level: 1, name: 'pve1' })).toBeVisible()
      let move = page.getByRole('button', { name: /^Move / }).first()
      const empty = page.getByText('No servers on this node.')
      await expect(move.or(empty)).toBeVisible()
      if (await empty.isVisible()) {
        await page.goBack()
        await page.getByRole('link', { name: 'pve2', exact: true }).click()
        move = page.getByRole('button', { name: /^Move / }).first()
      }
      await move.click()
      const dialog = page.getByRole('dialog')
      await expect(dialog.getByText('Move to', { exact: true })).toBeVisible()
      // Contrast is wrong while the dialog still fades in.
      await dialog.evaluate((d) => Promise.all(d.getAnimations().map((a) => a.finished)))
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
    } finally {
      await context.close()
    }
  }
})

test('emptying a node is accessible on desktop and mobile', async ({ browser }) => {
  const server = (name: string, how: string, o = {}) => ({
    id: 1,
    name,
    project: { id: 1, name: 'Home lab' },
    memory_mb: 2048,
    how,
    firewall: false,
    wait: false,
    node: how === 'blocked' ? '' : 'pve2',
    reason: '',
    notes: [],
    ...o,
  })
  const item = (name: string, state: string, reason = '') => ({
    server_id: 1,
    name,
    project: 'Home lab',
    state,
    reason,
    since: '2026-12-27T08:00:00Z',
    to: state === 'moving' ? 'pve2' : '',
  })
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      let run: object | null = null
      await page.route('**/nodes/*/empty', (r) =>
        r.fulfill({
          json: {
            servers: [
              server('web-1', 'live', { notes: ['Its snapshot stays on pve1.'] }),
              server('web-2', 'live', { firewall: true }),
              server('db-1', 'restart', { reason: 'different CPU model' }),
              server('busy-1', 'blocked', { wait: true, reason: 'Another action is running' }),
              server('files-1', 'blocked', { reason: 'It is in rescue mode' }),
            ],
            targets: ['pve2'],
            snapshots: 2,
            volumes: 0,
            templates: 1,
            other_guests: 1,
            reason: '',
          },
        }),
      )
      await page.route('**/nodes/*/empty/run', (r) => r.fulfill({ json: { run } }))
      await page.goto('/admin/locations')
      await page.getByRole('main').getByRole('link', { name: /^home/ }).first().click()
      await page.getByRole('link', { name: 'pve1', exact: true }).click()
      await page.getByRole('button', { name: 'Empty node' }).click()
      const dialog = page.getByRole('dialog')
      await expect(dialog.getByText('busy-1: Another action is running.')).toBeVisible()
      await dialog.evaluate((d) => Promise.all(d.getAnimations().map((a) => a.finished)))
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
      run = {
        id: 1,
        node: 'pve1',
        status: 'running',
        reason: 'pve1 is not online',
        restart: true,
        firewall: '',
        started_by: 'admin@example.test',
        started: '2026-12-27T08:00:00Z',
        finished: null,
        items: [
          item('web-1', 'moving'),
          item('busy-1', 'waiting', 'Another action is running'),
          item('db-1', 'failed', 'The copy failed'),
        ],
      }
      await page.reload()
      await expect(page.getByTestId('empty-run')).toContainText('0 of 3 moved')
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
    } finally {
      await context.close()
    }
  }
})

test('alert form is accessible on desktop and mobile', async ({ browser }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      await page.goto('/projects')
      await page.getByRole('link', { name: /^Home lab/ }).click()
      await page.getByRole('navigation').getByRole('link', { name: 'Alerts', exact: true }).click()
      await page.getByRole('button', { name: 'Add alert' }).click()
      const form = page.getByRole('dialog')
      await expect(form.getByText('admin@example.test')).toBeVisible()
      await form.getByLabel('Custom').check()
      await form.getByLabel('With a label').check()
      await form.getByRole('button', { name: 'Add alert' }).click()
      await expect(form.getByText('Enter a name.')).toBeVisible()
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
    } finally {
      await context.close()
    }
  }
})

test('admin alert form is accessible on desktop and mobile', async ({ browser }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      await page.goto('/admin/alerts')
      await page.getByRole('button', { name: 'Add alert' }).click()
      const form = page.getByRole('dialog')
      await expect(form.getByText('admin@example.test')).toBeVisible()
      await form.getByLabel('Choose').check()
      await expect(form.getByLabel('pve1 (home)')).toBeVisible()
      await form.getByRole('button', { name: 'Add alert' }).click()
      await expect(form.getByText('Choose at least one node.')).toBeVisible()
      for (const width of [1440, 360]) {
        await page.setViewportSize({ width, height: 844 })
        await checkAccessibility(page)
      }
    } finally {
      await context.close()
    }
  }
})

test('webhook form, deliveries and secret are accessible', async ({ browser }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    const context = await browser.newContext({ colorScheme, storageState: adminState() })
    try {
      const page = await context.newPage()
      await page.goto('/admin/webhooks')
      const more = page.getByRole('button', { name: 'More actions for Local tool' })
      await more.click()
      await page.getByRole('menuitem', { name: 'Send test' }).click()
      await expect(page.getByText(/^Waiting to retry at/).first()).toBeVisible()
      await expect(page.getByRole('menu')).toHaveCount(0)
      await checkAccessibility(page)

      await page.getByRole('button', { name: 'Add webhook' }).click()
      const form = page.getByRole('dialog')
      await form.getByLabel('Only these').check()
      await form.getByRole('button', { name: 'Add webhook' }).click()
      await expect(form.getByText('Choose at least one.')).toBeVisible()
      await checkAccessibility(page)
      await form.getByRole('button', { name: 'Cancel' }).click()
      await expect(form).toHaveCount(0)

      await more.click()
      await page.getByRole('menuitem', { name: 'New secret' }).click()
      await page.getByRole('button', { name: 'Replace secret' }).click()
      await expect(page.getByLabel('Your signing secret')).toHaveValue(/^whsec_/)
      await expect(page.getByText('The old secret stops working at once')).toHaveCount(0)
      await checkAccessibility(page)
    } finally {
      await context.close()
    }
  }
})

test('single sign-on pages are accessible on desktop and mobile', async ({ browser }) => {
  const { sso, sso_user } = JSON.parse(process.env.NEBLA_E2E_HARNESS!) as {
    sso: { issuer: string; client_id: string; secret: string }
    sso_user: string
  }
  const admin = await adminPage(browser)
  try {
    const settings = {
      name: 'Test ID',
      issuer: sso.issuer,
      client_id: sso.client_id,
      client_secret: sso.secret,
      create_accounts: true,
      trust_email: false,
      only: false,
    }
    const saved = await admin.request.put('/v1/admin/settings/sso', { data: settings })
    expect(saved.ok()).toBeTruthy()
    const me = (await (await admin.request.get('/v1/me')).json()) as { email: string }
    const as = { sub: 'a11y', email: me.email, name: 'A', email_verified: true }
    expect((await admin.request.post(sso_user, { data: as })).ok()).toBeTruthy()
    for (const colorScheme of ['light', 'dark'] as const) {
      const context = await browser.newContext({ colorScheme })
      try {
        const page = await context.newPage()
        // Leaves the page that asks to connect the existing account.
        await page.goto('/v1/auth/sso/start')
        for (const { path, heading } of [
          { path: '/sso/connect', heading: 'Connect your account' },
          { path: '/login?sso_error=sso_failed', heading: 'Welcome back' },
        ]) {
          await page.goto(path)
          await expect(page.getByRole('heading', { name: heading })).toBeVisible()
          for (const width of [1440, 360]) {
            await page.setViewportSize({ width, height: 844 })
            await checkAccessibility(page)
          }
        }
      } finally {
        await context.close()
      }
    }
  } finally {
    expect((await admin.request.delete('/v1/admin/settings/sso')).ok()).toBeTruthy()
    await admin.context().close()
  }
})
