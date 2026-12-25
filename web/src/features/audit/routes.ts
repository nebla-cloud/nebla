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

export const side = 'project'

export default [
  {
    path: 'audit-log',
    name: 'audit-log',
    component: () => import('./ProjectAuditPage.vue'),
    meta: {
      side: 'project',
      roles: ['owner'],
      nav: { label: 'Audit log', order: 35, icon: 'i-lucide-scroll-text', group: 'Project' },
    },
  },
] satisfies RouteRecordRaw[]
