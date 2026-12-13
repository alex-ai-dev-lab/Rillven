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
import { useMemo, useState, type ReactNode } from 'react'
import { useParams } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { SectionPageLayout } from '@/components/layout'
import { useSystemOptions, getOptionValue } from '../hooks/use-system-options'
import type { SystemOption } from '../types'
import { SettingsPageProvider } from './settings-page-context'

type SettingsPageProps<
  TSettings extends Record<string, string | number | boolean | unknown[]>,
  TSectionId extends string,
  TExtraArgs extends unknown[] = [],
> = {
  categoryId?: string
  routePath: string
  defaultSettings: TSettings
  defaultSection: TSectionId
  getSectionContent: (
    sectionId: TSectionId,
    settings: TSettings,
    ...extraArgs: TExtraArgs
  ) => ReactNode
  getSectionMeta: (sectionId: TSectionId) => {
    titleKey: string
  }
  extraArgs?: TExtraArgs
  loadingMessage?: string
  resolveSettings?: (
    settings: TSettings,
    raw: SystemOption[] | undefined
  ) => TSettings
}

type SettingsPageFrameProps = {
  title: ReactNode
  notice?: ReactNode
  children: ReactNode
}

function SettingsPageFrame(props: SettingsPageFrameProps) {
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const [titleStatusContainer, setTitleStatusContainer] =
    useState<HTMLSpanElement | null>(null)

  return (
    <SettingsPageProvider
      actionsContainer={actionsContainer}
      actionsContainerReady={actionsContainer !== null}
      titleStatusContainer={titleStatusContainer}
    >
      <SectionPageLayout settingsWorkspace>
        <SectionPageLayout.Title>
          <span className='inline-flex max-w-full min-w-0 flex-wrap items-center gap-2 align-middle'>
            <span className='min-w-0 wrap-anywhere'>{props.title}</span>
            <span
              ref={setTitleStatusContainer}
              className='inline-flex max-w-full min-w-0 items-center empty:hidden'
            />
          </span>
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div
            ref={setActionsContainer}
            className='flex max-w-full min-w-0 flex-wrap items-center justify-end gap-2'
          />
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex w-full min-w-0 flex-col gap-4'>
            {props.notice}
            {props.children}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
    </SettingsPageProvider>
  )
}

/**
 * Generic settings page component
 * Handles loading state, data fetching, and section rendering
 */
export function SettingsPage<
  TSettings extends Record<string, string | number | boolean | unknown[]>,
  TSectionId extends string,
  TExtraArgs extends unknown[] = [],
>({
  categoryId,
  routePath,
  defaultSettings,
  defaultSection,
  getSectionContent,
  getSectionMeta,
  extraArgs,
  loadingMessage = 'Loading settings...',
  resolveSettings,
}: SettingsPageProps<TSettings, TSectionId, TExtraArgs>) {
  const { t } = useTranslation()
  const query = useSystemOptions()
  const options = query.data?.data
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const params = useParams({ from: routePath as any })
  const activeSection = (params?.section ?? defaultSection) as TSectionId
  const sectionMeta = getSectionMeta(activeSection)

  // These two forms compare writes against their initial server values.
  const guardRead =
    (categoryId === 'site' && activeSection === 'system-info') ||
    (categoryId === 'operations' && activeSection === 'behavior')

  const settings = useMemo(() => {
    if (
      guardRead &&
      (query.isPlaceholderData ||
        query.data?.success !== true ||
        !Array.isArray(options) ||
        !options.every(
          (option) =>
            typeof option?.key === 'string' && typeof option.value === 'string'
        ))
    )
      return null

    const base = getOptionValue(options, defaultSettings) as TSettings
    return resolveSettings ? resolveSettings(base, options) : base
  }, [
    guardRead,
    query.isPlaceholderData,
    query.data?.success,
    options,
    defaultSettings,
    resolveSettings,
  ])

  const loading = !guardRead && query.isLoading
  let message: string | undefined
  let retry = false
  if (loading) {
    message = t(loadingMessage)
  } else if (guardRead) {
    if (!query.isEnabled) {
      if (!settings) message = t('Settings have not been requested yet.')
    } else if (query.fetchStatus === 'paused') {
      message = t('Waiting for a network connection.')
    } else if (query.isFetching) {
      if (!settings) message = t(loadingMessage)
      else if (query.isError) message = t('Refreshing...')
    } else if (!settings || query.isError) {
      message = settings
        ? t('Could not refresh settings.')
        : t('Could not load settings.')
      retry = true
    }
  }

  // Keep the form in the same React slot when a background refresh fails.
  return (
    <SettingsPageFrame
      title={t(sectionMeta.titleKey)}
      notice={
        message && (
          <div
            className={
              settings && !loading
                ? 'flex flex-wrap items-center gap-3 text-sm'
                : 'flex min-h-40 flex-col items-center justify-center gap-3 text-sm'
            }
          >
            <span className='text-muted-foreground' role='status'>
              {message}
            </span>
            {retry && (
              <Button
                type='button'
                variant='outline'
                onClick={() => void query.refetch({ cancelRefetch: false })}
              >
                {t('Retry')}
              </Button>
            )}
          </div>
        )
      }
    >
      {!loading &&
        settings &&
        getSectionContent(
          activeSection,
          settings,
          ...((extraArgs ?? []) as TExtraArgs)
        )}
    </SettingsPageFrame>
  )
}
