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

import type { Webhook, WebhookDelivery } from './queries'

export function makeDelivery(over: Partial<WebhookDelivery> = {}): WebhookDelivery {
  return {
    id: 1,
    created_at: '2026-12-25T14:02:00Z',
    event: 'server.create',
    status: 'delivered',
    attempts: 1,
    last_attempt_at: '2026-12-25T14:02:01Z',
    next_attempt_at: null,
    response_code: 200,
    error: null,
    ...over,
  }
}

export function makeWebhook(over: Partial<Webhook> = {}): Webhook {
  return {
    id: 1,
    created_at: '2026-12-25T14:00:00Z',
    name: 'Deploy bot',
    url: 'https://hooks.example.com/services/T0/path-secret',
    topics: [],
    status: 'active',
    paused_reason: null,
    needs_secret: false,
    last_delivery: null,
    ...over,
  }
}
