import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ClusterInfo, Me } from '../api/types'
import { setPref } from '../lib/prefs'
import { parseHash } from '../lib/router'
import type { InboxCounts } from './aiops/useInbox'
import { inboxCounts } from './aiops/useInbox'
import { approvalRow, suggestionRow, type InboxRow } from './aiops/inboxRows'
import { bellOf, TopBar } from './TopBar'

// What the Inbox has pending for the person, as each test sets it.
let counts: InboxCounts
const none: InboxCounts = { total: 0, byKind: { case: 0, proposal: 0, approval: 0, known: 0, knowledge: 0, rule: 0 }, p0: 0, p1: 0 }

vi.mock('./aiops/useInbox', async (original) => ({
  ...(await original<typeof import('./aiops/useInbox')>()),
  useInboxCounts: () => counts,
}))
vi.mock('../lib/cases', async (original) => ({ ...(await original<typeof import('../lib/cases')>()), useIssueMe: () => null }))

const admin: Me = { mode: 'oidc', user: { subject: 's', username: 'ann', name: 'Ann' }, admin: true, roles: ['superAdmin'], method: 'oidc', sessionIdleSeconds: 0 }
// Signed in with no role: nothing in Cases is for them.
const nobody: Me = { mode: 'oidc', user: { subject: 'n', username: 'ned', name: 'Ned' }, admin: false, roles: [], method: 'oidc', sessionIdleSeconds: 0 }
const cluster = { id: 'local', name: 'Here', state: 'connected' } as unknown as ClusterInfo

const bar = (me: Me = admin, hash = '#/aiops/inbox') => {
  const route = parseHash(hash)
  return render(
    <TopBar
      cluster={cluster}
      counts={{ alerts: 2 }}
      tones={{ alerts: 'err' }}
      tab={route.view === 'tabs' ? route.tab : null}
      stream="open"
      updatedAt={null}
      refreshedAt={null}
      settings={null}
      theme="light"
      onTheme={() => undefined}
      me={me}
      route={route}
      onEditCluster={() => undefined}
    />,
  )
}

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  counts = { total: 3, byKind: { case: 2, proposal: 1, approval: 0, known: 0, knowledge: 0, rule: 0 }, p0: 0, p1: 0 }
  setPref('221b.last-area', 'kubernetes')
  setPref('221b.nodes-area', 'kubernetes')
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the top bar’s icons (CF-41, CF-80)', () => {
  it('puts Live first, then the bell, the gear and the account; no yellow i', () => {
    bar()
    const ids = ['live', 'inbox-bell', 'admin-link', 'account']
    const els = ids.map((id) => screen.getByTestId(id))
    // Each follows the one before it, side by side.
    for (let i = 1; i < els.length; i++) expect(els[i - 1]!.compareDocumentPosition(els[i]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const meta = els[0]!.parentElement!
    expect(meta.firstElementChild).toBe(els[0])
    expect(els[0]!.nextElementSibling).toBe(els[1])
    expect(screen.queryByTestId('admin-flag')).toBeNull()
    expect(screen.queryByTestId('alerts-bell')).toBeNull()
  })
})

