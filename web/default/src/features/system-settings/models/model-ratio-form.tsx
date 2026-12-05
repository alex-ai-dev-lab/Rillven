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
  memo,
  useCallback,
  useRef,
  useState,
  useImperativeHandle,
  type Ref,
} from 'react'
import { type UseFormReturn } from 'react-hook-form'
import { Code2, Eye } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageActionsPortal } from '../components/settings-page-context'
import {
  mergePricingDraft,
  readModelPricing,
  type ModelPricingRevision,
} from './model-pricing-draft'
import type {
  ModelPricingEditorHandle,
  ModelRatioData,
} from './model-pricing-sheet'
import { ModelRatioVisualEditor } from './model-ratio-visual-editor'

type ModelFormValues = {
  ModelPrice: string
  ModelRatio: string
  CacheRatio: string
  CreateCacheRatio: string
  CompletionRatio: string
  ImageRatio: string
  AudioRatio: string
  AudioCompletionRatio: string
  ExposeRatioEnabled: boolean
  BillingMode: string
  BillingExpr: string
}

type ModelRatioFormProps = {
  draftRef?: Ref<{ stage(): Promise<boolean> }>
  form: UseFormReturn<ModelFormValues>
  onSave: (values: ModelFormValues) => Promise<void>
  onSaveModel: (
    data: ModelRatioData,
    revision: ModelPricingRevision | undefined
  ) => Promise<void>
  getModelRevision: (name: string) => ModelPricingRevision | undefined
  onReset: () => void
  isSaving: boolean
  isResetting: boolean
}

