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
// Each curve sweeps out a ribbon as t varies from 0 to 1.
const pathA = (t: number) =>
  `M-80 ${255 + 196 * t} C80 ${290 + 212 * t} 90 ${650 - 210 * t} 396 ${475 - 86 * t} S827 ${100 + 53 * t} 1040 ${245 - 195 * t}`
const pathB = (t: number) =>
  `M-80 ${632 - 120 * t} C160 ${531 + 100 * t} 182 ${212 + 232 * t} 503 ${335 + 68 * t} S844 ${600 - 308 * t} 1040 ${187 + 100 * t}`
const pathC = (t: number) =>
  `M-70 ${475 + 92 * t} C147 ${350 + 98 * t} 230 ${608 - 80 * t} 470 ${509 - 84 * t} S811 ${102 + 244 * t} 1040 ${389 + 100 * t}`

const ribbons = [
  { curve: pathA, opacity: 0.56 },
  { curve: pathB, opacity: 0.39 },
  { curve: pathC, opacity: 0.26 },
]
const strands = Array.from({ length: 47 }, (_, index) => {
  const t = index / 46
  return { t, weight: Math.sin(Math.PI * t) ** 2 }
})

// A stable sky across login, setup and invitation screens.
let seed = 430
function random() {
  seed = (16807 * seed) % 2147483647
  return seed / 2147483647
}
const stars = Array.from({ length: 250 }, () => ({
  x: random() * 100 + '%',
  y: random() * 100 + '%',
  size: random(),
}))
const flares = [
  [15, 26, 5],
  [9, 69, 3],
  [86, 73, 4],
  [80, 15, 3],
  [91, 32, 5],
  [31, 9, 2],
  [62, 91, 2],
  [8, 42, 2],
  [89, 58, 2],
  [19, 84, 2],
] as const
</script>
<template>
  <div aria-hidden="true" class="sky pointer-events-none absolute inset-0 -z-10 overflow-hidden">
    <svg
      class="ribbons absolute inset-0 size-full"
      viewBox="0 0 960 720"
      preserveAspectRatio="none"
    >
      <defs>
        <linearGradient id="lightwave" x1="0" y1="0" x2="1" y2="0">
          <stop stop-color="var(--color-mint-deep)" />
          <stop offset=".19" stop-color="var(--color-mint)" />
          <stop offset=".43" stop-color="var(--color-sky-deep)" />
          <stop offset=".71" stop-color="var(--color-sky)" />
          <stop offset=".95" stop-color="var(--color-rose-deep)" />
        </linearGradient>
        <linearGradient id="veil" x1="0" y1="0" x2="1" y2="0">
          <stop stop-color="var(--color-mint-deep)" />
          <stop offset=".3" stop-color="var(--color-sky-deep)" />
          <stop offset=".66" stop-color="var(--color-sky-deep)" />
          <stop offset="1" stop-color="var(--color-rose-deep)" />
        </linearGradient>
        <filter id="mist" x="-50%" y="-100%" width="200%" height="300%">
          <feGaussianBlur stdDeviation="36" />
        </filter>
        <filter id="bloom" x="-50%" y="-100%" width="200%" height="300%">
          <feGaussianBlur stdDeviation="7" />
        </filter>
      </defs>
      <g v-for="{ curve, opacity } in ribbons" :key="opacity" fill="none">
        <path
          :d="curve(0.55)"
          stroke="url(#veil)"
          stroke-width="96"
          :opacity="opacity"
          filter="url(#mist)"
        />
        <path
          :d="curve(0.6)"
          stroke="url(#veil)"
          stroke-width="16"
          :opacity="opacity"
          filter="url(#bloom)"
        />
        <g stroke="url(#lightwave)">
          <path
            v-for="{ t, weight } in strands"
            :key="t"
            :d="curve(t)"
            :stroke-width="0.7 + weight * 0.45"
            :opacity="opacity * (0.12 + 0.55 * weight)"
          />
          <path :d="curve(0.61)" stroke-width="1.45" :opacity="opacity * 1.35" />
          <path :d="curve(0.64)" stroke-width="2.3" :opacity="opacity" filter="url(#bloom)" />
        </g>
      </g>
    </svg>
    <svg class="stars absolute inset-0 size-full" fill="currentColor">
      <circle
        v-for="s in stars"
        :key="s.x"
        :cx="s.x"
        :cy="s.y"
        :r="0.2 + 0.95 * s.size ** 3"
        :opacity="0.18 + 0.68 * s.size"
      />
      <svg
        v-for="[x, y, k] in flares"
        :key="x"
        :x="x + '%'"
        :y="y + '%'"
        width="1"
        height="1"
        overflow="visible"
      >
        <path
          :transform="'scale(' + k / 6 + ')'"
          d="M0-7C.6-1.4 1-1 6 0C1 1 .6 1.4 0 7C-.6 1.4-1 1-6 0C-1-1-.6-1.4 0-7Z"
        />
      </svg>
    </svg>
  </div>
</template>
<style scoped>
.sky {
  color: var(--color-ink-400);
  opacity: 0.75;
  --haze: 0.48;
}
.dark .sky {
  background: var(--nb-sidebar);
  color: white;
  opacity: 1;
  --haze: 0.25;
}
.sky::before {
  content: '';
  position: absolute;
  inset: 0;
  opacity: var(--haze);
  background:
    radial-gradient(ellipse 49% 44% at 8% 76%, var(--color-mint-deep), transparent 86%),
    radial-gradient(ellipse 52% 46% at 92% 36%, var(--color-rose-deep), transparent 86%),
    radial-gradient(ellipse 53% 66% at 53% 47%, var(--color-sky-deep), transparent 94%);
}
@media (max-width: 530px) {
  .ribbons {
    left: -5%;
    top: 0;
    width: 110%;
    height: 210px;
    mask-image: linear-gradient(black 72%, transparent);
  }
  .sky::before {
    background:
      radial-gradient(ellipse 72% 38% at 0 23%, var(--color-mint-deep), transparent),
      radial-gradient(ellipse 65% 32% at 100% 11%, var(--color-rose-deep), transparent),
      radial-gradient(ellipse 78% 46% at 50% 26%, var(--color-sky-deep), transparent);
  }
}
</style>
