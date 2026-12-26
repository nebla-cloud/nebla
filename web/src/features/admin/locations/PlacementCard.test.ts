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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp } from '@/test/mount'
import PlacementCard from './PlacementCard.vue'

let unmount: () => void
let puts: unknown[]
let status: number

beforeEach(() => {
  puts = []
  status = 200
  server.use(
    http.put('*/v1/admin/locations/1/placement', async ({ request }) => {
      puts.push(await request.json())
      return status === 200
        ? json(200, {})
        : json(status, { error: { code: 'internal', message: 'It broke' } })
    }),
  )
  const { wrapper } = mountApp(PlacementCard, {
    props: { location: { id: 1, placement_strategy: 'spread' } },
  })
  unmount = () => wrapper.unmount()
})

afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

const radio = (value: string) =>
  document.body.querySelector<HTMLInputElement>(`input[type="radio"][value="${value}"]`)!
const checked = (value: string) => radio(value).checked

describe('PlacementCard', () => {
  it('shows the current choice and saves another', async () => {
    await vi.waitFor(() => expect(checked('spread')).toBe(true))
    expect(document.body.textContent).toContain('Use the node with the most free memory.')
    expect(document.body.textContent).toContain('Use the fullest node that still has room.')
    radio('fill').click()
    await vi.waitFor(() => expect(puts).toEqual([{ strategy: 'fill' }]))
    await vi.waitFor(() => expect(document.body.textContent).toContain('Placement saved'))
    expect(checked('fill')).toBe(true)
  })

  it('goes back to the old choice when saving fails', async () => {
    status = 500
    await vi.waitFor(() => expect(checked('spread')).toBe(true))
    radio('fill').click()
    await vi.waitFor(() => expect(document.body.textContent).toContain("Couldn't save placement"))
    expect(checked('spread')).toBe(true)
  })

  it('saves the last choice when it changes again during a save', async () => {
    await vi.waitFor(() => expect(checked('spread')).toBe(true))
    radio('fill').click()
    await nextTick()
    radio('spread').click()
    await vi.waitFor(() => expect(puts).toEqual([{ strategy: 'fill' }, { strategy: 'spread' }]))
    expect(checked('spread')).toBe(true)
  })
})
