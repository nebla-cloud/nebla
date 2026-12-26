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

import type { Alert, AlertIncident } from './queries'

export function makeAlert(over: Partial<Alert> = {}): Alert {
  return {
    id: 1,
    created_at: '2026-12-26T10:00:00Z',
    name: 'High CPU',
    metric: 'server_cpu',
    limit: 90,
    for_minutes: 10,
    scope: 'all',
    selector: '',
    targets: [],
    remind: 'never',
    recipients: [{ id: 7, name: 'Jo', email: 'jo@example.com' }],
    enabled: true,
    covered: 3,
    active_count: 0,
    unreadable: [],
    ...over,
  }
}

export function makeIncident(over: Partial<AlertIncident> = {}): AlertIncident {
  return {
    id: 1,
    alert_id: 1,
    alert_name: 'High CPU',
    metric: 'server_cpu',
    limit: 90,
    for_minutes: 10,
    target: 'server:12',
    target_name: 'web-1',
    detail: '',
    value: 97.4,
    peak: 99,
    peak_detail: '',
    started_at: '2026-12-25T11:04:00Z',
    ended_at: null,
    end_reason: null,
    ...over,
  }
}
