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
import { z } from 'zod'

const id = z.number().int().positive()
const flag = z.union([z.literal(0), z.literal(1)])
const model = z.object({
  id,
  model_name: z.string().min(1),
  description: z.string(),
  icon: z.string(),
  tags: z.string(),
  vendor_id: z.number().int().nonnegative(),
  endpoints: z.string(),
  name_rule: z.number().int().min(0).max(3),
  status: flag,
  sync_official: flag,
})
export type Details = z.infer<typeof model>
export type Fields = Omit<Details, 'id'>
export const blank = (name = ''): Fields => ({
  model_name: name,
  description: '',
  icon: '',
  tags: '',
  vendor_id: 0,
  endpoints: '',
  name_rule: 0,
  status: 1,
  sync_official: 1,
})

const groups = z
  .object({
    state: z.literal('known'),
    enabled_groups: z.array(z.string().trim().min(1)),
  })
  .transform((a) => a.enabled_groups)
  .refine((g) => g.length === new Set(g).size)
  .nullable()
  .catch(null)
const decimal = z.string().regex(/^(0|[1-9]\d*)(\.\d+)?$/)
const amount = z.object({ price: decimal }).strict()
const pair = z.object({ input: decimal, output: decimal }).strict()
const values = z.union([amount, pair])
type Values = z.infer<typeof values>
const unit = z.enum(['usd_per_request', 'usd_per_million_tokens', 'ratio'])
const stored = z.object({
  kind: z.enum(['fixed', 'ratio']),
  unit,
  values,
  quota_per_unit: decimal.optional(),
})
const price = z.object({
  state: z.enum(['configured', 'missing', 'unknown']),
  source: z.enum(['exact', 'inherited', 'partial', 'mixed', 'none', 'unknown']),
  scope: z.enum(['single', 'shared', 'unknown']),
  pricing_key: z.string().nullish(),
  kind: z.enum(['fixed', 'ratio', 'tiered_expr']).nullish(),
  base_zero: z.boolean().nullish(),
  completion_source: z
    .enum(['explicit', 'inherited', 'locked', 'none'])
    .nullish(),
  unit: unit.nullish(),
  values: values.nullish(),
  quota_per_unit: decimal.nullish(),
  expected: z.string().min(1).optional(),
  reason: z.string().optional(),
  allowed_actions: z.array(
    z.enum(['keep', 'set', 'create_if_missing', 'replace_existing'])
  ),
})
export type Price = z.infer<typeof price>
const preview = z.object({
  operation: z.literal('model_setup_preview_v1'),
  model_name: z.string(),
  model_id: id.optional(),
  metadata_state: z.enum(['absent', 'present', 'ambiguous']),
  association: groups,
  pricing: price,
})
export type Preview = z.infer<typeof preview>
const configuration = z.object({
  operation: z.literal('model_configuration_v1'),
  revision: z.string().min(1),
  model,
  association: groups,
})
export type Configuration = z.infer<typeof configuration>
const saved = z.object({
  operation: z.enum([
    'model_setup_v1',
    'model_base_pricing_v1',
    'model_configuration_update_v1',
  ]),
  committed: z.literal(true),
  action: z.string(),
  model,
  apply_state: z.enum(['published', 'pending']),
  association: groups,
  accepted_values: values.optional(),
  pricing: stored.optional(),
})
export type Receipt = z.infer<typeof saved>
const envelope = z.object({ success: z.literal(true), data: z.unknown() })
export function readConfiguration(raw: unknown, modelId: number, name: string) {
  const c = configuration.parse(envelope.parse(raw).data)
  if (c.model.id !== modelId || c.model.model_name !== name)
    throw new Error('model_changed')
  return c
}
export function readPreview(raw: unknown, name: string, modelId?: number) {
  const p = preview.parse(envelope.parse(raw).data)
  if (
    p.model_name !== name ||
    (p.metadata_state === 'present') !== (p.model_id !== undefined) ||
    (modelId !== undefined && p.model_id !== modelId)
  )
    throw new Error('model_changed')
  return p
}

export function validName(name: string) {
  return (
    !!name &&
    [...name].length <= 128 &&
    name.trim() === name &&
    !/[\p{Cc}\p{Cs}]/u.test(name)
  )
}

// Keep decimal intent as a string all the way to the server. Never use display rounding here.
export function canonical(text: string) {
  if (!/^(?:\d+\.?\d*|\.\d+)$/.test(text) || text.length > 64) return null
  const [whole, fraction = ''] = text.split('.')
  const part = fraction.replace(/0+$/, '')
  const result = (whole.replace(/^0+/, '') || '0') + (part ? '.' + part : '')
  return result.length <= 64 ? result : null
}
export type Draft = {
  mode: 'fixed' | 'ratio' | 'keep'
  input: string
  output: string
  price: string
  zero: boolean
}
export function initialDraft(p?: Price): Draft {
  const v = p?.values
  return {
    mode: p?.kind === 'fixed' ? 'fixed' : 'ratio',
    input: v && 'input' in v ? v.input : '',
    output: v && 'input' in v ? v.output : '',
    price: v && 'price' in v ? v.price : '',
    zero: false,
  }
}
export function priceAction(snapshot: Preview, nameRule: number) {
  const { pricing: p, metadata_state: state, model_name: name } = snapshot
  if (
    nameRule !== 0 ||
    state === 'ambiguous' ||
    p.reason ||
    p.scope !== 'single' ||
    !p.quota_per_unit ||
    !canonical(p.quota_per_unit) ||
    canonical(p.quota_per_unit) === '0' ||
    (p.pricing_key && p.pricing_key !== name)
  )
    return null
  const existing = state === 'present'
  if (existing && !p.expected) return null
  if (p.state === 'missing' && p.source === 'none' && !p.kind && !p.values) {
    const action = existing ? 'create_if_missing' : 'set'
    return p.allowed_actions.includes(action) ? action : null
  }
  if (
    !existing ||
    p.source !== 'exact' ||
    p.state !== 'configured' ||
    !p.allowed_actions.includes('replace_existing')
  )
    return null
  if (
    p.kind === 'fixed' &&
    p.unit === 'usd_per_request' &&
    p.values &&
    'price' in p.values &&
    canonical(p.values.price) !== null &&
    p.base_zero === (canonical(p.values.price) === '0')
  )
    return 'replace_existing'
  if (
    p.kind === 'ratio' &&
    p.completion_source === 'explicit' &&
    p.unit ===
      (p.quota_per_unit === '500000' ? 'usd_per_million_tokens' : 'ratio') &&
    p.values &&
    'input' in p.values &&
    p.base_zero === false &&
    [p.values.input, p.values.output].every(
      (x) => canonical(x) && canonical(x) !== '0'
    )
  )
    return 'replace_existing'
  return null
}

