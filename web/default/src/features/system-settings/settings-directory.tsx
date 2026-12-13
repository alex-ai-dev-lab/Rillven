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
import { useLayoutEffect, useRef, useState } from 'react'
import { Link, useLocation } from '@tanstack/react-router'
import {
  ArrowRight,
  Boxes,
  Cable,
  ChevronDown,
  Search,
  Users,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useAuthStore } from '@/stores/auth-store'
import { useSidebarView } from '@/hooks/use-sidebar-view'
import { Button } from '@/components/ui/button'
import { Main } from '@/components/layout/components/main'
import './settings-directory.css'
import {
  destinations,
  matchDestinations,
  resourcePaths,
} from './settings-discovery'

type Visit = { query: string; expanded: string[]; focus: string; top: number }
// A bookmark must not store unfinished queries. Restore only the same history
// entry within the current session and only if the target is still rendered.
const visits = new Map<string, Visit>()

export function SettingsDirectory() {
  const session = useAuthStore((s) => s.auth.sessionVersion)
  return <DirectoryVisit key={session} session={session} />
}

function DirectoryVisit({ session }: { session: number }) {
  const { t } = useTranslation()
  const { rootGroups, settingsGroups, settingsState, retrySettings } =
    useSidebarView()
  const entry = useLocation({ select: (l) => l.state.__TSR_key })
  const visitKey = session + ':' + entry
  const [initial] = useState(() => (entry ? visits.get(visitKey) : undefined))
  const [query, setQuery] = useState(initial?.query ?? '')
  const [expanded, setExpanded] = useState(initial?.expanded ?? [])
  const input = useRef<HTMLInputElement>(null)
  const frame = useRef<HTMLDivElement>(null)
  const results = useRef<HTMLDivElement>(null)
  const ready = settingsState === 'ready'
  const searching = !!query.trim()
  const all = destinations(rootGroups)
  const shortcuts = [
    {
      icon: Boxes,
      name: t('Model management'),
      hint: t('Add a model and set its price'),
    },
    {
      icon: Cable,
      name: t('Channel management'),
      hint: t('Connect upstream services'),
    },
    {
      icon: Users,
      name: t('User management'),
      hint: t('Manage accounts and roles'),
    },
  ]
  const allowed = resourcePaths.flatMap((url, index) => {
    const item = all.find((r) => r.url === url)
    return item ? [{ ...item, ...shortcuts[index] }] : []
  })
  const groups = settingsGroups.flatMap((g) => g.items).filter((g) => !!g.items)
  const detail = destinations(settingsGroups).filter(
    (d) => d.url !== '/system-settings'
  )
  const { matches, auto } = matchDestinations([...allowed, ...detail], query)
  const remember = (url: string) => {
    if (!entry) return
    if (visits.size >= 20) visits.delete(visits.keys().next().value!)
    visits.set(visitKey, {
      query,
      expanded,
      focus: url,
      top: frame.current?.scrollTop ?? 0,
    })
  }
  useLayoutEffect(() => {
    if (!ready || !initial || !frame.current) return
    // Never replay a previously consumed link after the next palette navigation.
    visits.delete(visitKey)
    const target = [
      ...frame.current.querySelectorAll<HTMLAnchorElement>('a[data-entry]'),
    ].find((a) => a.dataset.entry === initial.focus)
    frame.current.scrollTop = initial.top
    target?.focus({ preventScroll: true })
    if (target) {
      const box = target.getBoundingClientRect(),
        bounds = frame.current.getBoundingClientRect()
      if (box.top < bounds.top || box.bottom > bounds.bottom)
        target.scrollIntoView({ block: 'nearest' })
    }
  }, [ready, initial, visitKey])
  const reset = () => {
    setQuery('')
    input.current?.focus()
  }
  const descriptions: Record<string, string> = {
    '/system-settings/billing/model-pricing': t(
      'Edit multiple prices, tool fees and rules'
    ),
    '/system-settings/site/notice': t('Configure the site notice'),
    '/system-settings/content/announcements': t(
      'Edit signed-in console announcements'
    ),
  }
  return (
    <Main
      className='settings-directory overflow-y-auto'
      data-visual-region='section-page'
      role='region'
      aria-labelledby='directory-title'
    >
      <div className='directory-body' ref={frame}>
        <header>
          <h1 id='directory-title'>{t('Platform settings')}</h1>
          {ready && settingsGroups.length > 0 && (
            <div className='directory-search'>
              <Search aria-hidden='true' size={17} />
              <input
                ref={input}
                type='search'
                aria-label={t('Search platform settings')}
                placeholder={t('Search pricing, payments, SMTP…')}
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value)
                  if (frame.current) frame.current.scrollTop = 0
                }}
                onKeyDown={(e) => {
                  if (
                    e.nativeEvent.isComposing ||
                    e.nativeEvent.keyCode === 229 ||
                    e.repeat
                  )
                    return
                  if (e.key === 'Escape') {
                    reset()
                    return
                  }
                  if (!searching || !['Enter', 'ArrowDown'].includes(e.key))
                    return
                  e.preventDefault()
                  const first = results.current?.querySelector('a')
                  if (auto && e.key === 'Enter') first?.click()
                  else first?.focus()
                }}
              />
              {query && (
                <button
                  type='button'
                  aria-label={t('Clear search')}
                  onClick={reset}
                >
                  <X size={16} />
                </button>
              )}
            </div>
          )}
        </header>
        {settingsState === 'waiting' ? (
          <p role='status'>{t('Loading...')}</p>
        ) : settingsState === 'error' ? (
          <div role='alert' className='space-y-4'>
            <p>{t('Unable to load settings navigation.')}</p>
            <Button variant='outline' onClick={retrySettings}>
              {t('Retry')}
            </Button>
          </div>
        ) : !settingsGroups.length ? (
          <p>{t('No visible settings.')}</p>
        ) : searching ? (
          <div className='directory-results' ref={results}>
            <span role='status' className='sr-only'>
              {t('Results')}: {matches.length}
            </span>
            {!matches.length && (
              <div className='space-y-3'>
                <p>{t('No results found.')}</p>
                <Button variant='outline' onClick={reset}>
                  {t('Clear search')}
                </Button>
              </div>
            )}
            {matches.map((m) => {
              const short = allowed.find((r) => r.url === m.url)
              return (
                <Link
                  key={m.url}
                  to={m.url}
                  data-entry={m.url}
                  onClick={() => remember(m.url)}
                >
                  <div>
                    <strong>{short?.name ?? m.title}</strong>
                    <small>
                      {short?.hint ?? descriptions[m.url] ?? m.group}
                    </small>
                  </div>
                  <ArrowRight size={17} aria-hidden='true' />
                </Link>
              )
            })}
          </div>
        ) : (
          <>
            {!!allowed.length && (
              <nav
                className='directory-shortcuts'
                aria-label={t('Management shortcuts')}
              >
                {allowed.map(({ url, icon: Icon, name, hint }) => (
                  <Link
                    key={url}
                    to={url}
                    data-entry={url}
                    onClick={() => remember(url)}
                  >
                    <span className='directory-emblem'>
                      <Icon size={18} aria-hidden='true' />
                    </span>
                    <div>
                      <strong>{name}</strong>
                      <small>{hint}</small>
                    </div>
                    <ArrowRight size={15} aria-hidden='true' />
                  </Link>
                ))}
              </nav>
            )}
            <div className='directory-sections'>
              {groups.map(({ id, title, items = [], icon: Icon }) => {
                const key = id ?? title
                const open = expanded.includes(key)
                return (
                  <section key={key}>
                    <div className='directory-heading'>
                      {Icon && <Icon size={17} aria-hidden='true' />}
                      <h2>{title}</h2>
                      {items.length > 2 && (
                        <button
                          type='button'
                          aria-controls={'directory-' + key}
                          aria-expanded={open}
                          aria-label={
                            (open ? t('Collapse') : t('Show all')) +
                            ': ' +
                            title +
                            ' (' +
                            items.length +
                            ')'
                          }
                          onClick={() =>
                            setExpanded(
                              open
                                ? expanded.filter((s) => s !== key)
                                : [...expanded, key]
                            )
                          }
                        >
                          {open ? t('Collapse') : t('All') + ' ' + items.length}
                          <ChevronDown size={14} aria-hidden='true' />
                        </button>
                      )}
                    </div>
                    <div id={'directory-' + key} className='directory-links'>
                      {items.slice(0, open ? items.length : 2).map((item) => (
                        <Link
                          key={item.url}
                          to={item.url}
                          data-entry={item.url}
                          onClick={() => remember(String(item.url))}
                        >
                          {item.title}
                          <ArrowRight size={15} aria-hidden='true' />
                        </Link>
                      ))}
                    </div>
                  </section>
                )
              })}
            </div>
            {!groups.length && <p>{t('No visible settings.')}</p>}
          </>
        )}
      </div>
    </Main>
  )
}
