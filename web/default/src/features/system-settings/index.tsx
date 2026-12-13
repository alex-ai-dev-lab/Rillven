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
import { useLayoutEffect } from 'react'
import { Outlet, useRouter } from '@tanstack/react-router'

const leaf = /\/system-settings\/[^/]+\/[^/]+\/?$/
const workspace = () =>
  document.querySelector<HTMLElement>('[data-settings-workspace]')

export function SystemSettings() {
  const router = useRouter()
  useLayoutEffect(() => {
    // The same Main can survive a leaf change. Do not reset document scroll,
    // in-page tabs, a real hash target, or a visit restored from history.
    const positions = new Map<string, number>()
    let change: { key: string; type: string } | undefined
    const offHistory = router.history.subscribe(({ location, action }) => {
      const key = location.state.__TSR_key
      change = key ? { key, type: action.type } : undefined
      const previous = router.state.resolvedLocation
      const owner = workspace()
      const previousKey = previous?.state.__TSR_key
      if (!previousKey || !owner || !previous || !leaf.test(previous.pathname))
        return
      if (positions.size >= 32) positions.delete(positions.keys().next().value!)
      positions.set(previousKey, owner.scrollTop)
    })
    const offResolved = router.subscribe(
      'onResolved',
      ({ fromLocation: from, toLocation: to }) => {
        const current = change
        change = undefined
        if (
          !current ||
          current.key !== to.state.__TSR_key ||
          !from ||
          to.hash ||
          from.pathname === to.pathname ||
          !leaf.test(from.pathname) ||
          !leaf.test(to.pathname)
        )
          return
        const top = current.type === 'PUSH' ? 0 : positions.get(current.key)
        const owner = workspace()
        if (owner && top !== undefined) owner.scrollTop = top
      }
    )
    return () => {
      offHistory()
      offResolved()
    }
  }, [router])
  return <Outlet />
}
