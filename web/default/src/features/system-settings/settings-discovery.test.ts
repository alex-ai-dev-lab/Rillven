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
import { describe, expect, it } from 'bun:test'
import type { TFunction } from 'i18next'
import { SYSTEM_SETTINGS_VIEW } from '@/components/layout/config/system-settings.config'
import { filterSidebarGroups } from '@/components/layout/lib/sidebar-navigation'
import { SETTINGS_CATEGORIES } from './settings-catalog'
import { destinations, matchDestinations } from './settings-discovery'
import { displayAreas, layout, readPreference } from './settings-layout'
import { settingsAddress } from './settings-links'

const t = ((key: string) => key) as TFunction
const base = '/system-settings'
const price = base + '/billing/model-pricing'
const model = '/models/metadata'
const keys = SETTINGS_CATEGORIES.flatMap((c) =>
  c.getItems(t).map((i) => c.id + '/' + i.id)
)
const nav = (preference?: unknown) =>
  SYSTEM_SETTINGS_VIEW.getNavGroups(t, preference)
const visible = (role = 100, admin = '', user = '') =>
  destinations(filterSidebarGroups(nav(), { role, admin, user }))
const urls = (items: ReturnType<typeof destinations>) => items.map((x) => x.url)

describe('Settings directory', () => {
  it('places every physical destination exactly once, without moving the underlying URL', () => {
    expect(
      Object.values(layout)
        .flatMap((g) => g.keys)
        .sort()
    ).toEqual([...keys].sort())
    expect(displayAreas(keys).map((g) => g.keys.length)).toEqual([
      12, 5, 7, 12, 5, 8,
    ])
    expect(urls(visible()).sort()).toEqual(
      [base, ...keys.map((k) => base + '/' + k)].sort()
    )
    expect(displayAreas([...keys, 'content/future'])[3].keys).toContain(
      'content/future'
    )
  })
  it('honors exact roles and both independent module switches even for directory shortcuts', () => {
    for (const role of [0, 1, 10, 99, 101]) expect(visible(role)).toEqual([])
    const disabled = '{"admin":{"setting":false}}'
    expect(visible(100, disabled)).toEqual([])
    expect(visible(100, '', disabled)).toEqual([])
    expect(visible(100, '{"admin":{"models":false}}')).toHaveLength(50)
  })
  it('distinguishes an absent value, old default, unreadable and customized snapshots', () => {
    expect(readPreference({})).toBeUndefined()
    expect(readPreference({ SystemSettingsNavigation: 'broken' })).toBeNull()
    expect(displayAreas(keys, null)).toEqual([])
    const preset = {
      order: [
        'operations',
        'models',
        'site',
        'auth',
        'billing',
        'security',
        'content',
      ],
      areas: {
        site: {
          enabled: true,
          order: [
            'system-info',
            'notice',
            'header-navigation',
            'sidebar-modules',
            'settings-navigation',
          ],
        },
        auth: {
          enabled: true,
          order: [
            'basic-auth',
            'oauth',
            'passkey',
            'bot-protection',
            'custom-oauth',
          ],
        },
        billing: {
          enabled: true,
          order: [
            'quota',
            'currency',
            'model-pricing',
            'group-pricing',
            'payment',
            'checkin',
          ],
        },
        models: {
          enabled: true,
          order: [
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
        },
        security: {
          enabled: true,
          order: [
            'rate-limit',
            'sensitive-words',
            'ssrf',
            'upstream-error-rules',
            'anti-poison-guard',
          ],
        },
        content: {
          enabled: true,
          order: [
            'dashboard',
            'appearance',
            'announcements',
            'api-info',
            'faq',
            'uptime-kuma',
            'chat',
            'drawing',
          ],
        },
        operations: {
          enabled: true,
          order: [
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
        },
      },
    }
    expect(
      readPreference({ SystemSettingsNavigation: JSON.stringify(preset) })
    ).toBeUndefined()
    preset.areas.site.order.reverse()
    expect(readPreference({ SystemSettingsNavigation: preset })).toEqual(preset)
    expect(displayAreas(keys, preset)).toHaveLength(7)
  })
  it('reads the native and older property without mutating either, preserving custom order and hidden sections', () => {
    const custom = {
      order: ['billing', 'site', 'billing', 'old'],
      areas: {
        billing: {
          order: ['payment', 'quota'],
          sections: { 'model-pricing': false },
        },
        operations: { enabled: false },
      },
    }
    const input = {
      SystemSettingsNavigation: JSON.stringify(custom),
      system_settings_navigation: { order: ['models'] },
    }
    const original = JSON.stringify(input)
    const pref = readPreference(input)
    expect(pref).toEqual(custom)
    expect(readPreference({ system_settings_navigation: custom })).toEqual(pref)
    const deck = displayAreas(keys, pref)
    expect(deck.map((g) => g.id).slice(0, 2)).toEqual(['billing', 'site'])
    expect(deck[0].keys.slice(0, 2)).toEqual([
      'billing/payment',
      'billing/quota',
    ])
    expect(deck).toHaveLength(6)
    const items = destinations(nav(pref))
    expect(urls(items)).not.toContain(price)
    expect(urls(items).some((url) => url.includes('/operations/'))).toBe(false)
    for (const q of [
      'model-pricing',
      '批量定价',
      base + '/models/model-pricing',
    ])
      expect(matchDestinations(items, q).matches).toEqual([])
    expect(JSON.stringify(input)).toBe(original)
  })
  it('preserves disabled remapped IDs and applies cross-area hiding only with explicit evidence', () => {
    for (const [id, target] of [
      ['channel-test', 'operations/channel-test'],
      ['model-endpoint-defaults', 'operations/model-endpoint-defaults'],
      ['model-pricing', 'billing/model-pricing'],
    ]) {
      const custom = {
        areas: {
          models: { sections: { [id]: false } },
          billing: { sections: { 'model-pricing': true } },
        },
      }
      expect(displayAreas(keys, custom).flatMap((g) => g.keys)).not.toContain(
        target
      )
    }
    expect(
      urls(
        destinations(
          nav({ areas: { site: { sections: { appearance: false } } } })
        )
      )
    ).not.toContain(base + '/content/appearance')
    expect(
      urls(destinations(nav({ areas: { models: { enabled: false } } })))
    ).toContain(price)
    expect(
      urls(
        destinations(
          nav({
            areas: { models: { enabled: false, order: ['model-pricing'] } },
          })
        )
      )
    ).not.toContain(price)
  })
  it('resolves ten old addresses, not arbitrary invalid slugs or preference-only IDs', () => {
    const aliases: Record<string, string> = {
      'site/header-navigation': 'content/header-navigation',
      'site/sidebar-modules': 'content/sidebar-modules',
      'site/settings-navigation': 'content/settings-navigation',
      'models/user-agents': 'security/user-agents',
      'models/client-identity': 'security/client-identity',
      'models/model-pricing': 'billing/model-pricing',
      'security/upstream-error-rules': 'models/upstream-error-rules',
      'content/uptime-kuma': 'operations/uptime-kuma',
      'operations/overview': '',
      'models/routing-reliability': 'operations/behavior',
    }
    for (const [from, to] of Object.entries(aliases)) {
      const target = to ? base + '/' + to : base
      expect(settingsAddress(base + '/' + from)).toBe(target)
      expect(urls(visible())).toContain(target)
    }
    for (const key of [
      'site/appearance',
      'models/channel-test',
      'models/model-endpoint-defaults',
      'models/unknown',
    ])
      expect(settingsAddress(base + '/' + key)).toBe(base + '/' + key)
  })
  it('distinguishes a single model from bulk rules, keeping weak or hidden choices from triggering automatic navigation', () => {
    const items = [
      { title: 'Models', url: model, group: 'Workspace' },
      ...visible(),
    ]
    const match = (q: string) => matchDestinations(items, q)
    for (const q of ['模型定价', 'Model pricing', '模型价格', 'モデル料金']) {
      expect(urls(match(q).matches)).toEqual([model, price])
      expect(match(q).auto).toBe(false)
    }
    for (const q of [
      '批量定价',
      '高级定价',
      'model-pricing',
      'Ｂｕｌｋ　ｐｒｉｃｉｎｇ',
      base + '/models/model-pricing',
    ]) {
      expect(urls(match(q).matches)).toEqual([price])
      expect(match(q).auto).toBe(true)
    }
    for (const q of ['添加模型', '设置一个模型', '模型管理'])
      expect(urls(match(q).matches)).toEqual([model])
    for (const q of ['公告', '设置', '重试', '模型', '价格', ''])
      expect(match(q).auto).toBe(false)
    for (const q of [
      'https://invalid.example/',
      price + '?unknown',
      price + '#unknown',
      'erased-night-owl',
    ])
      expect(match(q).matches).toEqual([])
    expect(matchDestinations(visible(), '模型定价').auto).toBe(false)
    expect(matchDestinations(visible(), '模型管理').matches).toEqual([])
  })
})
