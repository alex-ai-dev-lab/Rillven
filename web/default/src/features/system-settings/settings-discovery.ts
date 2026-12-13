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
import type { NavGroup } from '@/components/layout/types'
import { settingsAddress } from './settings-links'

export const resourcePaths = ['/models/metadata', '/channels', '/users']
const shortcuts: Record<string, string[]> = {
  '/models/metadata': [
    'Model management',
    'Add model',
    'New model',
    'Single model pricing',
    'Model pricing',
    'Model price',
    '添加模型',
    '新增模型',
    '设置一个模型',
    '模型管理',
    '模型定价',
    '模型价格',
    '单个模型定价',
    '单个模型价格',
    '添加模型并定价',
    '输入价格',
    '输出价格',
    '新模型多少钱',
    'モデル管理',
    'モデル単価',
    'モデル料金',
    'モデルを追加',
    '新規モデル',
  ],
  '/channels': [
    'Channel management',
    'Upstream channels',
    '渠道管理',
    '添加渠道',
    '关联渠道',
    'チャネル管理',
    'チャンネル管理',
  ],
  '/users': [
    'User management',
    '用户管理',
    '用户角色',
    '管理员角色',
    'ユーザー管理',
  ],
  '/system-settings': [
    'Platform settings',
    '平台设置',
    '全部设置',
    'プラットフォーム設定',
  ],
  '/system-settings/billing/model-pricing': [
    'Model pricing',
    'Model price',
    'Bulk pricing',
    'Tool fees',
    'Advanced pricing',
    '模型定价',
    '模型价格',
    '新模型多少钱',
    '高级定价',
    '批量定价',
    '批量改价',
    '工具价格',
    '工具调用费',
    '价格同步',
    '官方价格',
    '所有模型定价',
    '全体模型价格',
    '一括料金設定',
    '一括料金変更',
    'モデル料金',
    '高度な料金設定',
  ],
  '/system-settings/billing/payment': [
    'Stripe',
    '支付方式',
    '支付网关',
    'Payment methods',
    '決済ゲートウェイ',
  ],
  '/system-settings/billing/group-pricing': ['分组倍率', '组倍率', '分组定价'],
  '/system-settings/security/rate-limit': ['限流', '模型请求限流'],
  '/system-settings/site/system-info': [
    '站点地址',
    '服务器地址',
    '系统名称',
    '站点名称',
    '站点标志',
    '品牌',
    'logo',
  ],
  '/system-settings/site/notice': [
    '公告',
    '通知',
    '全站通知',
    '系统公告',
    '公告接口',
    'お知らせ',
  ],
  '/system-settings/content/announcements': [
    '公告',
    '通知',
    '全站通知',
    '登录后弹窗',
    'お知らせ',
  ],
  '/system-settings/content/api-info': ['控制台显示的 API 地址'],
  '/system-settings/operations/behavior': [
    '重试次数',
    '最大重试',
    '最大重试次数',
    'Retry times',
    '重试',
  ],
  '/system-settings/operations/monitoring': [
    '重试状态码',
    '自动重试状态码',
    'Auto-retry status codes',
    '重试',
  ],
  '/system-settings/operations/email': ['SMTP', '邮件'],
}
const ambiguous = new Set([
  '定价',
  '价格',
  '模型',
  '批量',
  '支付',
  '站点',
  '控制台',
  '导航',
  'api',
  '设置',
  '价',
  'pricing',
  'model',
  'limit',
  '重试',
  '公告',
  '通知',
  '全站通知',
  'お知らせ',
  '模型定价',
  '模型价格',
  '新模型多少钱',
  'model pricing',
  'model price',
  'モデル料金',
])
const fold = (value: string) =>
  value.normalize('NFKC').toLowerCase().trim().replace(/\s+/g, ' ')
export type Destination = {
  url: string
  title: string
  group: string
  keywords?: readonly string[]
}

// Accept only groups already filtered by role, site switches and personal visibility.
export function destinations(groups: NavGroup[]): Destination[] {
  const targets = new Map<string, Destination>()
  for (const group of groups)
    for (const item of group.items) {
      for (const link of item.items ?? [item]) {
        const url = link.url
        if (!url || targets.has(url)) continue
        targets.set(url, {
          url,
          title: link.title,
          keywords: link.keywords,
          group: item.items ? item.title : group.title,
        })
      }
    }
  return [...targets.values()]
}
export function matchDestinations(list: Destination[], raw: string) {
  const q = fold(raw)
  if (!q) return { matches: list, auto: false }
  if (q.startsWith('/') || /[?#]/.test(q) || q.includes('://')) {
    const path = settingsAddress(q)
    const matches = list.filter((r) => r.url === path)
    return { matches, auto: matches.length === 1 }
  }
  const slug = list.filter(
    (r) =>
      r.url.startsWith('/system-settings/') &&
      r.url.split('/').at(-1) === q &&
      q.includes('-')
  )
  if (slug.length || q === 'model-pricing')
    return { matches: slug, auto: slug.length === 1 }
  const tagged = list.map((r) => ({
    r,
    words: [r.title, ...(r.keywords ?? []), ...(shortcuts[r.url] ?? [])].map(
      fold
    ),
  }))
  const exact = tagged
    .filter(({ words }) => words.includes(q))
    .map(({ r }) => r)
  if (exact.length)
    return {
      matches: exact,
      auto: exact.length === 1 && q.length > 1 && !ambiguous.has(q),
    }
  const terms = q.split(/[ _-]+/).filter(Boolean)
  const matches = tagged
    .filter(({ r, words }) => {
      const corpus = [...words, fold(r.group), r.url]
        .join(' ')
        .replace(/[_-]/g, ' ')
      return terms.length && terms.every((t) => corpus.includes(t))
    })
    .map(({ r }) => r)
  return { matches, auto: false }
}
