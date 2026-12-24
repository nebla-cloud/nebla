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

import { computed, ref } from 'vue'
import { api } from '@/api/client'
import { ApiError, unwrap } from '@/api/errors'
import { setMe, useSession } from '@/lib/session'
import { inlineError } from './authError'

// Turning on an authenticator app: password, then QR code, then the first code.
export function useTotpEnrollment() {
  const { me } = useSession()
  const enrollment = ref<{ secret: string; otpauth_url: string } | null>(null)
  const password = ref('')
  const code = ref('')
  const busy = ref(false)
  const error = ref<string | null>(null)
  const grouped = computed(() => enrollment.value?.secret.replace(/(.{4})(?=.)/g, '$1 ') ?? '')

  function setEnabled(on: boolean) {
    if (!me.value) return
    setMe({
      ...me.value,
      totp_enabled: on,
      two_factor_setup_required: on ? undefined : me.value.two_factor_setup_required,
    })
  }

  function reset() {
    enrollment.value = null
    password.value = ''
    code.value = ''
    error.value = null
  }

  async function run(fn: () => Promise<void>) {
    if (busy.value) return
    busy.value = true
    error.value = null
    try {
      await fn()
    } catch (e) {
      error.value = inlineError(e)
    } finally {
      busy.value = false
    }
  }

  function enroll() {
    if (!password.value) return
    return run(async () => {
      try {
        enrollment.value = unwrap(
          await api.POST('/auth/totp/enroll', { body: { password: password.value } }),
        )
        password.value = ''
      } catch (e) {
        if (e instanceof ApiError && e.code === 'totp_already_enabled') {
          setMe(unwrap(await api.GET('/me')))
          reset()
          return
        }
        throw e
      }
    })
  }

  function verify() {
    if (!code.value.trim()) return
    return run(async () => {
      unwrap(await api.POST('/auth/totp/verify', { body: { code: code.value.trim() } }))
      setEnabled(true)
      reset()
    })
  }

  return {
    enrollment,
    password,
    code,
    busy,
    error,
    grouped,
    setEnabled,
    reset,
    run,
    enroll,
    verify,
  }
}
