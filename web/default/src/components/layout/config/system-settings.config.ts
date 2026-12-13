/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { TFunction } from 'i18next'
import { LayoutGrid } from 'lucide-react'
import { SETTINGS_CATEGORIES } from '@/features/system-settings/settings-catalog'
import {
  displayAreas,
  layout,
  taskTitles,
} from '@/features/system-settings/settings-layout'
import type { NavCollapsible, NavGroup, SidebarView } from '../types'

function getSystemSettingsNavGroups(
  t: TFunction,
  preference?: unknown
): NavGroup[] {
  const entries = new Map(
    SETTINGS_CATEGORIES.flatMap((area) =>
      area.getItems(t).map((item) => [area.id + '/' + item.id, item] as const)
    )
  )
  const groups: NavCollapsible[] = displayAreas(
    [...entries.keys()],
    preference
  ).map(({ id, keys }) => {
    const area = SETTINGS_CATEGORIES.find((x) => x.id === id)!
    const title =
      preference === undefined
        ? layout[id as keyof typeof layout]?.title
        : area.titleEn
    return {
      id: 'settings-' + id,
      title: t(title ?? area.titleEn),
      icon: area.icon,
      items: keys.map((key) => {
        const item = entries.get(key)!
        return {
          title: taskTitles[key] ? t(taskTitles[key]) : item.title,
          url: item.url,
          keywords: [
            item.title,
            item.titleKey,
            ...item.keywords.filter(
              (x) => key !== 'models/overview' || x !== '模型管理'
            ),
          ],
        }
      }),
    }
  })
  return [
    {
      id: 'system-administration',
      title: t('System Administration'),
      items: [
        {
          id: 'settings',
          title: t('All settings'),
          icon: LayoutGrid,
          url: '/system-settings',
        },
        ...groups,
      ],
    },
  ]
}

/**
 * Nested sidebar view for `/system-settings/*`.
 *
 * Activates the Vercel / Cloudflare-style drill-in sidebar:
 * the root navigation is replaced by the system administration
 * groups, with a "Back to Dashboard" affordance in the header.
 */
export const SYSTEM_SETTINGS_VIEW: SidebarView = {
  id: 'system-settings',
  pathPattern: /^\/system-settings(\/|$)/,
  parent: {
    to: '/dashboard/overview',
    label: 'Back to Dashboard',
  },
  getNavGroups: getSystemSettingsNavGroups,
}
