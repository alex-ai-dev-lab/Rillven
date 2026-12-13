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
// One dialog lifetime. Stop drains the current group; closing the dialog
// abandons its requests and makes every outstanding callback obsolete.
export class ChannelTestSession {
  private readonly controller = new AbortController()
  private readonly pending = new Set<string>()
  private batch = false
  private stopRequested = false

  get signal() {
    return this.controller.signal
  }
  get active() {
    return !this.signal.aborted
  }
  get stopped() {
    return this.stopRequested
  }

  claim(model: string, inBatch = false) {
    if (!this.active || this.batch !== inBatch || this.pending.has(model))
      return false
    this.pending.add(model)
    return true
  }
  release(model: string) {
    this.pending.delete(model)
  }

  startBatch() {
    if (!this.active || this.batch || this.pending.size) return false
    this.batch = true
    this.stopRequested = false
    return true
  }
  stop() {
    if (this.batch) this.stopRequested = true
  }
  close() {
    this.stop()
    this.controller.abort()
  }
  finishBatch() {
    this.batch = false
  }

  async run(models: string[], test: (model: string) => Promise<unknown>) {
    const concurrency = 5
    for (let start = 0; start < models.length; start += concurrency) {
      if (!this.active || !this.batch || this.stopped) return
      await Promise.allSettled(
        models.slice(start, start + concurrency).map(test)
      )
      if (!this.active || this.stopped || start + concurrency >= models.length)
        return
      await new Promise((resolve) => setTimeout(resolve, 100))
    }
  }
}

export function matchingModels(names: string, searchTerm: string) {
  const keyword = searchTerm.trim().toLowerCase()
  return Array.from(
    new Set(
      names
        .split(',')
        .map((name) => name.trim())
        .filter((name) => name && name.toLowerCase().includes(keyword))
    )
  )
}

export function channelTestFailure(
  response: unknown,
  fallback: string,
  pricing: string
) {
  const data =
    response && typeof response === 'object'
      ? (response as { message?: unknown; error_code?: unknown })
      : undefined
  const code =
    typeof data?.error_code === 'string' ? data.error_code : undefined
  // The same code also covers invalid tier expressions and aliases. Older
  // messages may suggest changing site settings, even to non-root users.
  if (code === 'model_price_error') return { code, message: pricing }
  const message =
    typeof data?.message === 'string' && data.message.trim()
      ? data.message
      : fallback
  return { code, message }
}
