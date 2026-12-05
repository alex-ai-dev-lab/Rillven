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
import { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { useAuthStore } from '@/stores/auth-store'
import { sendChatCompletion } from '../api'
import { MESSAGE_STATUS, ERROR_MESSAGES } from '../constants'
import {
  buildChatCompletionPayload,
  updateAssistantMessageWithError,
  updateLastAssistantMessage,
  processStreamingContent,
  finalizeMessage,
} from '../lib'
import { sendStreamRequest } from '../lib/stream-request'
import type {
  ChatCompletionRequest,
  Message,
  PlaygroundConfig,
  ParameterEnabled,
} from '../types'

interface UseChatHandlerOptions {
  config: PlaygroundConfig
  parameterEnabled: ParameterEnabled
  userId: number
  isCurrentSession: () => boolean
  onMessageUpdate: (updater: (prev: Message[]) => Message[]) => void
}

/**
 * Hook for handling chat message sending and receiving
 */
export function useChatHandler({
  config,
  parameterEnabled,
  userId,
  isCurrentSession,
  onMessageUpdate,
}: UseChatHandlerOptions) {
  const activeRequest = useRef<AbortController | null>(null)
  const [isGenerating, setIsGenerating] = useState(false)

  const cancelRequest = useCallback(() => {
    const request = activeRequest.current
    activeRequest.current = null
    request?.abort()
  }, [])

  useEffect(() => {
    const unsubscribe = useAuthStore.subscribe(() => {
      if (!isCurrentSession()) cancelRequest()
    })
    return () => {
      unsubscribe()
      cancelRequest()
    }
  }, [cancelRequest, isCurrentSession])

  const isActive = useCallback(
    (request: AbortController) =>
      activeRequest.current === request && isCurrentSession(),
    [isCurrentSession]
  )

  const finishRequest = useCallback(
    (request: AbortController) => {
      if (!isActive(request)) return false
      activeRequest.current = null
      setIsGenerating(false)
      return true
    },
    [isActive]
  )

  // Handle stream update
  const handleStreamUpdate = useCallback(
    (type: 'reasoning' | 'content', chunk: string) => {
      onMessageUpdate((prev) =>
        updateLastAssistantMessage(prev, (message) => {
          if (message.status === MESSAGE_STATUS.ERROR) return message

          if (type === 'reasoning') {
            // Direct API reasoning_content
            return {
              ...message,
              reasoning: {
                content: (message.reasoning?.content || '') + chunk,
                duration: 0,
              },
              isReasoningStreaming: true,
              status: MESSAGE_STATUS.STREAMING,
            }
          }

          // Content streaming: handle <think> tags
          return {
            ...processStreamingContent(message, chunk),
            status: MESSAGE_STATUS.STREAMING,
          }
        })
      )
    },
    [onMessageUpdate]
  )

  // Handle stream complete
  const handleStreamComplete = useCallback(() => {
    onMessageUpdate((prev) =>
      updateLastAssistantMessage(prev, (message) =>
        message.status === MESSAGE_STATUS.COMPLETE ||
        message.status === MESSAGE_STATUS.ERROR
          ? message
          : { ...finalizeMessage(message), status: MESSAGE_STATUS.COMPLETE }
      )
    )
  }, [onMessageUpdate])

  // Handle stream error
  const handleStreamError = useCallback(
    (error: string, errorCode?: string) => {
      toast.error(error)
      onMessageUpdate((prev) =>
        updateAssistantMessageWithError(prev, error, errorCode)
      )
    },
    [onMessageUpdate]
  )

  // Send non-streaming chat request
  const sendNonStreamingChat = useCallback(
    async (payload: ChatCompletionRequest, request: AbortController) => {
      try {
        const response = await sendChatCompletion(
          payload,
          userId,
          request.signal
        )
        if (!finishRequest(request)) return

        const choice = response.choices?.[0]
        if (!choice) {
          handleStreamError(ERROR_MESSAGES.PARSE_ERROR)
          return
        }

        onMessageUpdate((prev) =>
          updateLastAssistantMessage(prev, (message) => ({
            ...finalizeMessage(
              {
                ...message,
                versions: [
                  {
                    ...message.versions[0],
                    content: choice.message?.content || '',
                  },
                ],
              },
              choice.message?.reasoning_content
            ),
            status: MESSAGE_STATUS.COMPLETE,
          }))
        )
      } catch (error: unknown) {
        if (!finishRequest(request)) return
        const err = error as {
          response?: {
            data?: { message?: string; error?: { code?: string } }
          }
          message?: string
        }
        handleStreamError(
          err?.response?.data?.message ||
            err?.message ||
            ERROR_MESSAGES.API_REQUEST_ERROR,
          err?.response?.data?.error?.code || undefined
        )
      }
    },
    [finishRequest, onMessageUpdate, handleStreamError, userId]
  )

  // Send chat request (stream or non-stream based on config)
  const sendChat = useCallback(
    (messages: Message[]) => {
      if (!isCurrentSession()) return
      const payload = buildChatCompletionPayload(
        messages,
        config,
        parameterEnabled
      )
      cancelRequest()
      const request = new AbortController()
      activeRequest.current = request
      setIsGenerating(true)

      if (!config.stream) {
        void sendNonStreamingChat(payload, request)
        return
      }

      sendStreamRequest(payload, userId, request.signal, {
        onUpdate: (type, chunk) => {
          if (isActive(request)) handleStreamUpdate(type, chunk)
        },
        onComplete: () => {
          if (finishRequest(request)) handleStreamComplete()
        },
        onError: (message, code) => {
          if (finishRequest(request)) handleStreamError(message, code)
        },
      })
    },
    [
      cancelRequest,
      config,
      finishRequest,
      handleStreamComplete,
      handleStreamError,
      handleStreamUpdate,
      isActive,
      isCurrentSession,
      parameterEnabled,
      sendNonStreamingChat,
      userId,
    ]
  )

  // Stop generation
  const stopGeneration = useCallback(() => {
    if (!isCurrentSession()) return
    cancelRequest()
    setIsGenerating(false)
    onMessageUpdate((prev) =>
      updateLastAssistantMessage(prev, (message) =>
        message.status === MESSAGE_STATUS.LOADING ||
        message.status === MESSAGE_STATUS.STREAMING
          ? { ...finalizeMessage(message), status: MESSAGE_STATUS.COMPLETE }
          : message
      )
    )
  }, [cancelRequest, isCurrentSession, onMessageUpdate])

  return {
    sendChat,
    stopGeneration,
    isGenerating,
  }
}
