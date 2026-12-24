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

import type { RouteLocationNormalized } from 'vue-router'

/** Where to come back to after a redirect. A mailed link's token stays out: ?next= reaches history and server logs. */
export function nextPath(route: Pick<RouteLocationNormalized, 'fullPath'>): string {
  const [path = '', fragment = ''] = route.fullPath.split('#')
  return new URLSearchParams(fragment).has('token') ? path : route.fullPath
}
