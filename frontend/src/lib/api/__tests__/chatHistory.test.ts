import { describe, expect, it } from 'vitest'

import { historyQuery, localDayBound } from '@/lib/api/chatHistory'

describe('chat history query', () => {
  it('sends only the limit when no filter is set', () => {
    expect(historyQuery({})).toBe('limit=100')
  })

  it('turns local dates into whole-day instants', () => {
    const from = localDayBound('2026-11-20', false)!
    const to = localDayBound('2026-11-20', true)!
    expect(new Date(from).getHours()).toBe(0)
    expect(new Date(to).getTime() - new Date(from).getTime()).toBe(24 * 3600 * 1000 - 1)
    expect(localDayBound('20/11/2026', false)).toBeUndefined()
  })

  it('carries search, dates and the cursor', () => {
    const q = new URLSearchParams(
      historyQuery(
        { search: '  salam ', fromDate: '2026-11-01', toDate: '2026-11-02' },
        { before_at: '2026-11-02T10:00:00Z', before_id: 'abc' },
        50
      )
    )
    expect(q.get('q')).toBe('salam')
    expect(q.get('from')).toBeTruthy()
    expect(q.get('to')).toBeTruthy()
    expect(q.get('before_at')).toBe('2026-11-02T10:00:00Z')
    expect(q.get('before_id')).toBe('abc')
    expect(q.get('limit')).toBe('50')
  })
})
