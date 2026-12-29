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

import type { AppLogin } from './app'
import { inject, provide, ref, type InjectionKey } from 'vue'

// Resolves once the user has saved the passwords; password is '' when only an app has one.
type Reveal = (password: string, app?: AppLogin | null) => Promise<void>

const key: InjectionKey<Reveal> = Symbol('rootPassword')

// For a page that renders the dialog above rows and tabs that can go away under it.
export function useRootPasswordHost() {
  const password = ref('')
  const app = ref<AppLogin | null>(null)
  let saved = () => {}
  const reveal: Reveal = (value, login) => {
    password.value = value
    app.value = login ?? null
    return new Promise((resolve) => (saved = resolve))
  }
  function done() {
    password.value = ''
    app.value = null
    saved()
  }
  provide(key, reveal)
  return { password, app, done }
}

// A function and not an emit: Vue drops emits from a row that has already gone.
export function useRevealPassword(): Reveal {
  const reveal = inject(key, null)
  if (!reveal) throw new Error('Nowhere to show the password.')
  return reveal
}
