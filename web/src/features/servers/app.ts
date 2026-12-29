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

import type { Server } from '@/api/types'

// An app's admin login, shown once.
export type AppLogin = { name: string; username: string; password: string }

export function loginOf(server: Server, password: string | null): AppLogin | null {
  if (!password || !server.app?.username) return null
  return { name: server.app.name, username: server.app.username, password }
}

// The app's web page; null when it has none or the server has no public address.
export function appUrl(server: Server): string | null {
  const { ipv4, ipv6 } = server.public_net
  const host = ipv4?.ip ?? (ipv6 && `[${ipv6.ip}]`)
  if (!server.app?.port || !host) return null
  return `https://${host}${server.app.port === 443 ? '' : `:${server.app.port}`}`
}

export const installNote = (name: string) =>
  `${name} is installed when the server first starts. That can take several minutes and needs internet access.`

export const APP_STATUS_COMMAND = 'systemctl status nebla-app'
