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
import type { CatalogEntry } from './queries'
import { eolNote, groupSystems, searchSystems, supportEnded } from './store'

const entry = (
  system: string,
  version: string,
  over: Partial<CatalogEntry> = {},
): CatalogEntry => ({
  key: `${system.toLowerCase()}-${version}`,
  system,
  summary: `${system} summary`,
  eol: null,
  description: `${system} ${version}`,
  os_flavor: system.toLowerCase(),
  os_version: version,
  retired: false,
  locations: [],
  ...over,
})

const versions = (all: ReturnType<typeof groupSystems>) =>
  all.map((s) => [s.system, s.versions.map((v) => v.os_version)])

describe('groupSystems', () => {
  it('keeps the list order of systems and sorts versions by number, newest first', () => {
    const all = groupSystems([
      entry('Debian', '9'),
      entry('Alpine', '3.24'),
      entry('Debian', '10'),
      entry('Alpine', 'edge'),
      entry('Alpine', '3.25'),
    ])
    expect(versions(all)).toEqual([
      ['Debian', ['10', '9']],
      ['Alpine', ['3.25', '3.24', 'edge']],
    ])
    expect(all[0]).toMatchObject({ summary: 'Debian summary', flavor: 'debian' })
  })

  it('drops retired entries, and a system that has nothing else', () => {
    const all = groupSystems([
      entry('Debian', '13'),
      entry('Debian', '11', { retired: true }),
      entry('CentOS', '8', { retired: true }),
    ])
    expect(versions(all)).toEqual([['Debian', ['13']]])
  })
})

describe('searchSystems', () => {
  const all = groupSystems([
    entry('Ubuntu', '26.04', { summary: 'Popular, LTS' }),
    entry('Alpine', '3.25', { summary: 'Small and light' }),
  ])
  const found = (q: string) => searchSystems(all, q).map((s) => s.system)

  it.each([
    ['alp', ['Alpine']],
    ['26.04', ['Ubuntu']],
    ['SMALL', ['Alpine']],
    ['ubuntu 26', ['Ubuntu']],
    ['  ', ['Ubuntu', 'Alpine']],
    ['windows', []],
  ])('%s finds %j', (q, systems) => expect(found(q)).toEqual(systems))
})

describe('eolNote', () => {
  // Late in the day, so a comparison of instants rather than days would be off by one.
  const now = new Date(2027, 0, 1, 23, 30)

  it.each([
    [null, null],
    ['2027-04-02', null], // 91 days ahead
    ['2027-04-01', 'Support ends 1 Apr 2027'], // 90 days ahead
    ['2027-01-01', 'Support ends 1 Jan 2027'],
    ['2026-12-31', 'Support ended 31 Dec 2026'],
  ])('%s gives %s', (eol, note) => expect(eolNote(eol, now)).toBe(note))
})

describe('supportEnded', () => {
  const now = new Date(2027, 0, 1, 23, 30)

  it.each([
    [null, false],
    ['2027-01-01', false],
    ['2026-12-31', true],
  ])('%s gives %s', (eol, ended) => expect(supportEnded(eol, now)).toBe(ended))
})
