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
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { useBlocker, useNavigate } from '@tanstack/react-router'
import { Loader2, ArrowUpRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useAuthStore } from '@/stores/auth-store'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetContent,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from '@/components/ui/sheet'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { canEditModelPricing, validateEndpoints } from '../../lib'
import {
  blank,
  changes,
  initialDraft,
  priceAction,
  priceWrite,
  validName,
  type Fields,
  type Intent,
  type Configuration,
  type Draft,
} from '../../lib/model-setup'
import type { Model } from '../../types'
import {
  Availability,
  ModelOptions,
  PriceEditor,
  PriceSummary,
  SavedResult,
  actionStyle,
} from './model-setup-fields'
import {
  accountScope,
  useDetails,
  usePricing,
  useSubmission,
} from './use-model-setup'

type Props = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: Model | null
}
type SessionProps = { id?: number; name: string; close: () => void }

export function ModelMutateDrawer({ open, onOpenChange, currentRow }: Props) {
  if (!open) return null
  return (
    <DrawerSession
      key={JSON.stringify([currentRow?.id, currentRow?.model_name])}
      id={currentRow?.id}
      name={currentRow?.model_name ?? ''}
      close={() => onOpenChange(false)}
    />
  )
}

function DrawerSession({ id, name, close }: SessionProps) {
  const { t } = useTranslation()
  const [start] = useState(accountScope)
  const current = useAuthStore(accountScope)
  const role = useAuthStore((s) => s.auth.user?.role)
  const [attempt, retry] = useState(0)
  const [opener] = useState(() => document.activeElement)
  const noAccess = start !== current || !role || role < 10
  const invalidId = id !== undefined && (!Number.isSafeInteger(id) || id <= 0)
  const detail = useDetails(
    noAccess || invalidId ? undefined : id,
    name,
    attempt
  )
  const loading = id !== undefined && !detail?.data
  const [mustConfirm, setMustConfirm] = useState(false)
  const [pending, setPending] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const askClose = () => {
    if (pending) return
    if (!noAccess && mustConfirm) setConfirm(true)
    else close()
  }
  const heading = useRef<HTMLHeadingElement>(null)
  const focusTitle = useCallback(() => heading.current?.focus(), [])
  const blocker = useBlocker({
    shouldBlockFn: () => !noAccess && (mustConfirm || pending),
    withResolver: true,
    enableBeforeUnload: !noAccess && (mustConfirm || pending),
  })
  const blocked = blocker.status === 'blocked'
  useEffect(() => {
    if (pending && blocked) blocker.reset()
  }, [blocked, blocker, pending])
  const restore = () => {
    if (id) {
      const trigger = document.querySelector<HTMLElement>(
        `[data-model-edit="${id}"]`
      )
      if (trigger) return trigger
    }
    if (
      opener instanceof HTMLElement &&
      opener.isConnected &&
      opener !== document.body &&
      (!id || opener.dataset.modelEdit === String(id))
    )
      return opener
    return Array.from(document.querySelectorAll('main button')).find(
      (x) => x.textContent?.trim() === t('Add Model')
    ) as HTMLElement | undefined
  }
  const back = () => {
    setConfirm(false)
    blocker.reset?.()
  }
  return (
    <Sheet
      open
      onOpenChange={(v) => {
        if (!v) askClose()
      }}
    >
      <SheetContent
        finalFocus={restore}
        className='h-dvh w-full min-w-0 gap-0 overflow-hidden break-words sm:max-w-[536px] [@media(max-height:340px)]:overflow-y-auto'
      >
        <SheetHeader className='shrink-0 border-b px-5 py-4 pe-12'>
          <SheetTitle className='text-xl leading-7 font-semibold'>
            <span tabIndex={-1} ref={heading}>
              {t(id ? 'Edit Model' : 'Add Model')}
            </span>
          </SheetTitle>
          <SheetDescription className='sr-only'>
            {t('Model information')}
          </SheetDescription>
        </SheetHeader>
        {noAccess || invalidId || loading ? (
          <div className='grid min-h-0 gap-3 overflow-auto p-5' role='status'>
            {t(
              noAccess
                ? 'Access changed. Reopen the model to continue.'
                : invalidId
                  ? 'The original record was not found. Refresh the model list.'
                  : (detail?.error?.label ?? 'Checking this model…')
            )}
            {detail?.error && !noAccess && !invalidId && (
              <Button
                className={actionStyle}
                variant='outline'
                onClick={() => retry((x) => x + 1)}
              >
                {t('Retry')}
              </Button>
            )}
            <Button className={actionStyle} variant='outline' onClick={close}>
              {t('Back to model list')}
            </Button>
          </div>
        ) : (
          <Workspace
            name={name}
            id={id}
            root={canEditModelPricing(role)}
            configuration={detail?.data}
            close={askClose}
            guard={setMustConfirm}
            wait={setPending}
            initialFocus={focusTitle}
          />
        )}
        <ConfirmDialog
          open={!pending && !noAccess && (confirm || blocked)}
          onOpenChange={(v) => {
            if (!v) back()
          }}
          title={t('Leave without saving?')}
          desc={t('Your unsaved edits will be lost.')}
          cancelBtnText={t('Continue editing')}
          confirmText={t('Discard changes')}
          destructive
          handleConfirm={() => {
            if (blocked) blocker.proceed()
            else close()
          }}
        />
      </SheetContent>
    </Sheet>
  )
}

