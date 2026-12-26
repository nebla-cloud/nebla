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
import { makeAlert } from './fixtures'
import { condition, formatValue, howLong, presets } from './metrics'

describe('alert wording', () => {
  it('writes values with their unit, to one decimal', () => {
    expect(formatValue('server_cpu', 97.44)).toBe('97.4%')
    expect(formatValue('server_network_out', 120)).toBe('120 Mbit/s')
    expect(formatValue('server_disk_read', 0.05)).toBe('0.1 MB/s')
  })

  it('writes an alert as one sentence', () => {
    expect(condition(makeAlert())).toBe('CPU above 90% for 10 minutes')
    expect(condition(makeAlert({ for_minutes: 60 }))).toBe('CPU above 90% for 1 hour')
    expect(condition(makeAlert({ metric: 'server_disk_write', limit: 200, for_minutes: 5 }))).toBe(
      'Disk write above 200 MB/s for 5 minutes',
    )
  })

  it.each([
    [20_000, 'less than a minute'],
    [60_000, '1 minute'],
    [22 * 60_000, '22 minutes'],
    [60 * 60_000, '1 hour'],
    [135 * 60_000, '2 hours 15 minutes'],
    [26 * 3_600_000, '1 day 2 hours'],
  ])('writes %i ms as %s', (ms, want) => {
    const start = '2026-12-25T11:00:00Z'
    expect(howLong(start, new Date(Date.parse(start) + ms).toISOString())).toBe(want)
  })

  it('has a preset for high CPU: 90% for 10 minutes', () => {
    expect(presets.find((p) => p.name === 'High CPU')).toMatchObject({
      metric: 'server_cpu',
      limit: 90,
      for_minutes: 10,
    })
  })
})
