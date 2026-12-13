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
import { describe, expect, test } from 'bun:test'
import {
  ChannelTestSession,
  matchingModels,
  channelTestFailure,
} from './channel-test-session'

function deferred() {
  let release!: () => void
  const done = new Promise<void>((resolve) => {
    release = resolve
  })
  return { done, release }
}

const names = Array.from({ length: 11 }, (_, i) => 'model-' + i)

describe('channel test sessions', () => {
  for (const oldFirst of [true, false]) {
    test(
      'stopped sessions do not revive after reopening; old finishes first: ' +
        oldFirst,
      async () => {
        const sessions = [new ChannelTestSession(), new ChannelTestSession()]
        const gates = [deferred(), deferred()]
        const started = [0, 0],
          visible = [0, 0]
        const runs = sessions.map((s, n) => {
          expect(s.startBatch()).toBe(true)
          expect(s.startBatch()).toBe(false)
          const task = s
            .run(names, async (model) => {
              expect(s.claim(model, true)).toBe(true)
              started[n]++
              await gates[n].done
              if (s.active) visible[n]++
              s.release(model)
            })
            .finally(() => s.finishBatch())
          s.stop()
          if (n === 0) s.close()
          return task
        })
        for (const i of oldFirst ? [0, 1] : [1, 0]) {
          gates[i].release()
          await runs[i]
        }
        expect(started).toEqual([5, 5])
        expect(visible).toEqual([0, 5])
        expect(sessions[0].startBatch()).toBe(false)
        expect(sessions[1].startBatch()).toBe(true)
      }
    )
  }
  test('a running single test excludes a duplicate and a batch', () => {
    const s = new ChannelTestSession()
    expect(s.claim('m')).toBe(true)
    expect(s.claim('m')).toBe(false)
    expect(s.claim('other')).toBe(true)
    expect(s.startBatch()).toBe(false)
    s.release('other')
    s.release('m')
    expect(s.startBatch()).toBe(true)
    expect(s.claim('m')).toBe(false)
    s.close()
    expect(s.signal.aborted).toBe(true)
  })
  test('stop during the inter-group delay does not send the next group', async () => {
    const s = new ChannelTestSession()
    s.startBatch()
    let n = 0
    const run = s.run(names, async () => {
      n++
    })
    await new Promise((resolve) => setTimeout(resolve, 15))
    s.stop()
    await run
    expect(n).toBe(5)
  })
  test('normal run tests the click-time filtered set, not a page or a selection', async () => {
    const s = new ChannelTestSession()
    const source = names.join(',') + ',, model-3 ,other'
    const all = matchingModels(source, ' MODEL- ')
    expect(all).toEqual(names)
    s.startBatch()
    const sent: string[] = []
    await s.run(all, async (m) => {
      sent.push(m)
    })
    expect(sent).toEqual(names)
    expect(matchingModels(source, 'model-1')).toEqual(['model-1', 'model-10'])
  })
  test('a price error is not evidence of a missing price', () => {
    for (const message of ['missing', 'invalid tier', null]) {
      expect(
        channelTestFailure(
          { message, error_code: 'model_price_error' },
          'fallback',
          'pricing'
        )
      ).toEqual({ message: 'pricing', code: 'model_price_error' })
    }
    for (const body of [undefined, null, 'not json', { message: {} }])
      expect(channelTestFailure(body, 'fallback', 'pricing').message).toBe(
        'fallback'
      )
    expect(
      channelTestFailure({ message: 'offline' }, 'fallback', 'pricing').message
    ).toBe('offline')
  })
})
