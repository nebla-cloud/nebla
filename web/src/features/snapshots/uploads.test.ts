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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from 'msw'
import { setProjectSource } from '@/api/client'
import { ApiError } from '@/api/errors'
import { json, server } from '@/test/server'
import {
  CLOSED_MESSAGE,
  cancelUpload,
  resetUploads,
  startUpload,
  tuning,
  useUploads,
} from './uploads'

const snapshot = { id: 9, name: 'img', status: 'creating' }
const action = { id: 50, command: 'import_snapshot', status: 'running', progress: 0 }
const err = (status: number, code: string, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify({ error: { code, message: code + ' happened' } }), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  })

const bytes = (n: number) => new File([new Uint8Array(n).fill(7)], 'disk.qcow2')
const entry = () => useUploads().value[0]
const body = { upload: { file_name: 'disk.qcow2', size: 10 }, location: '4' }

let puts: { offset: number; len: number }[]
let sleeps: number[]
let posts: unknown[]
let clock: number

function serve(opts: { chunkMax?: number; put?: (n: number) => Response | undefined } = {}) {
  puts = []
  posts = []
  let offset = 0
  let calls = 0
  server.use(
    http.post('*/v1/snapshots', async ({ request }) => {
      posts.push(await request.json())
      return json(201, {
        snapshot,
        action,
        upload: { offset: 0, size: 10, chunk_max: opts.chunkMax ?? 4 },
      })
    }),
    http.put('*/v1/snapshots/9/upload', async ({ request }) => {
      const at = Number(request.headers.get('Upload-Offset'))
      const len = (await request.arrayBuffer()).byteLength
      puts.push({ offset: at, len })
      const fail = opts.put?.(++calls)
      if (fail) return fail
      offset = at + len
      return json(200, { offset, size: 10, state: offset === 10 ? 'processing' : 'receiving' })
    }),
    http.get('*/v1/snapshots/9/upload', () => json(200, { offset, size: 10, state: 'receiving' })),
  )
}

const done = () => vi.waitFor(() => expect(entry()?.state).not.toBe('uploading'))

beforeEach(() => {
  resetUploads()
  sleeps = []
  clock = 0
  tuning.sleep = async (ms) => {
    sleeps.push(ms)
    clock += ms
  }
  tuning.now = () => clock
})
afterEach(() => resetUploads())

