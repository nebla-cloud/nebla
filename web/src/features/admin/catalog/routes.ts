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
    path: 'os-images',
    component: () => import('./CatalogShell.vue'),
    meta: { side: 'admin' },
    children: [
      // The nav entry sits on the named child, so linking by name renders the Installed tab.
      {
        path: '',
        name: 'admin-catalog',
        component: () => import('./InstalledPage.vue'),
        meta: { side: 'admin', nav: { label: 'OS images', order: 20, icon: 'i-lucide-disc' } },
      },
      { path: 'store', name: 'admin-catalog-store', component: () => import('./StorePage.vue') },
    ],
  },
] satisfies RouteRecordRaw[]
