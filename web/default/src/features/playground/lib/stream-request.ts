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
import { SSE } from 'sse.js'
import { getCommonHeaders } from '@/lib/api'
import { API_ENDPOINTS, ERROR_MESSAGES } from '../constants'
import type { ChatCompletionRequest, ChatCompletionChunk } from '../types'

export function sendStreamRequest(
  payload: ChatCompletionRequest,
  userId: number,
  signal: AbortSignal,
  handlers: {
    onUpdate: (type: 'reasoning' | 'content', chunk: string) => void
    onComplete: () => void
    onError: (error: string, errorCode?: string) => void
  }
): void {
  if (signal.aborted) return

  const source = new SSE(API_ENDPOINTS.CHAT_COMPLETIONS, {
    headers: getCommonHeaders(userId),
    method: 'POST',
    payload: JSON.stringify(payload),
    start: false,
  })
  let finished = false
  let receivedFinishReason = false

  const close = () => {
    finished = true
    signal.removeEventListener('abort', close)
    source.close()
  }

  const fail = (message: string, code?: string) => {
    if (finished) return
    close()
    handlers.onError(message, code)
  }

  const complete = () => {
    if (finished) return
    close()
    handlers.onComplete()
  }

  signal.addEventListener('abort', close, { once: true })
  source.addEventListener('message', (event: MessageEvent<string>) => {
    if (finished) return
    if (event.data === '[DONE]') {
      complete()
      return
    }

    try {
      const chunk: ChatCompletionChunk = JSON.parse(event.data)
      const choice = chunk.choices?.[0]
      const delta = choice?.delta
      if (delta?.reasoning_content) {
        handlers.onUpdate('reasoning', delta.reasoning_content)
      }
      if (delta?.content) {
        handlers.onUpdate('content', delta.content)
      }
      if (choice?.finish_reason) receivedFinishReason = true
    } catch {
      fail(ERROR_MESSAGES.PARSE_ERROR)
    }
  })

  source.addEventListener('error', (event: Event & { data?: string }) => {
    if (finished) return
    let message = event.data || ERROR_MESSAGES.API_REQUEST_ERROR
    let code: string | undefined
    if (event.data) {
      try {
        const parsed = JSON.parse(event.data) as {
          error?: { message?: string; code?: string }
        }
        message = parsed?.error?.message || message
        code = parsed?.error?.code
      } catch {
        // Use the plain response when the error body is not JSON.
      }
    }
    fail(message, code)
  })

  source.addEventListener('readystatechange', () => {
    if (source.readyState !== SSE.CLOSED || finished) return
    if (receivedFinishReason) complete()
    else fail(ERROR_MESSAGES.CONNECTION_CLOSED)
  })

  try {
    source.stream()
  } catch {
    fail(ERROR_MESSAGES.STREAM_START_ERROR)
  }
}
