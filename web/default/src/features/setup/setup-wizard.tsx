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
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { cn } from '@/lib/utils'
import { useSystemConfig } from '@/hooks/use-system-config'
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Form } from '@/components/ui/form'
import { Skeleton } from '@/components/ui/skeleton'
import { ErrorState } from '@/components/error-state'
import { LanguageSwitcher } from '@/components/language-switcher'
import { LoadingState } from '@/components/loading-state'
import { buildSetupPayload, readWizardStatus, submitSetup } from './api'
import { AdminStep } from './components/admin-step'
import { CompleteStep } from './components/complete-step'
import { DatabaseStep } from './components/database-step'
import { StepNavigation } from './components/step-navigation'
import { UsageModeStep } from './components/usage-mode-step'
import {
  attemptSetup,
  requiresStatusCheck,
  setupNoticeText,
  type SetupNotice,
} from './setup-outcome'
import type { SetupFormValues, SetupStatus } from './types'

const STEPS = [
  {
    titleKey: 'Database check',
    descriptionKey: 'Verify your database connection',
  },
  {
    titleKey: 'Administrator account',
    descriptionKey: 'Create credentials for the root user',
  },
  {
    titleKey: 'Usage mode',
    descriptionKey: 'Choose how the platform will operate',
  },
  {
    titleKey: 'Review & initialize',
    descriptionKey: 'Confirm settings and finish setup',
  },
]

const DEFAULT_FORM_VALUES: SetupFormValues = {
  username: '',
  password: '',
  confirmPassword: '',
  usageMode: 'external',
}

