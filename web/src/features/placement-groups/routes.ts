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
    path: 'placement-groups',
    name: 'placement-groups',
    component: () => import('./PlacementGroupsPage.vue'),
    meta: {
      side: 'project',
      nav: { label: 'Placement groups', order: 16.5, icon: 'i-lucide-ungroup' },
    },
  },
  {
    path: 'placement-groups/:groupId',
    name: 'placement-group',
    component: () => import('./PlacementGroupPage.vue'),
    meta: { side: 'project' },
  },
] satisfies RouteRecordRaw[]
