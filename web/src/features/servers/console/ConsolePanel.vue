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
import { computed, nextTick, onMounted, ref, toRef } from 'vue'
import { useMediaQuery } from '@vueuse/core'
import type { DropdownMenuItem } from '@nuxt/ui'
import UButton from '@nuxt/ui/components/Button.vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'
import UIcon from '@nuxt/ui/components/Icon.vue'
import PasteDialog from './PasteDialog.vue'
import TouchKeyboard from './TouchKeyboard.vue'
import VncScreen from './VncScreen.vue'
import { useConsole } from './useConsole'

const props = withDefaults(
  defineProps<{
    serverId: number
    autoConnect?: boolean
    fill?: boolean
    // The #actions slot is hidden on phones; these go in the menu there instead.
    menu?: DropdownMenuItem[]
  }>(),
  {
    autoConnect: true,
    fill: false,
    menu: () => [],
  },
)

const con = useConsole(toRef(props, 'serverId'))
const { state, error, grant } = con
const screen = ref<InstanceType<typeof VncScreen> | null>(null)
const root = ref<HTMLElement | null>(null)
const pasteOpen = ref(false)
const keyboard = ref<InstanceType<typeof TouchKeyboard> | null>(null)
const typing = ref(false)
const touch = useMediaQuery('(pointer: coarse)')
const fullSize = ref(false)

const label = computed(
  () =>
    ({
      idle: 'Disconnected',
      connecting: 'Connecting…',
      connected: 'Connected',
      disconnected: 'Disconnected',
      failed: "Couldn't connect",
    })[state.value],
)
const live = computed(() => state.value === 'connected')
const canFullscreen = typeof document !== 'undefined' && document.fullscreenEnabled === true

async function onConnect() {
  con.opened()
  await nextTick()
  if (fullSize.value) screen.value?.setFullSize(true)
  screen.value?.focus()
}

function onCredentials() {
  con.fail("The console didn't accept its password. Try again.")
}

function ctrlAltDel() {
  screen.value?.sendCtrlAltDel()
  screen.value?.focus()
}

function typeText(text: string) {
  screen.value?.typeText(text)
  screen.value?.focus()
}

function toggleKeyboard() {
  if (typing.value) keyboard.value?.hide()
  else keyboard.value?.show()
}

function toggleSize() {
  fullSize.value = !fullSize.value
  screen.value?.setFullSize(fullSize.value)
}

const phoneMenu = computed<DropdownMenuItem[][]>(() => {
  const own: DropdownMenuItem[] = [
    {
      label: 'Ctrl+Alt+Del',
      icon: 'i-lucide-keyboard',
      disabled: !live.value,
      onSelect: ctrlAltDel,
    },
    {
      label: 'Paste text',
      icon: 'i-lucide-clipboard-paste',
      disabled: !live.value,
      onSelect: () => (pasteOpen.value = true),
    },
  ]
  if (canFullscreen)
    own.push({ label: 'Fullscreen', icon: 'i-lucide-maximize', onSelect: fullscreen })
  return props.menu.length ? [own, props.menu] : [own]
})

function fullscreen() {
  void root.value?.requestFullscreen().catch(() => {})
}

onMounted(() => {
  if (props.autoConnect) void con.connect()
})
</script>

