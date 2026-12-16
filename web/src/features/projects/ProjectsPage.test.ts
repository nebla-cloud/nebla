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

import { expect, it } from 'vitest'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp } from '@/test/mount'
import ProjectsPage from './ProjectsPage.vue'

it('links each role and server count to its project and merges scoped actions newest first', async () => {
  server.use(
    http.get('*/v1/projects', () =>
      json(200, {
        projects: [
          { id: 5, name: 'Home', role: 'owner', usage: { servers: 1 } },
          { id: 7, name: 'Team', role: 'member', usage: { servers: 2 } },
        ],
      }),
    ),
    http.get('*/v1/actions', ({ request }) => {
      const id = Number(request.headers.get('Project-ID'))
      return json(200, {
        actions: [
          {
            id,
            command: id === 5 ? 'start_server' : 'reboot_server',
            status: 'success',
            started: '2026-11-18T10:00:00Z',
            resources: [],
            progress: 100,
          },
        ],
      })
    }),
  )
  const { wrapper } = mountApp(ProjectsPage)
  await expect.poll(() => wrapper.text()).toContain('Reboot server')
  await expect.poll(() => wrapper.text()).toContain('Power on server')
  expect(wrapper.get('a[href="/p/5/servers"]').text()).toContain('Owner')
  expect(wrapper.get('a[href="/p/7/servers"]').text()).toContain('2 servers')
  expect(wrapper.text().indexOf('Reboot')).toBeLessThan(wrapper.text().indexOf('Power on'))
  expect(wrapper.get('a[href="/p/7/activity"]').text()).toContain('Team')
  wrapper.unmount()
})

it('keeps the project cards usable if the activity request fails', async () => {
  server.use(
    http.get('*/v1/projects', () =>
      json(200, {
        projects: [{ id: 5, name: 'Home', role: 'owner', usage: { servers: 1 } }],
      }),
    ),
    http.get('*/v1/actions', () =>
      json(503, { error: { code: 'unavailable', message: 'Try again' } }),
    ),
  )
  const { wrapper } = mountApp(ProjectsPage)
  await expect.poll(() => wrapper.text()).toContain("activity couldn't be loaded")
  expect(wrapper.get('a[href="/p/5/servers"]').text()).toContain('1 server')
  expect(wrapper.get('a[href="/p/5/servers"]').find('img').exists()).toBe(false)
  wrapper.unmount()
})
