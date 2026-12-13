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
import {
  SYSTEM_SETTINGS_AREA_ORDER_DEFAULT,
  SYSTEM_SETTINGS_SECTION_ORDER_DEFAULT,
} from './maintenance/config'
import { legacyDestination } from './settings-links'

// Display order only. The registry, not this projection, owns membership, URLs and components.
export const layout = {
  models: {
    title: 'Models & routing',
    keys: [
      'billing/model-pricing',
      'models/global',
      'models/overview',
      'operations/model-endpoint-defaults',
      'operations/channel-test',
      'models/channel-affinity',
      'models/header-rules',
      'models/upstream-error-rules',
      'models/gemini',
      'models/claude',
      'models/grok',
      'models/model-deployment',
    ],
  },
  billing: {
    title: 'Payments & quota',
    keys: [
      'billing/payment',
      'billing/group-pricing',
      'billing/currency',
      'billing/quota',
      'billing/checkin',
    ],
  },
  security: {
    title: 'Request controls',
    keys: [
      'security/rate-limit',
      'security/request-guard',
      'security/sensitive-words',
      'security/ssrf',
      'security/anti-poison-guard',
      'security/client-identity',
      'security/user-agents',
    ],
  },
  site: {
    title: 'Site & content',
    keys: [
      'site/system-info',
      'content/appearance',
      'site/notice',
      'content/header-navigation',
      'content/sidebar-modules',
      'content/settings-navigation',
      'content/dashboard',
      'content/announcements',
      'content/api-info',
      'content/faq',
      'content/chat',
      'content/drawing',
    ],
  },
  auth: {
    title: 'Sign-in & registration',
    keys: [
      'auth/basic-auth',
      'auth/oauth',
      'auth/custom-oauth',
      'auth/passkey',
      'auth/bot-protection',
    ],
  },
  operations: {
    title: 'Operations & alerts',
    keys: [
      'operations/monitoring',
      'operations/behavior',
      'operations/email',
      'operations/worker',
      'operations/uptime-kuma',
      'operations/logs',
      'operations/performance',
      'operations/update-checker',
    ],
  },
}
export const taskTitles: Record<string, string> = {
  'billing/model-pricing': 'Bulk pricing',
  'models/global': 'Model defaults',
  'models/overview': 'Model operations',
  'operations/model-endpoint-defaults': 'Default endpoints',
  'operations/channel-test': 'Channel tests',
  'billing/payment': 'Payment gateways',
  'billing/group-pricing': 'Groups & multipliers',
  'security/rate-limit': 'Rate limits',
  'security/request-guard': 'Request approval',
  'site/system-info': 'Site details & terms',
  'site/notice': 'Site notice',
  'content/announcements': 'Console announcements',
  'auth/basic-auth': 'Registration & passwords',
  'auth/oauth': 'Third-party sign-in',
  'operations/monitoring': 'Monitoring & alerts',
  'operations/behavior': 'System behavior & retries',
}

// The legacy backend and client have different 48-item lists. Only this
// exact historical server default is interchangeable with an uncustomized site.
const legacyOrder = [
  'operations',
  'models',
  'site',
  'auth',
  'billing',
  'security',
  'content',
]
const legacyAreas: Record<string, string[]> = {
  site: [
    'system-info',
    'notice',
    'header-navigation',
    'sidebar-modules',
    'settings-navigation',
  ],
  auth: ['basic-auth', 'oauth', 'passkey', 'bot-protection', 'custom-oauth'],
  billing: [
    'quota',
    'currency',
    'model-pricing',
    'group-pricing',
    'payment',
    'checkin',
  ],
  models: [
    'overview',
    'global',
    'gemini',
    'claude',
    'grok',
    'user-agents',
    'client-identity',
    'model-pricing',
    'channel-affinity',
    'model-deployment',
  ],
  security: [
    'rate-limit',
    'sensitive-words',
    'ssrf',
    'upstream-error-rules',
    'anti-poison-guard',
  ],
  content: [
    'dashboard',
    'appearance',
    'announcements',
    'api-info',
    'faq',
    'uptime-kuma',
    'chat',
    'drawing',
  ],
  operations: [
    'overview',
    'behavior',
    'monitoring',
    'channel-test',
    'email',
    'worker',
    'logs',
    'performance',
    'update-checker',
  ],
}
const oldIdentifiers: Record<string, string> = {
  'models/channel-test': 'operations/channel-test',
  'models/model-endpoint-defaults': 'operations/model-endpoint-defaults',
  'site/appearance': 'content/appearance',
}

