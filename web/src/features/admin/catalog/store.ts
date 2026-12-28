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

import { formatDate } from '@/lib/format'
import type { CatalogEntry, CatalogLocationState } from './queries'

export interface StoreSystem {
  system: string
  summary: string
  flavor: string
  versions: CatalogEntry[]
}

// Versions without a number, such as a rolling release, sort after numbered ones.
const numbers = (e: CatalogEntry) => (e.os_version.match(/\d+/g) ?? []).map(Number)

function newestFirst(a: CatalogEntry, b: CatalogEntry): number {
  const [x, y] = [numbers(a), numbers(b)]
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const diff = (y[i] ?? -1) - (x[i] ?? -1)
    if (diff) return diff
  }
  return 0
}

export function groupSystems(entries: CatalogEntry[]): StoreSystem[] {
  const systems = new Map<string, StoreSystem>()
  for (const e of entries) {
    if (e.retired) continue
    const s = systems.get(e.system)
    if (s) s.versions.push(e)
    else
      systems.set(e.system, {
        system: e.system,
        summary: e.summary,
        flavor: e.os_flavor,
        versions: [e],
      })
  }
  for (const s of systems.values()) s.versions.sort(newestFirst)
  return [...systems.values()]
}

export function searchSystems(all: StoreSystem[], q: string): StoreSystem[] {
  const wanted = q.trim().toLowerCase()
  return all.filter((s) =>
    [s.system, s.summary, ...s.versions.map((v) => `${s.system} ${v.os_version}`)].some((text) =>
      text.toLowerCase().includes(wanted),
    ),
  )
}

export function versionLabel(e: CatalogEntry): string {
  return e.os_version || e.description
}

// Whether there is already something to show for it there. A failed build doesn't count, so
// adding it again retries it.
export function has(l: CatalogLocationState): boolean {
  return l.state !== 'off' && l.state !== 'unavailable' && l.state !== 'failed'
}

const day = 24 * 60 * 60 * 1000

// eol is a calendar date, compared with the viewer's own.
export function eolNote(eol: string | null, now: Date): string | null {
  if (!eol) return null
  const today = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())
  const left = (Date.parse(eol) - today) / day
  if (left > 90) return null
  // Without the time, the date would be read as UTC and show a day early west of it.
  const date = formatDate(`${eol}T00:00:00`)
  return left < 0 ? `Support ended ${date}` : `Support ends ${date}`
}
