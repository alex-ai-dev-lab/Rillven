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
import { isAxiosError } from 'axios'
import { api } from '@/lib/api'
import {
  readConfiguration,
  readPreview,
  readReceipt,
  readLegacyId,
  matchesFields,
  type Intent,
  type Receipt,
} from './model-setup'
import { businessErrors } from './model-setup-messages'

export type Result = Pick<Receipt, 'model' | 'association'> & Partial<Receipt>

export type Failure = {
  kind: 'unknown' | 'offline' | 'conflict' | 'refused' | 'denied' | 'invalid'
  label: string
  id?: number
}

const options = { skipErrorHandler: true, skipBusinessError: true }
const readOptions = (signal: AbortSignal) => ({
  ...options,
  disableDuplicate: true,
  signal,
})
export async function fetchModel(
  id: number,
  name: string,
  signal: AbortSignal
) {
  const { data } = await api.get(
    `/api/models/${id}/configuration`,
    readOptions(signal)
  )
  return readConfiguration(data, id, name)
}
export async function fetchPricing(
  name: string,
  id: number | undefined,
  signal: AbortSignal
) {
  const { data } = await api.get('/api/models/setup/preview', {
    ...readOptions(signal),
    params: { model_name: name, model_id: id },
  })
  return readPreview(data, name, id)
}

export function issue(error: unknown, write = false): Failure {
  const response = isAxiosError(error) ? error.response : undefined
  const status = response?.status
  if (status === 401 || status === 403)
    return {
      kind: 'denied',
      label:
        status === 401
          ? 'Session expired!'
          : 'You no longer have permission for this action.',
    }
  const code = response?.data?.code
  const item =
    typeof code === 'string' &&
    Object.prototype.hasOwnProperty.call(businessErrors, code)
      ? businessErrors[code]
      : undefined
  if (item && response?.data?.success === false && item.http === status) {
    return {
      kind:
        code === 'setup_commit_unknown'
          ? 'unknown'
          : status === 409 || status === 404
            ? 'conflict'
            : 'refused',
      label: item.key,
    }
  }
  if (write)
    return {
      kind: 'unknown',
      label:
        status === 429
          ? 'Too many requests. Check the result before trying again.'
          : 'The server did not confirm this save.',
    }
  return {
    kind: 'invalid',
    label:
      status === 404
        ? 'The server does not support this workflow. Nothing was sent.'
        : 'Current record unavailable. Check it again before saving.',
  }
}

// Deliberately not a queued mutation: never resume a save on reconnect.
export async function submitModel(
  i: Intent,
  root: boolean,
  originalName: string,
  revision: string,
  signal: AbortSignal
): Promise<{ receipt: Result } | { failure: Failure }> {
  if (!navigator.onLine)
    return {
      failure: {
        kind: 'offline',
        label: 'Offline. Nothing was sent. Save again after reconnecting.',
      },
    }
  const config = { ...options, signal }
  try {
    if (!root && i.id === undefined) {
      const { data } = await api.post('/api/models/', i.fields, config)
      if (data?.success === false)
        return { failure: { kind: 'refused', label: 'Request failed' } }
      const id = readLegacyId(data, i.name)
      try {
        const c = await fetchModel(id, i.name, signal)
        if (!matchesFields(c.model, i)) throw new Error()
        return { receipt: { model: c.model, association: c.association } }
      } catch (e) {
        const failure = issue(e, true)
        return {
          failure:
            failure.kind === 'denied'
              ? failure
              : {
                  id,
                  kind: 'unknown',
                  label: 'The server did not confirm this save.',
                },
        }
      }
    }
    const res =
      i.id === undefined
        ? await api.post(
            '/api/models/setup',
            { model: i.fields, pricing: i.pricing },
            config
          )
        : i.pricing
          ? await api.put(
              `/api/models/${i.id}/base-pricing`,
              { model_name: i.name, pricing: i.pricing },
              config
            )
          : await api.patch(
              `/api/models/${i.id}/configuration`,
              {
                intent: i.action,
                original_name: originalName,
                revision,
                changes: i.fields,
              },
              config
            )
    return { receipt: readReceipt(res.data, i) }
  } catch (e) {
    return { failure: issue(e, true) }
  }
}
