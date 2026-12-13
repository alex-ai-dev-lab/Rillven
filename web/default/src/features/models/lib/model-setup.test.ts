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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'
import {
  blank,
  canonical,
  changes,
  initialDraft,
  needsConfirmation,
  priceAction,
  priceWrite,
  readConfiguration,
  readLegacyId,
  readPreview,
  readReceipt,
  validName,
  type Draft,
  type Intent,
  type Preview,
  type Price,
  type PriceWrite,
} from './model-setup.ts'

const name = '中文 X+1/v2'
const model = { ...blank(name), id: 41, status: 0, sync_official: 0 } as const
const absent: Preview = {
  operation: 'model_setup_preview_v1',
  model_name: name,
  metadata_state: 'absent',
  association: [],
  pricing: {
    state: 'missing',
    source: 'none',
    scope: 'single',
    kind: null,
    base_zero: null,
    completion_source: 'none',
    quota_per_unit: '500000',
    allowed_actions: ['keep', 'set'],
  },
}
const missing: Preview = {
  ...absent,
  model_id: 41,
  metadata_state: 'present',
  pricing: {
    ...absent.pricing,
    expected: 'rev-1',
    allowed_actions: ['create_if_missing'],
  },
}
const ratio: Price = {
  ...missing.pricing,
  source: 'exact',
  kind: 'ratio',
  pricing_key: name,
  state: 'configured',
  base_zero: false,
  completion_source: 'explicit',
  unit: 'usd_per_million_tokens',
  values: { input: '3', output: '15' },
  allowed_actions: ['replace_existing'],
}
const present: Preview = { ...missing, pricing: ratio }
const amounts: Draft = { ...initialDraft(), input: '4', output: '15' }
const expected: PriceWrite = {
  action: 'replace_existing',
  kind: 'ratio',
  unit: 'usd_per_million_tokens',
  values: { input: '4', output: '15' },
  expected: 'rev-1',
  expected_quota_per_unit: '500000',
}
const intent: Intent = {
  id: 41,
  name,
  fields: {},
  action: expected.action,
  pricing: expected,
}
const result = {
  operation: 'model_base_pricing_v1',
  committed: true,
  model,
  action: expected.action,
  apply_state: 'published',
  accepted_values: expected.values,
  pricing: {
    kind: expected.kind,
    unit: expected.unit,
    values: expected.values,
    quota_per_unit: '500000',
  },
}
const ok = (data: unknown) => ({ success: true, data })

describe('one-model draft and projection limits', () => {
  test('model names use code points, not UTF-16 length, case folding or auto trimming', () => {
    assert(validName(name))
    assert(validName('😀'.repeat(128)))
    for (const text of [
      '',
      ' x',
      'x\uFEFF',
      'a\nb',
      '\ud800',
      '😀'.repeat(129),
    ])
      assert(!validName(text))
  })
  test('small positive decimals remain positive and 0 is explicit', () => {
    for (const [v, s] of [
      ['.125', '0.125'],
      ['01.200', '1.2'],
      ['0.000004', '0.000004'],
      ['0.00000001', '0.00000001'],
      ['000.000', '0'],
    ])
      assert.equal(canonical(v), s)
    for (const invalid of [
      '',
      '.',
      ',5',
      '1,2',
      ' 0',
      '1e5',
      '-1',
      '+1',
      '1'.repeat(65),
      '0.0.1',
    ])
      assert.equal(canonical(invalid), null)
  })
  test('explicit keep has no money, confirmation or stale unit field', () => {
    assert.deepEqual(
      priceWrite(absent, 0, {
        ...amounts,
        mode: 'keep',
        price: '8',
        zero: true,
      }),
      { action: 'keep' }
    )
    assert.equal(priceWrite(present, 0, { ...amounts, mode: 'keep' }), null)
    assert.equal(priceWrite(absent, 0, initialDraft()), null)
  })
  test('add and amend use distinct actions with the original target digest only on existing models', () => {
    assert.deepEqual(priceWrite(absent, 0, amounts), {
      action: 'set',
      kind: 'ratio',
      unit: 'usd_per_million_tokens',
      expected_quota_per_unit: '500000',
      values: expected.values,
    })
    assert.deepEqual(priceWrite(missing, 0, amounts), {
      ...expected,
      action: 'create_if_missing',
    })
    assert.deepEqual(
      priceWrite(present, 0, {
        ...initialDraft(ratio),
        input: '4',
        price: '99',
      }),
      expected
    )
    assert.equal(priceWrite(present, 0, initialDraft(ratio)), null)
    assert.equal(
      priceWrite(present, 0, { ...amounts, mode: 'fixed', price: '10' }),
      null
    )
  })
  test('only raw dual ratios for a nondefault unit; no guessed conversion', () => {
    assert.deepEqual(
      priceWrite(
        { ...absent, pricing: { ...absent.pricing, quota_per_unit: '250000' } },
        0,
        amounts
      ),
      { action: 'set', kind: 'ratio', unit: 'ratio', values: expected.values }
    )
    for (const x of ['', '0', '0.0', '-1', '0,2']) {
      assert.equal(priceWrite(absent, 0, { ...amounts, output: x }), null)
      assert.equal(priceWrite(absent, 0, { ...amounts, input: x }), null)
    }
  })
  test('never edit shared or derived pricing even if an action was included', () => {
    for (const change of [
      { source: 'partial' },
      { source: 'mixed' },
      { source: 'inherited' },
      { scope: 'shared' },
      { expected: '' },
      { state: 'unknown' },
      { pricing_key: '*' },
      { reason: 'advanced_or_mixed' },
      { completion_source: 'locked' },
      { completion_source: 'inherited' },
      { base_zero: true },
      { quota_per_unit: null },
      { quota_per_unit: '0' },
      { values: { input: '1', output: '0' } },
      { allowed_actions: [] },
    ] as Partial<Price>[])
      assert.equal(
        priceAction({ ...present, pricing: { ...ratio, ...change } }, 0),
        null
      )
    assert.equal(priceAction(absent, 1), null)
  })
  test('a zero transition in either direction requires fresh confirmation', () => {
    const free: Draft = { ...amounts, mode: 'fixed', price: '0.00' }
    assert(needsConfirmation(absent.pricing, free))
    assert.equal(priceWrite(absent, 0, free), null)
    assert.deepEqual(priceWrite(absent, 0, { ...free, zero: true }), {
      action: 'set',
      kind: 'fixed',
      unit: 'usd_per_request',
      values: { price: '0' },
      confirm_zero_change: true,
    })
    const fixed: Preview = {
      ...present,
      pricing: {
        ...ratio,
        kind: 'fixed',
        unit: 'usd_per_request',
        completion_source: 'none',
        base_zero: true,
        values: { price: '0' },
      },
    }
    assert.equal(priceWrite(fixed, 0, { ...free, zero: true }), null)
    assert.equal(priceWrite(fixed, 0, { ...free, price: '2' }), null)
    assert.deepEqual(
      priceWrite(fixed, 0, { ...free, price: '2', zero: true }),
      {
        action: 'replace_existing',
        kind: 'fixed',
        unit: 'usd_per_request',
        values: { price: '2' },
        expected: 'rev-1',
        confirm_zero_change: true,
      }
    )
  })
})