type RecordData = Record<string, unknown>
const object = (value: unknown): value is RecordData =>
  value !== null && typeof value === 'object' && !Array.isArray(value)
const strings = (value: unknown) =>
  Array.isArray(value)
    ? value.filter((v): v is string => typeof v === 'string')
    : []
const off = (value: unknown) =>
  value === false || value === 0 || value === 'false' || value === '0'
const sameOrder = (value: unknown, expected: string[]) =>
  Array.isArray(value) &&
  value.length === expected.length &&
  value.every((v, i) => v === expected[i])
function defaultLayout(value: RecordData) {
  if (
    !object(value.areas) ||
    Object.keys(value).length !== 2 ||
    !sameOrder(value.order, legacyOrder) ||
    Object.keys(value.areas).length !== legacyOrder.length
  )
    return false
  const areas = value.areas
  return legacyOrder.every((area) => {
    const entry = areas[area]
    return (
      object(entry) &&
      Object.keys(entry).length === 2 &&
      entry.enabled === true &&
      sameOrder(entry.order, legacyAreas[area])
    )
  })
}

// undefined = default, null = unreadable (do not silently present all items).
export function readPreference(
  status: RecordData
): RecordData | null | undefined {
  const raw = Object.hasOwn(status, 'SystemSettingsNavigation')
    ? status.SystemSettingsNavigation
    : status.system_settings_navigation
  if (
    raw === undefined ||
    raw === null ||
    (typeof raw === 'string' && !raw.trim())
  )
    return undefined
  try {
    const value: unknown = typeof raw === 'string' ? JSON.parse(raw) : raw
    if (!object(value) || (!object(value.areas) && !Array.isArray(value.order)))
      return null
    if (
      ('areas' in value && !object(value.areas)) ||
      ('order' in value && !Array.isArray(value.order))
    )
      return null
    return defaultLayout(value) ? undefined : value
  } catch {
    return null
  }
}

export type DisplayArea = { id: string; keys: string[] }
export function displayAreas(
  keys: string[],
  preference?: unknown
): DisplayArea[] {
  const known = new Set(keys)
  if (preference === null) return []
  if (!object(preference)) {
    const pending = new Set(keys)
    const sections = Object.entries(layout).map(([id, group]) => ({
      id,
      keys: group.keys.filter((key) => pending.delete(key)),
    }))
    // A newly registered page must stay reachable before its visual group is refined.
    for (const key of pending) {
      const parent = key.split('/')[0]
      sections
        .find((g) => g.id === (parent === 'content' ? 'site' : parent))
        ?.keys.push(key)
    }
    return sections.filter((g) => g.keys.length)
  }
  const areas = object(preference.areas) ? preference.areas : {}
  const sequence = new Set([
    ...strings(preference.order),
    ...SYSTEM_SETTINGS_AREA_ORDER_DEFAULT,
  ])
  const hidden = new Set<string>()
  const result: DisplayArea[] = []
  for (const id of sequence) {
    if (!SYSTEM_SETTINGS_AREA_ORDER_DEFAULT.includes(id)) continue
    const area = areas[id]
    const config = object(area) ? area : {}
    const disabled = off(config.enabled)
    const flags = object(config.sections) ? config.sections : {}
    const order = strings(config.order)
    for (const entry of [...order, ...Object.keys(flags)]) {
      if (!disabled && !off(flags[entry])) continue
      const key = id + '/' + entry
      // Disabled legacy leaves must not be resurrected by their current name.
      if (key === 'operations/overview' || key === 'models/routing-reliability')
        continue
      hidden.add(
        oldIdentifiers[key] ??
          legacyDestination(id, entry)?.slice('/system-settings/'.length) ??
          key
      )
    }
    if (disabled) continue
    const ranked = [
      ...order,
      ...(SYSTEM_SETTINGS_SECTION_ORDER_DEFAULT[id] ?? []),
    ].map((n) => id + '/' + n)
    const rest = keys.filter((key) => key.startsWith(id + '/'))
    result.push({
      id,
      keys: [...new Set([...ranked, ...rest])].filter((k) => known.has(k)),
    })
  }
  return result
    .map((g) => ({ ...g, keys: g.keys.filter((k) => !hidden.has(k)) }))
    .filter((g) => g.keys.length > 0)
}
