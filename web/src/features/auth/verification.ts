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

import { computed } from 'vue'
import { useRoute } from 'vue-router'

// The token and email a mailed link carries. Read the raw fragment so encoded plus signs in email addresses survive decoding.
export function useVerificationLink() {
  const route = useRoute()
  return computed(() => {
    const fields = new URLSearchParams(route.fullPath.split('#')[1] ?? '')
    return { token: fields.get('token') || undefined, email: fields.get('email') || '' }
  })
}
