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
import { plainText, typedChange, untypeable } from './keys'

describe('typedChange', () => {
  it('reports added text', () => {
    expect(typedChange('__', '__ls')).toEqual({ backspaces: 0, text: 'ls' })
  })

  it('reports deletions', () => {
    expect(typedChange('__ls', '__')).toEqual({ backspaces: 2, text: '' })
  })

  it('retypes from the first change when the keyboard corrects a word', () => {
    expect(typedChange('__teh', '__the ')).toEqual({ backspaces: 2, text: 'he ' })
  })

  it('counts an emoji as one character', () => {
    expect(typedChange('_😀', '_')).toEqual({ backspaces: 1, text: '' })
  })
})

describe('plainText', () => {
  it('undoes smart punctuation', () => {
    const plain = plainText('\u201ca\u201d \u2018b\u2019\u2014c\u2013d\u2026\u00a0')
    expect(plain).toBe('"a" \'b\'--c-d... ')
    expect(untypeable(plain)).toEqual([])
  })
})
