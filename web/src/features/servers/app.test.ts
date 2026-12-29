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

import { describe, expect, it } from 'vitest'
import { mountApp } from '@/test/mount'
import { appUrl, loginOf } from './app'
import ServerApp from './ServerApp.vue'
import { makeServer } from './fixtures'

const app = {
  key: 'demo',
  name: 'Demo',
  website: 'https://example.com',
  port: 443,
  username: 'admin',
}
const v6 = { ipv4: null, ipv6: { id: 2, ip: '2001:db8::1' }, floating_ips: [] }

describe('app', () => {
  it('builds the address from the public IP and port', () => {
    expect(appUrl(makeServer({ app }))).toBe('https://203.0.113.10')
    expect(appUrl(makeServer({ app: { ...app, port: 8443 }, public_net: v6 }))).toBe(
      'https://[2001:db8::1]:8443',
    )
    expect(appUrl(makeServer({ app: { ...app, port: null } }))).toBeNull()
    expect(
      appUrl(makeServer({ app, public_net: { ipv4: null, ipv6: null, floating_ips: [] } })),
    ).toBeNull()
  })

  it('has a login only with a password', () => {
    expect(loginOf(makeServer({ app }), 'x')).toEqual({
      name: 'Demo',
      username: 'admin',
      password: 'x',
    })
    expect(loginOf(makeServer({ app }), null)).toBeNull()
    expect(loginOf(makeServer(), 'x')).toBeNull()
  })

  it('shows the app without claiming it is ready', () => {
    mountApp(ServerApp, { props: { server: makeServer({ app }) } })
    const text = document.body.textContent!
    expect(text).toContain("Nebla can't see when it's done")
    expect(text).toContain('Your browser warns you the first time')
    expect(document.body.querySelector('a')!.href).toBe('https://203.0.113.10/')
  })
})
