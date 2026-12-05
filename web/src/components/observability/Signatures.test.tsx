// Observability › Signatures and a signature's page (Phase 14 M2, MX-17 to
// MX-20): the rows as drawn, the filters, the page's numbers and score, and
// what a SuperAdmin is offered that nobody else is.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Me } from '../../api/types'
import { parseHash, setRouteForTests } from '../../lib/router'
import type { SignatureDetail, SignatureRow } from '../../lib/signatures'
import { Signatures } from './Signatures'

const version = {
  versionId: 'v2',
  number: 2,
  title: 'Fabric connection drop between executors',
  appliesKind: 'StatefulSet',
  appliesSelector: 'app.kubernetes.io/component=executor',
  detector: 'invariant-break',
  metric: 'fabric_connection_drops_total',
  fires: 'at once',
  duringChange: 'record',
  holdSeconds: 1800,
  predicts: 'loss of the executor',
  outcomes: [{ kind: 'restarted' }, { kind: 'gone' }],
  withinSeconds: 1200,
  likelihood: 80,
  leadTime: '10 to 15 minutes, sometimes less',
  severity: 'error',
  channels: [{ id: 'c1', name: '#ops-early-warnings', kind: 'slack', earlyWarnings: true }],
  checks: ['The executor’s node: network errors and drops, in the last 30 minutes'],
  counts: { followed: 4, notFollowed: 1, prevented: 2, duringChange: 1 },
  createdAt: '2026-10-30T10:00:00Z',
  createdBy: 'mikhail',
} as const

const fabric: SignatureRow = {
  signatureId: 's1',
  check: 'engine.fabric-drop',
  state: 'live',
  origin: 'operator',
  stateChangedAt: '2026-11-01T10:00:00Z',
  stateChangedBy: 'ada',
  createdAt: '2026-10-30T10:00:00Z',
  createdBy: 'mikhail',
  newest: 2,
  inEffect: 2,
  version: { ...version, outcomes: [...version.outcomes], channels: [...version.channels], checks: [...version.checks], counts: { ...version.counts } },
  estimate: 80,
  medianLeadSeconds: 660,
  leads: 4,
  lastFiredAt: '2026-12-04T14:02:00Z',
  notEvaluated: [{ cluster: 'edge', name: 'edge-01', state: 'no-object', reason: 'no object it applies to', checkedAt: '2026-12-04T14:00:00Z' }],
  tells: { named: true, told: [{ id: 'c1', name: '#ops-early-warnings', kind: 'slack', earlyWarnings: true }], nobody: false },
}
const target: SignatureRow = {
  ...fabric,
  signatureId: 's2',
  check: 'target.not-scraped',
  origin: 'builtin',
  version: { ...fabric.version, metric: undefined, detector: 'target-not-scraped', likelihood: null, appliesKind: undefined, appliesSelector: undefined },
  estimate: null,
  medianLeadSeconds: null,
  notEvaluated: [],
}
const spill: SignatureRow = { ...fabric, signatureId: 's3', check: 'engine.spill-rate', state: 'retired', origin: 'suggested', originCase: 'C-41' }
const detail: SignatureDetail = {
  ...fabric,
  text: { ...fabric.version, form: 'id: engine.fabric-drop\n' },
  versions: [
    { number: 2, createdAt: '2026-10-31T10:00:00Z', inEffect: true },
    { number: 1, createdAt: '2026-10-30T10:00:00Z' },
  ],
  backtests: [
    {
      backtestId: 'b',
      version: 2,
      cluster: 'local',
      clusterName: 'lakehouse-prod',
      state: 'done',
      from: '2026-10-15T10:00:00Z',
      to: '2026-10-30T10:00:00Z',
      fired: 6,
      duringChange: 1,
      followed: 4,
      medianLeadSeconds: 660,
      startedAt: '2026-10-30T10:00:00Z',
    },
  ],
  mayChange: true,
  canBacktest: true,
}

const calls: string[] = []
vi.mock('../../lib/signatures', async (original) => ({
  ...(await original<typeof import('../../lib/signatures')>()),
  fetchSignatures: () => Promise.resolve({ signatures: [fabric, target, spill], mayChange: true }),
  fetchSignature: (id: string) => {
    calls.push('get ' + id)
    return Promise.resolve(detail)
  },
  fetchFirings: () =>
    Promise.resolve({
      firings: [
        {
          alertHistoryId: 'f1',
          groupId: 'f1',
          version: 2,
          cluster: 'local',
          objectKind: 'Pod',
          namespace: 'lakehouse',
          name: 'engine-executor-1',
          began: '2026-11-28T03:41:00Z',
          pilot: false,
          raised: true,
          duringChange: false,
          holdsUntil: '2026-11-28T04:11:00Z',
          outcomeDueAt: '2026-11-28T04:01:00Z',
          result: 'followed',
          outcomeSeenKind: 'restarted',
          outcomeSeenAt: '2026-11-28T03:50:00Z',
          caseKey: 'C-47',
        },
      ],
      hidden: 1,
      clusters: [],
    }),
}))

