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
import { http } from 'msw'
import { json, server } from '@/test/server'
import { mountApp } from '@/test/mount'
import NodeMemoryLimit from './NodeMemoryLimit.vue'

const GB = 1024 ** 3
let unmount = () => {}
let puts: unknown[]

beforeEach(() => {
  puts = []
  server.use(
    http.put('*/v1/admin/locations/1/nodes/7', async ({ request }) => {
      puts.push(await request.json())
      return json(200, {})
    }),
  )
})

afterEach(() => {
  unmount()
  document.body.innerHTML = ''
})

function mount(over: Record<string, number> = {}) {
  const node = {
    id: 7,
    name: 'pve1',
    memory_limit_percent: 0,
    memory_promised: 0,
    max_mem: 32 * GB,
    ...over,
  }
  const { wrapper } = mountApp(NodeMemoryLimit, { props: { locationId: 1, node } })
  unmount = () => wrapper.unmount()
}

const input = () => document.body.querySelector<HTMLInputElement>('input')!
async function save(value: string) {
  await vi.waitFor(() => expect(input()).toBeTruthy())
  input().value = value
  input().dispatchEvent(new Event('input'))
  document.body.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
}

describe('NodeMemoryLimit', () => {
  it('saves a limit', async () => {
    mount()
    expect(input().value).toBe('')
    expect(input().placeholder).toBe('No limit')
    await save('90')
    await vi.waitFor(() => expect(puts).toEqual([{ memory_limit_percent: 90 }]))
    await vi.waitFor(() => expect(document.body.textContent).toContain('Memory limit saved'))
  })

  it('removes the limit when emptied', async () => {
    mount({ memory_limit_percent: 90 })
    expect(input().value).toBe('90')
    await save('')
    await vi.waitFor(() => expect(puts).toEqual([{ memory_limit_percent: 0 }]))
  })

  it.each(['5', '401', '90.5', 'abc', '0'])('refuses %s', async (v) => {
    mount()
    await save(v)
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain('Enter a number from 10 to 400.'),
    )
    expect(puts).toEqual([])
  })

  it('warns when more memory is promised than the node has', () => {
    mount({ memory_promised: 48 * GB })
    const line = document.body.querySelector('[data-testid="promised"]')!
    expect(line.textContent).toContain('48 GB of 32 GB promised to servers')
    expect(line.className).toContain('text-warning')
  })

  it('shows the promised memory quietly otherwise', () => {
    mount({ memory_promised: 8 * GB })
    const line = document.body.querySelector('[data-testid="promised"]')!
    expect(line.textContent).toContain('8 GB of 32 GB promised to servers')
    expect(line.className).not.toContain('text-warning')
  })
})
