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

import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { api } from '@/api/client'
import { unwrap } from '@/api/errors'
import type { components } from '@/api/schema'
import { useSession } from '@/lib/session'
import { catalogKey } from '../catalog/queries'

export type AdminSettings = components['schemas']['AdminSettings']
export type AdminSettingsInput = components['schemas']['AdminSettingsInput']

const key = ['admin', 'settings']

export function useAdminSettings() {
  return useQuery({
    queryKey: key,
    queryFn: async (): Promise<AdminSettings> => unwrap(await api.GET('/admin/settings')),
  })
}

export function useSaveSettings() {
  const qc = useQueryClient()
  const session = useSession()
  return useMutation({
    mutationFn: async (body: AdminSettingsInput): Promise<AdminSettings> =>
      unwrap(await api.PUT('/admin/settings', { body })),
    onSuccess: (data, input) => {
      qc.setQueryData(key, data)
      if (input.image_imports) void qc.invalidateQueries({ queryKey: ['locations'] })
      if (input.os_catalog_online !== undefined) {
        void qc.invalidateQueries({ queryKey: catalogKey })
      }
      // The login page reads signup_enabled from the manifest, and a new two-factor rule can hold
      // this session; the save already worked.
      return session.refresh().catch(() => {})
    },
  })
}

export type EmailSettings = components['schemas']['EmailSettings']
export type EmailSettingsInput = components['schemas']['EmailSettingsInput']

const emailKey = ['admin', 'settings', 'email']

export function useEmailSettings() {
  return useQuery({
    queryKey: emailKey,
    queryFn: async (): Promise<EmailSettings> => unwrap(await api.GET('/admin/settings/email')),
  })
}

// Saving or removing changes password_reset_enabled and verification in the manifest.
function refreshSession(session: ReturnType<typeof useSession>) {
  void session.refresh().catch(() => {})
}

export function useSaveEmail() {
  const qc = useQueryClient()
  const session = useSession()
  return useMutation({
    mutationFn: async (body: EmailSettingsInput): Promise<EmailSettings> =>
      unwrap(await api.PUT('/admin/settings/email', { body })),
    onSuccess: (data) => {
      qc.setQueryData(emailKey, data)
      refreshSession(session)
    },
  })
}

export function useRemoveEmail() {
  const qc = useQueryClient()
  const session = useSession()
  return useMutation({
    mutationFn: async (): Promise<void> => {
      unwrap(await api.DELETE('/admin/settings/email'))
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: emailKey })
      refreshSession(session)
    },
  })
}

export function useTestEmail() {
  return useMutation({
    mutationFn: async (body: EmailSettingsInput): Promise<void> => {
      unwrap(await api.POST('/admin/settings/email/test', { body }))
    },
  })
}

export type SsoSettings = components['schemas']['SsoSettings']
export type SsoSettingsInput = components['schemas']['SsoSettingsInput']

const ssoKey = ['admin', 'settings', 'sso']

export function useSsoSettings() {
  return useQuery({
    queryKey: ssoKey,
    queryFn: async (): Promise<SsoSettings> => unwrap(await api.GET('/admin/settings/sso')),
  })
}

export function useSaveSso() {
  const qc = useQueryClient()
  const session = useSession()
  return useMutation({
    mutationFn: async (body: SsoSettingsInput): Promise<SsoSettings> =>
      unwrap(await api.PUT('/admin/settings/sso', { body })),
    onSuccess: (data) => {
      qc.setQueryData(ssoKey, data)
      refreshSession(session)
    },
  })
}

export function useRemoveSso() {
  const qc = useQueryClient()
  const session = useSession()
  return useMutation({
    mutationFn: async () => unwrap(await api.DELETE('/admin/settings/sso')),
    onSuccess: async () => {
      refreshSession(session)
      await qc.invalidateQueries({ queryKey: ssoKey })
    },
  })
}
