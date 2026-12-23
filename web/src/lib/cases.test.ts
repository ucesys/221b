import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { call } from '../api/call'
import type { IssueMe, OpKnown } from '../api/issues'
import type { Me } from '../api/types'
import { casesAccess, forgetSharedForTests, inboxOrder, ISSUE_ME_RETRY, knownDrafts, knownPending, knownReopened, mayReport, setIssueMeForTests, useIssueMe, useShared } from './cases'

const me = (over: Partial<Me> = {}): Me => ({ mode: 'oidc', user: { subject: 's', username: 'ann' }, admin: false, roles: ['viewer'], method: 'oidc', sessionIdleSeconds: 0, ...over })
const im = (over: Partial<IssueMe> = {}): IssueMe => ({ person: { id: 'ann' }, report: false, operator: false, admin: false, company: '', reportURL: '/report', ...over })

describe('who sees Cases (CS-01, CS-02, ADR-88)', () => {
  it('offers a SuperAdmin who operates every tab', () => {
    const a = casesAccess(me({ admin: true, roles: ['superAdmin'] }), im({ report: true, operator: true, admin: true }))
    expect(a).toMatchObject({ show: true, approver: true, operator: true, reporter: true, console: true })
    expect(a.tabs).toEqual(['inbox', 'jobs', 'library'])
  })

  it('offers an operator who is no SuperAdmin the Inbox and the Library', () => {
    expect(casesAccess(me({ roles: ['admin'] }), im({ report: true, operator: true })).tabs).toEqual(['inbox', 'library'])
  })

  it('offers someone who may only report the Inbox, for their own cases, and the known issues', () => {
    const a = casesAccess(me(), im({ report: true }))
    expect(a.tabs).toEqual(['inbox', 'library'])
    expect(a.approver).toBe(false)
  })

  it('reads Reporter among the roles /api/v1/me sends (web-api#9)', () => {
    // Me.roles is typed with Reporter: before, this did not compile.
    expect(casesAccess(me({ roles: ['viewer', 'reporter'] }), im({ report: true })).tabs).toEqual(['inbox', 'library'])
  })

  it('offers nothing to someone with nothing there, and nothing while the issue service is off but to SuperAdmins', () => {
    expect(casesAccess(me(), im()).show).toBe(false)
    expect(casesAccess(me(), null).show).toBe(false)
    expect(casesAccess(me({ admin: true, roles: ['superAdmin'] }), null).tabs).toEqual(['inbox', 'jobs', 'library'])
    expect(casesAccess(null, null).show).toBe(false)
  })

  it('lets operators and holders of the Report permission report', () => {
    expect(mayReport(im({ report: true }))).toBe(true)
    expect(mayReport(im({ operator: true }))).toBe(true)
    expect(mayReport(im())).toBe(false)
    expect(mayReport(null)).toBe(false)
  })
})

describe('what waits in the Inbox (CS-03, CS-04)', () => {
  it('orders every group alike: what waits, then P0 first, then the oldest (IB-03)', () => {
    const items = [
      { id: 'decided', waiting: false, priority: 1, since: '2026-11-01T00:00:00Z' },
      { id: 'p3-old', waiting: true, priority: 3, since: '2026-11-01T00:00:00Z' },
      { id: 'p1-new', waiting: true, priority: 1, since: '2026-11-05T00:00:00Z' },
      { id: 'none', waiting: true, since: '2026-10-01T00:00:00Z' },
      { id: 'p1-old', waiting: true, priority: 1, since: '2026-11-02T00:00:00Z' },
      { id: 'p0', waiting: true, priority: 0, since: '2026-11-06T00:00:00Z' },
    ]
    expect([...items].sort(inboxOrder).map((x) => x.id)).toEqual(['p0', 'p1-old', 'p1-new', 'p3-old', 'none', 'decided'])
  })

  it('lists known issues an agent proposed', () => {
    const k = (id: string, over: Partial<OpKnown> = {}): OpKnown => ({ id, title: id, status: 'investigating', kind: 'normal', updated: '', following: false, source: 'agent', created: '', ...over })
    const ks = [k('KI-1', { draft: true }), k('KI-2'), k('KI-3', { draft: true, owner: { id: 'ann' } })]
    expect(knownDrafts(ks, 'ann').map((x) => x.id)).toEqual(['KI-1', 'KI-3'])
    expect(knownDrafts(ks, 'ann', 'mine').map((x) => x.id)).toEqual(['KI-3'])
    expect(knownDrafts(ks, 'ann', 'unassigned').map((x) => x.id)).toEqual(['KI-1'])
  })

  it('lists a known issue back for its owner: investigating again because the agents still see it (wave 6)', () => {
    const k = (id: string, over: Partial<OpKnown> = {}): OpKnown => ({ id, title: id, status: 'investigating', kind: 'normal', updated: '', following: false, source: 'operator', created: '', ...over })
    const back = k('KI-4', { owner: { id: 'ann' }, stillPresent: { count: 1, last: '2026-11-06T00:00:00Z' } })
    expect(knownReopened(back, 'ann')).toBe(true)
    expect(knownReopened(back, 'cy')).toBe(false)
    expect(knownReopened({ ...back, status: 'identified' }, 'ann')).toBe(false)
    expect(knownReopened({ ...back, stillPresent: undefined }, 'ann')).toBe(false)
    expect(knownPending([k('KI-1', { draft: true }), back, k('KI-5')], 'ann').map((x) => x.id)).toEqual(['KI-1', 'KI-4'])
  })
})

