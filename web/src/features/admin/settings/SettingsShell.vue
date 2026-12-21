<!--
Copyright (C) 2026 The Nebla contributors

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
-->

<script setup lang="ts">
import { RouterView } from 'vue-router'
import PageHeader from '@/components/PageHeader.vue'
import SectionTabs from '@/components/SectionTabs.vue'

const tabs = [
  { key: 'general', label: 'General', to: { name: 'admin-settings-general' } },
  { key: 'sign-in', label: 'Sign-in', to: { name: 'admin-settings-sign-in' } },
  { key: 'email', label: 'Email', to: { name: 'admin-settings-email' } },
]
</script>

<template>
  <div class="flex flex-col gap-6">
    <PageHeader title="Settings" description="Panel-wide options that apply to everyone." />
    <SectionTabs label="Settings sections" :tabs="tabs" />
    <RouterView />
  </div>
</template>