describe('the bell is the Inbox’s (CF-80)', () => {
  it('is plain, with no number, when nothing waits', () => {
    counts = none
    bar()
    const bell = screen.getByTestId('inbox-bell')
    expect(bell.getAttribute('data-state')).toBe('none')
    expect(bell.style.color).toBe('')
    expect(bell.getAttribute('title')).toBe('Nothing waiting for you in AIOps › Inbox')
    expect(bell.getAttribute('aria-label')).toBe('Nothing waiting for you in AIOps › Inbox')
    expect(bell.textContent).toBe('')
    expect(bell.getAttribute('href')).toBe('#/aiops/inbox')
  })

  it('is yellow while something waits, says how much, and opens the Inbox', () => {
    bar()
    const bell = screen.getByTestId('inbox-bell')
    expect(bell.getAttribute('data-state')).toBe('waiting')
    expect(bell.style.color).toBe('var(--warn)')
    expect(bell.getAttribute('title')).toBe('3 waiting for you: open AIOps › Inbox')
    // No count on it, and none on the Cases switch either (CF-88).
    expect(bell.textContent).toBe('')
    expect(screen.queryByTestId('cases-count')).toBeNull()
    expect(bell.getAttribute('href')).toBe('#/aiops/inbox')
  })

  it('is red while a P0 or P1 case waits, in every area', () => {
    counts = { ...counts, total: 12, p0: 1 }
    bar(admin, '#/nodes')
    let bell = screen.getByTestId('inbox-bell')
    expect(bell.getAttribute('data-state')).toBe('p01')
    expect(bell.style.color).toBe('var(--err)')
    expect(bell.getAttribute('title')).toBe('12 waiting for you, 1 P0: open AIOps › Inbox')
    expect(bell.textContent).toBe('')
    cleanup()
    counts = { ...counts, total: 4, p0: 0, p1: 2 }
    bar()
    bell = screen.getByTestId('inbox-bell')
    expect(bell.getAttribute('data-state')).toBe('p01')
    expect(bell.getAttribute('title')).toBe('4 waiting for you, 2 P1: open AIOps › Inbox')
  })

  it('is not there for whoever cannot see Cases', () => {
    bar(nobody, '#/nodes')
    expect(screen.getByTestId('live')).toBeTruthy()
    expect(screen.queryByTestId('inbox-bell')).toBeNull()
    expect(screen.queryByTestId('admin-flag')).toBeNull()
  })

  it('names both priorities when both wait', () => {
    expect(bellOf({ ...none, total: 5, p0: 1, p1: 3 })).toEqual({ state: 'p01', text: '5 waiting for you, 1 P0 and 3 P1: open AIOps › Inbox' })
    expect(bellOf({ ...none, total: 1 })).toEqual({ state: 'waiting', text: '1 waiting for you: open AIOps › Inbox' })
    expect(bellOf(none).state).toBe('none')
  })

  it('counts what the Inbox counts, and the P0 and P1 cases among it', () => {
    const row = (over: Partial<InboxRow>): InboxRow => ({
      key: Math.random().toString(36),
      kind: 'case',
      open: ['case', '1'],
      ref: 'C-1',
      title: 't',
      status: 'New',
      tone: 'info',
      pending: true,
      since: '',
      assignable: true,
      mine: false,
      origin: 'people',
      ...over,
    })
    const c = inboxCounts([
      row({ priority: 0 }),
      row({ priority: 1 }),
      row({ priority: 1 }),
      row({ priority: 2 }),
      // Closed: done, not waiting.
      row({ priority: 0, pending: false }),
      row({ kind: 'proposal', assignable: false }),
      row({ kind: 'approval', assignable: false, pending: false }),
    ])
    expect(c).toMatchObject({ total: 5, p0: 1, p1: 2 })
    expect(c.byKind).toMatchObject({ case: 4, proposal: 1, approval: 0 })
  })

  it('counts what the person asked for and someone else decides, which makes the bell yellow (IN-11)', () => {
    const version = { kind: 'script', state: 'pending', what: 'reserve v2', requestedBy: 'Ann', requestedAt: '2026-11-02T00:00:00Z', script: 'reserve', version: 2 } as const
    // Their own, waiting for another SuperAdmin: listed and counted, as everything pending in the Inbox is.
    const own = inboxCounts([approvalRow({ ...version, own: true, waitingFor: 'another SuperAdmin' })])
    expect(own).toMatchObject({ total: 1, p0: 0, p1: 0 })
    expect(own.byKind.approval).toBe(1)
    expect(bellOf(own)).toEqual({ state: 'waiting', text: '1 waiting for you: open AIOps › Inbox' })
    // The approver's row of the same version counts the same.
    const theirs = inboxCounts([approvalRow(version)])
    expect(theirs.byKind.approval).toBe(1)
    expect(bellOf(theirs)).toEqual({ state: 'waiting', text: '1 waiting for you: open AIOps › Inbox' })
    // Beside one that waits for them to decide, both count.
    expect(inboxCounts([approvalRow({ ...version, own: true, waitingFor: 'another SuperAdmin' }), approvalRow({ ...version, script: 'other', what: 'other v1', version: 1 })]).total).toBe(2)
    // Decided, it is no longer pending and leaves the count.
    expect(inboxCounts([approvalRow({ ...version, state: 'approved', own: true, waitingFor: 'another SuperAdmin' })]).total).toBe(0)
  })

  it('shows a mark that the count is not known, on the tab and on the bell, while the Inbox cannot be read (DB-15)', () => {
    // The numbers are of what was last read: nothing shows them.
    counts = { total: 3, byKind: { case: 2, proposal: 1, approval: 0, known: 0, knowledge: 0, rule: 0 }, p0: 1, p1: 0, unknown: true }
    expect(bellOf(counts)).toEqual({ state: 'unknown', text: 'What waits for you is not known: the database is unavailable. Open AIOps › Inbox' })
    // Nothing read at all: still unknown, never "Nothing waiting for you".
    expect(bellOf({ ...none, unknown: true }).state).toBe('unknown')
    bar()
    const tab = document.querySelector('[data-cases-tab=inbox]') as HTMLElement
    const mark = screen.getByTestId('inbox-count-unknown')
    expect(tab.contains(mark)).toBe(true)
    expect(mark.textContent).toBe('?')
    expect(mark.getAttribute('aria-label')).toBe('What waits for you is not known: the database is unavailable')
    expect(tab.textContent).toBe('Inbox?')
    const bell = screen.getByTestId('inbox-bell')
    expect(bell.getAttribute('data-state')).toBe('unknown')
    expect(bell.getAttribute('aria-label')).toBe('What waits for you is not known: the database is unavailable. Open AIOps › Inbox')
    // Not red for the P0 it last knew of, and a question mark that a screen reader skips for the name.
    expect(bell.style.color).toBe('')
    expect(screen.getByTestId('inbox-bell-unknown').textContent).toBe('?')
    expect(screen.getByTestId('inbox-bell-unknown').getAttribute('aria-hidden')).toBe('true')
    cleanup()
    // Known again: the number, and no mark.
    counts = { ...counts, unknown: false }
    bar()
    expect(screen.queryByTestId('inbox-count-unknown')).toBeNull()
    expect(screen.queryByTestId('inbox-bell-unknown')).toBeNull()
    expect((document.querySelector('[data-cases-tab=inbox]') as HTMLElement).textContent).toBe('Inbox3')
    expect(screen.getByTestId('inbox-bell').getAttribute('data-state')).toBe('p01')
  })

  it('counts a suggested validation rule, which makes the bell yellow (CF-87)', () => {
    const c = inboxCounts([suggestionRow({ id: 'node.etcd-slow', says: 'etcd is slow', type: 'other', jobs: ['nightly-audit'], from: ['other.etcd-slow'], runs: 3, clusters: 1, created: '2026-11-09T03:30:00Z' })])
    expect(c).toMatchObject({ total: 1, p0: 0, p1: 0 })
    expect(c.byKind.rule).toBe(1)
    expect(bellOf(c)).toEqual({ state: 'waiting', text: '1 waiting for you: open AIOps › Inbox' })
  })
})