describe('the shared lists read in the background (P3-01, web-lib#3)', () => {
  afterEach(() => {
    forgetSharedForTests()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it("marks every reading as the page's own, also from a loader that drops the flag", async () => {
    vi.useFakeTimers()
    const marked: boolean[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn((_url: string, init: RequestInit) => {
        marked.push((init.headers as Record<string, string>)['X-221B-Background'] === '1')
        return Promise.resolve(new Response('{"n":1}', { status: 200 }))
      }),
    )
    // As the Inbox's knowledge rows were read: the flag useShared passes is not handed on.
    const load = () => call<{ n: number }>('/api/v1/knowledge/drafts')
    const h = renderHook(() => useShared('test.background', load, 30_000))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(h.result.current.value).toEqual({ n: 1 })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(90_000)
    })
    h.unmount()
    // The first reading, as the page opens, is the person's; the three on the timer are not.
    expect(marked).toEqual([false, true, true, true])
  })

  it('reads in the background on the timer also while the list has never loaded', async () => {
    vi.useFakeTimers()
    const flags: boolean[] = []
    // The database is away: every reading fails, so the list never has a value.
    const load = (background: boolean) => {
      flags.push(background)
      return Promise.reject(new Error('The database is unavailable.'))
    }
    const h = renderHook(() => useShared('test.never', load, 30_000))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(h.result.current.error).toBe('The database is unavailable.')
    h.unmount()
    expect(flags).toEqual([false, true, true])
  })

  // web-lib-cut-32: a slow older reading answered after a newer one and put the old list back.
  it('keeps the newest answer when readings answer out of order', async () => {
    const pending: ((v: string) => void)[] = []
    const load = () => new Promise<string>((r) => pending.push(r))
    const h = renderHook(() => useShared('test.order', load, 60_000))
    // The first reading is slow; a reload after a change asks again.
    act(() => h.result.current.reload())
    await act(async () => {
      pending[1]!('after the change')
      await Promise.resolve()
    })
    await act(async () => {
      pending[0]!('before the change')
      await Promise.resolve()
    })
    expect(h.result.current.value).toBe('after the change')
    h.unmount()
  })

  it('leaves a call outside a shared list as its caller says', async () => {
    const marked: boolean[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn((_url: string, init: RequestInit) => {
        marked.push((init.headers as Record<string, string>)['X-221B-Background'] === '1')
        return Promise.resolve(new Response('{}', { status: 200 }))
      }),
    )
    await call('/api/v1/a')
    await call('/api/v1/b', {}, true)
    expect(marked).toEqual([false, true])
  })
})

describe('who the issue service sees, asked again after a failure (web-lib#9)', () => {
  afterEach(() => {
    setIssueMeForTests(null, false)
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  const serveMe = (statuses: number[]) => {
    const asked: number[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(() => {
        const status = statuses[Math.min(asked.length, statuses.length - 1)]!
        asked.push(status)
        return Promise.resolve(new Response(status === 200 ? JSON.stringify(im({ operator: true })) : '{"error":"The database is unavailable."}', { status }))
      }),
    )
    return asked
  }

  it('asks again while the page shows it, after the database or the leader was away', async () => {
    vi.useFakeTimers()
    setIssueMeForTests(null, false)
    const asked = serveMe([503, 200])
    const h = renderHook(() => useIssueMe())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(h.result.current).toBeNull()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_ME_RETRY)
    })
    expect(asked).toEqual([503, 200])
    expect(h.result.current?.operator).toBe(true)
    h.unmount()
  })

  it('takes a 404 (the service is off) as the answer', async () => {
    vi.useFakeTimers()
    setIssueMeForTests(null, false)
    const asked = serveMe([404])
    const h = renderHook(() => useIssueMe())
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_ME_RETRY * 3)
    })
    expect(asked).toEqual([404])
    expect(h.result.current).toBeNull()
    h.unmount()
  })
})
