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

import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { mountApp } from '@/test/mount'
import SectionTabs from './SectionTabs.vue'

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
})

describe('SectionTabs', () => {
  it('renders a labelled nav of links and marks the current one', async () => {
    const m = mountApp(SectionTabs, {
      props: {
        label: 'Things',
        tabs: [
          { key: 'a', label: 'Alpha', to: '/a' },
          { key: 'b', label: 'Beta', to: '/b' },
        ],
      },
    })
    wrapper = m.wrapper
    await m.router.push('/b')
    await flushPromises()
    const nav = wrapper.get('nav[aria-label="Things"]')
    expect(nav.classes()).toContain('overflow-x-auto')
    const links = nav.findAll('a')
    expect(links.map((a) => a.text())).toEqual(['Alpha', 'Beta'])
    expect(links.map((a) => a.attributes('href'))).toEqual(['/a', '/b'])
    expect(links.map((a) => a.attributes('aria-current'))).toEqual([undefined, 'page'])
  })
})
