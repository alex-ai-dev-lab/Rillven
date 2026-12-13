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
// Only explicit historical addresses redirect; migrated preference IDs are not routes.
const links = {
  'site/header-navigation': '/system-settings/content/header-navigation',
  'site/sidebar-modules': '/system-settings/content/sidebar-modules',
  'site/settings-navigation': '/system-settings/content/settings-navigation',
  'models/user-agents': '/system-settings/security/user-agents',
  'models/client-identity': '/system-settings/security/client-identity',
  'models/model-pricing': '/system-settings/billing/model-pricing',
  'security/upstream-error-rules':
    '/system-settings/models/upstream-error-rules',
  'content/uptime-kuma': '/system-settings/operations/uptime-kuma',
  'operations/overview': '/system-settings',
  'models/routing-reliability': '/system-settings/operations/behavior',
} as const
export function legacyDestination(
  area: string,
  section: string
): string | undefined {
  const key = area + '/' + section
  return Object.hasOwn(links, key)
    ? links[key as keyof typeof links]
    : undefined
}
export function settingsAddress(input: string) {
  const segments = input.split('/')
  return segments.length === 4 && segments[1] === 'system-settings'
    ? (legacyDestination(segments[2], segments[3]) ?? input)
    : input
}