describe('the area switch (CF-88)', () => {
  const pressed = () => ['kubernetes', 'automation', 'cases'].filter((a) => screen.getByTestId(`area-${a}`).getAttribute('aria-pressed') === 'true')

  it('has no count on Cases, whatever waits', () => {
    counts = { ...counts, total: 7, p1: 1 }
    bar()
    const cases = screen.getByTestId('area-cases')
    expect(cases.textContent).toBe('AIOps')
    expect(cases.getAttribute('title')).toBe('AIOps')
    expect(screen.queryByTestId('cases-count')).toBeNull()
  })

  it('keeps Cases selected in Administration after coming from Cases', () => {
    bar(admin, '#/aiops/mycroft/wiki')
    expect(pressed()).toEqual(['cases'])
    cleanup()
    bar(admin, '#/admin/settings/general')
    expect(pressed()).toEqual(['cases'])
    expect(screen.getByTestId('cases-nav')).toBeTruthy()
    cleanup()
    bar(admin, '#/admin/auth/roles')
    expect(pressed()).toEqual(['cases'])
  })

  it('keeps Automation selected in Administration after coming from Automation', () => {
    bar(admin, '#/scripts')
    expect(pressed()).toEqual(['automation'])
    cleanup()
    bar(admin, '#/admin/auth/users')
    expect(pressed()).toEqual(['automation'])
  })

  it('keeps Kubernetes after coming from Kubernetes, Cases before it or not', () => {
    bar(admin, '#/aiops/inbox')
    cleanup()
    bar(admin, '#/alerts')
    expect(pressed()).toEqual(['kubernetes'])
    cleanup()
    bar(admin, '#/admin/settings/general')
    expect(pressed()).toEqual(['kubernetes'])
  })

  it('falls back to Kubernetes when the remembered area is not this person’s', () => {
    setPref('221b.last-area', 'automation')
    // A SuperViewer sees Cases but not Automation.
    const viewer: Me = { ...admin, admin: false, roles: ['superViewer'] }
    bar(viewer, '#/admin/settings/general')
    expect(screen.queryByTestId('area-automation')).toBeNull()
    expect(screen.getByTestId('area-kubernetes').getAttribute('aria-pressed')).toBe('true')
  })
})

// web-lib#5: two tabs of one browser in different areas rewrote the
// last area to each other for ever.
describe('the last area, kept for the next page (web-lib#5)', () => {
  it('is written when this tab moves, not when another tab writes its own', () => {
    bar(admin, '#/aiops/inbox')
    expect(localStorage.getItem('221b.last-area')).toBe(JSON.stringify('aiops'))
    // Another tab, on a cluster tab, writes kubernetes.
    localStorage.setItem('221b.last-area', JSON.stringify('kubernetes'))
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: '221b.last-area' }))
    })
    expect(localStorage.getItem('221b.last-area')).toBe(JSON.stringify('kubernetes'))
  })
})