describe('uploads', () => {
  it('posts the file name and size, then sends chunks at their offsets', async () => {
    serve()
    await startUpload(bytes(10), body)
    await done()
    expect(posts).toEqual([body])
    expect(puts).toEqual([
      { offset: 0, len: 4 },
      { offset: 4, len: 4 },
      { offset: 8, len: 2 },
    ])
    expect(entry()).toMatchObject({
      id: 9,
      fileName: 'disk.qcow2',
      sent: 10,
      size: 10,
      state: 'processing',
    })
  })

  it('asks for the offset after a failed chunk and resumes there', async () => {
    serve({ put: (n) => (n === 2 ? err(500, 'internal') : undefined) })
    await startUpload(bytes(10), body)
    await done()
    expect(puts.map((p) => p.offset)).toEqual([0, 4, 4, 8])
    expect(sleeps).toEqual([1000])
    expect(entry()?.state).toBe('processing')
  })

  it('treats an offset mismatch at the file size as done', async () => {
    serve({ put: (n) => (n === 3 ? err(409, 'upload_offset_mismatch') : undefined) })
    server.use(
      http.get('*/v1/snapshots/9/upload', () =>
        json(200, { offset: 10, size: 10, state: 'processing' }),
      ),
    )
    await startUpload(bytes(10), body)
    await done()
    expect(entry()).toMatchObject({ state: 'processing', sent: 10 })
  })

  it('gives up after five tries at one offset and keeps the error', async () => {
    serve({ put: (n) => (n >= 2 ? err(503, 'upstream_down') : undefined) })
    await startUpload(bytes(10), body)
    await done()
    expect(puts.filter((p) => p.offset === 4)).toHaveLength(5)
    expect(sleeps).toEqual([1000, 2000, 4000, 8000])
    expect(entry()).toMatchObject({ state: 'failed', sent: 4 })
    expect(entry()?.error).toContain('upstream_down happened')
  })

  it('stops at once on an image error', async () => {
    serve({ put: (n) => (n === 3 ? err(422, 'checksum_mismatch') : undefined) })
    await startUpload(bytes(10), body)
    await done()
    expect(puts).toHaveLength(3)
    expect(entry()).toMatchObject({ state: 'failed', error: 'checksum_mismatch happened' })
  })

  it('waits for Retry-After while the import job picks a host', async () => {
    serve({
      put: (n) => (n === 1 ? err(409, 'upload_not_ready', { 'Retry-After': '3' }) : undefined),
    })
    await startUpload(bytes(10), body)
    await done()
    expect(sleeps).toEqual([3000])
    expect(entry()?.state).toBe('processing')
  })

  it('registers beforeunload only while an upload runs', async () => {
    const add = vi.spyOn(window, 'addEventListener')
    const remove = vi.spyOn(window, 'removeEventListener')
    serve()
    await startUpload(bytes(10), body)
    expect(add.mock.calls.filter((c) => c[0] === 'beforeunload')).toHaveLength(1)
    await done()
    expect(remove.mock.calls.filter((c) => c[0] === 'beforeunload')).toHaveLength(1)
    add.mockRestore()
    remove.mockRestore()
  })

  it('cancels: deletes the upload, waits for the action to fail, then deletes the snapshot', async () => {
    const calls: string[] = []
    let polls = 0
    serve({ put: () => new Promise(() => {}) as never })
    server.use(
      http.delete(
        '*/v1/snapshots/9/upload',
        () => (calls.push('upload'), new Response(null, { status: 204 })),
      ),
      http.get('*/v1/actions/50', () =>
        json(200, { ...action, status: ++polls < 2 ? 'running' : 'error' }),
      ),
      http.delete(
        '*/v1/snapshots/9',
        () => (calls.push('snapshot'), json(200, { action: { ...action, id: 51 } })),
      ),
    )
    await startUpload(bytes(10), body)
    await cancelUpload(9)
    expect(calls).toEqual(['upload', 'snapshot'])
    expect(polls).toBe(2)
    expect(entry()?.state).toBe('cancelled')
  })

  it('keeps the snapshot when the upload is already closed', async () => {
    const calls: string[] = []
    serve({ put: () => new Promise(() => {}) as never })
    server.use(
      http.delete('*/v1/snapshots/9/upload', () => err(410, 'upload_closed')),
      http.delete('*/v1/snapshots/9', () => (calls.push('snapshot'), json(200, { action }))),
    )
    await startUpload(bytes(10), body)
    await cancelUpload(9)
    expect(calls).toEqual([])
    expect(entry()?.state).toBe('processing')
  })

  it('rejects when the snapshot cannot be created', async () => {
    server.use(http.post('*/v1/snapshots', () => err(422, 'invalid_input')))
    await expect(startUpload(bytes(10), body)).rejects.toBeInstanceOf(ApiError)
    expect(useUploads().value).toEqual([])
  })

  it('gives five fresh tries when a failed chunk was stored anyway', async () => {
    serve({ put: (n) => (n >= 2 ? err(503, 'upstream_down') : undefined) })
    // The failed PUT at 4 stored its bytes, so the offset moves to 8.
    server.use(
      http.get('*/v1/snapshots/9/upload', () =>
        json(200, { offset: 8, size: 10, state: 'receiving' }),
      ),
    )
    await startUpload(bytes(10), body)
    await done()
    expect(puts.filter((p) => p.offset === 8)).toHaveLength(5)
    expect(sleeps).toEqual([1000, 1000, 2000, 4000, 8000])
    expect(entry()?.state).toBe('failed')
  })

  it('does not retry upload_failed', async () => {
    serve({ put: (n) => (n === 2 ? err(502, 'upload_failed') : undefined) })
    await startUpload(bytes(10), body)
    await done()
    expect(puts).toHaveLength(2)
    expect(sleeps).toEqual([])
    expect(entry()).toMatchObject({ state: 'failed', error: 'upload_failed happened' })
  })

  it('runs a cancel once and drops the unload guard while cancelling', async () => {
    const calls: string[] = []
    const remove = vi.spyOn(window, 'removeEventListener')
    serve({ put: () => new Promise(() => {}) as never })
    server.use(
      http.delete(
        '*/v1/snapshots/9/upload',
        () => (calls.push('upload'), new Response(null, { status: 204 })),
      ),
      http.get('*/v1/actions/50', () => json(200, { ...action, status: 'error' })),
      http.delete(
        '*/v1/snapshots/9',
        () => (calls.push('snapshot'), json(200, { action: { ...action, id: 51 } })),
      ),
    )
    await startUpload(bytes(10), body)
    const first = cancelUpload(9)
    expect(entry()?.state).toBe('cancelling')
    expect(remove.mock.calls.filter((c) => c[0] === 'beforeunload')).toHaveLength(1)
    await cancelUpload(9)
    await first
    expect(calls).toEqual(['upload', 'snapshot'])
    expect(entry()?.state).toBe('cancelled')
    remove.mockRestore()
  })

  it('cancels in the project the upload started in', async () => {
    const ids: (string | null)[] = []
    serve({ put: () => new Promise(() => {}) as never })
    let project = 7
    setProjectSource(() => project)
    server.use(
      http.delete('*/v1/snapshots/9/upload', () => new Response(null, { status: 204 })),
      http.get('*/v1/actions/50', () => json(200, { ...action, status: 'error' })),
      http.delete(
        '*/v1/snapshots/9',
        ({ request }) => (ids.push(request.headers.get('Project-ID')), json(200, { action })),
      ),
    )
    await startUpload(bytes(10), body)
    project = 8
    await cancelUpload(9)
    setProjectSource(null)
    expect(ids).toEqual(['7'])
  })
  it('fails when the last chunk failed and its reply was lost', async () => {
    // The last chunk is taken, then a proxy times out while Proxmox stores the file and the checksum fails.
    serve({ put: (n) => (n === 3 ? err(504, 'gateway_timeout') : undefined) })
    server.use(
      http.get('*/v1/snapshots/9/upload', () =>
        json(200, { offset: 10, size: 10, state: 'closed' }),
      ),
      http.get('*/v1/snapshots/9', () => json(200, { ...snapshot, status: 'error' })),
    )
    await startUpload(bytes(10), body)
    await done()
    expect(entry()).toMatchObject({ state: 'failed', error: CLOSED_MESSAGE })
  })

  it('counts a closed upload whose snapshot is available as done', async () => {
    serve({ put: (n) => (n === 3 ? err(504, 'gateway_timeout') : undefined) })
    server.use(
      http.get('*/v1/snapshots/9/upload', () =>
        json(200, { offset: 10, size: 10, state: 'closed' }),
      ),
      http.get('*/v1/snapshots/9', () => json(200, { ...snapshot, status: 'available' })),
    )
    await startUpload(bytes(10), body)
    await done()
    expect(entry()).toMatchObject({ state: 'processing', sent: 10 })
  })

  it('counts processing at the file size after a lost reply as done', async () => {
    serve({ put: (n) => (n === 3 ? err(504, 'gateway_timeout') : undefined) })
    server.use(
      http.get('*/v1/snapshots/9/upload', () =>
        json(200, { offset: 10, size: 10, state: 'processing' }),
      ),
    )
    await startUpload(bytes(10), body)
    await done()
    expect(entry()).toMatchObject({ state: 'processing', sent: 10 })
  })

  it('waits out upload_not_ready for minutes, not tries', async () => {
    serve({
      put: (n) => (n <= 90 ? err(409, 'upload_not_ready', { 'Retry-After': '2' }) : undefined),
    })
    await startUpload(bytes(10), body)
    await done()
    expect(sleeps).toHaveLength(90)
    expect(entry()?.state).toBe('processing')
  })

  it('gives up on upload_not_ready after four minutes', async () => {
    serve({ put: () => err(409, 'upload_not_ready', { 'Retry-After': '2' }) })
    await startUpload(bytes(10), body)
    await done()
    expect(clock).toBe(4 * 60 * 1000)
    expect(puts).toHaveLength(121)
    expect(entry()?.state).toBe('failed')
  })
})
