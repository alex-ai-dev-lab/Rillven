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
import React from 'react'
import { useNavigate } from '@tanstack/react-router'
import { ArrowRight, Laptop, Moon, Sun } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useAuthStore } from '@/stores/auth-store'
import { useTheme } from '@/context/theme-provider'
import { useSidebarView } from '@/hooks/use-sidebar-view'
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import {
  destinations,
  matchDestinations,
} from '@/features/system-settings/settings-discovery'

export function CommandMenu({
  open,
  setOpen,
}: {
  open: boolean
  setOpen: React.Dispatch<React.SetStateAction<boolean>>
}) {
  const version = useAuthStore((s) => s.auth.sessionVersion)
  return (
    <CommandDialog
      modal
      open={open}
      onOpenChange={setOpen}
      className='top-[min(33dvh,max(0.5rem,calc(100dvh_-_22rem)))]! max-h-[calc(100dvh-1rem)] sm:max-w-lg'
    >
      {open && <Palette key={version} close={() => setOpen(false)} />}
    </CommandDialog>
  )
}
function Palette({ close }: { close: () => void }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { setTheme } = useTheme()
  const { rootGroups, settingsGroups } = useSidebarView()
  const [query, setQuery] = React.useState('')
  const armed = React.useRef('')
  const themes = [
    { url: 'theme:light', title: t('Light'), icon: Sun, theme: 'light' },
    { url: 'theme:dark', title: t('Dark'), icon: Moon, theme: 'dark' },
    { url: 'theme:system', title: t('System'), icon: Laptop, theme: 'system' },
  ] as const
  const items = destinations([...rootGroups, ...settingsGroups])
  const { matches, auto } = matchDestinations(
    [
      ...items,
      ...themes.map(({ url, title }) => ({ url, title, group: t('Theme') })),
    ],
    query
  )
  const stamp = (key?: string) =>
    JSON.stringify([key, query, matches.map((m) => m.url)])
  const selected = (e: React.KeyboardEvent<HTMLDivElement>) =>
    e.currentTarget.querySelector<HTMLElement>(
      '[cmdk-item][aria-selected="true"]'
    )
  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'Enter') return
    const item = selected(e)
    const id = item?.dataset.target
    const deny = () => {
      e.preventDefault()
      e.stopPropagation()
    }
    if (
      e.repeat ||
      e.nativeEvent.isComposing ||
      e.nativeEvent.keyCode === 229 ||
      !item ||
      !id
    )
      return deny()
    const b = item.getBoundingClientRect()
    const list = item.closest('[cmdk-list]')?.getBoundingClientRect()
    if (
      !list ||
      b.top < Math.max(0, list.top) - 1 ||
      b.bottom > Math.min(innerHeight, list.bottom) + 1 ||
      !item.contains(
        document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2)
      )
    ) {
      item.scrollIntoView({ block: 'nearest' })
      return deny()
    }
    if (!(auto && matches[0]?.url === id) && armed.current !== stamp(id))
      return deny()
  }
  const sections = new Map<string, typeof matches>()
  for (const item of matches)
    sections.set(item.group, [...(sections.get(item.group) ?? []), item])
  return (
    <Command
      label={t('Command Palette')}
      shouldFilter={false}
      onKeyDownCapture={onKeyDown}
      onKeyUpCapture={(e) => {
        if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(e.key))
          armed.current = stamp(selected(e)?.dataset.target)
      }}
    >
      <CommandInput
        placeholder={t('Type a command or search...')}
        value={query}
        onValueChange={(value) => {
          armed.current = ''
          setQuery(value)
        }}
      />
      <CommandList className='h-[clamp(3rem,calc(100dvh-4.5rem),18rem)]'>
        <CommandEmpty>{t('No results found.')}</CommandEmpty>
        {[...sections].map(([heading, links]) => (
          <CommandGroup key={heading} heading={heading}>
            {links.map((item) => {
              const option = themes.find((x) => x.url === item.url)
              const Icon = option?.icon ?? ArrowRight
              return (
                <CommandItem
                  key={item.url}
                  data-target={item.url}
                  value={item.url}
                  className='min-h-10 data-[selected=true]:forced-colors:underline'
                  onSelect={() => {
                    close()
                    if (option) setTheme(option.theme)
                    else void navigate({ to: item.url })
                  }}
                >
                  <Icon className='size-4 shrink-0' />
                  <span className='min-w-0 wrap-anywhere'>{item.title}</span>
                </CommandItem>
              )
            })}
          </CommandGroup>
        ))}
      </CommandList>
    </Command>
  )
}