export function SetupWizard() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { systemName, logo, loading: systemConfigLoading } = useSystemConfig()

  const [currentStep, setCurrentStep] = useState(0)
  const [setupStatus, setSetupStatus] = useState<SetupStatus | undefined>()

  const form = useForm<SetupFormValues>({
    defaultValues: DEFAULT_FORM_VALUES,
    // Step navigation validates manually. Keep errors on blur until an edit.
    mode: 'onSubmit',
  })

  const watchedValues = form.watch()

  const {
    data: statusResponse,
    isLoading,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['setup-status'],
    queryFn: readWizardStatus,
    enabled: !setupStatus,
    retry: false,
  })

  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<SetupNotice>()
  const locked = useRef(false)
  const done = useRef(false)
  const active = useRef(true)
  const focusStep = useRef(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const message = useRef<HTMLDivElement>(null)
  const actions = useRef<HTMLDivElement>(null)

  useEffect(() => {
    active.current = true
    return () => {
      active.current = false
    }
  }, [])

  const finish = useCallback(
    (confirmedWrite: boolean) => {
      if (done.current || !active.current) return
      done.current = true
      if (confirmedWrite) {
        toast.success(t('System initialized successfully! Redirecting…'), {
          style: { marginTop: '3.5rem' },
        })
      }
      void queryClient.invalidateQueries({
        queryKey: ['setup-status'],
        refetchType: 'none',
      })
      void navigate({ to: '/', replace: true })
    },
    [navigate, queryClient, t]
  )

  useEffect(() => {
    if (!statusResponse?.success || !statusResponse.data) return
    const status = statusResponse.data
    if (status.status === true) {
      finish(false)
      return
    }
    if (setupStatus || status.status !== false) return
    setSetupStatus(status)
    form.setValue(
      'usageMode',
      status.SelfUseModeEnabled
        ? 'self'
        : status.DemoSiteEnabled
          ? 'demo'
          : 'external'
    )
  }, [statusResponse, finish, setupStatus, form])

  useEffect(() => {
    if (!focusStep.current) return
    focusStep.current = false
    heading.current?.focus({ preventScroll: true })
    heading.current?.scrollIntoView({ block: 'nearest' })
  }, [currentStep])

  useEffect(() => {
    if (!notice || busy) return
    actions.current?.scrollIntoView({ block: 'nearest' })
    message.current?.focus({ preventScroll: true })
    message.current?.scrollIntoView({ block: 'nearest' })
  }, [notice, busy])

  const currentStepComponent = useMemo(() => {
    if (currentStep === 0) {
      return <DatabaseStep status={setupStatus} />
    }
    if (currentStep === 1) {
      return (
        <AdminStep
          form={form}
          rootInitialized={Boolean(setupStatus?.root_init)}
        />
      )
    }
    if (currentStep === 2) {
      return <UsageModeStep form={form} />
    }
    return <CompleteStep status={setupStatus} values={watchedValues} />
  }, [currentStep, setupStatus, form, watchedValues])

  const validateAdminStep = () => {
    if (setupStatus?.root_init) return true

    const username = form.getValues('username')?.trim()
    const password = form.getValues('password')?.trim()
    const confirmPassword = form.getValues('confirmPassword')?.trim()

    if (!username) {
      form.setError(
        'username',
        {
          type: 'manual',
          message: 'Please enter an administrator username',
        },
        { shouldFocus: true }
      )
      return false
    }

    if (!password || password.length < 8) {
      form.setError(
        'password',
        {
          type: 'manual',
          message: 'Password must be at least 8 characters',
        },
        { shouldFocus: true }
      )
      return false
    }

    if (password !== confirmPassword) {
      form.setError(
        'confirmPassword',
        {
          type: 'manual',
          message: 'Passwords do not match',
        },
        { shouldFocus: true }
      )
      return false
    }

    return true
  }

  const validateUsageModeStep = () => {
    const usageMode = form.getValues('usageMode')
    if (!usageMode) {
      form.setError(
        'usageMode',
        {
          type: 'manual',
          message: 'Select a usage mode to continue',
        },
        { shouldFocus: true }
      )
      return false
    }
    return true
  }

  const checkOnly = requiresStatusCheck(notice)
  const handleNextStep = () => {
    if (locked.current || done.current) return
    if (currentStep === 1 && !validateAdminStep()) return
    if (currentStep === 2 && !validateUsageModeStep()) return
    focusStep.current = true
    setCurrentStep((step) => Math.min(step + 1, STEPS.length - 1))
  }

  const handlePreviousStep = () => {
    if (locked.current || done.current || checkOnly) return
    setNotice(undefined)
    focusStep.current = true
    setCurrentStep((step) => Math.max(step - 1, 0))
  }

  const handleSubmit = async () => {
    if (!setupStatus || locked.current || done.current) return
    if (!checkOnly && (!validateAdminStep() || !validateUsageModeStep())) return
    locked.current = true
    setBusy(true)
    const result = await attemptSetup(
      notice,
      navigator.onLine !== false,
      readWizardStatus,
      () =>
        submitSetup(buildSetupPayload(form.getValues(), setupStatus.root_init))
    )
    if (!active.current) return
    if (result.kind === 'complete') {
      finish(!checkOnly)
      return
    }
    locked.current = false
    setBusy(false)
    setNotice(result)
  }

  const statusFailed =
    !setupStatus &&
    !isLoading &&
    (isError ||
      !statusResponse?.success ||
      typeof statusResponse.data?.status !== 'boolean')

  return (
    <div className='bg-muted/40 relative min-h-svh py-4 lg:py-10 [@media(max-height:899px)]:py-3'>
      <div className='absolute top-3 right-3 z-10 sm:top-4 sm:right-4'>
        <LanguageSwitcher />
      </div>
      <div className='container mx-auto flex max-w-5xl flex-col gap-4 px-3 sm:px-6 lg:gap-8 [@media(max-height:899px)]:gap-3'>
        <div className='flex items-center gap-3 pe-14 lg:flex-col lg:pe-0 [@media(max-height:899px)]:flex-row [@media(max-height:899px)]:pe-14'>
          <div className='relative size-9 shrink-0 lg:size-12'>
            {systemConfigLoading ? (
              <Skeleton className='absolute inset-0 rounded-full' />
            ) : (
              <img
                src={logo}
                alt={t('System logo')}
                className='size-full rounded-full object-cover shadow-sm'
              />
            )}
          </div>
          {systemConfigLoading ? (
            <Skeleton className='h-7 w-40' />
          ) : (
            <h1 className='text-lg font-semibold tracking-tight wrap-anywhere lg:text-2xl'>
              {t('Initialize')} {systemName}
            </h1>
          )}
          <p className='text-muted-foreground text-center text-base max-lg:sr-only [@media(max-height:899px)]:sr-only'>
            {t(
              'Follow the guided steps to prepare your workspace before the first login.'
            )}
          </p>
        </div>

        <Card className='shadow-lg'>
          <CardHeader className='space-y-2 max-lg:sr-only [@media(max-height:899px)]:sr-only'>
            <CardTitle className='text-xl font-semibold'>
              {t('System setup wizard')}
            </CardTitle>
            <CardDescription>
              {t('Complete these steps to finish the initial installation.')}
            </CardDescription>
          </CardHeader>

          <CardContent className='space-y-4 px-3 sm:px-5 lg:space-y-6'>
            <ol className='grid gap-3 lg:grid-cols-4 [@media(max-height:899px)]:grid-cols-1'>
              {STEPS.map((step, index) => {
                const isActive = currentStep === index
                const isCompleted = currentStep > index
                return (
                  <li
                    key={step.titleKey}
                    aria-current={isActive ? 'step' : undefined}
                    className={cn(
                      'min-w-0 rounded-xl border p-3',
                      !isActive &&
                        'max-lg:sr-only [@media(max-height:899px)]:sr-only',
                      isActive && 'border-primary ring-primary/20 ring-2',
                      !isActive &&
                        isCompleted &&
                        'border-primary/40 bg-primary/5',
                      !isActive && !isCompleted && 'border-muted bg-card'
                    )}
                  >
                    <div className='flex items-start gap-3'>
                      <span
                        className={cn(
                          'flex min-h-6 min-w-6 shrink-0 items-center justify-center rounded-md border px-1.5 text-xs font-semibold',
                          isActive || isCompleted
                            ? 'border-primary bg-primary text-primary-foreground'
                            : 'border-muted-foreground/40 text-muted-foreground'
                        )}
                      >
                        {index + 1}
                        <span className='lg:sr-only [@media(max-height:899px)]:not-sr-only'>
                          {' '}
                          / {STEPS.length}
                        </span>
                      </span>
                      <div className='space-y-1'>
                        <h2
                          ref={isActive ? heading : undefined}
                          tabIndex={isActive ? -1 : undefined}
                          className='focus:ring-ring scroll-my-3 rounded text-sm font-semibold wrap-anywhere outline-none focus:ring-2 focus:ring-offset-2'
                        >
                          {t(step.titleKey)}
                        </h2>
                        <p className='text-muted-foreground text-xs'>
                          {t(step.descriptionKey)}
                        </p>
                      </div>
                    </div>
                  </li>
                )
              })}
            </ol>

            {!setupStatus && !statusFailed && (
              <LoadingState message={t('Loading setup status…')} />
            )}
            {statusFailed && (
              <ErrorState
                title={t('We could not load the setup status.')}
                onRetry={() => refetch()}
              />
            )}
            {setupStatus && (
              <Form {...form}>
                <form
                  className='space-y-6'
                  onSubmit={(event) => event.preventDefault()}
                >
                  {currentStepComponent}
                </form>
              </Form>
            )}
            {notice && !busy && (
              <div
                role='group'
                ref={message}
                aria-label={setupNoticeText(notice, t)}
                tabIndex={-1}
                className='bg-muted text-foreground focus:ring-ring scroll-my-3 rounded-lg p-3 text-sm wrap-anywhere outline-none focus:ring-2 focus:ring-offset-2'
              >
                {setupNoticeText(notice, t)}
              </div>
            )}
          </CardContent>
          {setupStatus && (
            <CardFooter
              ref={actions}
              className='w-full justify-end border-t p-3 sm:p-5'
            >
              <StepNavigation
                currentStep={currentStep}
                totalSteps={STEPS.length}
                onBack={handlePreviousStep}
                onNext={handleNextStep}
                onSubmit={handleSubmit}
                isSubmitting={busy}
                checkOnly={checkOnly}
                resubmit={notice?.kind === 'incomplete'}
              />
            </CardFooter>
          )}
        </Card>
      </div>
    </div>
  )
}