describe('strict reads and receipts', () => {
  test('details must target exactly this ID and include original zero/empty fields', () => {
    const c = { operation: 'model_configuration_v1', model, revision: 'A' }
    assert.deepEqual(readConfiguration(ok(c), 41, name).model, model)
    for (const data of [
      null,
      { ...c, revision: '' },
      { ...c, model: { ...model, id: 42 } },
      { ...c, model: { ...model, endpoints: undefined } },
      { ...c, model: { ...model, status: false } },
    ])
      assert.throws(() => readConfiguration(ok(data), 41, name))
    assert.throws(() =>
      readConfiguration({ success: false, data: c }, 41, name)
    )
    assert.deepEqual(changes(model, { ...model, description: 'edited' }), {
      description: 'edited',
    })
  })
  test('association failure is not a confirmed empty result; stale preview has no authority', () => {
    assert.deepEqual(
      readPreview(
        ok({ ...present, association: { state: 'known', enabled_groups: [] } }),
        name,
        41
      ).association,
      []
    )
    for (const a of [
      null,
      undefined,
      { state: 'known' },
      { state: 'unknown' },
      { state: 'known', enabled_groups: [' '] },
    ])
      assert.equal(
        readPreview(ok({ ...present, association: a }), name, 41).association,
        null
      )
    assert.throws(() => readPreview(ok(present), name, 42))
    assert.throws(() => readPreview(ok(present), name.toLowerCase(), 41))
    assert.throws(() => readPreview({ success: false, data: absent }, name))
  })
  test('reject stale identifiers, mixed units, uncommitted writes and unknown envelopes', () => {
    assert.equal(readReceipt(ok(result), intent).model.id, 41)
    assert.equal(
      readReceipt(ok({ ...result, apply_state: 'pending' }), intent)
        .apply_state,
      'pending'
    )
    for (const patch of [
      { committed: false },
      { action: 'set' },
      { model: { ...model, id: 77 } },
      { model: { ...model, model_name: 'other' } },
      { apply_state: 'complete' },
      { operation: 'old' },
      { accepted_values: { input: '4', output: '11' } },
      { pricing: { ...result.pricing, unit: 'ratio' } },
      { pricing: { ...result.pricing, quota_per_unit: '222' } },
      { pricing: { ...result.pricing, values: { input: '4', output: '10' } } },
    ])
      assert.throws(() => readReceipt(ok({ ...result, ...patch }), intent))
    assert.throws(() => readReceipt({ success: false, data: result }, intent))
  })
  test('a rounded stored output does not alter the single accepted input', () => {
    const values = { input: '3', output: '1' }
    const actual = {
      ...result,
      accepted_values: values,
      pricing: {
        ...result.pricing,
        values: { input: '3', output: '0.9999999999999999' },
      },
    }
    assert.deepEqual(
      readReceipt(ok(actual), { ...intent, pricing: { ...expected, values } })
        .accepted_values,
      values
    )
  })
  test('old administrator route recognizes only a positive id with the requested name', () => {
    assert.equal(readLegacyId(ok(model), name), 41)
    assert.throws(() => readLegacyId(ok({ ...model, id: 0 }), name))
    assert.throws(() => readLegacyId(ok(model), 'other'))
  })
})
