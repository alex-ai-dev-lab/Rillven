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
import { useCallback, useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useAuthStore } from '@/stores/auth-store'
import {
  matchesFields,
  type Intent,
  type Preview,
  type Configuration,
} from '../../lib/model-setup'
import {
  fetchModel,
  fetchPricing,
  issue,
  submitModel,
  type Result,
  type Failure,
} from '../../lib/model-setup-api'
import { modelsQueryKeys } from '../../lib/query-keys'

type Read<T> = { data?: T; error?: Failure }
export function useDetails(
  id: number | undefined,
  name: string,
  attempt: number
) {
  const [read, setRead] = useState<Read<Configuration> & { attempt: number }>()
  useEffect(() => {
    if (!id) return
    const ctrl = new AbortController()
    fetchModel(id, name, ctrl.signal)
      .then((data) => {
        if (!ctrl.signal.aborted) setRead({ data, attempt })
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setRead({ error: issue(err), attempt })
      })
    return () => ctrl.abort()
  }, [id, name, attempt])
  return read?.attempt === attempt ? read : undefined
}
export function usePricing(
  enabled: boolean,
  name: string,
  id: number | undefined,
  attempt: number
) {
  const [read, setRead] = useState<Read<Preview> & { key: string }>()
  const key = JSON.stringify([enabled, name, id, attempt])
  useEffect(() => {
    if (!enabled) return
    const ctrl = new AbortController()
    const task = window.setTimeout(
      () => {
        fetchPricing(name, id, ctrl.signal)
          .then((data) => {
            if (!ctrl.signal.aborted) setRead({ data, key })
          })
          .catch((err) => {
            if (!ctrl.signal.aborted) setRead({ error: issue(err), key })
          })
      },
      id ? 0 : 200
    )
    return () => {
      window.clearTimeout(task)
      ctrl.abort()
    }
  }, [id, key, enabled, name])
  return read?.key === key ? read : undefined
}

export function accountScope() {
  const { user, sessionVersion } = useAuthStore.getState().auth
  return JSON.stringify([
    sessionVersion,
    user?.id,
    user?.role,
    user?.status,
    user?.permissions?.admin_permissions,
    window.location.origin,
  ])
}

export function useSubmission(
  root: boolean,
  original: string,
  c?: Configuration
) {
  const client = useQueryClient()
  const [scope] = useState(accountScope)
  const task = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [receipt, setReceipt] = useState<Result>()
  const [failure, setFailure] = useState<Failure>()
  const [check, setCheck] = useState<string>()
  const [refreshFailed, setRefreshFailed] = useState(false)
  const [sent, setSent] = useState<Intent>()
  useEffect(() => () => task.current?.abort(), [])
  const refresh = useCallback(async () => {
    setRefreshFailed(false)
    const queryKey = modelsQueryKeys.lists()
    try {
      await client.invalidateQueries({ queryKey }, { throwOnError: true })
      const active = client.getQueriesData<{ success: boolean }>({
        queryKey,
        type: 'active',
      })
      if (active.some(([, d]) => !d?.success)) setRefreshFailed(true)
    } catch {
      setRefreshFailed(true)
    }
  }, [client])
  const submit = async (intent: Intent) => {
    if (task.current || receipt || scope !== accountScope()) return
    const controller = new AbortController()
    task.current = controller
    setBusy(true)
    setFailure(undefined)
    setSent(intent)
    setCheck(undefined)
    const result = await submitModel(
      intent,
      root,
      original,
      c?.revision ?? '',
      controller.signal
    )
    if (controller.signal.aborted || scope !== accountScope()) return
    task.current = null
    setBusy(false)
    if ('failure' in result) {
      setFailure(result.failure)
      return
    }
    setReceipt(result.receipt)
    const id = result.receipt.model.id
    void client.invalidateQueries({ queryKey: modelsQueryKeys.detail(id) })
    void client.invalidateQueries({ queryKey: modelsQueryKeys.missing() })
    if (intent.pricing && intent.pricing.action !== 'keep') {
      void client.invalidateQueries({ queryKey: ['system-options'] })
      void client.invalidateQueries({ queryKey: ['pricing'] })
    }
    void refresh()
  }

  // Only read after losing the response. Current equality never proves which attempt persisted.
  const verify = async () => {
    if (!sent || task.current || scope !== accountScope()) return
    const ctrl = new AbortController()
    task.current = ctrl
    setBusy(true)
    setCheck(undefined)
    try {
      const named =
        root && sent.pricing
          ? await fetchPricing(sent.name, sent.id, ctrl.signal)
          : undefined
      if (named?.metadata_state === 'absent') {
        setCheck(
          'No matching record found. This does not confirm that the save failed.'
        )
        return
      }
      const id = sent.id ?? failure?.id ?? named?.model_id
      if (!id) throw new Error()
      const current = await fetchModel(id, sent.name, ctrl.signal)
      if (ctrl.signal.aborted || scope !== accountScope()) return
      if (!matchesFields(current.model, sent)) {
        setCheck(
          'Current values differ from your draft. No request was resent.'
        )
        return
      }
      if (sent.pricing && sent.pricing.action !== 'keep') {
        const v = named?.pricing
        if (!v || v.state !== 'configured' || !v.values || v.source !== 'exact')
          throw new Error()
        const draft = sent.pricing
        if (
          v.kind !== draft.kind ||
          v.unit !== draft.unit ||
          JSON.stringify(v.values) !== JSON.stringify(draft.values) ||
          (draft.expected_quota_per_unit !== undefined &&
            draft.expected_quota_per_unit !== v.quota_per_unit)
        ) {
          setCheck(
            'Current values differ from your draft. No request was resent.'
          )
          return
        }
        // Model details and price were separate reads, not one transactional snapshot.
        if (!sent.id) {
          setCheck(
            'Details and prices match in separate reads. This does not confirm the save.'
          )
          return
        }
      }
      setCheck(
        'The current record matches your draft. This does not confirm who saved it.'
      )
    } catch (e) {
      if (ctrl.signal.aborted || scope !== accountScope()) return
      if (issue(e).kind === 'denied') setFailure(issue(e))
      else setCheck('No record could be verified. Your draft is still here.')
    } finally {
      if (!ctrl.signal.aborted) {
        task.current = null
        setBusy(false)
      }
    }
  }
  return {
    submit,
    receipt,
    failure,
    busy,
    check,
    verify,
    refresh,
    refreshFailed,
    clearFailure: () => setFailure(undefined),
  }
}
