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
import type { VueWrapper } from '@vue/test-utils'
import { useToast } from '@nuxt/ui/composables/useToast'
import { json, server } from '@/test/server'
import { mountApp as mountRaw } from '@/test/mount'
import GeneralTab from './GeneralTab.vue'

let puts: unknown[] = []
let wrappers: VueWrapper[] = []

function mountApp(c: typeof GeneralTab) {
  const m = mountRaw(c)
  wrappers.push(m.wrapper)
  return m
}

function serve(selfSignup: boolean, putStatus = 200) {
  server.use(
    http.get('*/v1/admin/settings', () =>
      json(200, { self_signup: selfSignup, image_imports: 'public', os_catalog_online: true }),
    ),
    http.put('*/v1/admin/settings', async ({ request }) => {
      const body = await request.json()
      puts.push(body)
      return putStatus === 200
        ? json(200, { image_imports: 'public', ...(body as object) })
        : json(500, { error: { code: 'internal', message: 'Could not save the setting.' } })
    }),
  )
}

async function ready(w: VueWrapper) {
  await vi.waitFor(() => expect(w.find('select[name=image_imports]').exists()).toBe(true))
}

afterEach(() => {
  wrappers.forEach((w) => w.unmount())
  wrappers = []
  useToast().clear()
  document.body.innerHTML = ''
})

beforeEach(() => {
  puts = []
})

describe('GeneralTab', () => {
  it('saves the image import policy without changing sign-ups', async () => {
    serve(false)
    const { wrapper } = mountApp(GeneralTab)
    await ready(wrapper)
    expect(wrapper.text()).toContain('Members can import from public addresses only.')
    const select = wrapper.get('select[name=image_imports]')
    await select.setValue('any')
    await vi.waitFor(() => expect(puts).toEqual([{ self_signup: false, image_imports: 'any' }]))
    expect(wrapper.text()).toContain(
      'Members can import from any address the panel can reach, including your private network.',
    )
    await select.setValue('off')
    await vi.waitFor(() =>
      expect(puts.at(-1)).toEqual({ self_signup: false, image_imports: 'off' }),
    )
    expect(wrapper.text()).toContain("Members can't import images.")
  })

  it('restores the saved import mode after a failed change', async () => {
    serve(true, 500)
    const { wrapper } = mountApp(GeneralTab)
    await ready(wrapper)
    const select = wrapper.get<HTMLSelectElement>('select[name=image_imports]')
    await select.setValue('off')
    await vi.waitFor(() =>
      expect(document.body.textContent).toContain('Could not save the setting.'),
    )
    expect(puts).toEqual([{ self_signup: true, image_imports: 'off' }])
    expect(select.element.value).toBe('public')
  })

  describe('audit log retention', () => {
    let days = 365
    function serveDays(status = 200) {
      const body = () => ({
        self_signup: true,
        image_imports: 'public',
        audit_retention_days: days,
      })
      server.use(
        http.get('*/v1/admin/settings', () => json(200, body())),
        http.put('*/v1/admin/settings', async ({ request }) => {
          const put = (await request.json()) as { audit_retention_days: number }
          puts.push(put)
          if (status !== 200)
            return json(status, {
              error: {
                code: 'invalid_input',
                message: 'audit_retention_days must be 0 or 30 to 3650',
              },
            })
          days = put.audit_retention_days
          return json(200, body())
        }),
      )
    }
    const keep = (w: VueWrapper) => w.get<HTMLSelectElement>('select[name=audit_retention]')
    const custom = (w: VueWrapper) => w.find<HTMLInputElement>('input[name=audit_retention_days]')
    const save = async (w: VueWrapper) => {
      const form = w.findAll('form').find((f) => f.text().includes('Save retention'))!
      await form.trigger('submit')
    }

    it('shows what is saved, including a custom number of days', async () => {
      days = 365
      serveDays()
      const a = mountApp(GeneralTab).wrapper
      await ready(a)
      expect(keep(a).element.selectedOptions[0]!.text.trim()).toBe('1 year')
      expect(custom(a).exists()).toBe(false)
      a.unmount()
      days = 45
      const b = mountApp(GeneralTab).wrapper
      await ready(b)
      expect(keep(b).element.value).toBe('custom')
      expect(custom(b).element.value).toBe('45')
    })

    it('saves only when asked, and warns before entries are deleted', async () => {
      days = 365
      serveDays()
      const { wrapper } = mountApp(GeneralTab)
      await ready(wrapper)
      await keep(wrapper).setValue('90')
      expect(puts).toEqual([])
      expect(wrapper.text()).toContain('Entries older than 90 days will be deleted for good.')
      await save(wrapper)
      await vi.waitFor(() =>
        expect(puts).toEqual([{ self_signup: true, audit_retention_days: 90 }]),
      )
      await vi.waitFor(() => expect(wrapper.text()).not.toContain('will be deleted for good'))
      await keep(wrapper).setValue('0')
      expect(wrapper.text()).not.toContain('will be deleted for good')
      await save(wrapper)
      await vi.waitFor(() => expect(puts).toHaveLength(2))
      expect(puts[1]).toMatchObject({ audit_retention_days: 0 })
    })

    it('refuses an empty or impossible number instead of keeping entries forever', async () => {
      days = 365
      serveDays()
      const { wrapper } = mountApp(GeneralTab)
      await ready(wrapper)
      await keep(wrapper).setValue('custom')
      for (const v of ['', '0', '29', '3651', '40.5']) {
        await custom(wrapper).setValue(v)
        await save(wrapper)
        await vi.waitFor(() => expect(wrapper.text()).toContain('Enter 30 to 3650 days.'))
      }
      expect(puts).toEqual([])
      await custom(wrapper).setValue('30')
      await save(wrapper)
      await vi.waitFor(() =>
        expect(puts).toEqual([{ self_signup: true, audit_retention_days: 30 }]),
      )
    })

    it("shows the server's answer next to the field", async () => {
      days = 365
      serveDays(422)
      const { wrapper } = mountApp(GeneralTab)
      await ready(wrapper)
      await keep(wrapper).setValue('730')
      await save(wrapper)
      await vi.waitFor(() =>
        expect(wrapper.text()).toContain('audit_retention_days must be 0 or 30 to 3650'),
      )
    })
  })

  it('saves the OS list switch and marks the catalog stale', async () => {
    serve(false)
    const { wrapper, queryClient } = mountApp(GeneralTab)
    await ready(wrapper)
    queryClient.setQueryData(['admin', 'catalog'], { catalog: [] })
    expect(wrapper.text()).toContain('Get the OS and app lists from nebla.dev')
    expect(wrapper.text()).toContain(
      "Nebla checks once a day for new systems and apps. The request says nothing about your installation. When off, only the lists built into this version are used, but Nebla still checks the distributions' sites daily for new images of installed systems.",
    )
    const toggle = wrapper.get('[role="switch"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await vi.waitFor(() => expect(puts).toEqual([{ self_signup: false, os_catalog_online: false }]))
    await vi.waitFor(() =>
      expect(queryClient.getQueryState(['admin', 'catalog'])?.isInvalidated).toBe(true),
    )
  })
})
