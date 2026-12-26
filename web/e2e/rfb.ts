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

/// <reference lib="dom" />
import type { Page } from '@playwright/test'

// A tiny RFB 3.8 server in place of the console's websocket, so noVNC connects to a blank screen.
// Returns the key presses it gets as [keysym, down].
export async function fakeConsole(page: Page): Promise<{ keys: [number, boolean][] }> {
  const keys: [number, boolean][] = []
  await page.routeWebSocket(/\/v1\/console\//, (ws) => {
    let stage: 'version' | 'security' | 'init' | 'open' = 'version'
    const width = 720
    const height = 400
    ws.onMessage((message) => {
      const data = Buffer.from(message as Buffer)
      if (stage === 'version') {
        stage = 'security'
        ws.send(Buffer.from([1, 1])) // one security type: none
      } else if (stage === 'security') {
        stage = 'init'
        ws.send(Buffer.from([0, 0, 0, 0]))
      } else if (stage === 'init') {
        stage = 'open'
        const name = Buffer.from('test')
        const init = Buffer.alloc(24)
        init.writeUInt16BE(width, 0)
        init.writeUInt16BE(height, 2)
        // 32 bits per pixel, depth 24, little-endian true colour.
        init.set([32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16], 4)
        init.writeUInt32BE(name.length, 20)
        ws.send(Buffer.concat([init, name]))
      } else {
        // Client messages can share a frame; walk them by length.
        for (let at = 0; at < data.length;) {
          const type = data[at]!
          if (type === 4) keys.push([data.readUInt32BE(at + 4), data[at + 1] === 1])
          const size =
            type === 0
              ? 20
              : type === 2
                ? 4 + 4 * data.readUInt16BE(at + 2)
                : type === 3
                  ? 10
                  : type === 4
                    ? 8
                    : type === 5
                      ? 6
                      : data.length
          at += size
        }
      }
    })
    ws.send(Buffer.from('RFB 003.008\n'))
  })
  // noVNC only looks for send() and the rest one level up, and Playwright's socket is a subclass.
  await page.addInitScript(() => {
    const own = window.WebSocket.prototype
    const base = Object.getPrototypeOf(own) as object
    for (const [name, member] of Object.entries(Object.getOwnPropertyDescriptors(base)))
      if (!Object.hasOwn(own, name)) Object.defineProperty(own, name, member)
  })
  return { keys }
}
