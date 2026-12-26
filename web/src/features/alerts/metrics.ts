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

import type { Alert, AlertIncident, AlertInput, AlertMetric } from './queries'

const PERCENT = '%'

type Metric = { label: string; unit: string; lasts: boolean; note?: string }

const metrics: Record<AlertMetric, Metric> = {
  server_cpu: { label: 'CPU', unit: PERCENT, lasts: true },
  server_memory: {
    label: 'Memory',
    unit: PERCENT,
    lasts: true,
    note: 'This counts file cache, so a healthy server can sit near 90%.',
  },
  server_network_in: { label: 'Incoming traffic', unit: 'Mbit/s', lasts: true },
  server_network_out: { label: 'Outgoing traffic', unit: 'Mbit/s', lasts: true },
  server_disk_read: { label: 'Disk read', unit: 'MB/s', lasts: true },
  server_disk_write: { label: 'Disk write', unit: 'MB/s', lasts: true },
  server_disk_full: { label: 'Disk usage', unit: PERCENT, lasts: false },
  node_cpu: { label: 'Node CPU', unit: PERCENT, lasts: true },
  node_memory: { label: 'Node memory', unit: PERCENT, lasts: true },
  storage_full: { label: 'Storage usage', unit: PERCENT, lasts: false },
}

export const serverMetrics: AlertMetric[] = [
  'server_cpu',
  'server_memory',
  'server_network_in',
  'server_network_out',
  'server_disk_read',
  'server_disk_write',
]

// What the panel's own alerts can watch.
export const panelMetrics: AlertMetric[] = ['node_cpu', 'node_memory', 'storage_full']

export type Kind = 'server' | 'node' | 'storage'

// What a metric measures.
export function kindOf(m: AlertMetric): Kind {
  if (m === 'storage_full') return 'storage'
  return m.startsWith('node_') ? 'node' : 'server'
}

export const plural = (k: Kind): string => (k === 'storage' ? k : `${k}s`)

export const metric = (m: AlertMetric): Metric => metrics[m]

export const maxLimit = (m: AlertMetric): number => (metrics[m].unit === PERCENT ? 100 : 1_000_000)

export type Preset = Pick<AlertInput, 'name' | 'metric' | 'limit' | 'for_minutes'>

export const presets: Preset[] = [
  { name: 'High CPU', metric: 'server_cpu', limit: 90, for_minutes: 10 },
]

export const panelPresets: Preset[] = [
  { name: 'Node memory', metric: 'node_memory', limit: 90, for_minutes: 10 },
  { name: 'Storage almost full', metric: 'storage_full', limit: 85, for_minutes: 0 },
]

export const durations = [
  { minutes: 5, label: '5 minutes' },
  { minutes: 10, label: '10 minutes' },
  { minutes: 30, label: '30 minutes' },
  { minutes: 60, label: '1 hour' },
]

export const reminders: { value: AlertInput['remind']; label: string }[] = [
  { value: 'never', label: 'Never' },
  { value: 'hourly', label: 'Every hour' },
  { value: 'daily', label: 'Every day' },
]

export function formatValue(m: AlertMetric, value: number): string {
  const n = Math.round(value * 10) / 10
  const { unit } = metrics[m]
  return unit === PERCENT ? `${n}%` : `${n} ${unit}`
}

export function condition(a: Pick<Alert, 'metric' | 'limit' | 'for_minutes'>): string {
  const start = `${metrics[a.metric].label} above ${formatValue(a.metric, a.limit)}`
  const time = durations.find((d) => d.minutes === a.for_minutes)
  return time ? `${start} for ${time.label}` : start
}

export function reading(i: AlertIncident): string {
  const where = i.detail ? ` (${i.detail})` : ''
  return `${metrics[i.metric].label} ${formatValue(i.metric, i.value)}${where}, limit ${formatValue(i.metric, i.limit)}`
}

export const count = (n: number, one: string, many = `${one}s`): string =>
  `${n} ${n === 1 ? one : many}`

export function howLong(from: string, to: string): string {
  const total = Math.floor((Date.parse(to) - Date.parse(from)) / 60_000)
  if (total < 1) return 'less than a minute'
  const days = Math.floor(total / 1440)
  const hours = Math.floor((total % 1440) / 60)
  const minutes = total % 60
  const parts = [
    days ? count(days, 'day') : '',
    hours ? count(hours, 'hour') : '',
    minutes && !days ? count(minutes, 'minute') : '',
  ]
  return parts.filter(Boolean).join(' ')
}

const endings: Record<NonNullable<AlertIncident['end_reason']>, string> = {
  recovered: '',
  stopped: 'Server stopped',
  deleted: 'Server deleted',
  no_longer_matches: 'No longer covered by the alert',
  alert_changed: 'Alert changed',
  alert_paused: 'Alert paused',
  alert_deleted: 'Alert deleted',
}

// Why it ended, when that isn't simply that it recovered.
export function ending(i: AlertIncident): string {
  if (!i.end_reason) return ''
  const kind = kindOf(i.metric)
  if (i.end_reason === 'deleted' && kind !== 'server')
    return kind === 'node' ? 'Node removed' : 'Storage removed'
  return endings[i.end_reason]
}
