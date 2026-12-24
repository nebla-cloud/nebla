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

import { describe, expect, it } from 'vitest'
import { ssoErrorText, ssoStart } from './sso'

describe('sso', () => {
  it('explains known codes and falls back for the rest', () => {
    expect(ssoErrorText('sso_cancelled')).toBe('The sign-in was cancelled.')
    for (const code of ['sso_failed', 'constructor', '<b>'])
      expect(ssoErrorText(code)).toContain("The sign-in didn't work")
    for (const none of [undefined, null, '', ['sso_failed']]) expect(ssoErrorText(none)).toBeNull()
  })

  it('escapes next', () => {
    expect(ssoStart('/p/1?a=b&c=d')).toBe('/v1/auth/sso/start?next=%2Fp%2F1%3Fa%3Db%26c%3Dd')
    expect(ssoStart(null)).toBe('/v1/auth/sso/start')
  })
})
