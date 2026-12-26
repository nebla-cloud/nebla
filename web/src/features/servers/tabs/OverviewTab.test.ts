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
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { RouterView } from 'vue-router'
import { http } from 'msw'
import { json, server as msw } from '@/test/server'
import { mountApp, testRouter } from '@/test/mount'
import type { Action, Server } from '@/api/types'
import { makePlacementGroup, serveGroups } from '@/features/placement-groups/fixtures'
import { makePrimaryIP } from '@/features/primary-ips/fixtures'
import type { PrimaryIp } from '@/api/types'
import { makeServer } from '../fixtures'
import UTooltip from '@nuxt/ui/components/Tooltip.vue'
import OverviewTab from './OverviewTab.vue'

let mounted: VueWrapper | undefined

const metricsFixture = {
  metrics: {
    start: '2026-11-20T10:00:00Z',
    end: '2026-11-20T11:00:00Z',
    step: 60,
    time_series: {
      cpu: [
        [1, 12],
        [2, 18.4],
      ],
      'network.in': [
        [1, 1024],
        [2, 2.1 * 1024 * 1024],
      ],
      'network.out': [
        [1, 1000],
        [2, 0.4 * 1024 * 1024],
      ],
      'disk.read': [
        [1, 100],
        [2, 512],
      ],
      'disk.write': [
        [1, 50],
        [2, 3 * 1024],
      ],
      'memory.used': [
        [1, 536870912],
        [2, 1073741824],
      ],
      'memory.total': [
        [1, 2147483648],
        [2, 2147483648],
      ],
    },
  },
}

function act(id: number, over: Partial<Action> = {}): Action {
  return {
    id,
    command: 'start_server',
    status: 'success',
    progress: 100,
    resources: [{ id: 1, type: 'server' }],
    error: null,
    started: new Date(Date.now() - 120_000).toISOString(),
    finished: new Date(Date.now() - 110_000).toISOString(),
    ...over,
  }
}

const actions = [
  act(5, { command: 'reboot_server', status: 'running', progress: 40, finished: null }),
  act(4, { command: 'change_server_type' }),
  act(3, { command: 'rebuild_server', status: 'error' }),
  act(2, { command: 'start_server' }),
  act(1, { command: 'create_server' }),
]

let primaryIps: PrimaryIp[] = []
let puts: { id: string; body: unknown }[] = []
let deletes = 0

beforeEach(() => {
  primaryIps = []
  puts = []
  deletes = 0
  serveGroups([])
  msw.use(
    http.get('*/v1/primary_ips', () =>
      json(200, {
        primary_ips: primaryIps,
        meta: { pagination: { page: 1, per_page: 50, total_entries: primaryIps.length } },
      }),
    ),
    http.put('*/v1/primary_ips/:id', async ({ request, params }) => {
      puts.push({ id: String(params.id), body: await request.json() })
      return json(200, primaryIps[0])
    }),
    http.delete('*/v1/servers/:id', () => {
      deletes++
      return json(200, { action: act(9, { command: 'delete_server' }) })
    }),
    http.get('*/v1/projects/1', () =>
      json(200, { id: 1, name: 'Home lab', description: '', created: '2026-11-01T00:00:00Z' }),
    ),
    http.get('*/v1/servers/:id/metrics', () => json(200, metricsFixture)),
    http.get('*/v1/servers/:id/actions', () =>
      json(200, {
        actions,
        meta: { pagination: { page: 1, per_page: 25, total_entries: actions.length } },
      }),
    ),
  )
})

async function mountTab(s: Server) {
  const router = testRouter([
    { path: '/p/:projectId', component: RouterView },
    {
      path: '/p/:projectId/servers/:serverId/activity',
      name: 'server-activity',
      component: RouterView,
    },
    { path: '/p/:projectId/primary-ips/:primaryIpId', name: 'primary-ip', component: RouterView },
    {
      path: '/p/:projectId/placement-groups/:groupId',
      name: 'placement-group',
      component: RouterView,
    },
    {
      path: '/p/:projectId/floating-ips/:floatingIpId',
      name: 'floating-ip',
      component: RouterView,
    },
  ])
  await router.push('/p/1')
  const res = mountApp(OverviewTab, { router, props: { server: s } })
  mounted = res.wrapper
  await flushPromises()
  return res.wrapper
}

