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

import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createMemoryHistory } from 'vue-router'
import { http } from 'msw'
import { button, fill, settle } from '@/features/volumes/testkit'
import { createAppRouter } from '@/router'
import { navItems } from '@/router/nav'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import PlacementGroupPage from './PlacementGroupPage.vue'
import PlacementGroupsPage from './PlacementGroupsPage.vue'
import { makePlacementGroup, serveGroups, sharedGroup } from './fixtures'

let unmount: () => void
let role: string
let sent: { method: string; body: unknown }[]

const text = () => document.body.textContent!
const dialog = () => document.body.querySelector('[role="dialog"]') as HTMLElement
const submit = async () => {
  document.body.querySelector<HTMLFormElement>('#placement-group')!.requestSubmit()
  await settle()
}

beforeEach(() => {
  role = 'member'
  sent = []
  const record =
    (status: number, body: unknown) =>
    async ({ request }: { request: Request }) => {
      sent.push({ method: request.method, body: await request.json() })
      return json(status, body)
    }
  server.use(
    http.get('*/v1/projects/:id', () => json(200, { id: 7, name: 'Home', role })),
    http.get('*/v1/placement_groups/:id', () => json(200, sharedGroup())),
    http.post(
      '*/v1/placement_groups',
      record(201, { placement_group: makePlacementGroup({ id: 2, name: 'db' }) }),
    ),
    http.put('*/v1/placement_groups/:id', record(200, sharedGroup())),
    http.delete('*/v1/placement_groups/:id', () => {
      sent.push({ method: 'DELETE', body: null })
      return new Response(null, { status: 204 })
    }),
  )
})

afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

async function open(path: string) {
  const router = testRouter([
    {
      path: '/p/:projectId/placement-groups',
      name: 'placement-groups',
      component: PlacementGroupsPage,
    },
    {
      path: '/p/:projectId/placement-groups/:groupId',
      name: 'placement-group',
      component: PlacementGroupPage,
    },
    { path: '/p/:projectId/servers/:serverId', name: 'server', component: PlacementGroupPage },
  ])
  await router.push(path)
  const page = path.endsWith('groups') ? PlacementGroupsPage : PlacementGroupPage
  const m = mountApp(page, { router })
  unmount = () => m.wrapper.unmount()
  await settle()
  return router
}

const LIST = '/p/7/placement-groups'

describe('PlacementGroupsPage', () => {
  it('lists each group with its servers and whether they are separated', async () => {
    serveGroups([makePlacementGroup({ servers: [{ server: 5, name: 'web-1' }] }), sharedGroup()])
    await open(LIST)
    const [web, db] = Array.from(document.body.querySelectorAll('main li, ul li'))
    expect(web!.textContent).toContain('1 server')
    expect(web!.textContent).toContain('Separated')
    expect(db!.textContent).toContain('2 servers')
    expect(db!.textContent).toContain('Not separated: db-1 and db-2 share a host')
    expect(db!.querySelector('a')!.getAttribute('href')).toBe('/p/7/placement-groups/2')
  })

  it('explains groups when there are none, and creates one', async () => {
    serveGroups([])
    const router = await open(LIST)
    expect(text()).toContain(
      "Servers in a placement group never share a host, so one host failing can't take them all down.",
    )
    button('Create group').click()
    await settle()
    await fill('input[name="name"]', 'Not Valid')
    await submit()
    expect(sent).toEqual([])
    expect(dialog().textContent).toContain('Use lowercase letters')
    await fill('input[name="name"]', 'db')
    await fill('input[name="labels"]', 'env=prod')
    await submit()
    expect(sent).toEqual([{ method: 'POST', body: { name: 'db', labels: { env: 'prod' } } }])
    expect(router.currentRoute.value.fullPath).toBe('/p/7/placement-groups/2')
  })

  it('keeps the form open with the message when the name is taken', async () => {
    serveGroups([])
    server.use(
      http.post('*/v1/placement_groups', () =>
        json(409, { error: { code: 'uniqueness_error', message: 'That name is taken.' } }),
      ),
    )
    await open(LIST)
    button('Create group').click()
    await settle()
    await fill('input[name="name"]', 'db')
    await submit()
    expect(dialog().textContent).toContain('That name is taken.')
  })

  it('shows read-only members the groups without buttons', async () => {
    role = 'read_only'
    serveGroups([])
    await open(LIST)
    expect(text()).not.toContain('Create group')
  })
})

describe('PlacementGroupPage', () => {
  it('names the servers that share a host and links to every server', async () => {
    await open(`${LIST}/2`)
    expect(text()).toContain('Not separated: db-1 and db-2 share a host')
    expect(text()).toContain('Ask a panel admin to move one of them.')
    const links = Array.from(document.body.querySelectorAll('a')).map((a) => a.getAttribute('href'))
    expect(links).toEqual(['/p/7/servers/7', '/p/7/servers/8'])
  })

  it('edits the name and labels', async () => {
    await open(`${LIST}/2`)
    button('Edit').click()
    await settle()
    expect(dialog().querySelector<HTMLInputElement>('input[name="name"]')!.value).toBe('db')
    await fill('input[name="name"]', 'data')
    await submit()
    expect(sent).toEqual([{ method: 'PUT', body: { name: 'data', labels: {} } }])
  })

  it('says the servers stay before deleting', async () => {
    const router = await open(`${LIST}/2`)
    button('Delete').click()
    await settle()
    expect(dialog().textContent).toContain(
      'The servers stay. They just may share a host from now on.',
    )
    button('Delete group').click()
    await settle()
    expect(sent).toEqual([{ method: 'DELETE', body: null }])
    expect(router.currentRoute.value.name).toBe('placement-groups')
  })

  it('has no buttons for read-only members', async () => {
    role = 'read_only'
    await open(`${LIST}/2`)
    expect(text()).toContain('db-1')
    const shown = Array.from(document.body.querySelectorAll('button'), (b) => b.textContent.trim())
    for (const name of ['Edit', 'Delete']) expect(shown).not.toContain(name)
  })

  it("says so when the group doesn't exist", async () => {
    server.use(
      http.get('*/v1/placement_groups/:id', () =>
        json(404, { error: { code: 'not_found', message: 'not found' } }),
      ),
    )
    await open(`${LIST}/9`)
    expect(text()).toContain("This placement group doesn't exist.")
  })
})

it('sits right after Networks in the project menu', () => {
  unmount = () => {}
  const router = createAppRouter(createMemoryHistory())
  const labels = navItems(router, 'project', 'read_only').map((i) => i.label)
  expect(labels.indexOf('Placement groups')).toBe(labels.indexOf('Networks') + 1)
  expect(router.resolve('/p/1/placement-groups/3').name).toBe('placement-group')
})
