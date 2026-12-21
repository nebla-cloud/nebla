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
import type { QueryClient } from '@tanstack/vue-query'
import type { VueWrapper } from '@vue/test-utils'
import { useToast } from '@nuxt/ui/composables/useToast'
import type { components } from '@/api/schema'
import { json, server } from '@/test/server'
import { mountApp as mountRaw } from '@/test/mount'
import { resetSession, setMe } from '@/lib/session'
import EmailTab from './EmailTab.vue'

type Email = components['schemas']['EmailSettings']

const none: Email = {
  source: 'none',
  host: '',
  port: 587,
  security: 'starttls',
  username: '',
  from: '',
  password_set: false,
  env_available: false,
  needs_password: false,
}
const saved: Email = {
  ...none,
  source: 'panel',
  host: 'smtp.example.com',
  port: 587,
  username: 'mailer',
  from: 'nebla@example.com',
  password_set: true,
}

let puts: Record<string, unknown>[] = []
let tests: Record<string, unknown>[] = []
let deletes = 0
let manifestCalls = 0
let wrappers: VueWrapper[] = []
let client: QueryClient

const passwordRequired = () =>
  json(422, {
    error: {
      code: 'password_required',
      message: 'Enter the password again to use a different mail server or username.',
    },
  })

function serve(
  current: Email,
  opts: { test?: 'ok' | 'fail' | 'password'; put?: 'ok' | 'fail' | 'password' } = {},
) {
  server.use(
    http.get('*/v1/admin/settings/email', () => json(200, current)),
    http.put('*/v1/admin/settings/email', async ({ request }) => {
      const body = (await request.json()) as Record<string, unknown>
      puts.push(body)
      if (opts.put === 'password') return passwordRequired()
      if (opts.put === 'fail')
        return json(422, { error: { code: 'invalid', message: 'Host is required.' } })
      // The real server never echoes the password back.
      const echoed = { ...body, password: undefined }
      return json(200, { ...current, ...echoed, source: 'panel', password_set: true })
    }),
    http.delete('*/v1/admin/settings/email', () => {
      deletes++
      return new Response(null, { status: 204 })
    }),
    http.post('*/v1/admin/settings/email/test', async ({ request }) => {
      tests.push((await request.json()) as Record<string, unknown>)
      if (opts.test === 'password') return passwordRequired()
      return opts.test === 'fail'
        ? json(422, { error: { code: 'mail_failed', message: 'Connection refused.' } })
        : new Response(null, { status: 204 })
    }),
    http.get('*/v1/ui/manifest', () => {
      manifestCalls++
      return json(200, {
        setup_required: false,
        signup_enabled: true,
        branding: { product_name: 'Nebla', logo_url: '', primary_color: '' },
        admin_sections: [],
      })
    }),
    http.get('*/v1/me', () =>
      json(200, { id: 1, name: 'Ada', email: 'ada@example.com', is_admin: true }),
    ),
  )
}

async function mount(current: Email, opts?: Parameters<typeof serve>[1]) {
  serve(current, opts)
  setMe({ id: 1, name: 'Ada', email: 'ada@example.com', is_admin: true } as never)
  const { wrapper, queryClient } = mountRaw(EmailTab)
  client = queryClient
  wrappers.push(wrapper)
  await vi.waitFor(() => expect(wrapper.find('input[name=host]').exists()).toBe(true))
  return wrapper
}

const input = (w: VueWrapper, name: string) => w.get<HTMLInputElement>(`input[name=${name}]`)
const button = (w: VueWrapper, label: string) => w.findAll('button').find((b) => b.text() === label)
const dialog = () => document.body.querySelector('[role=dialog]')

afterEach(() => {
  wrappers.forEach((w) => w.unmount())
  wrappers = []
  useToast().clear()
  document.body.innerHTML = ''
})

beforeEach(() => {
  puts = []
  tests = []
  deletes = 0
  manifestCalls = 0
  resetSession()
})