export type PriceWrite =
  | { action: 'keep' }
  | {
      action: 'set' | 'create_if_missing' | 'replace_existing'
      kind: 'fixed' | 'ratio'
      unit: z.infer<typeof unit>
      values: Values
      expected?: string
      expected_quota_per_unit?: string
      confirm_zero_change?: true
    }
export function needsConfirmation(p: Price, d: Draft) {
  if (d.mode !== 'fixed' || canonical(d.price) === null) return false
  return (
    (canonical(d.price) === '0') !==
    (p.kind === 'fixed' && p.base_zero === true)
  )
}

export function priceWrite(
  s: Preview,
  rule: number,
  d: Draft
): PriceWrite | null {
  const p = s.pricing
  if (d.mode === 'keep')
    return s.metadata_state === 'absent' && p.allowed_actions.includes('keep')
      ? { action: 'keep' }
      : null
  const action = priceAction(s, rule)
  if (!action || (action === 'replace_existing' && p.kind !== d.mode))
    return null
  const expected = action === 'set' ? {} : { expected: p.expected }
  if (d.mode === 'fixed') {
    const value = canonical(d.price)
    const confirm = needsConfirmation(p, d)
    if (
      value === null ||
      (confirm && !d.zero) ||
      (p.values && 'price' in p.values && canonical(p.values.price) === value)
    )
      return null
    return {
      action,
      ...expected,
      kind: 'fixed',
      unit: 'usd_per_request',
      values: { price: value },
      ...(confirm ? { confirm_zero_change: true } : {}),
    }
  }
  const input = canonical(d.input),
    output = canonical(d.output)
  if (
    !input ||
    !output ||
    input === '0' ||
    output === '0' ||
    (p.values &&
      'input' in p.values &&
      canonical(p.values.input) === input &&
      canonical(p.values.output) === output)
  )
    return null
  const amountMode = p.quota_per_unit === '500000'
  return {
    action,
    ...expected,
    kind: 'ratio',
    unit: amountMode ? 'usd_per_million_tokens' : 'ratio',
    values: { input, output },
    ...(amountMode ? { expected_quota_per_unit: '500000' } : {}),
  }
}

export function changes(before: Fields, after: Fields) {
  const keys = Object.keys(blank()) as (keyof Fields)[]
  return Object.fromEntries(
    keys.filter((k) => before[k] !== after[k]).map((k) => [k, after[k]])
  ) as Partial<Fields>
}
export type Intent = {
  name: string
  id?: number
  fields: Partial<Fields>
  pricing?: PriceWrite
  action: PriceWrite['action'] | 'metadata' | 'rename'
}
export function matchesFields(actual: Details, i: Intent) {
  return (
    (i.id === undefined || i.id === actual.id) &&
    i.name === actual.model_name &&
    Object.entries(i.fields).every(([k, v]) => actual[k as keyof Fields] === v)
  )
}

function sameValues(a: Values, b: Values) {
  return 'price' in a
    ? 'price' in b && a.price === b.price
    : 'input' in b && a.input === b.input && a.output === b.output
}
export function readReceipt(raw: unknown, i: Intent) {
  const r = saved.parse(envelope.parse(raw).data)
  const operation =
    i.id === undefined
      ? 'model_setup_v1'
      : i.pricing
        ? 'model_base_pricing_v1'
        : 'model_configuration_update_v1'
  if (
    r.operation !== operation ||
    r.action !== i.action ||
    !matchesFields(r.model, i)
  )
    throw new Error('model_changed')
  const sent = i.pricing,
    actual = r.pricing
  if (sent && sent.action !== 'keep') {
    if (
      !actual ||
      !r.accepted_values ||
      !sameValues(sent.values, r.accepted_values) ||
      actual.kind !== sent.kind ||
      actual.unit !== sent.unit ||
      (sent.expected_quota_per_unit !== undefined &&
        actual.quota_per_unit !== sent.expected_quota_per_unit)
    )
      throw new Error('pricing_changed')
    const v = actual.values
    if (sent.unit === 'usd_per_million_tokens') {
      if (
        !('input' in v && 'input' in sent.values) ||
        sent.values.input !== v.input ||
        !/[1-9]/.test(v.output) ||
        !Number.isFinite(Number(v.output)) ||
        Math.abs(Number(sent.values.output) / Number(v.output) - 1) > 1e-12
      )
        throw new Error('pricing_changed')
    } else if (!sameValues(sent.values, v)) throw new Error('pricing_changed')
  } else if (actual || r.accepted_values)
    throw new Error('invalid_pricing_fields')
  return r
}
export function readLegacyId(raw: unknown, name: string) {
  const r = z
    .object({ id, model_name: z.literal(name) })
    .parse(envelope.parse(raw).data)
  return r.id
}
