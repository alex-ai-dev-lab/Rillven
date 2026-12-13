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
import { describe, expect, test } from 'bun:test'
import type { GetModelsResponse, Model } from '../types'
import { modelOrder, modelSelectionKey, validModelPage } from './model-list'

const row = {
  id: 41,
  model_name: 'one',
  name_rule: 0,
  status: 0,
  sync_official: 0,
  created_time: 0,
  updated_time: 0,
} satisfies Model
const page = (items: Model[]): GetModelsResponse => ({
  success: true,
  data: { items, total: items.length, page: 1, page_size: 20 },
})
describe('model catalogue', () => {
  test('allows only the four single-column server orders', () => {
    for (const id of [
      'id',
      'model_name',
      'created_time',
      'updated_time',
    ] as const) {
      for (const desc of [true, false])
        expect(modelOrder([{ id, desc }])).toEqual({
          sort_by: id,
          sort_order: desc ? 'desc' : 'asc',
        })
    }
    expect(modelOrder([])).toEqual({})
    expect(modelOrder([{ id: 'status', desc: true }])).toEqual({})
  })
  test('does not make ambiguous list responses selectable', () => {
    expect(validModelPage(page([]))).toBe(true)
    expect(validModelPage(page([row]))).toBe(true)
    expect(validModelPage({ ...page([row]), success: false })).toBe(false)
    expect(validModelPage(page([row, row]))).toBe(false)
    for (const change of [
      { id: 0 },
      { id: -1 },
      { id: '41' },
      { id: Number.MAX_SAFE_INTEGER + 1 },
      { name_rule: 7 },
      { model_name: '' },
      { enable_groups: 'default' },
      { quota_types: '0' },
      { bound_channels: [null] },
    ]) {
      expect(validModelPage(page([{ ...row, ...change } as Model]))).toBe(false)
    }
  })
  test('confirmation follows stable selected IDs and names, not slots or counts', () => {
    const second = { id: 39, model_name: 'two' }
    const key = modelSelectionKey([row, second])
    expect(modelSelectionKey([second, row])).toBe(key)
    expect(modelSelectionKey([{ ...row, id: 42 }, second])).not.toBe(key)
    expect(modelSelectionKey([{ ...row, model_name: 'new' }, second])).not.toBe(
      key
    )
    expect(modelSelectionKey([second])).not.toBe(key)
  })
})
