import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fetchAudit, filterAudit, type AuditEvent, type AuditPage } from '../api/admin'
import { setRouteForTests } from '../lib/router'
import { download } from '../lib/xlsx'
import { ACTION_GROUPS, actorOf, AdminAudit, inActivity } from './AdminAudit'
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
    window.history.replaceState(null, '', '#/observability/activity/audit')
    setRouteForTests('#/observability/activity/audit')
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
    window.history.replaceState(null, '', '#/observability/activity/audit?action=backup&outcome=denied')
    setRouteForTests('#/observability/activity/audit?action=backup&outcome=denied')
    render(<AdminAudit {...({} as AdminProps)} />)
    await waitFor(() => expect(rows()).toBe(1))
    expect(screen.getByTestId('audit-table').querySelector('[data-action]')!.getAttribute('data-action')).toBe('backup.restore')
    fireEvent.change(screen.getByTestId('audit-outcome'), { target: { value: '' } })
    expect(rows()).toBe(2)
    expect(window.location.hash).toBe('#/observability/activity/audit?action=backup')
  })
})

// Observability › Activity (MX-37): the audit log as drawn, with who did it and the groups of actions.
describe('the audit log in Activity', () => {
  it('tells a person, an agent and the console apart', () => {
    expect(actorOf(event('signin', { who: { subject: 'local:ada', name: 'Ada' } }))).toBe('person')
    expect(actorOf(event('case.analyze', { who: { subject: '221b', name: 'case analysis' } }))).toBe('agent')
    expect(actorOf(event('automation.run', { who: { subject: '221b', name: 'job facts' } }))).toBe('console')
    expect(actorOf(event('cards.notify.send', { who: { name: 'Watson' } }))).toBe('console')
    expect(actorOf(event('cards.approve', { who: { subject: 'standing:s1', name: 'standing approval' } }))).toBe('console')
    // The issue service names the console's own callers system:…: Lestrade
    // opening a case is the console's watch, as its other records say, and
    // the investigator is an agent.
    expect(actorOf(event('issue.report', { who: { subject: 'system:lestrade', name: 'Lestrade, the watch (no AI)' } }))).toBe('console')
    expect(actorOf(event('issue.report', { who: { subject: '221b', name: 'Lestrade (no AI)' } }))).toBe('console')
    expect(actorOf(event('issue.update', { who: { subject: 'system:housekeeping', name: 'Housekeeping' } }))).toBe('console')
    expect(actorOf(event('issue.analyze', { who: { subject: 'system:investigator', name: 'Investigator' } }))).toBe('agent')
  })

  it('keeps an event inside its window, who did it, its group and its cluster', () => {
    const now = Date.parse('2026-10-30T12:00:00Z')
    const signin = event('signin', { who: { subject: 'local:ada' }, time: '2026-10-30T11:30:00Z', cluster: 'edge' })
    expect(inActivity(signin, {}, now)).toBe(true)
    expect(inActivity(signin, { since: '1h' }, now)).toBe(true)
    expect(inActivity({ ...signin, time: '2026-10-29T11:30:00Z' }, { since: '24h' }, now)).toBe(false)
    expect(inActivity({ ...signin, time: '2026-10-29T11:30:00Z' }, { since: '48h' }, now)).toBe(true)
    expect(inActivity(signin, { who: 'person' }, now)).toBe(true)
    expect(inActivity(signin, { who: 'console' }, now)).toBe(false)
    expect(inActivity(signin, { what: 'signins' }, now)).toBe(true)
    expect(inActivity(signin, { what: 'approvals' }, now)).toBe(false)
    expect(inActivity(signin, { cluster: 'edge' }, now)).toBe(true)
    expect(inActivity(signin, { cluster: 'prod' }, now)).toBe(false)
    expect(ACTION_GROUPS.map((g) => g.label)).toEqual(['Changes to clusters', 'Approvals', 'Sign-ins', 'Observability'])
  })

  describe('the page', () => {
    const rows = () => screen.queryAllByRole('row').length - 1
    beforeEach(() => {
      window.history.replaceState(null, '', '#/observability/activity/audit')
      setRouteForTests('#/observability/activity/audit')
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

    it('shows When, Who with its tag, Action, On and How it ended, and narrows by who, a group and the cluster, in the address', async () => {
      vi.mocked(fetchAudit).mockResolvedValue({
        ...page,
        events: [...events, event('watson.approve', { who: { subject: 'local:dev', name: 'Dev' }, cluster: 'edge', target: 'rollout restart' }), event('case.analyze', { who: { subject: '221b', name: 'case analysis' }, target: 'C-50' })],
      })
      render(<AdminAudit {...({ clusters: [{ id: 'edge', name: 'Edge' }] } as unknown as AdminProps)} />)
      await waitFor(() => expect(rows()).toBe(6))
      expect(screen.getAllByRole('columnheader').map((h) => h.textContent?.replace(/[↑↓]/g, '').trim())).toEqual(['When', 'Who', 'Action', 'On', 'How it ended'])
      expect(document.querySelector('[data-actor="agent"]')!.textContent).toBe('agent')
      fireEvent.change(screen.getByTestId('audit-who'), { target: { value: 'agent' } })
      expect(rows()).toBe(1)
      expect(window.location.hash).toBe('#/observability/activity/audit?who=agent')
      fireEvent.change(screen.getByTestId('audit-who'), { target: { value: '' } })
      fireEvent.change(screen.getByTestId('audit-action'), { target: { value: 'group:approvals' } })
      expect(rows()).toBe(1)
      expect(screen.getByTestId('audit-table').querySelector('[data-action]')!.getAttribute('data-action')).toBe('watson.approve')
      expect(window.location.hash).toBe('#/observability/activity/audit?what=approvals')
      fireEvent.change(screen.getByTestId('audit-action'), { target: { value: '' } })
      fireEvent.change(screen.getByTestId('audit-cluster'), { target: { value: 'edge' } })
      expect(rows()).toBe(2)
      expect([...screen.getByTestId('audit-cluster').querySelectorAll('option')].map((o) => o.textContent)).toEqual(['All clusters', 'Edge'])
    })
  })
})
