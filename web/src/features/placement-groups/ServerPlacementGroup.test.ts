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
import { http } from 'msw'
import { makeServer } from '@/features/servers/fixtures'
import { button, fill, settle } from '@/features/volumes/testkit'
import { mountApp, testRouter } from '@/test/mount'
import { json, server } from '@/test/server'
import ServerPlacementGroup from './ServerPlacementGroup.vue'
import { makePlacementGroup, serveGroups } from './fixtures'

let unmount: () => void
let role: string
let bodies: unknown[]

const web = { id: 1, name: 'web' }
const text = () => document.body.textContent!
const picker = () =>
  document.body.querySelector<HTMLSelectElement>('select[name="placement_group"]')

beforeEach(() => {
  role = 'member'
  bodies = []
  serveGroups([makePlacementGroup(), makePlacementGroup({ id: 2, name: 'db' })])
  server.use(
    http.get('*/v1/projects/:id', () => json(200, { id: 7, name: 'Home', role })),
    http.put('*/v1/servers/:id', async ({ request }) => {
      bodies.push(await request.json())
      return json(200, makeServer())
    }),
  )
})

afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

async function mountIt(group: { id: number; name: string } | null) {
  const router = testRouter([
    {
      path: '/p/:projectId/placement-groups/:groupId',
      name: 'placement-group',
      component: ServerPlacementGroup,
    },
    { path: '/p/:projectId', name: 'here', component: ServerPlacementGroup },
  ])
  await router.push('/p/7')
  const m = mountApp(ServerPlacementGroup, {
    router,
    props: { server: makeServer({ placement_group: group }) },
  })
  unmount = () => m.wrapper.unmount()
  await settle()
}

describe('ServerPlacementGroup', () => {
  it('stays hidden while the project has no groups', async () => {
    serveGroups([])
    await mountIt(null)
    expect(text()).not.toContain('Placement group')
  })

  it('links to the group and changes it', async () => {
    await mountIt(web)
    expect(document.body.querySelector('a')!.getAttribute('href')).toBe('/p/7/placement-groups/1')
    button('Change group').click()
    await settle()
    expect(picker()!.value).toBe('1')
    expect(Array.from(picker()!.options).map((o) => o.text)).toEqual(['None', 'web', 'db'])
    await fill('select[name="placement_group"]', '2')
    button('Save').click()
    await settle()
    expect(bodies).toEqual([{ placement_group: '2' }])
    expect(picker()).toBeNull()
  })

  it('sends an empty group for None', async () => {
    await mountIt(web)
    button('Change group').click()
    await settle()
    await fill('select[name="placement_group"]', '')
    button('Save').click()
    await settle()
    expect(bodies).toEqual([{ placement_group: '' }])
  })

  it('shows why joining was refused and returns to the old group', async () => {
    const message = 'This server shares a host with db-1 from this placement group.'
    server.use(
      http.put('*/v1/servers/:id', () =>
        json(409, { error: { code: 'placement_group_conflict', message } }),
      ),
    )
    await mountIt(web)
    button('Change group').click()
    await settle()
    await fill('select[name="placement_group"]', '2')
    button('Save').click()
    await settle()
    expect(document.body.querySelector('[role="alert"]')!.textContent).toContain(message)
    expect(picker()!.value).toBe('1')
  })

  it('has no button for read-only members', async () => {
    role = 'read_only'
    await mountIt(web)
    expect(text()).toContain('web')
    const shown = Array.from(document.body.querySelectorAll('button'), (b) => b.textContent.trim())
    for (const name of ['Change group']) expect(shown).not.toContain(name)
  })
})
