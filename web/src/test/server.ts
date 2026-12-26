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

import { HttpResponse, http } from 'msw'
import { setupServer } from 'msw/node'

// Every page that lists servers also asks for primary IPs and placement groups; tests override this.
export const server = setupServer(
  http.get('*/v1/primary_ips', () =>
    HttpResponse.json({
      primary_ips: [],
      meta: { pagination: { page: 1, per_page: 50, total_entries: 0 } },
    }),
  ),
  http.get('*/v1/placement_groups', () =>
    HttpResponse.json({
      placement_groups: [],
      meta: { pagination: { page: 1, per_page: 50, total_entries: 0 } },
    }),
  ),
)

export function json(status: number, body: unknown) {
  return HttpResponse.json(body as Record<string, unknown>, { status })
}
