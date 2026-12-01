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

/**
 * J2Stream fork: owner-only chat history (GET /api/v1/overlays/:id/history).
 * message-processor stores every chat line an overlay receives and keeps it for
 * CHAT_HISTORY_RETENTION_DAYS (30 by default).
 */

import { apiClient } from '@/lib/api/client'
import type { ChatMessage } from '@/lib/types/message'

export interface HistoryEntry {
  message: ChatMessage
  deleted: boolean
}

export interface HistoryCursor {
  before_at: string
  before_id: string
}

export interface HistoryPage {
  messages: HistoryEntry[]
  next: HistoryCursor | null
}

export interface HistoryFilters {
  /** Free text, matched against message text and chatter names. */
  search?: string
  /** Local calendar dates from an <input type="date">, YYYY-MM-DD. */
  fromDate?: string
  toDate?: string
}

const DATE = /^\d{4}-\d{2}-\d{2}$/

/** Start (or end) of a local calendar day as an instant, or undefined for a bad date. */
export function localDayBound(date: string | undefined, end: boolean): string | undefined {
  if (!date || !DATE.test(date)) return undefined
  const d = new Date(`${date}T${end ? '23:59:59.999' : '00:00:00'}`)
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString()
}

export function historyQuery(
  filters: HistoryFilters,
  cursor?: HistoryCursor | null,
  limit = 100
): string {
  const params = new URLSearchParams()
  const search = filters.search?.trim()
  if (search) params.set('q', search)
  const from = localDayBound(filters.fromDate, false)
  if (from) params.set('from', from)
  const to = localDayBound(filters.toDate, true)
  if (to) params.set('to', to)
  if (cursor) {
    params.set('before_at', cursor.before_at)
    params.set('before_id', cursor.before_id)
  }
  params.set('limit', String(limit))
  return params.toString()
}

export async function fetchChatHistory(
  overlayId: string,
  filters: HistoryFilters,
  cursor?: HistoryCursor | null
): Promise<HistoryPage> {
  const page = await apiClient.get<HistoryPage>(
    `/api/v1/overlays/${encodeURIComponent(overlayId)}/history?${historyQuery(filters, cursor)}`
  )
  return { messages: page?.messages ?? [], next: page?.next ?? null }
}