<template>
  <div
    ref="root"
    class="flex flex-col overflow-hidden rounded-(--nb-radius-panel) border border-default bg-elevated [&:fullscreen]:h-screen [&:fullscreen]:rounded-none [&:fullscreen]:border-0"
    :class="[
      typing
        ? 'fixed inset-x-0 top-(--nb-viewport-top,0px) z-50 h-[calc(100dvh-var(--nb-keyboard))] rounded-none border-0'
        : fill
          ? 'h-full'
          : 'h-[70dvh] min-h-80',
    ]"
  >
    <div class="flex flex-wrap items-center gap-2 border-b border-default px-3 py-2">
      <span class="mr-auto inline-flex items-center gap-1.5 text-sm font-medium" role="status">
        <span
          aria-hidden="true"
          class="inline-block size-2 rounded-full"
          :class="live ? 'bg-(--nb-run)' : state === 'failed' ? 'bg-(--nb-err)' : 'bg-(--nb-off)'"
        />
        {{ label }}
      </span>
      <div v-if="touch && live" class="flex gap-2" @mousedown.prevent>
        <UButton
          size="sm"
          color="neutral"
          :variant="fullSize ? 'solid' : 'outline'"
          icon="i-lucide-zoom-in"
          aria-label="Full size"
          :aria-pressed="fullSize"
          @click="toggleSize"
        />
        <UButton
          size="sm"
          color="neutral"
          :variant="typing ? 'solid' : 'outline'"
          icon="i-lucide-keyboard"
          :aria-pressed="typing"
          @click="toggleKeyboard"
        >
          Keyboard
        </UButton>
      </div>
      <UDropdownMenu :items="phoneMenu" :content="{ align: 'end' }">
        <UButton
          size="sm"
          color="neutral"
          variant="outline"
          icon="i-lucide-ellipsis"
          aria-label="More console actions"
          class="sm:hidden"
        />
      </UDropdownMenu>
      <UButton
        size="sm"
        color="neutral"
        variant="outline"
        icon="i-lucide-keyboard"
        class="max-sm:hidden"
        :disabled="!live"
        @click="ctrlAltDel"
      >
        Ctrl+Alt+Del
      </UButton>
      <UButton
        size="sm"
        color="neutral"
        variant="outline"
        icon="i-lucide-clipboard-paste"
        class="max-sm:hidden"
        :disabled="!live"
        @click="pasteOpen = true"
      >
        Paste text
      </UButton>
      <div v-if="$slots.actions" class="contents max-sm:hidden"><slot name="actions" /></div>
      <UButton
        v-if="canFullscreen"
        size="sm"
        color="neutral"
        variant="outline"
        icon="i-lucide-maximize"
        aria-label="Fullscreen"
        title="Fullscreen"
        class="max-sm:hidden"
        @click="fullscreen"
      />
    </div>

    <div class="relative min-h-0 flex-1 bg-(--nb-term-bg) text-(--nb-term-fg)">
      <VncScreen
        v-if="grant"
        ref="screen"
        :key="grant.wss_url"
        :url="grant.wss_url"
        :password="grant.password"
        @connect="onConnect"
        @disconnect="con.closed()"
        @credentials-required="onCredentials"
      />
      <div
        v-if="!live"
        class="absolute inset-0 flex flex-col items-center justify-center gap-3 p-6 text-center"
      >
        <UIcon
          v-if="state === 'connecting'"
          name="i-lucide-loader-circle"
          class="size-6 motion-safe:animate-spin"
        />
        <template v-else-if="state === 'failed'">
          <p class="max-w-sm text-sm">{{ error }}</p>
          <UButton
            color="neutral"
            variant="solid"
            class="bg-(--nb-term-fg) text-(--nb-term-bg) hover:bg-(--nb-term-muted)"
            @click="con.connect()"
          >
            Try again
          </UButton>
        </template>
        <UButton
          v-else
          color="neutral"
          variant="solid"
          class="bg-(--nb-term-fg) text-(--nb-term-bg) hover:bg-(--nb-term-muted)"
          @click="con.connect()"
        >
          Reconnect
        </UButton>
      </div>
    </div>

    <TouchKeyboard
      v-if="touch && live"
      ref="keyboard"
      v-model:open="typing"
      class="relative"
      @press="(keysym, mods) => screen?.press(keysym, mods)"
      @type="(text) => screen?.typeText(text)"
    />

    <p v-if="live && !touch" class="border-t border-default px-3 py-1.5 text-xs text-muted">
      Keys go to the server while the screen has focus. Click outside it to get them back.
    </p>

    <PasteDialog v-model:open="pasteOpen" @submit="typeText" />
  </div>
</template>
