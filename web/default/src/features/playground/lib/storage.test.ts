/*
Copyright (C) 2026 Rillven contributors

This file is licensed under the GNU Affero General Public License, version 3
or later. See the LICENSE file for details.
*/
import { expect, test } from 'bun:test'
import { Window } from 'happy-dom'
import { STORAGE_KEYS } from '../constants'
import type { Message } from '../types'
import {
  loadConfig,
  loadMessages,
  loadParameterEnabled,
  saveConfig,
  saveMessages,
  saveParameterEnabled,
} from './storage'

test('Playground restores only the selected account’s data', async () => {
  const browser = new Window({ url: 'https://gateway.example' })
  const previousStorage = Object.getOwnPropertyDescriptor(
    globalThis,
    'localStorage'
  )
  const storage = browser.localStorage
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: storage,
  })
  try {
    const alice = 7
    const bob = 8
    const message: Message = {
      key: 'm1',
      from: 'user',
      versions: [{ id: 'v1', content: 'Alice’s draft' }],
    }
    storage.setItem(STORAGE_KEYS.CONFIG, JSON.stringify({ model: 'legacy' }))
    storage.setItem(
      STORAGE_KEYS.PARAMETER_ENABLED,
      JSON.stringify({ seed: true })
    )
    storage.setItem(STORAGE_KEYS.MESSAGES, JSON.stringify([message]))

    saveConfig(alice, { model: 'alice-model', stream: false })
    saveParameterEnabled(alice, { max_tokens: true, seed: false })
    saveMessages(alice, [message])

    expect(loadConfig(bob)).toEqual({})
    expect(loadParameterEnabled(bob)).toEqual({})
    expect(loadMessages(bob)).toBeNull()
    saveConfig(bob, { model: 'bob-model' })
    saveMessages(bob, [])

    expect(loadConfig(alice)).toEqual({ model: 'alice-model', stream: false })
    expect(loadParameterEnabled(alice)).toEqual({
      max_tokens: true,
      seed: false,
    })
    expect(loadMessages(alice)).toEqual([message])
    expect(loadConfig(bob)).toEqual({ model: 'bob-model' })
    expect(storage.getItem(STORAGE_KEYS.MESSAGES)).toBe(
      JSON.stringify([message])
    )
  } finally {
    if (previousStorage)
      Object.defineProperty(globalThis, 'localStorage', previousStorage)
    else Reflect.deleteProperty(globalThis, 'localStorage')
    await browser.happyDOM.close()
  }
})
