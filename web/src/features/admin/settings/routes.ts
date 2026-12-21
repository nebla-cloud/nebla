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

import type { RouteRecordRaw } from 'vue-router'

export const side = 'admin'

export default [
  {
    path: 'settings',
    name: 'admin-settings',
    component: () => import('./SettingsShell.vue'),
    redirect: { name: 'admin-settings-general' },
    meta: {
      side: 'admin',
      nav: { label: 'Settings', order: 80, icon: 'i-lucide-settings', group: 'System' },
    },
    children: [
      {
        path: 'general',
        name: 'admin-settings-general',
        component: () => import('./GeneralTab.vue'),
      },
      {
        path: 'sign-in',
        name: 'admin-settings-sign-in',
        component: () => import('./SignInTab.vue'),
      },
      { path: 'email', name: 'admin-settings-email', component: () => import('./EmailTab.vue') },
    ],
  },
] satisfies RouteRecordRaw[]