export const ModelRatioForm = memo(function ModelRatioForm({
  draftRef,
  form,
  onSave,
  onSaveModel,
  getModelRevision,
  onReset,
  isSaving,
  isResetting,
}: ModelRatioFormProps) {
  const { t } = useTranslation()
  const [editMode, setEditMode] = useState<'visual' | 'json'>('visual')
  const editorRef = useRef<ModelPricingEditorHandle>(null)
  const stagedRevisions = useRef(
    new Map<string, ModelPricingRevision | undefined>()
  )
  const openModel = useRef<{ name?: string; revision?: ModelPricingRevision }>(
    {}
  )
  const submitting = useRef(false)
  const [submittingEditor, setSubmittingEditor] = useState(false)
  const isStagedPricing = useCallback(
    (name: string) => stagedRevisions.current.has(name),
    []
  )
  const chooseModel = useCallback(
    (name?: string) => {
      if (!name) {
        openModel.current = {}
        return
      }
      const revision = stagedRevisions.current.has(name)
        ? stagedRevisions.current.get(name)
        : getModelRevision(name)
      openModel.current = { name, revision }
    },
    [getModelRevision]
  )

  const prepareSnapshot = useCallback(async () => {
    const active = await editorRef.current?.snapshot()
    if (active === null) return null
    const snapshot = active?.hasChanges
      ? mergePricingDraft(form.getValues(), active)
      : form.getValues()
    for (const [key, value] of Object.entries(snapshot)) {
      form.setValue(key as keyof ModelFormValues, value, {
        shouldDirty: true,
      })
    }
    if (active?.hasChanges) {
      if (active.originalName && active.originalName !== active.name) {
        stagedRevisions.current.delete(active.originalName)
      }
      openModel.current.name = active.name
      stagedRevisions.current.set(active.name, openModel.current.revision)
    }
    // The parent now owns the renamed draft, including after a failed save.
    // A subsequent snapshot must not mistake that same draft for a collision.
    editorRef.current?.markStaged()
    return (await form.trigger()) ? snapshot : null
  }, [form])

  const stagePricing = useCallback(async () => {
    try {
      return !!(await prepareSnapshot())
    } catch (error) {
      toast.error(
        error instanceof Error
          ? t(error.message)
          : t('Invalid model pricing JSON')
      )
      return false
    }
  }, [prepareSnapshot, t])

  useImperativeHandle(draftRef, () => ({ stage: stagePricing }), [stagePricing])

  const saveAll = useCallback(async () => {
    if (submitting.current || isSaving) return false
    submitting.current = true
    setSubmittingEditor(true)
    try {
      const snapshot = await prepareSnapshot()
      if (!snapshot) return false
      await onSave(snapshot)
      stagedRevisions.current.clear()
      const { name } = openModel.current
      if (name) {
        const values = readModelPricing(snapshot, name)
        openModel.current.revision = Object.keys(values).length
          ? { name, values }
          : undefined
      }
      return true
    } catch (error) {
      toast.error(
        error instanceof Error
          ? t(error.message)
          : t('Failed to save settings'),
        { id: 'system-settings-mutation' }
      )
      return false
    } finally {
      submitting.current = false
      setSubmittingEditor(false)
    }
  }, [isSaving, onSave, prepareSnapshot, t])

  const saveModel = useCallback(
    async (data: ModelRatioData) => {
      if (submitting.current || isSaving) return false
      submitting.current = true
      setSubmittingEditor(true)
      try {
        await onSaveModel(data, openModel.current.revision)
        if (data.originalName) stagedRevisions.current.delete(data.originalName)
        return true
      } catch (error) {
        toast.error(
          error instanceof Error
            ? t(error.message)
            : t('Failed to save settings'),
          { id: 'system-settings-mutation' }
        )
        return false
      } finally {
        submitting.current = false
        setSubmittingEditor(false)
      }
    },
    [isSaving, onSaveModel, t]
  )

  const handleFieldChange = useCallback(
    (field: keyof ModelFormValues, value: string) => {
      form.setValue(field, value, {
        shouldValidate: true,
        shouldDirty: true,
      })
    },
    [form]
  )

  const toggleEditMode = useCallback(async () => {
    try {
      if (await prepareSnapshot())
        setEditMode((prev) => (prev === 'visual' ? 'json' : 'visual'))
    } catch (error) {
      toast.error(
        error instanceof Error
          ? t(error.message)
          : t('Invalid model pricing JSON')
      )
    }
  }, [prepareSnapshot, t])

  return (
    <div className='space-y-6' inert={isSaving || submittingEditor}>
      <div className='flex justify-end'>
        <Button variant='outline' size='sm' onClick={toggleEditMode}>
          {editMode === 'visual' ? (
            <>
              <Code2 className='mr-2 h-4 w-4' />
              {t('Switch to JSON')}
            </>
          ) : (
            <>
              <Eye className='mr-2 h-4 w-4' />
              {t('Switch to Visual')}
            </>
          )}
        </Button>
      </div>

      <Form {...form}>
        <SettingsPageActionsPortal>
          <Button
            type='button'
            variant='destructive'
            size='sm'
            onClick={onReset}
            disabled={isResetting || isSaving || submittingEditor}
          >
            {t('Reset prices')}
          </Button>
          <Button
            type='button'
            size='sm'
            onClick={() => void saveAll()}
            disabled={isSaving || submittingEditor}
          >
            {isSaving ? t('Saving...') : t('Save all model prices')}
          </Button>
        </SettingsPageActionsPortal>
        {editMode === 'visual' ? (
          <div className='space-y-6'>
            <ModelRatioVisualEditor
              editorRef={editorRef}
              onSavePricing={saveModel}
              isStagedPricing={isStagedPricing}
              onChooseModel={chooseModel}
              onStagePricing={stagePricing}
              isSaving={isSaving || submittingEditor}
              modelPrice={form.watch('ModelPrice')}
              modelRatio={form.watch('ModelRatio')}
              cacheRatio={form.watch('CacheRatio')}
              createCacheRatio={form.watch('CreateCacheRatio')}
              completionRatio={form.watch('CompletionRatio')}
              imageRatio={form.watch('ImageRatio')}
              audioRatio={form.watch('AudioRatio')}
              audioCompletionRatio={form.watch('AudioCompletionRatio')}
              billingMode={form.watch('BillingMode')}
              billingExpr={form.watch('BillingExpr')}
              onChange={(field, value) => {
                const fieldMap: Record<string, keyof ModelFormValues> = {
                  'billing_setting.billing_mode': 'BillingMode',
                  'billing_setting.billing_expr': 'BillingExpr',
                }
                const formField =
                  fieldMap[field] || (field as keyof ModelFormValues)
                handleFieldChange(formField, value)
              }}
            />

            <FormField
              control={form.control}
              name='ExposeRatioEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Expose ratio API')}</FormLabel>
                    <FormDescription>
                      {t(
                        'Allow clients to query configured ratios via `/api/ratio`.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
          </div>
        ) : (
          <SettingsForm
            onSubmit={(event) => {
              event.preventDefault()
              void saveAll()
            }}
          >
            <FormField
              control={form.control}
              name='ModelPrice'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Model fixed pricing')}</FormLabel>
                  <FormControl>
                    <Textarea rows={8} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'JSON map of model → USD cost per request. Takes precedence over ratio based billing.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='ModelRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Model ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={8} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'JSON map of model → multiplier applied to quota billing.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='CacheRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Prompt cache ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={8} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t('Optional ratio used when upstream cache hits occur.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='CreateCacheRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Create cache ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={8} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Ratio applied when creating cache entries for supported models.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='CompletionRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Completion ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={8} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Applies to custom completion endpoints. JSON map of model → ratio.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='ImageRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Image ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={6} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Configure per-model ratio for image inputs or outputs.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='AudioRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Audio ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={6} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Ratio applied to audio inputs where supported by the upstream model.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='AudioCompletionRatio'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Audio completion ratio')}</FormLabel>
                  <FormControl>
                    <Textarea rows={6} {...field} />
                  </FormControl>
                  <FormDescription>
                    {t(
                      'Ratio applied to audio completions for streaming models.'
                    )}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={form.control}
              name='ExposeRatioEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Expose ratio API')}</FormLabel>
                    <FormDescription>
                      {t(
                        'Allow clients to query configured ratios via `/api/ratio`.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
          </SettingsForm>
        )}
      </Form>
    </div>
  )
})
