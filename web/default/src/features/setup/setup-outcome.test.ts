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
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  attemptSetup,
  setupNoticeText,
  type SetupNotice,
} from './setup-outcome'
import type { SetupResponse } from './types'

function status(installed: boolean): SetupResponse {
  return {
    success: true,
    data: { status: installed, root_init: installed, database_type: 'sqlite' },
  }
}

function unexpected(): never {
  throw Error('unexpected request')
}

test('setup: offline does not queue a write', async () => {
  let sends = 0
  const send = async () => {
    sends++
    return { success: true }
  }
  assert.deepEqual(await attemptSetup(undefined, false, unexpected, send), {
    kind: 'offline',
  })
  await Promise.resolve()
  assert.equal(sends, 0)
})

test('setup: unknown receipt requires a separate read, never replays', async () => {
  let sends = 0
  const send = async () => {
    sends++
    throw Error('response not delivered')
  }
  const unknown = await attemptSetup(undefined, true, unexpected, send)
  assert.equal(unknown.kind, 'unknown')
  const confirmed = await attemptSetup(
    { kind: 'unknown' },
    true,
    async () => status(true),
    send
  )
  assert.deepEqual(confirmed, { kind: 'complete' })
  assert.equal(sends, 1)
})

test('setup: failed and malformed reads keep the pending form read-only', async () => {
  let reads = 0
  let sends = 0
  const send = async () => {
    sends++
    return { success: true }
  }
  const previous: SetupNotice = { kind: 'unknown' }
  for (const read of [
    async () => {
      reads++
      throw Error('not reachable')
    },
    async () => {
      reads++
      return { success: false }
    },
    async () => {
      reads++
      return { success: true }
    },
  ]) {
    assert.equal(
      (await attemptSetup(previous, true, read, send)).kind,
      'unavailable'
    )
    assert.equal(
      (await attemptSetup({ kind: 'unavailable' }, false, read, send)).kind,
      'unavailable'
    )
  }
  assert.equal(reads, 3)
  assert.equal(sends, 0)
})

test('setup: status false is not proof of rollback, retry needs a new confirmation', async () => {
  let sends = 0
  const send = async () => {
    sends++
    return { success: true }
  }
  const read = await attemptSetup(
    { kind: 'unknown' },
    true,
    async () => status(false),
    send
  )
  assert.equal(read.kind, 'incomplete')
  assert.equal(sends, 0)
  const next = await attemptSetup(
    { kind: 'incomplete' },
    true,
    unexpected,
    send
  )
  assert.deepEqual(next, { kind: 'complete' })
  assert.equal(sends, 1)
})

test('setup: explicit rejection preserves diagnostics, language is resolved on display', async () => {
  const reply = await attemptSetup(undefined, true, unexpected, async () => ({
    success: false,
    message: 'Example refusal',
  }))
  assert.deepEqual(reply, { kind: 'rejected', reason: 'Example refusal' })
  if (reply.kind === 'rejected')
    assert.equal(
      setupNoticeText(reply, () => ''),
      'Example refusal'
    )
  const note: SetupNotice = {
    kind: 'rejected',
    reason: '用户名长度不能超过12个字符',
  }
  assert.match(
    setupNoticeText(note, (k) => k),
    /12 UTF-8 bytes/
  )
  assert.equal(
    setupNoticeText(note, () => '表示例'),
    '表示例'
  )
})
