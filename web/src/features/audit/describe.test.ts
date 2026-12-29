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

import { describe as suite, expect, it } from 'vitest'
import { describe, eventGroups, eventNames } from './describe'
import { makeEntry as entry } from './fixtures'

const change = (field: string, old: unknown, now: unknown) =>
  describe(entry({ event: 'server.update', changes: [{ field, old, new: now }] })).details[0]

suite('describe', () => {
  it('names the OS list setting', () => {
    expect(
      describe(
        entry({
          event: 'settings.update',
          changes: [{ field: 'os_catalog_online', old: true, new: false }],
        }),
      ).details[0],
    ).toMatch(/^OS and app lists from nebla\.dev: /)
  })

  it('says what happened, by outcome', () => {
    expect(describe(entry()).text).toBe('Deleted server web-1')
    expect(describe(entry({ outcome: 'started' })).text).toBe('Started deleting server web-1')
    expect(describe(entry({ outcome: 'failed' })).text).toBe('Deleting server web-1 failed')
  })

  it('writes a complete sentence for every event, with or without its resources', () => {
    expect(eventNames.length).toBeGreaterThan(100)
    for (const event of eventNames)
      for (const outcome of ['succeeded', 'started', 'failed'] as const)
        for (const resources of [[], [{ type: event.split('.')[0]!, id: 0, name: '' }]]) {
          const { text } = describe(entry({ event, outcome, resources }))
          expect(text, event).toMatch(/^[A-Z]/)
          expect(text, event).not.toMatch(/[{}[\]]|undefined| {2}|\s$/)
        }
  })

  it("doesn't claim a queued rebuild is done", () => {
    const resources = [{ type: 'os_template', id: 0, name: 'debian-13' }]
    expect(describe(entry({ event: 'os_template.refresh', resources })).text).toBe(
      'Started updating system image debian-13',
    )
  })

  it('words adding and removing a system image as the buttons do', () => {
    const resources = [{ type: 'os_template', id: 0, name: 'debian-13' }]
    const text = (event: 'enable' | 'disable') =>
      describe(entry({ event: `os_template.${event}`, resources })).text
    expect(text('enable')).toBe('Added system image debian-13')
    expect(text('disable')).toBe('Removed system image debian-13')
  })

  it('names placement groups, and the groups a server moved between', () => {
    const resources = [{ type: 'placement_group', id: 6, name: 'db' }]
    const text = (event: 'create' | 'update' | 'delete') =>
      describe(entry({ event: `placement_group.${event}`, resources })).text
    expect(text('create')).toBe('Created placement group db')
    expect(text('update')).toBe('Changed placement group db')
    expect(text('delete')).toBe('Deleted placement group db')
    expect(change('placement_group', 'web', 'db')).toBe('Placement group: web → db')
  })

  it('names each resource, and falls back to its number', () => {
    const resources = [
      { type: 'server', id: 9, name: 'web-1' },
      { type: 'volume', id: 3, name: '' },
    ]
    expect(describe(entry({ event: 'volume.attach', resources })).text).toBe(
      'Attached volume #3 to web-1',
    )
    expect(describe(entry({ event: 'volume.create', resources: resources.slice(1) })).text).toBe(
      'Created volume #3',
    )
    const firewall = [
      { type: 'firewall', id: 1, name: 'web' },
      { type: 'server', id: 9, name: 'web-1' },
      { type: 'server', id: 10, name: 'web-2' },
    ]
    expect(describe(entry({ event: 'firewall.apply', resources: firewall })).text).toBe(
      'Applied firewall web to web-1, web-2',
    )
  })

  it('tells your own account from someone else’s', () => {
    const self = { type: 'user', id: 5, name: 'jo@example.com' }
    const other = { type: 'user', id: 6, name: 'sam@example.com' }
    const text = (r: typeof self) =>
      describe(entry({ event: 'user.totp_disable', resources: [r] })).text
    expect(text(self)).toBe('Turned off two-factor for their own account')
    expect(text(other)).toBe('Turned off two-factor for sam@example.com')
  })

  it('reads naturally when people act on themselves', () => {
    const resources = [{ type: 'user', id: 5, name: 'jo@example.com' }]
    const text = (event: 'user.create' | 'user.update' | 'member.remove' | 'member.update') =>
      describe(entry({ event, resources })).text
    expect(text('user.create')).toBe('Created their own account')
    expect(text('user.update')).toBe('Changed their own account')
    expect(text('member.remove')).toBe('Left the project')
    expect(text('member.update')).toBe('Changed their own role')
  })

  it('sums up what an export covered', () => {
    const { details } = describe(
      entry({
        event: 'audit_log.export',
        resources: [],
        changes: [
          { field: 'format', new: 'csv' },
          { field: 'event', new: ['backup.create', 'backup.restore', 'backup.delete'] },
          { field: 'since', new: new Date(2026, 10, 25, 9, 5).toISOString() },
        ],
      }),
    )
    expect(details).toEqual(['Format: CSV', 'Events: Backups', 'Since: 25 Nov 2026, 09:05'])
  })

  it('shows what changed', () => {
    expect(change('name', 'a', 'b')).toBe('Name: a → b')
    expect(change('delete_protected', false, true)).toBe('Delete protection: off → on')
    expect(change('description', '', 'x')).toBe('Description: none → x')
    expect(change('labels', { a: '1' }, { a: '2', b: '' })).toBe('Labels: a=1 → a=2, b')
    expect(change('role', undefined, 'read_only')).toBe('Role: Read-only')
    expect(change('role', 'owner', undefined)).toBe('Role: Owner → none')
    expect(change('max_memory_mb', 1024, 0)).toBe('Memory limit (MB): 1024 → no limit')
    expect(change('backup_window_start', 120, 90)).toBe('Backup window start: 02:00 → 01:30')
    expect(change('audit_retention_days', 365, 0)).toBe('Keep audit log for (days): 365 → forever')
    expect(change('some_new_field', 1, 2)).toBe('Some new field: 1 → 2')
  })

  it('shows lists as what was added and removed', () => {
    expect(change('rules', ['a', 'b'], ['b', 'c'])).toBe('Rules: added c; removed a')
    expect(change('rules', ['a', 'b'], ['b', 'a'])).toBe('Rules: new order')
    expect(change('rules', undefined, ['a', 'b'])).toBe('Rules: a, b')
    expect(change('rules', [], ['a', 'b', 'c', 'd', 'e', 'f', 'g'])).toBe(
      'Rules: added a, b, c, d, e and 2 more',
    )
  })

  it('names the events a webhook follows', () => {
    expect(change('topics', undefined, [])).toBe('Events: everything')
    expect(change('topics', [], ['server', 'action', 'volume'])).toBe(
      'Events: everything → Servers, Volumes',
    )
    expect(change('topics', ['floating_ip'], ['floating_ip', 'primary_ip'])).toBe(
      'Events: Floating IP → IP addresses',
    )
  })

  it('never shows a secret', () => {
    const { details } = describe(
      entry({ event: 'email_settings.update', changes: [{ field: 'password', secret: true }] }),
    )
    expect(details).toEqual(['Password changed'])
  })

  it('explains an error code, even a new one', () => {
    const error = (error_code: string | null) =>
      describe(entry({ outcome: 'failed', error_code })).error
    expect(error('invalid_credentials')).toBe('Wrong password, or no such account.')
    expect(error('brand_new')).toBe('Brand new.')
    expect(error(null)).toBeNull()
  })

  it('puts every event in exactly one group', () => {
    const grouped = eventGroups.flatMap((g) => g.events)
    expect([...grouped].sort()).toEqual([...eventNames].sort())
    const topics = eventGroups.flatMap((g) => g.topics)
    expect([...topics].sort()).toEqual([...new Set(eventNames.map((e) => e.split('.')[0]))].sort())
  })
})
