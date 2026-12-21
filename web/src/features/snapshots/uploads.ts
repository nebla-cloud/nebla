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

import { readonly, ref, type Ref } from 'vue'
import { api, currentProject } from '@/api/client'
import { ApiError, errorMessage, unwrap } from '@/api/errors'
import type { components } from '@/api/schema'
import { deleteSnapshot } from './queries'

export type SnapshotUploadInput = components['schemas']['SnapshotInput'] & {
  upload: NonNullable<components['schemas']['SnapshotInput']['upload']>
}

export type UploadEntry = {
  id: number
  fileName: string
  sent: number
  size: number
  bytesPerSec: number
  state: 'uploading' | 'cancelling' | 'processing' | 'failed' | 'cancelled'
  error?: string
}

const CHUNK = 32 * 2 ** 20
const BACKOFF_MS = [1000, 2000, 4000, 8000, 16000]
const ACTION_POLL_MS = 1500
const ACTION_POLLS = 80
// upload_not_ready lasts until the import job picks a host; a busy queue delays that, so the wait is bounded by time,
// under the job's 5-minute window for the first byte.
const NOT_READY_MS = 4 * 60 * 1000

export const CLOSED_MESSAGE = "The upload failed. The snapshot's activity says why."

// Tests replace sleep, the clock and the chunk size.
export const tuning = {
  chunk: CHUNK,
  sleep: (ms: number) => new Promise<void>((r) => setTimeout(r, ms)),
  now: () => Date.now(),
}

type Run = {
  file: File
  project: number | null
  actionId: number
  abort: AbortController
}

// Module-level on purpose: the uploads must outlive the page that started them.
const entries = ref<UploadEntry[]>([])
const runs = new Map<number, Run>()
let refresh: (() => void) | null = null

export const useUploads = (): Readonly<Ref<UploadEntry[]>> =>
  readonly(entries) as Ref<UploadEntry[]>

// The tray registers this so a finished upload refreshes the snapshot lists.
export function onUploadSettled(fn: (() => void) | null): void {
  refresh = fn
}

export function dismissUpload(id: number): void {
  entries.value = entries.value.filter(
    (e) => e.id !== id || e.state === 'uploading' || e.state === 'cancelling',
  )
  runs.delete(id)
}

// For tests: puts an entry in the list without a transfer.
export function seedUpload(e: UploadEntry): void {
  entries.value = [...entries.value.filter((x) => x.id !== e.id), e]
  syncUnload()
}

export function resetUploads(): void {
  for (const r of runs.values()) r.abort.abort()
  runs.clear()
  entries.value = []
  refresh = null
  syncUnload()
}

const find = (id: number) => entries.value.find((e) => e.id === id)

function patch(id: number, p: Partial<UploadEntry>): void {
  entries.value = entries.value.map((e) => (e.id === id ? { ...e, ...p } : e))
  syncUnload()
}

const warn = (e: BeforeUnloadEvent) => {
  e.preventDefault()
  e.returnValue = 'Leaving stops the upload'
}
let listening = false
function syncUnload(): void {
  const any = entries.value.some((e) => e.state === 'uploading')
  if (any && !listening) window.addEventListener('beforeunload', warn)
  if (!any && listening) window.removeEventListener('beforeunload', warn)
  listening = any
}

const headers = (r: Run) => (r.project === null ? undefined : { 'Project-ID': String(r.project) })

export async function startUpload(file: File, body: SnapshotUploadInput): Promise<void> {
  const project = currentProject()
  const res = unwrap(
    await api.POST('/snapshots', {
      body,
      headers: project === null ? undefined : { 'Project-ID': String(project) },
    }),
  )
  const id = res.snapshot.id
  const up = res.upload ?? { offset: 0, size: file.size, chunk_max: tuning.chunk }
  const run: Run = { file, project, actionId: res.action.id, abort: new AbortController() }
  runs.set(id, run)
  entries.value = [
    ...entries.value.filter((e) => e.id !== id),
    {
      id,
      fileName: body.upload.file_name,
      sent: up.offset,
      size: up.size,
      bytesPerSec: 0,
      state: 'uploading',
    },
  ]
  syncUnload()
  refresh?.()
  void transfer(id, run, Math.min(tuning.chunk, up.chunk_max))
}

const live = (id: number, run: Run) => find(id)?.state === 'uploading' && !run.abort.signal.aborted

// Errors a retry can't fix. upload_failed arrives as a 502 but is already final.
const fatal = (e: unknown) => {
  if (!(e instanceof ApiError)) return false
  if (e.code === 'upload_failed') return true
  if (e.status === 409) return e.code !== 'upload_offset_mismatch' && e.code !== 'upload_not_ready'
  return e.status >= 400 && e.status < 500 && e.status !== 408 && e.status !== 429
}

type UploadStatus = components['schemas']['SnapshotUploadStatus']