const panels = (w: VueWrapper) =>
  w.findAll('section').filter((s) => s.classes().includes('rounded-(--nb-radius-panel)'))

beforeEach(() => {
  document.body.innerHTML = ''
})
afterEach(() => {
  mounted?.unmount()
  mounted = undefined
})

describe('OverviewTab', () => {
  it('puts the facts in a panel with a description list', async () => {
    const w = await mountTab(
      makeServer({
        public_net: {
          ipv4: { id: 1, ip: '203.0.113.10' },
          ipv6: { id: 2, ip: '2001:db8::10' },
          floating_ips: [],
        },
        labels: { env: 'prod' },
      }),
    )
    const facts = panels(w).find((p) => p.find('dl').exists())
    expect(facts).toBeTruthy()
    expect(facts!.findAll('dt').map((d) => d.text())).toEqual([
      'Name',
      'IPv4',
      'IPv6',
      'Image',
      'Type',
      'Location',
      'Created',
      'Labels',
    ])
    for (const ip of ['203.0.113.10', '2001:db8::10']) {
      const dd = facts!.findAll('dd').find((d) => d.text().includes(ip))!
      expect(dd.find('.font-mono').text()).toBe(ip)
    }
    expect(facts!.find('[aria-label="Copy IPv4"]').exists()).toBe(true)
    expect(facts!.find('[aria-label="Copy IPv6"]').exists()).toBe(true)
    expect(facts!.text()).toContain('Debian 13')
    expect(facts!.text()).toContain('small-2: 2 vCPU, 4 GB, 40 GB')
    expect(facts!.text()).toContain('env=prod')
    const buttons = facts!.findAll('button').map((b) => b.text())
    expect(buttons).toContain('Rename')
    expect(buttons).toContain('Edit labels')
  })

  it('shows the placement group in the facts', async () => {
    serveGroups([makePlacementGroup({ id: 6, name: 'db' })])
    const w = await mountTab(makeServer({ placement_group: { id: 6, name: 'db' } }))
    const term = w.findAll('dt').find((d) => d.text() === 'Placement group')!
    expect(term.element.nextElementSibling!.textContent).toContain('db')
  })

  it('lists each floating IP with a link to it', async () => {
    const w = await mountTab(
      makeServer({
        public_net: {
          ipv4: { id: 1, ip: '203.0.113.10' },
          ipv6: null,
          floating_ips: [
            { id: 3, ip: '203.0.113.50' },
            { id: 4, ip: '2001:db8::50' },
          ],
        },
      }),
    )
    const dts = w.findAll('dt').map((d) => d.text())
    expect(dts.filter((t) => t === 'Floating IP')).toHaveLength(2)
    const links = w.findAll('dd a')
    expect(links.map((a) => [a.text(), a.attributes('href')])).toEqual([
      ['203.0.113.50', '/p/1/floating-ips/3'],
      ['2001:db8::50', '/p/1/floating-ips/4'],
    ])
  })

  it('shows the OS name with the image slug as a second, muted value', async () => {
    const w = await mountTab(makeServer({ image: { ...makeServer().image!, name: 'debian-13' } }))
    const dds = w.findAll('dd').map((d) => d.text())
    expect(dds).toContain('Debian 13')
    expect(dds).toContain('debian-13')
  })

  it('puts Delete in the recent activity panel footer', async () => {
    const w = await mountTab(makeServer())
    const recent = panels(w).find(
      (p) => p.find('h2').exists() && p.find('h2').text() === 'Recent activity',
    )
    expect(recent).toBeTruthy()
    const footer = recent!.find('footer')
    expect(footer.text()).toContain('Delete this server and free its IP addresses.')
    expect(footer.findAll('button').map((b) => b.text())).toEqual(['Delete server'])
    expect(w.findAll('button').filter((b) => b.text() === 'Delete server')).toHaveLength(1)
  })

  it('lists the last 3 actions with a link to the activity tab', async () => {
    const w = await mountTab(makeServer({ id: 7 }))
    const recent = panels(w).find(
      (p) => p.find('h2').exists() && p.find('h2').text() === 'Recent activity',
    )!
    await vi.waitFor(() => expect(recent.findAll('li')).toHaveLength(3))
    const items = recent.findAll('li').map((li) => li.text())
    expect(items[0]).toContain('Reboot')
    expect(items[0]).toContain('Running 40%')
    expect(items[1]).toContain('Resize')
    expect(items[1]).toContain('Done')
    expect(items[1]).toContain('2 min ago')
    expect(items[2]).toContain('Rebuild')
    expect(items[2]).toContain('Failed')
    const all = recent.findAll('a').find((a) => a.text() === 'View all')!
    expect(all.attributes('href')).toBe('/p/1/servers/7/activity')
  })

  it('shows live metric cards for a running server', async () => {
    const w = await mountTab(makeServer())
    await vi.waitFor(() => expect(w.find('[data-metric="cpu"] [data-value]').text()).toBe('18%'))
    // The second figure sits in the card's unit slot.
    const reading = (k: string) => {
      const v = w.find(`[data-metric="${k}"] [data-value]`)
      return `${v.text()} ${v.element.nextElementSibling!.textContent!.trim()}`
    }
    expect(w.findAll('[data-metric]').map((c) => c.attributes('data-metric'))).toEqual([
      'cpu',
      'memory',
      'network',
      'disk',
    ])
    const mem = w.find('[data-metric="memory"] [data-value]')
    expect(mem.text()).toBe('50%')
    expect(mem.element.nextElementSibling?.textContent?.trim() ?? '').toBe('')
    expect(reading('network')).toBe('2.1 MB/s in / 410 KB/s out')
    expect(reading('disk')).toBe('512 B/s read / 3.0 KB/s write')
    const lines = (k: string) =>
      w.findAll(`[data-metric="${k}"] path[data-line]`).map((p) => p.attributes('stroke'))
    expect(lines('cpu')).toEqual(['var(--nb-busy)'])
    expect(lines('memory')).toEqual(['var(--nb-run)'])
    expect(lines('network')).toEqual(['var(--nb-run)', 'var(--nb-err)'])
    expect(lines('disk')).toEqual(['var(--nb-busy)', 'var(--nb-err)'])
    expect(w.find('[data-metric] [stroke-dasharray]').exists()).toBe(false)
    expect(w.find('[data-metric="cpu"] svg').attributes('aria-hidden')).toBe('true')
    expect(w.text()).not.toContain("Graphs appear once it's running")
  })

  it('shows placeholders while the metrics load', async () => {
    msw.use(http.get('*/v1/servers/:id/metrics', () => new Promise(() => {})))
    const w = await mountTab(makeServer())
    const values = w.findAll('[data-metric] [data-value]').map((v) => v.text())
    expect(values).toEqual(['—', '—', '—', '—'])
  })

  it('shows a dash for memory when the metrics carry no memory series', async () => {
    const rest = Object.fromEntries(
      Object.entries(metricsFixture.metrics.time_series).filter(([k]) => !k.startsWith('memory.')),
    )
    msw.use(
      http.get('*/v1/servers/:id/metrics', () =>
        json(200, { metrics: { ...metricsFixture.metrics, time_series: rest } }),
      ),
    )
    const w = await mountTab(makeServer())
    await vi.waitFor(() => expect(w.find('[data-metric="cpu"] [data-value]').text()).toBe('18%'))
    expect(w.find('[data-metric="memory"] [data-value]').text()).toBe('—')
  })

  it('an off server shows a note and makes no metrics request', async () => {
    const handler = vi.fn(() => json(200, metricsFixture))
    msw.use(http.get('*/v1/servers/9/metrics', handler))
    const w = await mountTab(makeServer({ id: 9, status: 'off' }))
    await new Promise((r) => setTimeout(r, 20))
    await flushPromises()
    expect(handler).not.toHaveBeenCalled()
    expect(w.find('[data-metric]').exists()).toBe(false)
    expect(w.text()).toContain("Graphs appear once it's running")
  })

  it('opens the label editor in place of the chips', async () => {
    const w = await mountTab(makeServer({ labels: { env: 'prod' } }))
    const edit = w.findAll('button').find((b) => b.text() === 'Edit labels')!
    await edit.trigger('click')
    await flushPromises()
    expect(w.findAll('button').some((b) => b.text() === 'Save labels')).toBe(true)
    expect(w.findAll('button').some((b) => b.text() === 'Edit labels')).toBe(false)
  })

  async function openDelete(count: number) {
    const w = await mountTab(
      makeServer({
        backups: {
          enabled: true,
          keep: 7,
          count,
          last_backup_at: null,
          next_backup_at: null,
        },
      }),
    )
    w.findAll('button')
      .find((b) => b.text() === 'Delete server')!
      .element.click()
    await flushPromises()
    return document.body.querySelector('[role="dialog"]')!.textContent ?? ''
  }

  it('the delete dialog says how many backups go with the server', async () => {
    expect(await openDelete(3)).toContain('3 backups will also be deleted.')
  })

  it('the delete dialog uses the singular for one backup', async () => {
    expect(await openDelete(1)).toContain('1 backup will also be deleted.')
  })

  it('the delete dialog is silent when there are no backups', async () => {
    expect(await openDelete(0)).not.toContain('backups will also be deleted')
  })

  it('lists the primary IPs with Assign and Unassign disabled while running', async () => {
    primaryIps = [makePrimaryIP({ id: 1, name: 'web-ip', server: { id: 1, name: 'web1' } })]
    const w = await mountTab(makeServer({ status: 'running' }))
    await vi.waitFor(() => expect(w.text()).toContain('web-ip'))
    const section = panels(w).find(
      (p) => p.find('h2').exists() && p.find('h2').text() === 'Primary IPs',
    )!
    expect(section.text()).toContain('web-ip')
    expect(section.text()).toContain('203.0.113.10')
    expect(section.text()).toContain('Stop the server first.')
    const unassign = section.find('button[aria-label="Unassign IPv4"]')
    expect(unassign.attributes('disabled')).toBeDefined()
    expect(section.find('button[aria-label="Assign IPv6"]').attributes('disabled')).toBeDefined()
  })

  it('enables Assign and Unassign on a stopped server', async () => {
    primaryIps = [makePrimaryIP({ id: 1, name: 'web-ip', server: { id: 1, name: 'web1' } })]
    const w = await mountTab(makeServer({ status: 'off' }))
    await vi.waitFor(() => expect(w.text()).toContain('web-ip'))
    const section = panels(w).find(
      (p) => p.find('h2').exists() && p.find('h2').text() === 'Primary IPs',
    )!
    expect(section.text()).not.toContain('Stop the server first.')
    expect(
      section.find('button[aria-label="Unassign IPv4"]').attributes('disabled'),
    ).toBeUndefined()
    expect(section.find('button[aria-label="Assign IPv6"]').attributes('disabled')).toBeUndefined()
  })

  it('pre-ticks the keep boxes from auto_delete and saves changes before deleting', async () => {
    primaryIps = [
      makePrimaryIP({
        id: 1,
        name: 'v4',
        ip: '203.0.113.60',
        server: { id: 1, name: 'web1' },
        auto_delete: false,
      }),
      makePrimaryIP({
        id: 2,
        name: 'v6',
        ip: '2001:db8::6',
        type: 'ipv6',
        server: { id: 1, name: 'web1' },
        auto_delete: true,
      }),
    ]
    const w = await mountTab(
      makeServer({
        public_net: {
          ipv4: { id: 1, ip: '203.0.113.60' },
          ipv6: { id: 2, ip: '2001:db8::6' },
          floating_ips: [],
        },
      }),
    )
    await vi.waitFor(() => expect(w.text()).toContain('v4'))
    await w
      .findAll('button')
      .find((b) => b.text() === 'Delete server')!
      .trigger('click')
    await flushPromises()
    const boxes = () =>
      Array.from(document.body.querySelectorAll<HTMLInputElement>('input[name^="keep-"]'))
    expect(boxes().map((b) => [b.name, b.checked])).toEqual([
      ['keep-1', true],
      ['keep-2', false],
    ])
    expect(document.body.textContent).toContain('Keep 203.0.113.60 in this project')
    expect(document.body.textContent).toContain('Kept IPs stay unassigned and count toward quota.')
    // Untick the first, tick the second.
    boxes()[0]!.click()
    boxes()[1]!.click()
    await flushPromises()
    const input = document.body.querySelector<HTMLInputElement>('input[name="confirm_name"]')!
    input.value = 'web1'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    const confirm = Array.from(document.body.querySelectorAll('button')).find(
      (b) => b.textContent?.trim() === 'Delete server' && b.getAttribute('type') === 'submit',
    ) as HTMLButtonElement
    confirm.click()
    await vi.waitFor(() => expect(deletes).toBe(1))
    expect(puts).toEqual([
      { id: '1', body: { auto_delete: true } },
      { id: '2', body: { auto_delete: false } },
    ])
  })
})

