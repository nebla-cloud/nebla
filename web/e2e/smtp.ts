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
import { createServer, type Server } from 'node:net'

export type Mail = { to: string; data: string }

export type SmtpCatcher = {
  port: number
  messages: Mail[]
  close(): Promise<void>
}

// A loopback SMTP server that speaks only what Go's net/smtp client sends: no TLS, no AUTH.
export async function startSmtpCatcher(): Promise<SmtpCatcher> {
  const messages: Mail[] = []
  const sockets = new Set<import('node:net').Socket>()
  const server: Server = createServer((socket) => {
    sockets.add(socket)
    socket.on('close', () => sockets.delete(socket))
    socket.on('error', () => {})
    let buffer = ''
    let to = ''
    let data: string[] | null = null
    const reply = (line: string) => socket.write(`${line}\r\n`)
    reply('220 catcher ESMTP')
    socket.on('data', (chunk) => {
      buffer += chunk.toString('utf8')
      for (let end = buffer.indexOf('\r\n'); end >= 0; end = buffer.indexOf('\r\n')) {
        const line = buffer.slice(0, end)
        buffer = buffer.slice(end + 2)
        if (data) {
          if (line === '.') {
            messages.push({ to, data: data.join('\r\n') })
            data = null
            reply('250 queued')
          } else data.push(line.startsWith('..') ? line.slice(1) : line)
          continue
        }
        const verb = line.slice(0, 4).toUpperCase()
        if (verb === 'EHLO' || verb === 'HELO') reply('250 catcher')
        else if (verb === 'MAIL') reply('250 ok')
        else if (verb === 'RCPT') {
          to = /<([^>]*)>/.exec(line)?.[1] ?? ''
          reply('250 ok')
        } else if (verb === 'DATA') {
          data = []
          reply('354 end with <CRLF>.<CRLF>')
        } else if (verb === 'RSET' || verb === 'NOOP') reply('250 ok')
        else if (verb === 'QUIT') {
          reply('221 bye')
          socket.end()
        } else reply('502 not supported')
      }
    })
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('smtp catcher has no port')
  return {
    port: address.port,
    messages,
    close: () =>
      new Promise<void>((resolve) => {
        for (const s of sockets) s.destroy()
        server.close(() => resolve())
      }),
  }
}

function decodePart(headers: string, body: string): string {
  const encoding = /^content-transfer-encoding:\s*(\S+)/im.exec(headers)?.[1]?.toLowerCase()
  if (encoding === 'base64') return Buffer.from(body.replace(/\s/g, ''), 'base64').toString('utf8')
  if (encoding === 'quoted-printable') {
    const bytes = body
      .replace(/=\r?\n/g, '')
      .replace(/=([0-9A-F]{2})/gi, (_, hex: string) => String.fromCharCode(parseInt(hex, 16)))
    return Buffer.from(bytes, 'latin1').toString('utf8')
  }
  return body
}

// The decoded text/plain part of a raw message, looking inside nested multiparts.
export function plainText(raw: string): string {
  const split = raw.search(/\r?\n\r?\n/)
  if (split < 0) return ''
  const headers = raw.slice(0, split)
  const body = raw.slice(split).replace(/^\r?\n\r?\n/, '')
  const type =
    /^content-type:\s*([^;\r\n]+)/im.exec(headers)?.[1]?.trim().toLowerCase() ?? 'text/plain'
  if (type.startsWith('multipart/')) {
    // Header values may be folded onto the next line, so look for the boundary across the whole block.
    const boundary = /boundary="?([^";\r\n\s]+)"?/i.exec(headers.replace(/\r?\n\s+/g, ' '))?.[1]
    if (!boundary) return ''
    for (const part of body.split(`--${boundary}`).slice(1)) {
      if (part.startsWith('--')) break
      const text = plainText(part.replace(/^\r?\n/, ''))
      if (text) return text
    }
    return ''
  }
  return type === 'text/plain' ? decodePart(headers, body) : ''
}

// The reset link in the first message to `to`.
export function resetLink(catcher: SmtpCatcher, to: string): string | undefined {
  for (const m of catcher.messages) {
    if (m.to !== to) continue
    const link = /https?:\/\/\S+#token=\S+/.exec(plainText(m.data))?.[0]
    if (link) return link
  }
  return undefined
}
