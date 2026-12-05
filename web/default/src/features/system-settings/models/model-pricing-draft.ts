/* Copyright (C) 2026 Rillven contributors. SPDX-License-Identifier: AGPL-3.0-or-later */
import { combineBillingExpr } from '@/features/pricing/lib/billing-expr'
import type { ModelRatioData } from './model-pricing-sheet'

export type PricingMaps = {
  ModelPrice: string
  ModelRatio: string
  CacheRatio: string
  CreateCacheRatio: string
  CompletionRatio: string
  ImageRatio: string
  AudioRatio: string
  AudioCompletionRatio: string
  BillingMode: string
  BillingExpr: string
}

export const pricingOptionKeys = {
  ModelPrice: 'ModelPrice',
  ModelRatio: 'ModelRatio',
  CacheRatio: 'CacheRatio',
  CreateCacheRatio: 'CreateCacheRatio',
  CompletionRatio: 'CompletionRatio',
  ImageRatio: 'ImageRatio',
  AudioRatio: 'AudioRatio',
  AudioCompletionRatio: 'AudioCompletionRatio',
  BillingMode: 'billing_setting.billing_mode',
  BillingExpr: 'billing_setting.billing_expr',
} as const satisfies Record<keyof PricingMaps, string>

type PricingField = keyof PricingMaps
type PricingValue = number | string
export type ModelPricingValues = Partial<Record<PricingField, PricingValue>>
export type ModelPricingRevision = { name: string; values: ModelPricingValues }
export type ModelPricingOptions = Record<
  (typeof pricingOptionKeys)[PricingField],
  string
>
export type SaveModelPricingRequest = {
  name: string
  original_name?: string
  values: ModelPricingValues
  expected?: ModelPricingValues
}

const pricingFields = Object.keys(pricingOptionKeys) as PricingField[]

const numericFields = {
  ModelPrice: 'price',
  ModelRatio: 'ratio',
  CacheRatio: 'cacheRatio',
  CreateCacheRatio: 'createCacheRatio',
  CompletionRatio: 'completionRatio',
  ImageRatio: 'imageRatio',
  AudioRatio: 'audioRatio',
  AudioCompletionRatio: 'audioCompletionRatio',
} as const

function parsePricingMap(value: string): Record<string, PricingValue> {
  const parsed: unknown = JSON.parse(value || '{}')
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('Invalid model pricing JSON')
  }
  return Object.assign(
    Object.create(null) as Record<string, PricingValue>,
    parsed
  )
}

// Build one snapshot before any React/form update. Invalid JSON must not turn
// an existing price map into an empty map, and an explicit zero is a price.
export function mergePricingDraft<T extends PricingMaps>(
  base: T,
  data: ModelRatioData,
  targets = [data.name]
): T {
  const next = { ...base }
  const name = data.name.trim()
  if (!name) throw new Error('Model name is required')
  const maps = {} as Record<PricingField, Record<string, PricingValue>>
  for (const field of pricingFields) maps[field] = parsePricingMap(base[field])
  const renamed =
    targets.length === 1 &&
    targets[0] === data.name &&
    data.originalName &&
    data.originalName !== name
  if (renamed && Object.values(maps).some((map) => Object.hasOwn(map, name))) {
    throw new Error('A model with this name already exists')
  }
  for (const rawName of targets) {
    const target = rawName.trim()
    for (const map of Object.values(maps)) {
      delete map[target]
      if (renamed) delete map[data.originalName!]
    }
    for (const [field, source] of Object.entries(numericFields)) {
      if (
        data.billingMode !== 'tiered_expr' &&
        data.price !== undefined &&
        data.price !== '' &&
        field !== 'ModelPrice'
      )
        continue
      const raw = data[source as keyof typeof data]
      if (raw === undefined || raw === '') continue
      const value = Number(raw)
      if (!Number.isFinite(value) || value < 0)
        throw new Error('Prices must be finite non-negative numbers')
      maps[field as keyof PricingMaps][target] = value
    }
    if (data.billingMode === 'tiered_expr') {
      const expression = combineBillingExpr(
        data.billingExpr || '',
        data.requestRuleExpr || ''
      )
      if (!expression) throw new Error('Billing expression is required')
      maps.BillingMode[target] = 'tiered_expr'
      maps.BillingExpr[target] = expression
    }
  }
  for (const field of pricingFields) {
    next[field] = JSON.stringify(maps[field], null, 2)
  }
  return next
}

export function readModelPricing(
  base: PricingMaps,
  model: string
): ModelPricingValues {
  const values: ModelPricingValues = {}
  for (const field of pricingFields) {
    const map = parsePricingMap(base[field])
    if (Object.hasOwn(map, model)) values[field] = map[model]
  }
  return values
}

export function toModelPricingValues(data: ModelRatioData): ModelPricingValues {
  const empty = Object.fromEntries(
    pricingFields.map((field) => [field, '{}'])
  ) as PricingMaps
  return readModelPricing(mergePricingDraft(empty, data), data.name.trim())
}

export function rebasePricingDraft<T extends PricingMaps>(
  previous: T,
  draft: T,
  persisted: ModelPricingOptions,
  savedNames: ReadonlySet<string | undefined>
): { baseline: T; draft: T } {
  const nextBase = { ...previous }
  const nextDraft = { ...draft }
  for (const field of pricingFields) {
    const oldMap = parsePricingMap(previous[field])
    const draftMap = parsePricingMap(draft[field])
    const persistedMap = parsePricingMap(persisted[pricingOptionKeys[field]])
    nextBase[field] = JSON.stringify(persistedMap, null, 2)
    for (const name of new Set([
      ...Object.keys(oldMap),
      ...Object.keys(draftMap),
    ])) {
      if (savedNames.has(name) || draftMap[name] === oldMap[name]) continue
      if (Object.hasOwn(draftMap, name)) persistedMap[name] = draftMap[name]
      else delete persistedMap[name]
    }
    nextDraft[field] = JSON.stringify(persistedMap, null, 2)
  }
  return { baseline: nextBase, draft: nextDraft }
}
