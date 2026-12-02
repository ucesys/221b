import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fetchAudit, filterAudit, type AuditEvent, type AuditPage } from '../api/admin'
import { setRouteForTests } from '../lib/router'
import { download } from '../lib/xlsx'
import { AdminAudit } from './AdminAudit'
import type { AdminProps } from './AdminPage'

vi.mock('../lib/xlsx', async (original) => ({ ...(await original<typeof import('../lib/xlsx')>()), download: vi.fn() }))
vi.mock('../api/admin', async (original) => ({ ...(await original<typeof import('../api/admin')>()), fetchAudit: vi.fn() }))

const event = (action: string, over: Partial<AuditEvent> = {}): AuditEvent => ({ time: '2026-10-30T10:00:00Z', action, who: { name: 'Ada', email: 'ada@example.com' }, outcome: 'ok', ...over })
const events = [
  event('settings.update', { detail: 'refresh 4s' }),
  event('backup.export', { who: { subject: 'bob' }, target: 'Backup-1' }),
  event('backup.restore', { outcome: 'denied' }),
  event('session.end', { cluster: 'edge', from: '10.0.0.9' }),
]
const page: AuditPage = { events, total: events.length, stored: true, dropped: 0, actions: ['settings.update', 'backup.export', 'backup.restore', 'session.end'] }

describe('the audit filter', () => {
  const none = { q: '', action: '', outcome: '' }
  const actions = (f: Partial<typeof none>) => filterAudit(events, { ...none, ...f }).map((e) => e.action)

  it('finds every word, in any field and any case', () => {
    expect(actions({ q: '  ' })).toHaveLength(4)
    expect(actions({ q: 'ADA refresh' })).toEqual(['settings.update'])
    expect(actions({ q: 'backup-1 bob' })).toEqual(['backup.export'])
    expect(actions({ q: '10.0.0.9 edge' })).toEqual(['session.end'])
    expect(actions({ q: 'ada bob' })).toEqual([])
  })

  it('narrows by an action, or the family it heads, and an outcome', () => {
    expect(actions({ action: 'backup' })).toEqual(['backup.export', 'backup.restore'])
    expect(actions({ action: 'backup.export' })).toEqual(['backup.export'])
    expect(actions({ action: 'back' })).toEqual([])
    expect(actions({ action: 'backup', outcome: 'denied' })).toEqual(['backup.restore'])
  })
})

describe('the Audit log page', () => {
  const rows = () => screen.queryAllByRole('row').length - 1
  beforeEach(() => {
    vi.mocked(fetchAudit).mockResolvedValue(page)
    window.history.replaceState(null, '', '#/admin/logs/audit')
    setRouteForTests('#/admin/logs/audit')
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
        unobserve() {}
      },
    )
  })
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    vi.unstubAllGlobals()
  })

  it('downloads what it shows from the Export menu every table has', async () => {
    const onToast = vi.fn()
    render(<AdminAudit {...({ onToast } as unknown as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(4))
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'bob' } })
    fireEvent.click(screen.getByRole('button', { name: 'Export' }))
    fireEvent.click(screen.getByRole('button', { name: /CSV/ }))
    const [text, file, type] = vi.mocked(download).mock.calls[0]!
    expect(file).toMatch(/^221b-audit-log-.*\.csv$/)
    expect(type).toContain('text/csv')
    expect(text).toContain('When,Action,Who,Cluster,Target,Outcome,Detail,From')
    expect(text).toContain('backup.export,bob,,Backup-1,ok')
    expect(text).not.toContain('settings.update')
    expect(onToast).toHaveBeenCalledWith(expect.stringContaining('221b-audit-log-'))
    for (const name of [/Excel/, /JSON/]) {
      fireEvent.click(screen.getByRole('button', { name: 'Export' }))
      fireEvent.click(screen.getByRole('button', { name }))
    }
    expect(vi.mocked(download).mock.calls.map((c) => String(c[1]).split('.').pop())).toEqual(['csv', 'xlsx', 'json'])
  })

  it('reads the log once however the search changes, and again on Refresh', async () => {
    render(<AdminAudit {...({} as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(4))
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'b' } })
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'bo' } })
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'bob' } })
    fireEvent.change(screen.getByTestId('audit-outcome'), { target: { value: 'ok' } })
    expect(rows()).toBe(1)
    expect(fetchAudit).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByTestId('audit-refresh'))
    await waitFor(() => expect(fetchAudit).toHaveBeenCalledTimes(2))
  })

  it('marks an event that came back from a backup, and only that one', async () => {
    vi.mocked(fetchAudit).mockResolvedValue({ ...page, events: [event('settings.update', { restored: '2026-10-29T08:00:00Z' }), event('backup.export')] })
    render(<AdminAudit {...({} as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(2))
    const marks = screen.getAllByTestId('audit-restored')
    expect(marks).toHaveLength(1)
    expect(marks[0]!.textContent).toMatch(/^Restored from the backup of /)
  })

  // owner-4: the page showed the newest 500 of the 2,000 kept; every kept
  // event is now within reach, 50 a page, the filters in the address.
  it('says when nothing matches, and pages every kept event, not the newest 500', async () => {
    const many = Array.from({ length: 2000 }, (_, i) => event('settings.update', { time: new Date(Date.UTC(2026, 9, 30) - i * 60_000).toISOString(), detail: `change ${i}` }))
    vi.mocked(fetchAudit).mockResolvedValue({ ...page, events: many, total: many.length, kept: many.length })
    render(<AdminAudit {...({} as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(50))
    expect(screen.getByTestId('pager-range').textContent).toBe('1–50 of 2,000')
    expect(screen.getByTestId('admin-audit').textContent).toContain('2000 kept events')
    fireEvent.click(screen.getByTestId('pager-last'))
    expect(screen.getByTestId('pager-range').textContent).toBe('1,951–2,000 of 2,000')
    expect(screen.getByTestId('audit-table').textContent).toContain('change 1999')
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'change 1999' } })
    expect(rows()).toBe(1)
    expect(window.location.hash).toContain('q=change+1999')
    fireEvent.change(screen.getByTestId('audit-search'), { target: { value: 'nothing-like-this' } })
    expect(screen.getByTestId('admin-audit').textContent).toContain('No event matches.')
  })

  it('keeps the action and outcome in the address', async () => {
    window.history.replaceState(null, '', '#/admin/logs/audit?action=backup&outcome=denied')
    setRouteForTests('#/admin/logs/audit?action=backup&outcome=denied')
    render(<AdminAudit {...({} as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(1))
    expect(screen.getByTestId('audit-table').querySelector('[data-action]')!.getAttribute('data-action')).toBe('backup.restore')
    fireEvent.change(screen.getByTestId('audit-outcome'), { target: { value: '' } })
    expect(rows()).toBe(2)
    expect(window.location.hash).toBe('#/admin/logs/audit?action=backup')
  })
})
