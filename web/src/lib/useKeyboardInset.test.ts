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
import { keyboardHeight } from './useKeyboardInset'

describe('keyboardHeight', () => {
  it('is what the keyboard covers', () => {
    expect(keyboardHeight(740, { height: 440, offsetTop: 0, scale: 1 })).toBe(300)
  })

  it('leaves out what the page has scrolled under the keyboard', () => {
    expect(keyboardHeight(740, { height: 440, offsetTop: 100, scale: 1 })).toBe(200)
  })

  it('ignores browser bars and pinch zoom', () => {
    expect(keyboardHeight(740, { height: 690, offsetTop: 0, scale: 1 })).toBe(0)
    expect(keyboardHeight(740, { height: 370, offsetTop: 0, scale: 2 })).toBe(0)
  })
})
