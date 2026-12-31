import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ClusterInfo, Me } from '../api/types'
import { setPref } from '../lib/prefs'
import { parseHash } from '../lib/router'
import type { InboxCounts } from './aiops/useInbox'
import { inboxCounts } from './aiops/useInbox'
import { approvalRow, suggestionRow, type InboxRow } from './aiops/inboxRows'
import { bellOf, startLink, TopBar } from './TopBar'
import type { SetupView } from '../api/setup'
import type { ClusterAlerts } from '../api/alertsAcross'
import type { AlertRow } from '../api/types'

// What the Inbox has pending for the person, as each test sets it.
let counts: InboxCounts
const none: InboxCounts = { total: 0, byKind: { case: 0, proposal: 0, approval: 0, known: 0, knowledge: 0, rule: 0, signature: 0 }, p0: 0, p1: 0 }

vi.mock('./aiops/useInbox', async (original) => ({
  ...(await original<typeof import('./aiops/useInbox')>()),
  useInboxCounts: () => counts,
}))
vi.mock('../lib/cases', async (original) => ({ ...(await original<typeof import('../lib/cases')>()), useIssueMe: () => null }))
// Getting started as each test sets it (MX-40), and every cluster's alerts for Observability's count (MX-34).
let setup: SetupView | null = null
const setupAsked: boolean[] = []
vi.mock('../api/setup', async (original) => ({
  ...(await original<typeof import('../api/setup')>()),
  useSetup: (on: boolean) => {
    setupAsked.push(on)
    return { view: on ? setup : null, error: '', reload: () => undefined, set: () => undefined }
  },
}))
let across: ClusterAlerts[] = []
vi.mock('../api/clusters', async (original) => ({
  ...(await original<typeof import('../api/clusters')>()),
  useClusters: () => ({
    clusters: [
      { id: 'local', name: 'Here', env: 'production', state: 'connected' },
      { id: 'dev', name: 'dev', env: 'development', state: 'connected' },
    ],
    loaded: true,
    error: '',
  }),
}))
vi.mock('../lib/observability', async (original) => ({
  ...(await original<typeof import('../lib/observability')>()),
  useObservedClusters: () => [
    { id: 'local', name: 'Here' },
    { id: 'dev', name: 'dev' },
  ],
}))
vi.mock('../api/alertsAcross', async (original) => ({ ...(await original<typeof import('../api/alertsAcross')>()), useAlertsAcross: (ids: string[]) => (ids.length ? across : []) }))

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
  counts = { total: 3, byKind: { case: 2, proposal: 1, approval: 0, known: 0, knowledge: 0, rule: 0, signature: 0 }, p0: 0, p1: 0 }
  setPref('221b.last-area', 'kubernetes')
  setPref('221b.nodes-area', 'kubernetes')
  setup = null
  setupAsked.length = 0
  across = []
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the top bar’s icons (CF-41, CF-80)', () => {
  it('puts Live first, then the time zone (MX-77), the bell, the gear and the account; no yellow i', () => {
    bar()
    const ids = ['live', 'time-zone', 'inbox-bell', 'admin-link', 'account']
    const els = ids.map((id) => screen.getByTestId(id))
    // Each follows the one before it, side by side.
    for (let i = 1; i < els.length; i++) expect(els[i - 1]!.compareDocumentPosition(els[i]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    const meta = els[0]!.parentElement!
    expect(meta.firstElementChild).toBe(els[0])
    // The zone's button sits in its wrapper, right beside Live.
    expect(els[0]!.nextElementSibling).toBe(els[1]!.parentElement)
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
    counts = { total: 3, byKind: { case: 2, proposal: 1, approval: 0, known: 0, knowledge: 0, rule: 0, signature: 0 }, p0: 1, p1: 0, unknown: true }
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
    bar(admin, '#/aiops/library/wiki')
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
    bar(admin, '#/nodes')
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

// MX-33: the fourth area, for everyone; its tabs in the bar.
describe('the Observability area (MX-33, MX-34)', () => {
  const areas = () => [...screen.getByTestId('area').querySelectorAll('button')].map((b) => b.textContent)
  const tabs = () => [...document.querySelectorAll('[data-observability-tab]')].map((t) => t.textContent)
  const viewer: Me = { ...admin, admin: false, roles: ['viewer'] }

  it('reads AIOps, Kubernetes, Automation, Observability for a SuperAdmin, and Kubernetes, Observability for whoever has neither of the others', () => {
    bar(admin, '#/nodes')
    expect(areas()).toEqual(['AIOps', 'Kubernetes', 'Automation', 'Observability'])
    cleanup()
    bar(nobody, '#/nodes')
    expect(areas()).toEqual(['Kubernetes', 'Observability'])
    expect(screen.getByTestId('area-observability').getAttribute('aria-pressed')).toBe('false')
  })

  it('shows its five tabs to a SuperAdmin and four to anyone else, Activity being a SuperAdmin’s', () => {
    bar(admin, '#/observability/timeline')
    expect(screen.getByTestId('area-observability').getAttribute('aria-pressed')).toBe('true')
    expect(tabs()).toEqual(['Alerts', 'Anomalies', 'Timeline', 'Signatures', 'Activity'])
    expect(document.querySelector('[data-observability-tab=timeline]')!.getAttribute('aria-current')).toBe('page')
    expect(document.querySelector('[data-observability-tab=alerts]')!.getAttribute('href')).toBe('#/observability/alerts')
    cleanup()
    bar(viewer, '#/observability/alerts')
    expect(tabs()).toEqual(['Alerts', 'Anomalies', 'Timeline', 'Signatures'])
  })

  it('leaves Alerts out of the Kubernetes bar, which counts nothing now', () => {
    bar(admin, '#/nodes')
    // What the bar measures is every tab it has, in or under More.
    const measured = [...document.querySelectorAll('.rk-tabmeasure > .rk-tab')].map((t) => t.textContent)
    expect(measured).toContain('Nodes')
    expect(measured).not.toContain('Alerts')
    expect(measured.join('')).not.toMatch(/\d/)
    expect(document.querySelector('[data-tab=alerts]')).toBeNull()
  })

  it('counts the alerts going on in every cluster on its Alerts tab, red while one nobody acknowledged is failing', () => {
    const row = (over: Partial<AlertRow>) => ({ key: Math.random().toString(36), kind: 'pod', severity: 'pending', name: 'p', status: '', statusTone: '', events: [], ...over }) as AlertRow
    across = [
      { cluster: 'local', loaded: true, error: '', rows: [row({}), row({ severity: 'recovered' })] },
      { cluster: 'dev', loaded: true, error: '', rows: [row({ severity: 'failed' })] },
    ]
    bar(admin, '#/observability/anomalies')
    const count = screen.getByTestId('observability-alerts-count')
    expect(count.textContent).toBe('2')
    expect(count.getAttribute('data-tone')).toBe('err')
    expect(document.querySelector('[data-observability-tab=alerts]')!.getAttribute('data-tone')).toBe('err')
  })

  it('names all clusters on the cluster button, or the one its filter chose, and a cluster picked there is the filter’s', () => {
    window.history.replaceState(null, '', '#/observability/alerts')
    bar(admin, '#/observability/alerts')
    const button = screen.getByTestId('cluster')
    expect(button.querySelector('.rk-clname')!.textContent).toBe('All clusters · 2')
    expect(screen.queryByTestId('cluster-version')).toBeNull()
    act(() => {
      button.click()
    })
    expect(screen.getByTestId('cluster-all').getAttribute('aria-current')).toBe('page')
    act(() => {
      ;(screen.getAllByTestId('cluster-row')[1]!.querySelector('button') as HTMLButtonElement).click()
    })
    expect(window.location.hash).toBe('#/c/dev/observability/alerts?cluster=dev')
    cleanup()
    bar(admin, '#/c/dev/observability/alerts?cluster=dev')
    expect(screen.getByTestId('cluster').querySelector('.rk-clname')!.textContent).toBe('dev')
    act(() => {
      screen.getByTestId('cluster').click()
    })
    act(() => {
      screen.getByTestId('cluster-all').click()
    })
    expect(window.location.hash).toBe('#/c/dev/observability/alerts')
    cleanup()
    // Elsewhere it names the cluster open, as before.
    bar(admin, '#/nodes')
    expect(screen.getByTestId('cluster').querySelector('.rk-clname')!.textContent).toBe('Here')
  })

  it('keeps Observability selected in Administration after coming from it', () => {
    bar(admin, '#/observability/alerts')
    cleanup()
    bar(admin, '#/admin/settings/general')
    expect(screen.getByTestId('area-observability').getAttribute('aria-pressed')).toBe('true')
    expect(screen.getByTestId('observability-nav')).toBeTruthy()
  })
})

// MX-40: while Getting started is not complete, a SuperAdmin's bar links to it, left of Live and apart from it.
describe('the link to Getting started (MX-40)', () => {
  const step = (id: string, title: string, state: string) => ({ id, n: 0, title, state, detail: '', why: '', link: '', where: '', action: '', docs: '' })
  const open = (): SetupView =>
    ({
      steps: [step('connect', 'Clusters', 'done'), step('metrics', 'Metrics', 'open'), step('ai', 'AI provider', 'open')],
      done: 1,
      dismissed: 0,
      open: 2,
      next: 'metrics',
      complete: false,
      kept: true,
    }) as SetupView

  it('comes before Live with the count and the address of Settings › Getting started; Live, the bell, the gear and the account keep their order', () => {
    setup = open()
    bar()
    const link = screen.getByTestId('start-link')
    expect(link.textContent).toBe('1 of 3')
    expect(link.getAttribute('href')).toBe('#/admin/settings/start')
    expect(link.getAttribute('title')).toBe('Getting started: 1 of 3 steps done. Next: Metrics.')
    expect(link.getAttribute('aria-label')).toBe('Getting started: 1 of 3 steps done. Next: Metrics. Opens the steps.')
    const live = screen.getByTestId('live')
    expect(link.compareDocumentPosition(live) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // Apart from Live: not one of the standing icons, which Live still leads.
    expect(live.parentElement!.contains(link)).toBe(false)
    expect(live.parentElement!.firstElementChild).toBe(live)
    const ids = ['live', 'time-zone', 'inbox-bell', 'admin-link', 'account']
    const els = ids.map((id) => screen.getByTestId(id))
    for (let i = 1; i < els.length; i++) expect(els[i - 1]!.compareDocumentPosition(els[i]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('is in every area and in Administration', () => {
    setup = open()
    for (const hash of ['#/nodes', '#/scripts', '#/observability/alerts', '#/aiops/inbox', '#/admin/auth/roles']) {
      bar(admin, hash)
      expect(screen.getByTestId('start-link').textContent).toBe('1 of 3')
      cleanup()
    }
  })

  it('is gone when every step is done or dismissed', () => {
    setup = { ...open(), done: 2, dismissed: 1, open: 0, next: undefined, complete: true }
    bar()
    expect(screen.queryByTestId('start-link')).toBeNull()
    expect(startLink(setup)).toBeNull()
    expect(startLink(null)).toBeNull()
  })

  it('is never shown to anyone who is no SuperAdmin, and their checklist is not even asked for', () => {
    setup = open()
    bar({ ...admin, admin: false, roles: ['admin'] }, '#/nodes')
    expect(screen.queryByTestId('start-link')).toBeNull()
    expect(setupAsked.every((on) => !on)).toBe(true)
  })
})