const admin: Me = { mode: 'oidc', user: { subject: 's', username: 'ann' }, admin: true, roles: ['superAdmin'], method: 'oidc', sessionIdleSeconds: 0 }
const viewer: Me = { ...admin, admin: false, roles: ['viewer'] }

function show(hash: string, me: Me) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  return render(<Signatures route={parseHash(hash)} me={me} now={new Date('2026-12-04T14:09:00Z').getTime()} onToast={() => undefined} clusters={[{ id: 'local', name: 'lakehouse-prod' }]} />)
}

// jsdom has no scrollTo on elements; the drawer scrolls its body to the top.
Element.prototype.scrollTo = () => {}

afterEach(() => {
  cleanup()
  calls.length = 0
})

describe('Observability › Signatures', () => {
  it('lists the signatures as drawn, retired ones behind their filter', async () => {
    show('#/observability/signatures', admin)
    const rows = await screen.findAllByTestId('signature-row')
    expect(rows.map((r) => r.getAttribute('data-check'))).toEqual(['engine.fabric-drop', 'target.not-scraped'])
    const row = rows[0]!
    expect(row.textContent).toContain('fabric_connection_drops_total')
    expect(row.textContent).toContain('StatefulSets labelled app.kubernetes.io/component=executor')
    expect(row.textContent).toContain('A change from a constant')
    expect(row.querySelector('[data-testid=signature-not-evaluated]')!.textContent).toBe('not evaluated on edge-01: no object it applies to')
    expect(row.querySelector('[data-testid=signature-counts]')!.textContent).toBe('4 · 1 · 2')
    expect(row.querySelector('[data-testid=signature-estimate]')!.textContent).toBe('80%')
    expect(row.textContent).toContain('11m')
    expect(rows[1]!.textContent).toContain('up')
    expect(rows[1]!.textContent).toContain('No data')
    expect(rows[1]!.textContent).toContain('Built in')
    expect(screen.getByTestId('signature-new')).toBeTruthy()
    const retired = document.querySelector('[data-testid=signature-state-filter][data-state=retired]')!
    expect(retired.textContent).toContain('1')
  })

  it('shows a Viewer no New signature', async () => {
    show('#/observability/signatures', viewer)
    await screen.findAllByTestId('signature-row')
    expect(screen.queryByTestId('signature-new')).toBeNull()
  })

  it('opens a signature’s page: its numbers, score, checks and firings, and what a SuperAdmin may do', async () => {
    show('#/observability/signatures?open=s1', admin)
    const page = await screen.findByTestId('signature-page')
    await waitFor(() => expect(page.getAttribute('data-state')).toBe('live'))
    expect(calls).toEqual(['get s1'])
    expect(screen.getByTestId('backtest-fired').textContent).toContain('6')
    expect(screen.getByTestId('backtest-followed').textContent).toContain('4 of 5')
    expect(screen.getByTestId('backtest-lead').textContent).toContain('11 min')
    expect(screen.getByTestId('signature-backtest-selector').textContent).toContain('app.kubernetes.io/component=executor')
    expect(screen.getByTestId('signature-score').textContent).toBe('Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80% · median warning 11 minutes')
    expect(screen.getByTestId('signature-tells').textContent).toContain('Slack #ops-early-warnings')
    const firing = await screen.findByTestId('signature-firing')
    expect(firing.textContent).toContain('restarted after 9 minutes')
    expect(firing.textContent).toContain('C-47')
    expect(screen.getByTestId('signature-firings-hidden').textContent).toBe('1 firing is on objects you may not see.')
    // Live with nothing newer, its newest version backtested: Draft, Test and Pilot are offered, Live is not.
    expect([...document.querySelectorAll('[data-testid=signature-to]')].map((b) => b.getAttribute('data-to'))).toEqual(['draft', 'test', 'pilot'])
    fireEvent.click(screen.getByTestId('signature-retire'))
    expect(screen.getByTestId('signature-move').textContent).toContain('Move engine.fabric-drop to Retired?')
    fireEvent.click(screen.getByTestId('signature-edit'))
    expect((screen.getByTestId('signature-form') as HTMLTextAreaElement).value).toBe('id: engine.fabric-drop\n')
  })
})
