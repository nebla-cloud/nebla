<!--
Copyright (C) 2026 The Nebla contributors

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
-->

<script setup lang="ts">
import { reactive, ref } from 'vue'
import UIcon from '@nuxt/ui/components/Icon.vue'
import {
  NAMED_KEYS,
  XK_BACKSPACE,
  keystrokes,
  plainText,
  typedChange,
  untypeable,
  type Modifier,
} from './keys'

// Opens the phone's own keyboard on a hidden field, and adds the keys it lacks.
const emit = defineEmits<{ press: [keysym: number, mods: Modifier[]]; type: [text: string] }>()
const open = defineModel<boolean>('open', { default: false })

// The field is never empty, so Backspace always has something to delete.
const FILLER = '_'.repeat(50)
const field = ref<HTMLTextAreaElement | null>(null)
let last = FILLER

const held = reactive<Record<Modifier, boolean>>({ ctrl: false, alt: false })
const problem = ref('')

const keys = [
  { key: 'Escape', label: 'Esc' },
  { key: 'Tab', label: 'Tab' },
  { key: 'ArrowLeft', label: 'Left', icon: 'i-lucide-arrow-left' },
  { key: 'ArrowUp', label: 'Up', icon: 'i-lucide-arrow-up' },
  { key: 'ArrowDown', label: 'Down', icon: 'i-lucide-arrow-down' },
  { key: 'ArrowRight', label: 'Right', icon: 'i-lucide-arrow-right' },
]
const modifiers: { key: Modifier; label: string }[] = [
  { key: 'ctrl', label: 'Ctrl' },
  { key: 'alt', label: 'Alt' },
]

function reset() {
  last = FILLER
  if (field.value) field.value.value = FILLER
}

// Ctrl and Alt apply to one key, then let go.
function press(keysym: number) {
  const mods = (['ctrl', 'alt'] as const).filter((m) => held[m])
  held.ctrl = held.alt = false
  emit('press', keysym, mods)
}

function onInput(e: Event) {
  const now = (e.target as HTMLTextAreaElement).value
  const { backspaces, text } = typedChange(last, now)
  last = now
  for (let i = 0; i < backspaces; i++) press(XK_BACKSPACE)

  const plain = plainText(text)
  const bad = untypeable(plain)
  problem.value = bad.length ? `Can't type ${bad.join(' ')} here` : ''
  const typed = [...plain].filter((c) => !bad.includes(c)).join('')
  if (typed) {
    if (held.ctrl || held.alt) {
      const [first, ...rest] = [...typed]
      press(keystrokes(first!.toLowerCase())![0]!.keysym)
      if (rest.length) emit('type', rest.join(''))
    } else {
      emit('type', typed)
    }
  }
  // Changing the field while a word is being composed would break the keyboard's own state.
  if (!(e as InputEvent).isComposing && (now.length < 10 || now.length > 200)) reset()
}

// A Bluetooth keyboard sends real keys.
function onKeydown(e: KeyboardEvent) {
  const keysym = NAMED_KEYS[e.key]
  if (keysym === undefined || e.isComposing) return
  e.preventDefault()
  press(keysym)
}

function show() {
  reset()
  field.value?.focus({ preventScroll: true })
  field.value?.setSelectionRange(FILLER.length, FILLER.length)
}

function hide() {
  field.value?.blur()
}

function closed() {
  open.value = false
  held.ctrl = held.alt = false
  problem.value = ''
}

defineExpose({ show, hide })

const keyClass =
  'grid h-11 min-w-0 flex-1 cursor-pointer place-items-center rounded-[8px] bg-ink-800 text-sm font-semibold text-(--nb-term-fg) active:bg-ink-700 aria-pressed:bg-(--nb-term-fg) aria-pressed:text-(--nb-term-bg)'
</script>

<template>
  <div class="bg-(--nb-term-bg) text-(--nb-term-fg)">
    <!-- 16px text, so iOS doesn't zoom in when it gets focus. -->
    <textarea
      ref="field"
      class="pointer-events-none absolute bottom-0 left-0 size-px resize-none overflow-hidden text-base opacity-0"
      aria-label="Type into the console"
      tabindex="-1"
      autocomplete="off"
      autocorrect="off"
      autocapitalize="off"
      spellcheck="false"
      @focus="open = true"
      @blur="closed"
      @compositionend="last.length > 200 && reset()"
      @input="onInput"
      @keydown="onKeydown"
    />
    <p v-if="problem" role="status" class="px-3 pt-2 text-xs">{{ problem }}</p>
    <!-- Keeping the press from moving focus keeps the phone's keyboard open. -->
    <div role="group" aria-label="Extra keys" class="flex gap-1 p-1.5" @mousedown.prevent>
      <button
        v-for="k in keys.slice(0, 2)"
        :key="k.key"
        type="button"
        :class="keyClass"
        @click="press(NAMED_KEYS[k.key]!)"
      >
        {{ k.label }}
      </button>
      <button
        v-for="m in modifiers"
        :key="m.key"
        type="button"
        :class="keyClass"
        :aria-pressed="held[m.key]"
        @click="held[m.key] = !held[m.key]"
      >
        {{ m.label }}
      </button>
      <button
        v-for="k in keys.slice(2)"
        :key="k.key"
        type="button"
        :class="keyClass"
        :aria-label="k.label"
        @click="press(NAMED_KEYS[k.key]!)"
      >
        <UIcon :name="k.icon!" class="size-4" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>
