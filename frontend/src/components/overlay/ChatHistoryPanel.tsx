'use client'

/**
 * This file is part of All-Chat.
 * Copyright (C) 2026 caesarakalaeii
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program. If not, see <https://www.gnu.org/licenses/>.
 */

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Search, X } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { ChatRow } from '@/components/overlay/ChatRow'
import { DEFAULT_VIEW_PREFS, type MonitorViewPrefs } from '@/app/overlay/[id]/view/viewPrefs'
import {
  fetchChatHistory,
  type HistoryCursor,
  type HistoryEntry,
  type HistoryFilters,
} from '@/lib/api/chatHistory'
import { DATE_ONLY, formatDateTime, useTranslations } from '@/lib/i18n'
import type { ViewItem } from '@/lib/utils/overlayViewModel'

/** History rows show their date in a separator line, so the row keeps the time only. */
function toViewItem(entry: HistoryEntry): ViewItem {
  return entry.deleted ? { ...entry.message, _moderated: { kind: 'delete' } } : entry.message
}

function dayOf(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : formatDateTime(d, DATE_ONLY)
}

/**
 * J2Stream fork: search the overlay's stored chat (owner only). Newest first,
 * a date line between days, "Load older" pages back through the retention window.
 */
export function ChatHistoryPanel({
  overlayId,
  prefs = DEFAULT_VIEW_PREFS,
  onClose,
}: {
  overlayId: string
  prefs?: MonitorViewPrefs
  onClose: () => void
}) {
  const t = useTranslations()
  const [search, setSearch] = useState('')
  const [fromDate, setFromDate] = useState('')
  const [toDate, setToDate] = useState('')
  const [applied, setApplied] = useState<HistoryFilters>({})
  const [entries, setEntries] = useState<HistoryEntry[]>([])
  const [next, setNext] = useState<HistoryCursor | null>(null)
  // True from the first render: the effect below starts the first page at once.
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  // Drops a slow response that a newer search has already replaced.
  const requestRef = useRef(0)

  // "Load older": appends the page after `cursor` for the applied filters.
  const loadOlder = useCallback(
    async (filters: HistoryFilters, cursor: HistoryCursor) => {
      const request = ++requestRef.current
      try {
        const page = await fetchChatHistory(overlayId, filters, cursor)
        if (request !== requestRef.current) return
        setEntries((prev) => [...prev, ...page.messages])
        setNext(page.next)
        setFailed(false)
      } catch {
        if (request === requestRef.current) setFailed(true)
      } finally {
        if (request === requestRef.current) setLoading(false)
      }
    },
    [overlayId]
  )

  // A new filter set (and the first render) loads the newest page. The state
  // updates run in the promise callbacks, never synchronously in the effect.
  useEffect(() => {
    const request = ++requestRef.current
    fetchChatHistory(overlayId, applied, null)
      .then((page) => {
        if (request !== requestRef.current) return
        setEntries(page.messages)
        setNext(page.next)
        setFailed(false)
      })
      .catch(() => {
        if (request === requestRef.current) setFailed(true)
      })
      .finally(() => {
        if (request === requestRef.current) setLoading(false)
      })
  }, [applied, overlayId])

  const begin = () => {
    setLoading(true)
    setFailed(false)
  }
  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    begin()
    setApplied({ search, fromDate, toDate })
  }
  const clear = () => {
    setSearch('')
    setFromDate('')
    setToDate('')
    begin()
    setApplied({})
  }

  // Each row with the date line to draw above it (only where the day changes).
  const rows = useMemo(
    () =>
      entries.map((entry, i) => {
        const day = dayOf(entry.message.timestamp)
        const prevDay = i > 0 ? dayOf(entries[i - 1].message.timestamp) : ''
        return { entry, day: day !== prevDay ? day : '' }
      }),
    [entries]
  )
  const rowPrefs = useMemo(() => ({ ...prefs, showModeration: false }), [prefs])

  return (
    <section
      aria-label={t('viewerOverlay.history.heading')}
      className="flex h-full min-h-0 flex-col bg-surface"
    >
      <form
        onSubmit={submit}
        className="flex flex-wrap items-end gap-2 border-b border-border px-3 py-2"
      >
        <label className="flex min-w-40 flex-1 flex-col gap-1 text-xs text-text-sub">
          {t('viewerOverlay.history.searchLabel')}
          <Input
            type="search"
            value={search}
            maxLength={200}
            placeholder={t('viewerOverlay.history.searchPlaceholder')}
            onChange={(e) => setSearch(e.target.value)}
          />
        </label>
        <label className="flex flex-col gap-1 text-xs text-text-sub">
          {t('viewerOverlay.history.from')}
          <Input type="date" value={fromDate} onChange={(e) => setFromDate(e.target.value)} />
        </label>
        <label className="flex flex-col gap-1 text-xs text-text-sub">
          {t('viewerOverlay.history.to')}
          <Input type="date" value={toDate} onChange={(e) => setToDate(e.target.value)} />
        </label>
        <Button type="submit" size="sm">
          <Search className="h-3.5 w-3.5" />
          {t('viewerOverlay.history.apply')}
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={clear}>
          {t('viewerOverlay.history.clear')}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onClose} className="ml-auto">
          <X className="h-3.5 w-3.5" />
          {t('viewerOverlay.history.close')}
        </Button>
      </form>
      <p className="border-b border-border px-3 py-1 text-xs text-text-dim">
        {t('viewerOverlay.history.retentionNote')}
      </p>
      <div className="min-h-0 flex-1 overflow-y-auto" aria-busy={loading}>
        {rows.map(({ entry, day }) => (
          <div key={entry.message.id}>
            {day && (
              <div className="sticky top-0 z-10 border-b border-border bg-surface-2 px-3 py-1 text-xs font-medium text-text-sub">
                {day}
              </div>
            )}
            <ChatRow item={toViewItem(entry)} prefs={rowPrefs} />
          </div>
        ))}
        {failed && (
          <p role="alert" className="px-3 py-4 text-sm text-destructive">
            {t('viewerOverlay.history.error')}
          </p>
        )}
        {!loading && !failed && entries.length === 0 && (
          <p className="px-3 py-4 text-sm text-text-sub">{t('viewerOverlay.history.empty')}</p>
        )}
        {loading && (
          <p className="px-3 py-4 text-sm text-text-sub">{t('viewerOverlay.history.loading')}</p>
        )}
        {!loading && next && (
          <div className="flex justify-center px-3 py-3">
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                begin()
                void loadOlder(applied, next)
              }}
            >
              {t('viewerOverlay.history.loadOlder')}
            </Button>
          </div>
        )}
        {!loading && !next && entries.length > 0 && (
          <p className="px-3 py-3 text-center text-xs text-text-dim">
            {t('viewerOverlay.history.end')}
          </p>
        )}
      </div>
    </section>
  )
}
