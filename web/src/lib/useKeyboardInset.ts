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

import { onBeforeUnmount, onMounted } from 'vue'

// Pinch zoom also shrinks the visual viewport, and browser bars move it a little; neither is a keyboard.
const MIN_KEYBOARD = 120

export function keyboardHeight(
  layoutHeight: number,
  vv: { height: number; offsetTop: number; scale: number },
): number {
  if (Math.abs(vv.scale - 1) > 0.01) return 0
  const covered = Math.round(layoutHeight - vv.height - vv.offsetTop)
  return covered >= MIN_KEYBOARD ? covered : 0
}

// iOS lays the keyboard over the page, so fixed elements need its height. Other browsers shrink the page.
export function useKeyboardInset(): void {
  const vv = window.visualViewport
  if (!vv) return
  const root = document.documentElement.style
  const update = () => {
    root.setProperty('--nb-keyboard', `${keyboardHeight(window.innerHeight, vv)}px`)
    root.setProperty('--nb-viewport-top', `${Math.max(0, Math.round(vv.offsetTop))}px`)
  }
  onMounted(() => {
    update()
    vv.addEventListener('resize', update)
    vv.addEventListener('scroll', update)
  })
  onBeforeUnmount(() => {
    vv.removeEventListener('resize', update)
    vv.removeEventListener('scroll', update)
  })
}
