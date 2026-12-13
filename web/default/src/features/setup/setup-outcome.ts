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
import type { SetupResponse } from './types'

export type SetupNotice =
  | { kind: 'offline' | 'unknown' | 'unavailable' | 'incomplete' }
  | { kind: 'rejected'; reason?: string }

export type SetupResult = SetupNotice | { kind: 'complete' }

export function requiresStatusCheck(notice?: SetupNotice) {
  return notice?.kind === 'unknown' || notice?.kind === 'unavailable'
}

// One button press means at most one request. A missing receipt is not a
// rejection: the next action must read, never replay the submitted form.
export async function attemptSetup(
  previous: SetupNotice | undefined,
  online: boolean,
  read: () => Promise<SetupResponse>,
  send: () => Promise<SetupResponse>
): Promise<SetupResult> {
  const check = requiresStatusCheck(previous)
  if (!online) return { kind: check ? 'unavailable' : 'offline' }
  try {
    if (check) {
      const reply = await read()
      if (reply?.success !== true || typeof reply.data?.status !== 'boolean') {
        return { kind: 'unavailable' }
      }
      return { kind: reply.data.status ? 'complete' : 'incomplete' }
    }
    const reply = await send()
    if (reply?.success === true) return { kind: 'complete' }
    if (reply?.success === false) {
      return { kind: 'rejected', reason: reply.message }
    }
    return { kind: 'unknown' }
  } catch {
    return { kind: check ? 'unavailable' : 'unknown' }
  }
}

export function setupNoticeText(
  notice: SetupNotice,
  t: (key: string) => string
) {
  switch (notice.kind) {
    case 'offline':
      return t('You’re offline. Nothing was sent. Reconnect and confirm again.')
    case 'unknown':
      return t(
        'No confirmation received. Check setup status before submitting again.'
      )
    case 'unavailable':
      return t('Status unavailable. Check your connection and try again.')
    case 'incomplete':
      return t(
        'Setup isn’t complete yet. The previous request may still finish.'
      )
    case 'rejected':
      // The original handler counts UTF-8 bytes, not displayed characters.
      if (notice.reason === '用户名长度不能超过12个字符') {
        return t(
          'Go back and shorten the administrator username to 12 UTF-8 bytes or less.'
        )
      }
      return notice.reason || t('Initialization failed, please try again.')
  }
}
