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

import type { Server, Snapshot } from '@/api/types'

const LOGIN_KEY =
  /^(["']?)(?:ssh_authorized_keys|users|chpasswd|password|ssh_pwauth)\1[ \t]*:(?:\s+|$)/gm

// Same answers as cloudinit.SetsLogin, without a YAML parser.
export function setsLogin(userData: string): boolean {
  if (userData.split('\n', 1)[0]!.trim() !== '#cloud-config') return false
  return [...userData.matchAll(LOGIN_KEY)].some((m) => {
    const value = userData.slice(m.index + m[0].length)
    // A list or map that never closes is not valid YAML.
    const close = value.startsWith('[') ? ']' : value.startsWith('{') ? '}' : ''
    return value.includes(close)
  })
}

export function noKeyNotice(o: {
  email: boolean
  setsLogin: boolean
  when: 'create' | 'rebuild' | 'restore'
}): { title: string; body: string } {
  if (o.when !== 'create')
    return {
      title: '',
      body: o.email
        ? 'This server has no SSH key. You will receive a new root password via email.'
        : `This server has no SSH key. A new root password is shown once after you start the ${o.when}.`,
    }
  const title = 'No SSH key selected.'
  if (o.setsLogin)
    return { title, body: 'Your user data sets up its own login, so no root password is made.' }
  return {
    title,
    body: o.email
      ? 'We recommend using an SSH key. Otherwise you will receive the root password via email.'
      : 'We recommend using an SSH key. Otherwise the root password is shown once after you create the server.',
  }
}

// The server's own snapshot that keeps its identity is left to the server, so nothing is promised.
export function rebuildSetsPassword(server: Server, snapshot?: Snapshot): boolean {
  if (snapshot?.server === server.id && snapshot.restore_keeps_identity === true) return false
  return server.rebuild_sets_root_password
}

export const passwordEmailedToast = {
  title: "We'll email the root password when the server is ready",
  color: 'success' as const,
}