async function getStatus(id: number, run: Run): Promise<UploadStatus> {
  return unwrap(
    await api.GET('/snapshots/{id}/upload', {
      params: { path: { id } },
      headers: headers(run),
      signal: run.abort.signal,
    }),
  )
}

// A closed upload whose reply was lost either finished meanwhile or failed; the snapshot tells which.
async function finished(id: number, run: Run): Promise<boolean> {
  const res = await api.GET('/snapshots/{id}', {
    params: { path: { id } },
    headers: headers(run),
    signal: run.abort.signal,
  })
  return res.data?.status === 'available'
}

async function putChunk(id: number, run: Run, offset: number, end: number): Promise<number> {
  const data = await run.file.slice(offset, end).arrayBuffer()
  const res = await api.PUT('/snapshots/{id}/upload', {
    params: { path: { id }, header: { 'Upload-Offset': offset } },
    headers: { ...headers(run), 'Content-Type': 'application/octet-stream' },
    // The generated type says string; the body is raw bytes.
    body: data as unknown as string,
    bodySerializer: (b) => b,
    credentials: 'include',
    signal: run.abort.signal,
  })
  if (res.error !== undefined && res.response.status === 409) {
    const code = (res.error as { error?: { code?: string } }).error?.code
    if (code === 'upload_not_ready') {
      const secs = Number(res.response.headers.get('Retry-After'))
      throw Object.assign(new ApiError(409, code, 'Nebla is not ready for the file yet.'), {
        retryAfter: Number.isFinite(secs) && secs > 0 ? secs : 1,
      })
    }
  }
  return unwrap(res).offset
}

async function transfer(id: number, run: Run, chunk: number): Promise<void> {
  const size = run.file.size
  let offset = find(id)?.sent ?? 0
  let tries = 0
  let notReadySince: number | undefined
  try {
    while (offset < size && live(id, run)) {
      const end = Math.min(offset + chunk, size)
      const began = performance.now()
      try {
        const from = offset
        offset = await putChunk(id, run, offset, end)
        const secs = (performance.now() - began) / 1000
        patch(id, { sent: offset, bytesPerSec: secs > 0 ? (offset - from) / secs : 0 })
        tries = 0
        notReadySince = undefined
        continue
      } catch (e) {
        if (!live(id, run)) return
        const wait = (e as { retryAfter?: number }).retryAfter
        if (wait !== undefined) {
          notReadySince ??= tuning.now()
          if (tuning.now() - notReadySince >= NOT_READY_MS) throw e
          await tuning.sleep(wait * 1000)
          continue
        }
        if (fatal(e)) throw e
        if (++tries >= BACKOFF_MS.length) throw e
        await tuning.sleep(BACKOFF_MS[tries - 1]!)
        if (!live(id, run)) return
        let st: UploadStatus | undefined
        try {
          st = await getStatus(id, run)
        } catch (g) {
          if (fatal(g)) throw g
        }
        if (st === undefined) continue
        if (st.state === 'closed') {
          // The failed request's reply was lost, often the last chunk's while Proxmox stored the file.
          if (await finished(id, run)) break
          throw new Error(CLOSED_MESSAGE, { cause: e })
        }
        // Bytes the server kept from the failed request count as progress.
        if (st.offset > offset) tries = 0
        offset = st.offset
        patch(id, { sent: offset })
      }
    }
    if (live(id, run)) patch(id, { sent: size, state: 'processing' })
  } catch (e) {
    if (live(id, run)) patch(id, { state: 'failed', error: errorMessage(e) })
  } finally {
    if (find(id)?.state !== 'uploading') refresh?.()
  }
}

async function waitForFailure(run: Run): Promise<void> {
  for (let i = 0; i < ACTION_POLLS; i++) {
    const a = unwrap(
      await api.GET('/actions/{id}', {
        params: { path: { id: run.actionId } },
        headers: headers(run),
      }),
    )
    if (a.status !== 'running') return
    await tuning.sleep(ACTION_POLL_MS)
  }
  throw new Error('The upload is taking a while to stop.')
}

export async function cancelUpload(id: number): Promise<void> {
  const run = runs.get(id)
  const e = find(id)
  if (!run || e?.state !== 'uploading') return
  patch(id, { state: 'cancelling' })
  run.abort.abort()
  try {
    unwrap(
      await api.DELETE('/snapshots/{id}/upload', {
        params: { path: { id } },
        headers: headers(run),
      }),
    )
  } catch (err) {
    if (err instanceof ApiError && err.status === 410) {
      // Every byte is in, so the import carries on without us.
      patch(id, { sent: e.size, state: 'processing' })
      refresh?.()
      return
    }
    patch(id, { state: 'failed', error: errorMessage(err) })
    return
  }
  try {
    await waitForFailure(run)
    await deleteSnapshot(id, headers(run))
    patch(id, { state: 'cancelled' })
  } catch (err) {
    patch(id, { state: 'failed', error: errorMessage(err) })
  }
  refresh?.()
}
