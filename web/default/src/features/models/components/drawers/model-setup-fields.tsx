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
import { useQuery } from '@tanstack/react-query'
import { ArrowUpRight, Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { JsonEditor } from '@/components/json-editor'
import { TagInput } from '@/components/tag-input'
import { getVendors } from '../../api'
import { ENDPOINT_TEMPLATES, getNameRuleOptions } from '../../constants'
import { parseModelTags, vendorsQueryKeys } from '../../lib'
import {
  canonical,
  needsConfirmation,
  type Draft,
  type Fields,
  type Price,
} from '../../lib/model-setup'
import type { Result } from '../../lib/model-setup-api'
import { reasons } from '../../lib/model-setup-messages'

const selectStyle =
  'bg-background border-input h-11 w-full min-w-0 rounded-lg border px-3 text-sm focus-visible:ring-2 focus-visible:ring-ring'
const hint = 'text-muted-foreground text-sm leading-5'
export const actionStyle =
  'h-auto min-h-11! max-w-full whitespace-normal py-2 break-words'

export function ModelOptions({
  fields,
  change,
  lockRule,
}: {
  fields: Fields
  change: (v: Partial<Fields>) => void
  lockRule: boolean
}) {
  const { t } = useTranslation()
  const vendors = useQuery({
    queryKey: vendorsQueryKeys.list(),
    queryFn: () => getVendors({ page_size: 1000 }),
  })
  const list = vendors.data?.success ? (vendors.data.data?.items ?? []) : []
  return (
    <details className='border-t pt-2'>
      <summary className='cursor-pointer py-3 font-semibold'>
        {t('More model options')}
      </summary>
      <div className='mt-1 grid min-w-0 gap-4'>
        <label className='grid gap-1.5'>
          {t('Description')}
          <Textarea
            name='description'
            value={fields.description}
            onChange={(e) => change({ description: e.target.value })}
          />
        </label>
        <div className='grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2'>
          <label className='grid gap-1.5'>
            {t('Vendor')}
            <select
              className={selectStyle}
              name='vendor_id'
              value={fields.vendor_id}
              disabled={!vendors.data?.success}
              onChange={(e) => change({ vendor_id: Number(e.target.value) })}
            >
              <option value='0'>{t('None')}</option>
              {fields.vendor_id > 0 &&
                !list.some((v) => v.id === fields.vendor_id) && (
                  <option value={fields.vendor_id}>#{fields.vendor_id}</option>
                )}
              {list.map((v) => (
                <option key={v.id} value={v.id}>
                  {v.name}
                </option>
              ))}
            </select>
          </label>
          <label className='grid gap-1.5'>
            {t('Icon')}
            <Input
              name='icon'
              className='h-11'
              value={fields.icon}
              onChange={(e) => change({ icon: e.target.value })}
            />
          </label>
        </div>
        {!vendors.isFetching && !vendors.data?.success && (
          <Button
            type='button'
            variant='ghost'
            onClick={() => void vendors.refetch()}
          >
            {t('Retry')}
          </Button>
        )}
        <div className='grid min-w-0 gap-1.5'>
          <span>{t('Tags')}</span>
          <TagInput
            value={parseModelTags(fields.tags)}
            onChange={(v) => change({ tags: v.join(',') })}
          />
        </div>
        <label className='grid gap-1.5'>
          {t('Name Rule')}
          <select
            className={selectStyle}
            name='name_rule'
            value={fields.name_rule}
            disabled={lockRule}
            onChange={(e) => change({ name_rule: Number(e.target.value) })}
          >
            {getNameRuleOptions(t).map((r) => (
              <option key={r.value} value={r.value}>
                {r.label}
              </option>
            ))}
          </select>
        </label>
        <label className='flex min-h-11 items-center justify-between gap-3'>
          {t('Allow catalog listing')}
          <Switch
            checked={fields.status === 1}
            onCheckedChange={(v) => change({ status: v ? 1 : 0 })}
          />
        </label>
        <div>
          <label className='flex min-h-11 items-center justify-between gap-3'>
            {t('Official Sync')}
            <Switch
              checked={fields.sync_official === 1}
              onCheckedChange={(v) => change({ sync_official: v ? 1 : 0 })}
            />
          </label>
          <p className={hint}>
            {t('Official model information sync does not lock prices.')}
          </p>
        </div>
        <details className='min-w-0 border-t'>
          <summary className='cursor-pointer py-3'>
            {t('Endpoint Configuration')}
          </summary>
          <p className={hint}>
            {t(
              'Custom endpoint settings may affect other models in the catalog.'
            )}
          </p>
          <select
            aria-label={t('Load template...')}
            value=''
            className={selectStyle + ' my-3'}
            onChange={(e) => {
              const k = e.target.value
              if (k)
                change({
                  endpoints: JSON.stringify(
                    { [k]: ENDPOINT_TEMPLATES[k] },
                    null,
                    2
                  ),
                })
            }}
          >
            <option value=''>{t('Load template...')}</option>
            {Object.keys(ENDPOINT_TEMPLATES).map((k) => (
              <option key={k} value={k}>
                {k}
              </option>
            ))}
          </select>
          {fields.endpoints.trimStart().startsWith('[') ? (
            <Textarea
              aria-label={t('Endpoints')}
              value={fields.endpoints}
              onChange={(e) => change({ endpoints: e.target.value })}
            />
          ) : (
            <JsonEditor
              value={fields.endpoints}
              onChange={(v) => change({ endpoints: v })}
              keyPlaceholder='endpoint_type'
              valuePlaceholder='{"path":"/v1/…","method":"POST"}'
              valueType='any'
            />
          )}
        </details>
      </div>
    </details>
  )
}

export function PriceEditor({
  price: p,
  draft: d,
  change,
  editing,
}: {
  price: Price
  draft: Draft
  change: (d: Draft) => void
  editing: boolean
}) {
  const { t } = useTranslation()
  const ratio = p.quota_per_unit !== '500000'
  const choices = editing
    ? (['ratio', 'fixed'] as const)
    : (['ratio', 'fixed', 'keep'] as const)
  const titles = {
    ratio: t(ratio ? 'Input multiplier' : 'Priced by token'),
    fixed: t('Priced per call'),
    keep: t('Leave unpriced'),
  }
  const unit =
    d.mode === 'fixed'
      ? t('USD / call')
      : ratio
        ? ''
        : t('USD per million tokens')
  const invalid = (d.mode === 'fixed' ? [d.price] : [d.input, d.output]).some(
    (v) =>
      v &&
      (canonical(v) === null || (d.mode === 'ratio' && canonical(v) === '0'))
  )
  const field = (name: 'price' | 'input' | 'output', label: string) => (
    <label className='grid min-w-0 content-end gap-1.5'>
      {t(label)}
      <Input
        className='h-11 tabular-nums'
        name={name}
        value={d[name]}
        autoComplete='off'
        inputMode='decimal'
        aria-describedby='model-price-unit'
        onChange={(e) => change({ ...d, [name]: e.target.value, zero: false })}
      />
    </label>
  )
  return (
    <fieldset className='grid min-w-0 gap-3'>
      <legend className='mb-2 text-base font-semibold'>
        {t('Base price')}
      </legend>
      {p.state !== 'configured' && (
        <div className='bg-muted flex gap-1 rounded-xl p-1'>
          {choices.map((mode) => (
            <button
              key={mode}
              type='button'
              aria-pressed={d.mode === mode}
              className='focus-visible:ring-ring aria-pressed:bg-background min-h-11 min-w-0 flex-1 rounded-lg px-1.5 py-1 text-sm font-medium break-words focus-visible:ring-2 aria-pressed:shadow-sm'
              onClick={() => change({ ...d, mode, zero: false })}
            >
              {titles[mode]}
            </button>
          ))}
        </div>
      )}
      {d.mode === 'keep' ? (
        <p className={hint}>{t('Not priced yet. This does not mean free.')}</p>
      ) : (
        <>
          <p id='model-price-unit' className={hint}>
            {unit ||
              t('Input multiplier') + ' / ' + t('Relative output multiplier')}
          </p>
          {d.mode === 'fixed' ? (
            field('price', 'Price per request')
          ) : (
            <div className='grid grid-cols-2 gap-3'>
              {field('input', ratio ? 'Input multiplier' : 'Input unit price')}
              {field(
                'output',
                ratio ? 'Relative output multiplier' : 'Output unit price'
              )}
            </div>
          )}
          {invalid && (
            <p role='alert' className='text-destructive-text text-sm'>
              {t(
                d.mode === 'fixed'
                  ? 'Enter a nonnegative decimal without separators.'
                  : 'Enter two positive decimals without separators.'
              )}{' '}
              {t('Use a period as the decimal point.')}
            </p>
          )}
          {needsConfirmation(p, d) && (
            <label className='bg-muted flex cursor-pointer items-start gap-3 rounded-xl p-3'>
              <input
                type='checkbox'
                className='mt-1 size-4 shrink-0'
                checked={d.zero}
                onChange={(e) => change({ ...d, zero: e.target.checked })}
              />
              <span>
                <strong className='block'>
                  {t(
                    p.base_zero
                      ? 'Confirm switching to a nonzero base price'
                      : 'Confirm a zero base price'
                  )}
                </strong>
                {t(
                  p.base_zero
                    ? 'This model will be billed at the new price.'
                    : 'The base price will be zero. Tool charges may still apply.'
                )}
              </span>
            </label>
          )}
          {editing && (
            <p className={hint}>
              {t(
                'Usage linked to this base price will change. Tool pricing settings will not.'
              )}
            </p>
          )}
        </>
      )}
    </fieldset>
  )
}

export function PriceSummary({ price: p }: { price: Price }) {
  const { t } = useTranslation()
  const v = p.values
  const reason =
    p.reason && Object.prototype.hasOwnProperty.call(reasons, p.reason)
      ? reasons[p.reason]
      : null
  return (
    <div className='grid gap-1.5'>
      <h3 className='text-base font-semibold'>{t('Base price')}</h3>
      {p.state === 'missing' ? (
        <p>{t('Not priced yet. This does not mean free.')}</p>
      ) : p.state === 'unknown' ? (
        <p>
          {t(
            'Pricing could not be read. Saving details will leave it unchanged.'
          )}
        </p>
      ) : (
        <>
          {p.base_zero && (
            <p>
              {t(
                'Base price is zero. Tools and other charges may still apply.'
              )}
            </p>
          )}
          {v && 'price' in v && p.unit === 'usd_per_request' && (
            <p>
              {v.price} {t('USD / call')}
            </p>
          )}
          {v &&
            'input' in v &&
            (p.unit === 'ratio' || p.unit === 'usd_per_million_tokens') && (
              <p className='tabular-nums'>
                {t(
                  p.unit === 'ratio' ? 'Input multiplier' : 'Input unit price'
                )}{' '}
                {v.input} ·{' '}
                {t(
                  p.unit === 'ratio'
                    ? 'Relative output multiplier'
                    : 'Output unit price'
                )}{' '}
                {v.output}
                {p.unit !== 'ratio' && ' ' + t('USD per million tokens')}
              </p>
            )}
        </>
      )}
      {reason && <p className={hint}>{t(reason)}</p>}
      {p.scope === 'shared' && (
        <p className={hint}>
          {p.pricing_key && (
            <>
              {t('Matched base price key')}: {p.pricing_key} ·{' '}
            </>
          )}
          {t('Some charges depend on the exact model name.')}
        </p>
      )}
    </div>
  )
}

export function Availability({
  association,
  disabled,
  openChannels,
}: {
  association: string[] | null
  disabled: boolean
  openChannels: () => void
}) {
  const { t } = useTranslation()
  return (
    <section className='grid gap-1 border-t pt-3'>
      <p>
        {t(
          !association
            ? 'Association not verified'
            : association.length
              ? 'Enabled association found'
              : 'No enabled association found'
        )}{' '}
        · {t('Not tested this time')}
      </p>
      <p className={hint}>{t('Review channel mappings separately.')}</p>
      <Button
        type='button'
        className={actionStyle + ' justify-self-start'}
        variant='outline'
        aria-disabled={disabled}
        aria-describedby={disabled ? 'model-lock' : undefined}
        onClick={() => {
          if (!disabled) openChannels()
        }}
      >
        {t('View related channels')}
        <ArrowUpRight />
      </Button>
    </section>
  )
}

export function SavedResult({ result: r }: { result: Result }) {
  const { t } = useTranslation()
  const saved =
    r.action === 'keep'
      ? 'Details saved without changing pricing.'
      : r.action === 'set'
        ? 'Model and pricing saved.'
        : r.action === 'rename'
          ? 'Model name changed.'
          : r.action === 'create_if_missing' || r.action === 'replace_existing'
            ? 'Base price saved.'
            : 'Model details saved.'
  const v = r.pricing?.values
  return (
    <div role='status' className='grid gap-3'>
      <div className='text-foreground flex items-center gap-2 text-lg font-semibold'>
        <Check className='size-5 shrink-0' />
        {t(saved)}
      </div>
      <p className='font-mono'>{r.model.model_name}</p>
      {v && 'price' in v && (
        <p>
          {v.price} {t('USD / call')}
          {v.price === '0' &&
            ' · ' +
              t('Base price is zero. Tools and other charges may still apply.')}
        </p>
      )}
      {v && 'output' in v && (
        <p>
          {v.input} / {v.output}{' '}
          {r.pricing?.unit === 'ratio'
            ? t('Relative output multiplier')
            : t('USD per million tokens')}
        </p>
      )}
      {r.accepted_values &&
        'output' in r.accepted_values &&
        v &&
        'output' in v &&
        r.accepted_values.output !== v.output && (
          <p>
            {t('Approximate output price at the saved ratio: {{amount}}', {
              amount: v.output,
            })}
          </p>
        )}
      {r.apply_state === 'pending' && (
        <p>{t('Saved. The local update is pending.')}</p>
      )}
    </div>
  )
}
