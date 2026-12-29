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
import { noKeyNotice, rebuildSetsPassword, setsLogin } from './rootPassword'
import { makeServer } from './fixtures'
import { makeSnapshot } from '@/features/snapshots/fixtures'

describe('setsLogin', () => {
  it.each(['ssh_authorized_keys', 'users', 'chpasswd', 'password', 'ssh_pwauth'])(
    'is true for %s',
    (key) => {
      expect(setsLogin(`#cloud-config\npackages: [htop]\n${key}: x\n`)).toBe(true)
    },
  )

  it.each([
    '',
    '#!/bin/sh\npassword: x\n',
    'password: x\n',
    '#cloud-config\n',
    '#cloud-config\npackages: [htop]\n',
    '#cloud-config\nphone_home: {password: x}\n',
    '#cloud-config\n- password\n',
    '#cloud-config\npassword: [\n',
  ])('is false for %j', (ud) => {
    expect(setsLogin(ud)).toBe(false)
  })
})

describe('noKeyNotice', () => {
  const title = 'No SSH key selected.'
  it.each([
    [
      { email: true, setsLogin: false, when: 'create' as const },
      title,
      'We recommend using an SSH key. Otherwise you will receive the root password via email.',
    ],
    [
      { email: false, setsLogin: false, when: 'create' as const },
      title,
      'We recommend using an SSH key. Otherwise the root password is shown once after you create the server.',
    ],
    [
      { email: true, setsLogin: true, when: 'create' as const },
      title,
      'Your user data sets up its own login, so no root password is made.',
    ],
    [
      { email: true, setsLogin: false, when: 'rebuild' as const },
      '',
      'This server has no SSH key. You will receive a new root password via email.',
    ],
    [
      { email: false, setsLogin: false, when: 'rebuild' as const },
      '',
      'This server has no SSH key. A new root password is shown once after you start the rebuild.',
    ],
    [
      { email: true, setsLogin: false, when: 'restore' as const },
      '',
      'This server has no SSH key. You will receive a new root password via email.',
    ],
    [
      { email: false, setsLogin: false, when: 'restore' as const },
      '',
      'This server has no SSH key. A new root password is shown once after you start the restore.',
    ],
  ])('%j', (o, t, body) => {
    expect(noKeyNotice(o)).toEqual({ title: t, body })
  })
})

describe('rebuildSetsPassword', () => {
  const keyless = makeServer({ id: 5, rebuild_sets_root_password: true })
  it('follows the server for images and other snapshots', () => {
    expect(rebuildSetsPassword(keyless)).toBe(true)
    expect(rebuildSetsPassword(keyless, makeSnapshot({ server: 6 }))).toBe(true)
    expect(rebuildSetsPassword(makeServer({ rebuild_sets_root_password: false }))).toBe(false)
  })

  it("is false for the server's own snapshot that keeps its identity", () => {
    expect(rebuildSetsPassword(keyless, makeSnapshot({ server: 5 }))).toBe(false)
    for (const keeps of [false, null])
      expect(
        rebuildSetsPassword(keyless, makeSnapshot({ server: 5, restore_keeps_identity: keeps })),
      ).toBe(true)
  })
})
