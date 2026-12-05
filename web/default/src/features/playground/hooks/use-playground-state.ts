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
import { useState, useCallback, useEffect, useRef } from 'react'
import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../constants'
import {
  loadConfig,
  saveConfig,
  loadParameterEnabled,
  saveParameterEnabled,
  loadMessages,
  saveMessages,
} from '../lib'
import type {
  Message,
  PlaygroundConfig,
  ParameterEnabled,
  ModelOption,
  GroupOption,
} from '../types'

/**
 * Main state management hook for playground
 */
export function usePlaygroundState(
  userId: number,
  isCurrentSession: () => boolean
) {
  // Load initial state from localStorage
  const [config, setConfig] = useState<PlaygroundConfig>(() => {
    const savedConfig = loadConfig(userId)
    return { ...DEFAULT_CONFIG, ...savedConfig }
  })

  const [parameterEnabled, setParameterEnabled] = useState<ParameterEnabled>(
    () => {
      const saved = loadParameterEnabled(userId)
      return { ...DEFAULT_PARAMETER_ENABLED, ...saved }
    }
  )

  const [messages, setMessages] = useState<Message[]>(() => {
    return loadMessages(userId) || []
  })

  const [models, setModels] = useState<ModelOption[]>([])
  const [groups, setGroups] = useState<GroupOption[]>([])
  const saved = useRef({ config, parameterEnabled, messages })

  useEffect(() => {
    if (isCurrentSession() && config !== saved.current.config) {
      saveConfig(userId, config)
      saved.current.config = config
    }
  }, [config, isCurrentSession, userId])

  useEffect(() => {
    if (
      isCurrentSession() &&
      parameterEnabled !== saved.current.parameterEnabled
    ) {
      saveParameterEnabled(userId, parameterEnabled)
      saved.current.parameterEnabled = parameterEnabled
    }
  }, [parameterEnabled, isCurrentSession, userId])

  useEffect(() => {
    if (isCurrentSession() && messages !== saved.current.messages) {
      saveMessages(userId, messages)
      saved.current.messages = messages
    }
  }, [messages, isCurrentSession, userId])

  // Update config with automatic save
  const updateConfig = useCallback(
    <K extends keyof PlaygroundConfig>(key: K, value: PlaygroundConfig[K]) => {
      setConfig((prev) =>
        prev[key] === value ? prev : { ...prev, [key]: value }
      )
    },
    []
  )

  // Update parameter enabled with automatic save
  const updateParameterEnabled = useCallback(
    (key: keyof ParameterEnabled, value: boolean) => {
      setParameterEnabled((prev) => ({ ...prev, [key]: value }))
    },
    []
  )

  // Update messages with automatic save
  const clearMessages = useCallback(() => {
    setMessages([])
  }, [])

  // Reset config to defaults
  const resetConfig = useCallback(() => {
    setConfig(DEFAULT_CONFIG)
    setParameterEnabled(DEFAULT_PARAMETER_ENABLED)
  }, [])

  return {
    // State
    config,
    parameterEnabled,
    messages,
    models,
    groups,

    // Setters
    setModels,
    setGroups,

    // Actions
    updateConfig,
    updateParameterEnabled,
    updateMessages: setMessages,
    clearMessages,
    resetConfig,
  }
}