describe('EmailTab', () => {
  describe('source line', () => {
    it.each([
      [saved, 'Using the settings saved here.'],
      [
        { ...none, source: 'env', host: 'smtp.env.test' } as Email,
        'Using PANEL_SMTP_URL. Saving here replaces it.',
      ],
      [none, "Email isn't set up, so invites and password resets aren't sent."],
      [
        { ...saved, needs_password: true } as Email,
        "The saved password can't be read. Enter it again.",
      ],
    ])('explains where the settings come from', async (current, line) => {
      const w = await mount(current)
      expect(w.text()).toContain(line)
      expect(w.text()).toContain('While email is set up, new accounts must verify their address.')
    })

    it('opens the password input when the saved password cannot be read', async () => {
      const w = await mount({ ...saved, needs_password: true })
      expect(w.find('input[name=password]').exists()).toBe(true)
    })
  })

  describe('fields', () => {
    it('labels every field and suggests a From address', async () => {
      const w = await mount(none)
      for (const [name, label] of [
        ['host', 'Host'],
        ['port', 'Port'],
        ['security', 'Security'],
        ['username', 'Username'],
        ['from', 'From'],
        ['password', 'Password'],
      ]) {
        const el = w.get(`[name=${name}]`)
        const id = el.attributes('id')
        expect(id, name).toBeTruthy()
        expect(w.get(`label[for="${id}"]`).text()).toBe(label)
      }
      expect(input(w, 'from').attributes('placeholder')).toBe(`nebla@${location.hostname}`)
    })

    it('port follows security until the port is edited', async () => {
      const w = await mount(none)
      const security = w.get<HTMLSelectElement>('select[name=security]')
      expect(input(w, 'port').element.value).toBe('587')
      await security.setValue('tls')
      expect(input(w, 'port').element.value).toBe('465')
      await security.setValue('none')
      expect(input(w, 'port').element.value).toBe('25')
      await input(w, 'port').setValue('2525')
      await security.setValue('starttls')
      expect(input(w, 'port').element.value).toBe('2525')
    })

    it('keeps a saved custom port when security changes', async () => {
      const w = await mount({ ...saved, port: 2525 })
      await w.get('select[name=security]').setValue('tls')
      expect(input(w, 'port').element.value).toBe('2525')
    })
  })

  describe('saving', () => {
    it('shows Saved and Replace, not a password input, and omits password', async () => {
      const w = await mount(saved)
      expect(w.find('input[name=password]').exists()).toBe(false)
      expect(w.text()).toContain('Saved')
      expect(button(w, 'Replace')).toBeTruthy()
      expect(w.get('[role=group]').attributes('aria-label')).toBe('Saved password')
      expect(button(w, 'Replace')!.attributes('aria-label')).toBe('Replace saved password')
      await input(w, 'from').setValue('hello@example.com')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(puts).toHaveLength(1))
      expect(puts[0]).toEqual({
        host: 'smtp.example.com',
        port: 587,
        security: 'starttls',
        username: 'mailer',
        from: 'hello@example.com',
      })
      await vi.waitFor(() => expect(manifestCalls).toBe(1))
      await vi.waitFor(() => expect(document.body.textContent).toContain('Email settings saved'))
    })

    it('sends the password after Replace and clears it after saving', async () => {
      const w = await mount(saved)
      await button(w, 'Replace')!.trigger('click')
      await input(w, 'password').setValue('hunter2')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(puts).toHaveLength(1))
      expect(puts[0]!.password).toBe('hunter2')
      await vi.waitFor(() => expect(w.find('input[name=password]').exists()).toBe(false))
      expect(w.html()).not.toContain('hunter2')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(puts).toHaveLength(2))
      expect(puts[1]).not.toHaveProperty('password')
    })

    it.each([
      ['host', 'other.example.com'],
      ['port', '2525'],
      ['username', 'someone-else'],
    ])('asks for the password again when %s changes', async (name, value) => {
      const w = await mount(saved)
      await input(w, name).setValue(value)
      expect(input(w, 'password').element.value).toBe('')
      expect(w.text()).toContain('Enter the password again for a different server or username.')
    })

    it('asks for the password again when security changes', async () => {
      const w = await mount(saved)
      await w.get('select[name=security]').setValue('tls')
      expect(w.find('input[name=password]').exists()).toBe(true)
      expect(w.text()).toContain('Enter the password again for a different server or username.')
    })

    it('marks the Password field when the server wants the password again', async () => {
      const w = await mount(saved, { put: 'password' })
      await input(w, 'host').setValue('other.example.com')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(w.text()).toContain('Enter the password again to use'))
      const field = input(w, 'password')
      expect(field.attributes('aria-invalid')).toBe('true')
      const ids = field.attributes('aria-describedby')!.split(' ')
      expect(ids.map((id) => document.getElementById(id)?.textContent).join(' ')).toContain(
        'Enter the password again to use a different mail server or username.',
      )
      expect(document.body.textContent).not.toContain('Email settings saved')
      expect(input(w, 'host').element.value).toBe('other.example.com')
      await field.setValue('x')
      expect(w.text()).not.toContain('Enter the password again to use')
    })

    it('does not ask for a password once the username is empty', async () => {
      const w = await mount(saved)
      await input(w, 'username').setValue('')
      expect(w.text()).not.toContain('Enter the password again for a different server or username.')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(puts).toHaveLength(1))
      expect(puts[0]).toEqual({
        host: 'smtp.example.com',
        port: 587,
        security: 'starttls',
        username: '',
        from: 'nebla@example.com',
      })
    })

    it('keeps unsaved edits when a refetch returns changed data', async () => {
      const w = await mount(saved)
      await input(w, 'host').setValue('draft.example.com')
      server.use(
        http.get('*/v1/admin/settings/email', () =>
          json(200, { ...saved, from: 'changed@example.com' }),
        ),
      )
      await client.invalidateQueries({ queryKey: ['admin', 'settings', 'email'] })
      await vi.waitFor(() =>
        expect(client.getQueryData<Email>(['admin', 'settings', 'email'])?.from).toBe(
          'changed@example.com',
        ),
      )
      expect(input(w, 'host').element.value).toBe('draft.example.com')
      expect(input(w, 'from').element.value).toBe('nebla@example.com')
    })

    it('follows a refetch while the form is untouched', async () => {
      const w = await mount(saved)
      server.use(
        http.get('*/v1/admin/settings/email', () =>
          json(200, { ...saved, from: 'changed@example.com' }),
        ),
      )
      await client.invalidateQueries({ queryKey: ['admin', 'settings', 'email'] })
      await vi.waitFor(() => expect(input(w, 'from').element.value).toBe('changed@example.com'))
    })

    it('shows a failed save inline and keeps the form', async () => {
      const w = await mount(none, { put: 'fail' })
      await input(w, 'host').setValue('smtp.example.com')
      await w.get('form').trigger('submit')
      await vi.waitFor(() => expect(document.body.textContent).toContain('Host is required.'))
      expect(input(w, 'host').element.value).toBe('smtp.example.com')
      expect(manifestCalls).toBe(0)
    })
  })

  describe('test email', () => {
    it('posts the unsaved values and toasts the admin address', async () => {
      const w = await mount(saved)
      await input(w, 'host').setValue('draft.example.com')
      await input(w, 'password').setValue('pw')
      await button(w, 'Send test email')!.trigger('click')
      await vi.waitFor(() =>
        expect(document.body.textContent).toContain('Test email sent to ada@example.com'),
      )
      expect(tests).toEqual([
        {
          host: 'draft.example.com',
          port: 587,
          security: 'starttls',
          username: 'mailer',
          from: 'nebla@example.com',
          password: 'pw',
        },
      ])
      expect(puts).toEqual([])
    })

    it('marks the Password field when the test needs the password again', async () => {
      const w = await mount(saved, { test: 'password' })
      await input(w, 'host').setValue('other.example.com')
      await button(w, 'Send test email')!.trigger('click')
      await vi.waitFor(() => expect(w.text()).toContain('Enter the password again to use'))
      expect(input(w, 'password').attributes('aria-invalid')).toBe('true')
      expect(w.find('[role=alert]').exists()).toBe(false)
      expect(document.body.textContent).not.toContain('Test email sent')
    })

    it('shows the server message inline on mail_failed and keeps the form', async () => {
      const w = await mount(saved, { test: 'fail' })
      await input(w, 'host').setValue('draft.example.com')
      await button(w, 'Send test email')!.trigger('click')
      await vi.waitFor(() => expect(w.get('[role=alert]').text()).toContain('Connection refused.'))
      expect(input(w, 'host').element.value).toBe('draft.example.com')
      expect(document.body.textContent).not.toContain('Test email sent')
    })
  })

  describe('removing', () => {
    it('offers Remove email settings for a panel config and deletes only on confirm', async () => {
      const w = await mount(saved)
      expect(button(w, 'Reset to default')).toBeUndefined()
      await button(w, 'Remove email settings')!.trigger('click')
      await vi.waitFor(() => expect(dialog()).not.toBeNull())
      expect(deletes).toBe(0)
      const cancel = [...dialog()!.querySelectorAll('button')].find(
        (b) => b.textContent === 'Cancel',
      )!
      cancel.click()
      await vi.waitFor(() => expect(dialog()).toBeNull())
      expect(deletes).toBe(0)

      await button(w, 'Remove email settings')!.trigger('click')
      await vi.waitFor(() => expect(dialog()).not.toBeNull())
      const confirm = [...dialog()!.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Remove email settings',
      )!
      confirm.click()
      await vi.waitFor(() => expect(deletes).toBe(1))
      await vi.waitFor(() => expect(manifestCalls).toBe(1))
    })

    async function removeSettings(w: VueWrapper, label = 'Remove email settings') {
      await button(w, label)!.trigger('click')
      await vi.waitFor(() => expect(dialog()).not.toBeNull())
      const confirm = [...dialog()!.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === label,
      )!
      confirm.click()
      await vi.waitFor(() => expect(document.body.textContent).toContain('Email settings removed'))
    }
    const nowServes = (respond: () => Response) =>
      server.use(http.get('*/v1/admin/settings/email', respond))

    it('empties the form after a remove, dropping unsaved edits', async () => {
      const w = await mount(saved)
      await input(w, 'from').setValue('draft@example.com')
      nowServes(() => json(200, none))
      await removeSettings(w)
      expect(input(w, 'host').element.value).toBe('')
      expect(input(w, 'from').element.value).toBe('')
      expect(w.text()).toContain("Email isn't set up")
    })

    it('never shows the removed settings again when the refetch fails', async () => {
      const w = await mount(saved)
      await input(w, 'from').setValue('draft@example.com')
      nowServes(() => json(500, { error: { code: 'internal_error', message: 'internal error' } }))
      await removeSettings(w)
      expect(w.find('form').exists()).toBe(false)
      expect(w.find('[role=alert]').exists() || w.text().includes('internal error')).toBe(true)

      const seen: string[] = []
      const watcher = new MutationObserver(() => {
        const host = document.querySelector<HTMLInputElement>('input[name=host]')
        if (host) seen.push(host.value)
      })
      watcher.observe(document.body, { childList: true, subtree: true })
      nowServes(() => json(200, none))
      await client.invalidateQueries({ queryKey: ['admin', 'settings', 'email'] })
      await vi.waitFor(() => expect(w.find('form').exists()).toBe(true))
      watcher.disconnect()
      expect(seen).not.toContain('smtp.example.com')
      expect(input(w, 'host').element.value).toBe('')
      expect(input(w, 'from').element.value).toBe('')
    })

    it.each([
      [false, 'Remove email settings', true],
      [true, 'Reset to default', false],
    ])('says verification ends only when no email is left (env: %s)', async (env, label, says) => {
      const w = await mount({ ...saved, env_available: env })
      await button(w, label)!.trigger('click')
      await vi.waitFor(() => expect(dialog()).not.toBeNull())
      const text = dialog()!.textContent!
      expect(text.includes("New accounts won't have to verify their address")).toBe(says)
      expect(text.includes('accounts still waiting for verification can log in')).toBe(says)
    })

    it('reads Reset to default when PANEL_SMTP_URL is available', async () => {
      const w = await mount({ ...saved, env_available: true })
      expect(button(w, 'Remove email settings')).toBeUndefined()
      expect(button(w, 'Reset to default')).toBeTruthy()
    })

    it.each([[none], [{ ...none, source: 'env', env_available: true } as Email]])(
      'has no remove button without a panel config',
      async (current) => {
        const w = await mount(current)
        expect(button(w, 'Remove email settings')).toBeUndefined()
        expect(button(w, 'Reset to default')).toBeUndefined()
      },
    )
  })
})