type WorkspaceProps = SessionProps & {
  root: boolean
  configuration?: Configuration
  guard: (v: boolean) => void
  wait: (v: boolean) => void
  initialFocus: () => void
}

function Workspace({
  id,
  name,
  configuration,
  root,
  close,
  guard,
  wait,
  initialFocus,
}: WorkspaceProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [base] = useState<Fields>(() =>
    configuration ? { ...blank(), ...configuration.model } : blank(name)
  )
  const [fields, update] = useState(base)
  const [draft, setDraft] = useState<Draft>(() => initialDraft())
  const [editingPrice, editPrice] = useState(false)
  const [attempt, retry] = useState(0)
  const [reconnected, online] = useState(false)
  const [notice, showNotice] = useState('')
  const [reviewing, review] = useState(false)
  useEffect(() => {
    const restored = () => online(true)
    const disconnected = () => online(false)
    window.addEventListener('online', restored)
    window.addEventListener('offline', disconnected)
    return () => {
      window.removeEventListener('online', restored)
      window.removeEventListener('offline', disconnected)
    }
  }, [])
  const statusRef = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const saving = useSubmission(root, name, configuration)
  const { receipt, busy, failure } = saving
  const key = fields.model_name
  const valid = validName(key)
  const rename = !!id && key !== name
  const delta = changes(base, fields)
  const infoDirty = Object.keys(delta).length > 0
  const denied = failure?.kind === 'denied'
  const preview = usePricing(
    root && valid && !denied && !receipt,
    key,
    rename ? undefined : id,
    attempt
  )
  const snapshot = preview?.data
  const price = snapshot?.pricing
  const action = snapshot ? priceAction(snapshot, fields.name_rule) : null
  const hasAmounts = !!(draft.input || draft.output || draft.price)
  const newPrice = !!(!id && root && action)
  const pickPrice = newPrice || editingPrice
  const submittedElsewhere = failure?.kind === 'unknown'
  const conflicts = failure?.kind === 'conflict'
  const dirty =
    !receipt &&
    !denied &&
    (infoDirty || editingPrice || hasAmounts || submittedElsewhere)
  const locked = busy || denied || submittedElsewhere || reviewing
  const canKeep = !!(
    snapshot?.metadata_state === 'absent' &&
    price?.allowed_actions.includes('keep')
  )
  const pricePayload =
    snapshot && pickPrice
      ? priceWrite(snapshot, fields.name_rule, draft)
      : undefined
  const newDuplicate = !id && snapshot?.metadata_state === 'present'
  const fault = preview?.error
  const unavailable = denied || fault?.kind === 'denied'
  const detailsBlocked = infoDirty || editingPrice || !!locked
  const extras =
    id && infoDirty && !rename
      ? root
        ? 'Save or discard your changes before opening bulk pricing.'
        : 'Save or discard your changes before viewing channels.'
      : ''
  const amountLocked = !id && hasAmounts
  const openBulk = () => {
    if (!detailsBlocked && root)
      void navigate({
        to: '/system-settings/billing/$section',
        params: { section: 'model-pricing' },
      })
  }
  const openChannels = () => {
    if (receipt || !detailsBlocked)
      void navigate({
        to: '/channels',
        search: { model: receipt?.model.model_name ?? key, status: ['all'] },
      })
  }

  useLayoutEffect(() => {
    guard(!!dirty)
    wait(busy)
  }, [guard, dirty, busy, wait])
  useEffect(() => {
    if (receipt) {
      panel.current?.scrollTo({ top: 0 })
      initialFocus()
    } else if (failure || notice) {
      statusRef.current?.focus()
    }
  }, [initialFocus, receipt, failure, notice])

  function changed(f: Partial<Fields>) {
    if (locked) return
    showNotice('')
    if (f.model_name !== undefined || f.name_rule !== undefined) {
      if (amountLocked) return
      setDraft(initialDraft())
      retry((n) => n + 1)
    } else if (draft.zero) setDraft((d) => ({ ...d, zero: false }))
    update((old) => ({ ...old, ...f }))
    if (failure && !conflicts) saving.clearFailure()
  }
  function writeIntent(): Intent | null {
    if (
      (!valid && !id) ||
      (rename && !valid) ||
      busy ||
      receipt ||
      unavailable ||
      submittedElsewhere ||
      conflicts ||
      reviewing
    )
      return null
    if (!id) {
      if (!root) return { name: key, fields, action: 'metadata' }
      const pricing = newPrice
        ? pricePayload
        : canKeep && !hasAmounts
          ? { action: 'keep' as const }
          : null
      return pricing
        ? { name: key, fields, pricing, action: pricing.action }
        : null
    }
    if (rename && root && (!snapshot || snapshot.metadata_state !== 'absent'))
      return null
    if (editingPrice) {
      if (!pricePayload || pricePayload.action === 'keep' || infoDirty)
        return null
      return {
        id,
        name: key,
        fields: {},
        pricing: pricePayload,
        action: pricePayload.action,
      }
    }
    if (!infoDirty || (rename && Object.keys(delta).length !== 1)) return null
    return {
      id,
      name: key,
      fields: delta,
      action: rename ? 'rename' : 'metadata',
    }
  }
  const intent = writeIntent()
  const submit = async () => {
    if (!intent) return
    if (
      (!id || delta.endpoints !== undefined) &&
      !validateEndpoints(fields.endpoints)
    ) {
      showNotice('Invalid JSON')
      return
    }
    showNotice('')
    wait(true)
    setDraft((d) => ({ ...d, zero: false }))
    await saving.submit(intent)
    wait(false)
  }
  const editPricing = (enable: boolean) => {
    if (busy || submittedElsewhere || infoDirty) return
    editPrice(enable)
    setDraft(initialDraft(enable ? price : undefined))
    showNotice('')
    saving.clearFailure()
    review(false)
  }
  const retryPreview = () => {
    setDraft((d) => ({ ...d, zero: false }))
    retry((n) => n + 1)
  }
  const conflictAction = async () => {
    if (submittedElsewhere || !root || (id && !editingPrice) || newDuplicate) {
      await saving.verify()
      return
    }
    review(true)
    retryPreview()
  }
  const saveLabel = editingPrice
    ? 'Save base price'
    : rename
      ? 'Rename only'
      : id
        ? 'Save changes'
        : root && newPrice && draft.mode !== 'keep'
          ? 'Save model and pricing'
          : 'Save details only'
  const canResume =
    reviewing &&
    snapshot &&
    action &&
    (action !== 'replace_existing' || draft.mode === price?.kind)
  const canUseLatest = reviewing && snapshot && !action && canKeep
  const finishReview = () => {
    if (canUseLatest) setDraft({ ...initialDraft(), mode: 'keep' })
    review(false)
    saving.clearFailure()
  }
  const simpleStatus =
    notice ||
    saving.check ||
    (failure?.kind === 'offline' && reconnected
      ? 'Back online. Save when you are ready.'
      : failure?.label) ||
    ''
  return (
    <>
      <div
        ref={panel}
        className='min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain px-5 py-5 [overflow-wrap:anywhere] [@media(max-height:340px)]:flex-none [@media(max-height:340px)]:overflow-visible'
      >
        {receipt ? (
          <div className='grid gap-5'>
            <SavedResult result={receipt} />
            {saving.refreshFailed && (
              <div role='alert' className='grid gap-2'>
                {t('Saved, but the list could not be refreshed.')}
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => void saving.refresh()}
                >
                  {t('Refresh list')}
                </Button>
              </div>
            )}
            <Availability
              association={receipt.association}
              disabled={false}
              openChannels={openChannels}
            />
          </div>
        ) : unavailable ? (
          <p role='alert'>
            {t('You no longer have permission for this action.')}
          </p>
        ) : (
          <fieldset disabled={!!locked} className='grid min-w-0 gap-5'>
            <div className='grid gap-1.5'>
              <div className='flex min-h-8 items-center justify-between gap-1 font-medium'>
                <label htmlFor='model-name'>{t('Model Name')}</label>
                {amountLocked && (
                  <button
                    type='button'
                    className='text-muted-foreground hover:text-foreground -my-2.5 min-h-11 text-xs underline underline-offset-4'
                    onClick={() => {
                      setDraft(initialDraft())
                      showNotice('')
                    }}
                  >
                    {t('Reset price inputs')}
                  </button>
                )}
              </div>
              <Input
                id='model-name'
                name='model_name'
                value={key}
                autoComplete='off'
                className='h-11 font-mono'
                readOnly={
                  editingPrice || amountLocked || !!(id && !rename && infoDirty)
                }
                onChange={(e) => changed({ model_name: e.target.value })}
              />
              {key && !valid && (
                <span className='text-destructive-text text-sm font-normal'>
                  {t(
                    'Use 1–128 characters with no control characters or surrounding spaces.'
                  )}
                </span>
              )}
            </div>
            {rename && (
              <p role='status'>
                {t(
                  'Pricing and channels will not move. Matching uses the new name and charges may change.'
                )}
              </p>
            )}
            <section className='grid min-w-0 gap-3 border-t pt-4'>
              {reviewing && snapshot && (
                <div role='status' className='bg-muted rounded-lg p-3'>
                  <p>
                    {t(
                      'Current prices were read again. Check your draft before saving.'
                    )}
                  </p>
                  {action && <PriceSummary price={snapshot.pricing} />}
                </div>
              )}
              {!root ? (
                <p className='text-muted-foreground'>
                  {t('Pricing is managed by a super administrator.')}
                </p>
              ) : (
                <>
                  {!valid ? (
                    <div className='grid gap-1.5'>
                      <h3 className='text-base font-semibold'>
                        {t('Base price')}
                      </h3>
                      <p className='text-muted-foreground'>
                        {t('Enter the model name to check its pricing.')}
                      </p>
                    </div>
                  ) : fault ? (
                    <div role='alert' className='grid gap-2'>
                      {t(fault.label)}
                      <Button
                        type='button'
                        variant='outline'
                        onClick={retryPreview}
                      >
                        {t('Retry')}
                      </Button>
                    </div>
                  ) : !snapshot || !price ? (
                    <p role='status'>{t('Checking pricing…')}</p>
                  ) : snapshot.metadata_state === 'ambiguous' ? (
                    <p role='alert'>
                      {t('More than one model record uses this name.')}
                    </p>
                  ) : newDuplicate ||
                    (rename && snapshot.metadata_state === 'present') ? (
                    <p role='alert'>
                      {t(
                        'A model with this name already exists. Review the existing record.'
                      )}
                    </p>
                  ) : pickPrice && action ? (
                    <PriceEditor
                      price={price}
                      editing={!!id}
                      draft={draft}
                      change={(d) => {
                        setDraft(d)
                        showNotice('')
                        if (!conflicts) saving.clearFailure()
                      }}
                    />
                  ) : (
                    <>
                      <PriceSummary price={price} />
                      {!id && canKeep && (
                        <p className='text-muted-foreground'>
                          {t('Saving details will not change any prices.')}
                        </p>
                      )}
                      {id && action && !rename && (
                        <Button
                          type='button'
                          className={actionStyle}
                          variant='outline'
                          aria-disabled={!!detailsBlocked}
                          aria-describedby={extras ? 'model-lock' : undefined}
                          onClick={() => editPricing(true)}
                        >
                          {t(
                            action === 'replace_existing'
                              ? 'Edit base price'
                              : 'Set base price'
                          )}
                        </Button>
                      )}
                    </>
                  )}
                  {editingPrice && (
                    <Button
                      type='button'
                      variant='ghost'
                      className={actionStyle}
                      onClick={() => editPricing(false)}
                    >
                      {t('End pricing edit')}
                    </Button>
                  )}
                  {!!id && !rename && !editingPrice && (
                    <Button
                      type='button'
                      variant='link'
                      aria-disabled={!!detailsBlocked}
                      aria-describedby={extras ? 'model-lock' : undefined}
                      className={actionStyle + ' justify-self-start px-0'}
                      onClick={openBulk}
                    >
                      {t('Open bulk pricing')}
                      <ArrowUpRight />
                    </Button>
                  )}
                </>
              )}
            </section>
            {!editingPrice && !rename && (
              <ModelOptions
                fields={fields}
                change={changed}
                lockRule={amountLocked}
              />
            )}
            {id && !editingPrice && !rename && (
              <Availability
                association={configuration?.association ?? null}
                disabled={!!detailsBlocked}
                openChannels={openChannels}
              />
            )}
          </fieldset>
        )}
      </div>
      <SheetFooter className='shrink-0 gap-2 border-t px-5 py-3'>
        {!receipt && !!extras && !failure && !notice && (
          <p
            id='model-lock'
            role='status'
            className='text-muted-foreground text-xs'
          >
            {t(extras)}
          </p>
        )}
        {!receipt && (busy || simpleStatus) && (
          <div
            ref={statusRef}
            tabIndex={-1}
            role='status'
            className='text-sm break-words outline-none'
          >
            {t(
              busy
                ? failure
                  ? 'Checking this model…'
                  : 'Save in progress. Do not submit again.'
                : simpleStatus
            )}
          </div>
        )}

        <div className='flex flex-wrap justify-end gap-2'>
          <Button
            type='button'
            variant='outline'
            className={actionStyle}
            disabled={busy}
            onClick={close}
          >
            {t(receipt || unavailable ? 'Back to model list' : 'Cancel')}
          </Button>
          {!receipt &&
            !unavailable &&
            (submittedElsewhere || conflicts ? (
              <Button
                type='button'
                className={actionStyle}
                disabled={busy}
                onClick={() => {
                  if (canResume || canUseLatest) finishReview()
                  else void conflictAction()
                }}
              >
                {t(
                  canUseLatest
                    ? 'Use the latest record'
                    : canResume
                      ? 'Review before saving again'
                      : 'Check current record'
                )}
              </Button>
            ) : (
              <Button
                type='button'
                className={actionStyle}
                disabled={!intent}
                onClick={() => void submit()}
              >
                {busy && <Loader2 className='animate-spin' />}
                {t(saveLabel)}
              </Button>
            ))}
        </div>
      </SheetFooter>
    </>
  )
}
