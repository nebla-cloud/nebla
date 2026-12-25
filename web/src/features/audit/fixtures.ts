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

import type { AuditEntry } from './queries'

export function makeEntry(over: Partial<AuditEntry> = {}): AuditEntry {
  return {
    id: 1,
    created_at: '2026-12-25T14:02:00Z',
    event: 'server.delete',
    outcome: 'succeeded',
    actor: { kind: 'user', id: 5, name: 'jo@example.com' },
    ip: '10.1.2.3',
    panel_admin: false,
    project: { id: 1, name: 'shop' },
    resources: [{ type: 'server', id: 9, name: 'web-1' }],
    changes: [],
    action_id: null,
    error_code: null,
    ...over,
  }
}
