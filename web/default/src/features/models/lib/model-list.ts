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
import type { SortingState } from '@tanstack/react-table'
import type { GetModelsParams, GetModelsResponse, Model } from '../types'

export function modelOrder(
  sorting: SortingState
): Pick<GetModelsParams, 'sort_by' | 'sort_order'> {
  const sort = sorting[0]
  switch (sort?.id) {
    case 'id':
    case 'model_name':
    case 'created_time':
    case 'updated_time':
      return { sort_by: sort.id, sort_order: sort.desc ? 'desc' : 'asc' }
    default:
      return {}
  }
}

// Only real, unambiguous rows can become bulk-action targets. Treat a rejected
// or malformed list as a failed read rather than an empty catalogue.
export function validModelPage(response: GetModelsResponse): boolean {
  const page = response?.data
  if (
    response?.success !== true ||
    !page ||
    !Array.isArray(page.items) ||
    !Number.isSafeInteger(page.total) ||
    page.total < page.items.length
  )
    return false
  const seen = new Set<number>()
  for (const row of page.items) {
    if (
      !Number.isSafeInteger(row?.id) ||
      row.id <= 0 ||
      seen.has(row.id) ||
      typeof row.model_name !== 'string' ||
      !row.model_name.trim() ||
      ![0, 1].includes(row.status) ||
      ![0, 1].includes(row.sync_official) ||
      ![0, 1, 2, 3].includes(row.name_rule) ||
      (row.enable_groups != null &&
        (!Array.isArray(row.enable_groups) ||
          row.enable_groups.some((g) => typeof g !== 'string'))) ||
      (row.quota_types != null &&
        (!Array.isArray(row.quota_types) ||
          row.quota_types.some((q) => typeof q !== 'number'))) ||
      (row.bound_channels != null &&
        (!Array.isArray(row.bound_channels) ||
          row.bound_channels.some((c) => typeof c?.name !== 'string'))) ||
      (row.matched_models != null &&
        (!Array.isArray(row.matched_models) ||
          row.matched_models.some((m) => typeof m !== 'string')))
    )
      return false
    seen.add(row.id)
  }
  return true
}

export function modelSelectionKey(rows: Pick<Model, 'id' | 'model_name'>[]) {
  return JSON.stringify(
    [...rows].sort((a, b) => a.id - b.id).map((row) => [row.id, row.model_name])
  )
}
