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

import { defineConfig, devices } from '@playwright/test'

export default defineConfig({
  testDir: 'e2e',
  globalSetup: './e2e/global-setup.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  timeout: 180_000,
  expect: { timeout: 15_000 },
  reporter: 'list',
  use: {
    baseURL: process.env.NEBLA_E2E_BASE_URL,
    trace: 'retain-on-failure',
    ...devices['Desktop Chrome'],
  },
  projects: [
    { name: 'first-run', testMatch: /first-run\.spec\.ts/ },
    // One admin password login for the suite; the per-email login limiter allows ten.
    {
      name: 'admin-session',
      testMatch: /admin-session\.setup\.ts/,
      dependencies: ['first-run'],
    },
    { name: 'catalog', testMatch: /catalog\.spec\.ts/, dependencies: ['admin-session'] },
    // Adds Ubuntu, which the specs after it build servers from.
    { name: 'os-store', testMatch: /os-store\.spec\.ts/, dependencies: ['catalog'] },
    {
      name: 'server-depth',
      testMatch: /server-depth\.spec\.ts/,
      dependencies: ['os-store'],
    },
    { name: 'firewalls', testMatch: /firewalls\.spec\.ts/, dependencies: ['server-depth'] },
    // Attaches a volume to the server server-depth leaves behind.
    { name: 'volumes', testMatch: /volumes\.spec\.ts/, dependencies: ['firewalls'] },
    // Backs up and restores the server server-depth leaves behind.
    { name: 'backups', testMatch: /backups\.spec\.ts/, dependencies: ['volumes'] },
    // Takes a snapshot of a fresh server, builds from it, restores and deletes it.
    { name: 'snapshots', testMatch: /snapshots\.spec\.ts/, dependencies: ['backups'] },
    // Assigns and moves a floating IP between the servers server-depth and firewalls leave behind.
    {
      name: 'floating-ips',
      testMatch: /floating-ips\.spec\.ts/,
      dependencies: ['snapshots'],
    },
    // Creates a network, joins two of the servers left behind, then detaches and deletes it.
    { name: 'networks', testMatch: /networks\.spec\.ts/, dependencies: ['floating-ips'] },
    // Fills a placement group with a server on each host, then removes the group and its servers.
    {
      name: 'placement-groups',
      testMatch: /placement-groups\.spec\.ts/,
      dependencies: ['networks'],
    },
    // Moves a server of its own to the other node, then empties a node, which moves what others left there.
    { name: 'moves', testMatch: /moves\.spec\.ts/, dependencies: ['placement-groups'] },
    // Reserves a primary IP and moves it between two servers it creates itself.
    {
      name: 'primary-ips',
      testMatch: /primary-ips\.spec\.ts/,
      dependencies: ['moves'],
    },
    // Needs the Home lab project that first-run creates; runs last so it can't disturb server specs.
    { name: 'people', testMatch: /people\.spec\.ts/, dependencies: ['primary-ips'] },
    // Creates a server and has a member delete it.
    { name: 'audit', testMatch: /audit\.spec\.ts/, dependencies: ['people'] },
    // Receives a panel webhook while it deletes a server of its own.
    { name: 'webhooks', testMatch: /webhooks\.spec\.ts/, dependencies: ['audit'] },
    // Puts a server of its own over a limit, with a test mail server.
    { name: 'alerts', testMatch: /alerts\.spec\.ts/, dependencies: ['webhooks'] },
    { name: 'enroll', testMatch: /enroll\.spec\.ts/, dependencies: ['alerts'] },
    { name: 'passkeys', testMatch: /passkeys\.spec\.ts/, dependencies: ['enroll'] },
    { name: 'admin', testMatch: /admin\.spec\.ts/, dependencies: ['passkeys'] },
    // Walks the panel at phone size and removes the server and firewall it creates.
    { name: 'mobile', testMatch: /mobile\.spec\.ts/, dependencies: ['admin'] },
    // Sets up a fake identity provider and removes it again.
    { name: 'sso', testMatch: /sso\.spec\.ts/, dependencies: ['mobile'] },
    // Saves email settings, which turn on verification, so it runs last and removes them again.
    { name: 'email', testMatch: /email\.spec\.ts/, dependencies: ['sso'] },
  ],
})