describe('OverviewTab protection', () => {
  const tips = (w: VueWrapper) => w.findAllComponents(UTooltip).map((t) => t.props('text'))
  const deleteBtn = (w: VueWrapper) =>
    w.findAll('button').find((b) => b.text() === 'Delete server')!

  it('disables Delete server with the tooltip while delete protection is on', async () => {
    const w = await mountTab(makeServer({ protection: { delete: true, rebuild: false } }))
    expect(deleteBtn(w).attributes('disabled')).toBeDefined()
    expect(tips(w)).toContain('Turn off delete protection first.')
  })

  it('leaves Delete server alone while protection is off', async () => {
    const w = await mountTab(makeServer())
    expect(deleteBtn(w).attributes('disabled')).toBeUndefined()
    expect(tips(w)).not.toContain('Turn off delete protection first.')
  })

  it('keeps a protected auto_delete IP, ticked and disabled, without a flip', async () => {
    primaryIps = [
      makePrimaryIP({
        id: 1,
        name: 'v4',
        ip: '203.0.113.60',
        server: { id: 1, name: 'web1' },
        auto_delete: true,
        protection: { delete: true },
      }),
    ]
    const w = await mountTab(
      makeServer({
        public_net: {
          ipv4: { id: 1, ip: '203.0.113.60' },
          ipv6: null,
          floating_ips: [],
        },
      }),
    )
    await vi.waitFor(() => expect(w.text()).toContain('v4'))
    await deleteBtn(w).trigger('click')
    await flushPromises()
    const box = document.body.querySelector<HTMLInputElement>('input[name="keep-1"]')!
    expect(box.checked).toBe(true)
    expect(box.disabled).toBe(true)
    expect(document.body.textContent).toContain('Protected, kept')
    const input = document.body.querySelector<HTMLInputElement>('input[name="confirm_name"]')!
    input.value = 'web1'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    const confirm = Array.from(document.body.querySelectorAll('button')).find(
      (b) => b.textContent?.trim() === 'Delete server' && b.getAttribute('type') === 'submit',
    ) as HTMLButtonElement
    confirm.click()
    await vi.waitFor(() => expect(deletes).toBe(1))
    expect(puts).toEqual([])
  })
})
