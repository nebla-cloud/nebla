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
import { afterEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import TouchKeyboard from './TouchKeyboard.vue'

let wrapper: VueWrapper | undefined
afterEach(() => wrapper?.unmount())

function open() {
  const w = mount(TouchKeyboard, { attachTo: document.body })
  wrapper = w
  const vm = w.vm as unknown as { show: () => void; hide: () => void }
  vm.show()
  const field = w.get('textarea')
  const el = field.element as HTMLTextAreaElement
  const button = (name: string) =>
    w.findAll('button').find((b) => (b.attributes('aria-label') ?? b.text()) === name)!
  return { w, vm, field, el, button }
}

describe('TouchKeyboard', () => {
  it('follows the focus of its field', () => {
    const { w, vm, el } = open()
    expect(document.activeElement).toBe(el)
    vm.hide()
    expect(w.emitted('update:open')).toEqual([[true], [false]])
  })

  it('sends typed text and deletions', async () => {
    const { w, field, el } = open()
    await field.setValue(`${el.value}ls`)
    await field.setValue(el.value.slice(0, -1))
    expect(w.emitted('type')).toEqual([['ls']])
    expect(w.emitted('press')).toEqual([[0xff08, []]])
  })

  it('holds Ctrl for one key', async () => {
    const { w, field, el, button } = open()
    await button('Ctrl').trigger('click')
    expect(button('Ctrl').attributes('aria-pressed')).toBe('true')
    await field.setValue(`${el.value}C`)
    expect(w.emitted('press')).toEqual([[0x63, ['ctrl']]])
    expect(button('Ctrl').attributes('aria-pressed')).toBe('false')
    await field.setValue(`${el.value}d`)
    expect(w.emitted('type')).toEqual([['d']])
  })

  it('combines both modifiers with an extra key', async () => {
    const { w, button } = open()
    await button('Ctrl').trigger('click')
    await button('Alt').trigger('click')
    await button('Left').trigger('click')
    expect(w.emitted('press')).toEqual([[0xff51, ['ctrl', 'alt']]])
  })

  it('names characters it cannot type and sends the rest', async () => {
    const { w, field, el } = open()
    await field.setValue(`${el.value}caf\u00e9`)
    expect(w.emitted('type')).toEqual([['caf']])
    expect(w.get('[role="status"]').text()).toBe("Can't type \u00e9 here")
  })

  it('always leaves something for Backspace to delete', async () => {
    const { field, el } = open()
    await field.setValue('___')
    expect(el.value.length).toBeGreaterThan(10)
  })

  it('sends Tab from a real keyboard instead of moving focus', async () => {
    const { w, field, el } = open()
    await field.trigger('keydown', { key: 'Tab' })
    expect(w.emitted('press')).toEqual([[0xff09, []]])
    expect(document.activeElement).toBe(el)
  })
})
