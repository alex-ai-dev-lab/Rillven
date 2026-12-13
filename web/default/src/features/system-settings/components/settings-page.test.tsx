/*
Copyright (C) 2026 RenewAPI contributors

This file is licensed under the GNU Affero General Public License,
version 3 or later. See the repository LICENSE for the full text.
*/
import { act, createRef } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import {
  onlineManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { afterEach, expect, test } from 'bun:test'
import { Window } from 'happy-dom'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { api } from '@/lib/api'
import { SectionPageLayout } from '@/components/layout'
import { SettingsPage } from './settings-page'
import {
  SettingsPageFormActions,
  SettingsPageProvider,
} from './settings-page-context'

let browser: Window
let root: Root
let client: QueryClient
const adapter = api.defaults.adapter
const wasOnline = onlineManager.isOnline()
const globals = new Map<string, PropertyDescriptor | undefined>()

afterEach(async () => {
  await act(async () => root?.unmount())
  client?.clear()
  onlineManager.setOnline(wasOnline)
  api.defaults.adapter = adapter
  await browser?.happyDOM.close()
  for (const [key, descriptor] of globals) {
    if (descriptor) Object.defineProperty(globalThis, key, descriptor)
    else Reflect.deleteProperty(globalThis, key)
  }
  globals.clear()
})

async function setup(
  categoryId: string,
  section: string,
  initial: unknown,
  enabled = true
) {
  browser = new Window({ url: 'http://localhost' })
  browser.SyntaxError = SyntaxError
  for (const [key, value] of Object.entries({
    window: browser,
    scrollTo: browser.scrollTo.bind(browser),
    document: browser.document,
    navigator: browser.navigator,
    HTMLElement: browser.HTMLElement,
    Element: browser.Element,
    Node: browser.Node,
    getComputedStyle: browser.getComputedStyle.bind(browser),
    IS_REACT_ACT_ENVIRONMENT: true,
  })) {
    globals.set(key, Object.getOwnPropertyDescriptor(globalThis, key))
    Object.defineProperty(globalThis, key, {
      configurable: true,
      writable: true,
      value,
    })
  }
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    resources: { en: { translation: {} } },
    interpolation: { escapeValue: false },
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled } },
  })
  const state = { answer: initial, reads: 0, renders: 0 }
  api.defaults.adapter = async (config) => {
    state.reads++
    return {
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: state.answer,
    }
  }
  const host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  const parent = createRootRoute()
  const page = createRoute({
    getParentRoute: () => parent,
    path: 'settings/$section',
    component: () => (
      <SettingsPage
        categoryId={categoryId}
        defaultSection='fallback'
        routePath='/settings/$section'
        defaultSettings={{ label: 'default' }}
        getSectionMeta={() => ({ titleKey: 'Panel' })}
        getSectionContent={(_, settings) => {
          state.renders++
          return (
            <form>
              <SettingsPageFormActions onSave={() => {}} />
              <input defaultValue={settings.label} />
            </form>
          )
        }}
      />
    ),
  })
  const router = createRouter({
    routeTree: parent.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/settings/' + section] }),
  })
  await router.load()
  await act(async () =>
    root.render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </I18nextProvider>
    )
  )
  await settle()
  return { host, state }
}
async function settle() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 5))
  })
}
const rejected = { success: false, message: 'fixture' }
for (const [category, section] of [
  ['site', 'system-info'],
  ['operations', 'behavior'],
]) {
  test(
    category +
      ' rejects failed defaults and allows a confirmed empty array on one retry',
    async () => {
      const { host, state } = await setup(category, section, rejected)
      expect(state.renders).toBe(0)
      expect(host.querySelector('form')).toBeNull()
      const retry = host.querySelector('button')!
      expect(retry.textContent).toContain('Retry')
      state.answer = { success: true, data: [] }
      await act(async () => {
        retry.click()
        retry.click()
      })
      await settle()
      expect(state.reads).toBe(2)
      expect(host.querySelector('input')?.value).toBe('default')
      expect(
        host.querySelectorAll('[data-visual-region=page-heading] button')
      ).toHaveLength(1)
      expect(host.querySelector('form .h-9')).toBeNull()
    }
  )
}
test('a refresh error does not recreate the valid form or lose input focus', async () => {
  const { host, state } = await setup('site', 'system-info', {
    success: true,
    data: [{ key: 'label', value: 'loaded' }],
  })
  const field = host.querySelector('input')!
  expect(field.value).toBe('loaded')
  field.focus()
  field.value = 'local draft'
  field.setSelectionRange(2, 6)
  state.answer = rejected
  await act(async () => {
    await client.refetchQueries({ queryKey: ['system-options'] })
  })
  await settle()
  expect(host.querySelector('[role=status]')?.textContent).toContain(
    'Could not refresh settings.'
  )
  expect(host.querySelector('input')).toBe(field)
  expect(document.activeElement).toBe(field)
  expect([field.value, field.selectionStart, field.selectionEnd]).toEqual([
    'local draft',
    2,
    6,
  ])
})
test('an invalid response cannot seed default values', async () => {
  const { host, state } = await setup('operations', 'behavior', {
    success: true,
    data: [null],
  })
  expect(state.renders).toBe(0)
  expect(host.querySelector('button')?.textContent).toContain('Retry')
})
test('offline reads wait for connectivity without enabling a draft', async () => {
  onlineManager.setOnline(false)
  const { host, state } = await setup('operations', 'behavior', rejected)
  expect(state.reads).toBe(0)
  expect(host.querySelector('button,form')).toBeNull()
  expect(host.querySelector('[role=status]')?.textContent).toContain(
    'Waiting for a network connection.'
  )
})
test('disabled initial query has neither a draft nor a manual fetch', async () => {
  const { host, state } = await setup('site', 'system-info', rejected, false)
  expect(state.reads).toBe(0)
  expect(host.querySelector('button,form')).toBeNull()
  expect(host.querySelector('[role=status]')?.textContent).toContain(
    'not been requested'
  )
})
test('other categories retain their existing rendering and plain layouts stay unmarked', async () => {
  const { host } = await setup('content', 'chat', { success: true, data: [] })
  expect(host.querySelector('[data-settings-workspace] input')).not.toBeNull()
  const save = createRef<HTMLButtonElement>()
  await act(async () =>
    root.render(
      <SectionPageLayout fixedContent data-visual-region='sample'>
        <SectionPageLayout.Content>
          <SettingsPageProvider actionsContainer={null} actionsContainerReady>
            <SettingsPageFormActions
              onSave={() => {}}
              isSaving
              saveButtonRef={save}
            />
          </SettingsPageProvider>
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  )
  expect(host.querySelector('[data-settings-workspace]')).toBeNull()
  expect(host.querySelector('[data-visual-region=sample] button')).toBe(
    save.current
  )
  expect(save.current?.disabled).toBe(true)
})
