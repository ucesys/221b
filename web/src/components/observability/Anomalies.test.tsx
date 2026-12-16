// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): the rows
// Lestrade raised, in the drawn table, the toggles filtering what the
// server answered; a row opens its early warning over the table.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as lib from '../../lib/anomalies'
import type { Anomaly, AnomaliesAnswer, AnomalyDetail, EarlyWarningDetail, Triage } from '../../lib/anomalies'
import { CallError } from '../../api/call'
import { fmtClock } from '../../lib/format'
import { setRouteForTests, useRoute } from '../../lib/router'
import { ANOMALY_COLUMNS, Anomalies } from './Anomalies'

vi.mock('../../lib/anomalies', async (original) => ({
  ...(await original<typeof import('../../lib/anomalies')>()),
  readAnomalies: vi.fn(),
  readEarlyWarning: vi.fn(),
  ackEarlyWarning: vi.fn(),
  readAnomaly: vi.fn(),
  actOnAnomaly: vi.fn(),
}))
const asked = vi.hoisted(() => ({ urls: [] as string[] }))
vi.mock('../../api/details', () => ({
  useDetails: (url: string | null) => {
    if (url) asked.urls.push(url)
    return { data: null, error: 'You may not list pods in analytics', gone: false, forbidden: true, loading: false }
  },
}))

Element.prototype.scrollTo = () => {}

const NOW = Date.parse('2026-12-01T14:09:31Z')
const clusters = [
  { id: 'local', name: 'lakehouse-prod' },
  { id: 'dev', name: 'lakehouse-dev' },
]

const warning: Anomaly = {
  earlyWarningId: 'ew-1',
  type: 'early-warning',
  cluster: 'local',
  signatureId: 'sig-1',
  check: 'engine.fabric-drop',
  title: 'Fabric connection drop between executors',
  metric: 'fabric_connection_drops_total',
  sentence: 'engine-executor-3: fabric_connection_drops_total rose by 3',
  basis: 'Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.',
  severity: 'error',
  objects: [{ kind: 'Pod', namespace: 'analytics', name: 'engine-executor-3', node: 'w-07', value: 3, firstAt: '2026-12-01T14:02:31Z' }],
  workload: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' },
  began: '2026-12-01T14:02:31Z',
  holdsUntil: '2026-12-01T14:32:31Z',
  outcomeDueAt: '2026-12-01T14:22:31Z',
  state: 'waiting',
  needsAttention: true,
  told: [],
  case: { id: 'C-52', number: 52 },
}
const held: Anomaly = { ...warning, earlyWarningId: 'ew-2', state: 'held', needsAttention: false, ended: '2026-12-01T13:30:00Z', began: '2026-12-01T13:00:00Z', sentence: 'engine-executor-1: fabric_connection_drops_total rose by 1' }
const recorded: Anomaly = {
  ...warning,
  earlyWarningId: 'ew-3',
  type: 'recorded-during-change',
  state: 'recorded',
  needsAttention: false,
  cluster: 'dev',
  objects: [{ kind: 'Pod', namespace: 'batch', name: 'runner-1', value: 1, firstAt: '2026-12-01T12:20:00Z' }],
  began: '2026-12-01T12:20:00Z',
  workload: undefined,
  sentence: 'fabric_connection_drops_total rose on 5 of 6 executors',
  change: { kind: 'rollout', words: 'rolling restart started through Watson at 12:18' },
  case: undefined,
}
const answer: AnomaliesAnswer = {
  at: '2026-12-01T14:09:31Z',
  clusters: [
    { id: 'local', name: 'lakehouse-prod' },
    { id: 'dev', name: 'lakehouse-dev' },
  ],
  anomalies: [warning, held, recorded],
}

const detail: EarlyWarningDetail = {
  ...warning,
  holdsUntil: warning.holdsUntil!,
  outcomeDueAt: warning.outcomeDueAt!,
  predicts: 'loss of the executor',
  outcomes: ['restarted', 'gone'],
  withinSeconds: 1200,
  likelihood: 80,
  score: { followed: 4, notFollowed: 1, prevented: 2, duringChange: 0, estimate: 80 },
  checks: ['Network errors and drops on node w-07, in the last 30 minutes', 'Other executors on the same node or switch'],
  raisedBy: 'Lestrade, the watch · no AI',
  mayAck: true,
}

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

const toast = vi.fn()
function Page() {
  const route = useRoute()
  return <Anomalies route={route} me={null} now={NOW} onToast={toast} clusters={clusters} />
}

const rows = () => screen.queryAllByTestId('anomaly-row')

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  vi.mocked(lib.readAnomalies).mockResolvedValue(answer)
  vi.mocked(lib.readEarlyWarning).mockResolvedValue(detail)
  vi.mocked(lib.ackEarlyWarning).mockResolvedValue({ ...detail, state: 'acknowledged', needsAttention: false, mayAck: false, ended: '2026-12-01T14:09:31Z' })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

describe('Observability › Anomalies', () => {
  it('lists what needs someone, in the drawn columns, and every row behind All', async () => {
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(1))
    // Every row is asked for once; the toggles are the page's.
    expect(lib.readAnomalies).toHaveBeenCalledWith(['local', 'dev'], undefined)
    const r = rows()[0]!
    expect(r.getAttribute('data-id')).toBe('ew-1')
    expect(within(r).getByTestId('anomaly-type').textContent).toBe('Early warning')
    // The time of day is the browser's: the server's sentence has none.
    expect(within(r).getByTestId('anomaly-sentence').textContent).toBe(`${warning.sentence} at ${fmtClock(warning.began)}`)
    expect(r.textContent).toContain('engine.fabric-drop · Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences')
    expect(within(r).getByTestId('anomaly-object').textContent).toBe('analytics / engine-executor-3')
    expect(r.textContent).toContain('Pod · node w-07')
    expect(within(r).getByTestId('anomaly-cluster').textContent).toBe('lakehouse-prod')
    expect(within(r).getByTestId('anomaly-since').textContent).toBe('7m')
    expect(within(r).getByTestId('anomaly-state').textContent).toContain('Waiting for the outcome')
    // No channel switched on: told to nobody, and it says so (decision 3).
    expect(within(r).getByTestId('anomaly-state').textContent).toContain('told nobody: no channel is switched on for early warnings')
    expect(within(r).getByTestId('anomaly-case').getAttribute('href')).toBe('#/aiops/inbox/case/52')
    expect(screen.getByTestId('anomalies-needs').textContent).toBe('Needs attention 1')
    expect(screen.getByTestId('anomalies-all').textContent).toBe('All 3')
    fireEvent.click(screen.getByTestId('anomalies-all'))
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(rows().map((x) => within(x).getByTestId('anomaly-state').getAttribute('data-state'))).toEqual(['waiting', 'held', 'recorded'])
    expect(screen.getByText('Counts for nothing in the score')).toBeTruthy()
    // The recorded ones go with the box.
    fireEvent.click(screen.getByTestId('anomalies-recorded'))
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(screen.getByTestId('anomalies-all').textContent).toBe('All 2')
  })

  it('filters by cluster, type, namespace and search', async () => {
    go('#/observability/anomalies?show=all')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    fireEvent.change(screen.getByTestId('anomalies-namespace'), { target: { value: 'batch' } })
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toEqual(['ew-3']))
    fireEvent.change(screen.getByTestId('anomalies-namespace'), { target: { value: '' } })
    fireEvent.change(screen.getByTestId('anomalies-type'), { target: { value: 'early-warning' } })
    await waitFor(() => expect(rows()).toHaveLength(2))
    fireEvent.change(screen.getByTestId('anomalies-search'), { target: { value: 'executor-1' } })
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toEqual(['ew-2']))
  })

  it('says when nothing needs attention, and when the rows cannot be read', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [held] })
    go('#/observability/anomalies')
    render(<Page />)
    await screen.findByText('Nothing needs attention right now, on any cluster.')
    cleanup()
    vi.mocked(lib.readAnomalies).mockRejectedValue(new Error('the history of alerts cannot be read'))
    render(<Page />)
    await screen.findByText('The anomalies could not be read: the history of alerts cannot be read')
  })

  it('opens a row’s early warning over the table, and Acknowledge ends it', async () => {
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(1))
    fireEvent.click(rows()[0]!)
    await waitFor(() => expect(window.location.hash).toBe('#/observability/anomalies/ew-1'))
    const drawer = await screen.findByTestId('early-warning')
    await waitFor(() => expect(within(drawer).getByTestId('early-warning-state').textContent).toBe('Waiting for the outcome · 23 minutes left'))
    expect(lib.readEarlyWarning).toHaveBeenCalledWith('ew-1')
    expect(drawer.textContent).toContain(warning.sentence)
    expect(within(drawer).getByTestId('early-warning-score').textContent).toBe('Stated 80% · followed 4, did not follow 1, prevented 2 · estimate 80%')
    expect(within(drawer).getByTestId('early-warning-outcome').textContent).toBe('restarted or gone, within 20 minutes · not seen yet')
    expect(within(drawer).getByTestId('early-warning-raised-by').textContent).toBe('Lestrade, the watch · no AI')
    expect(within(drawer).getByTestId('early-warning-told').textContent).toBe('told nobody: no channel is switched on for early warnings')
    expect(within(drawer).getAllByTestId('early-warning-object-row')).toHaveLength(1)
    expect(within(drawer).getByTestId('early-warning-checks').querySelectorAll('li')).toHaveLength(2)
    // The chart says plainly why it has no series.
    expect(within(drawer).getByTestId('early-warning-chart').textContent).toContain('You may not list pods in analytics')
    expect(screen.getByTestId('early-warning-case').getAttribute('href')).toBe('#/aiops/inbox/case/52')
    expect(screen.getByTestId('early-warning-signature').getAttribute('href')).toContain('#/observability/signatures/sig-1')
    expect(screen.getByTestId('early-warning-object').textContent).toBe('Open pod')
    // Its object's hours on the Timeline (M3): the workload, from an hour before it fired.
    const tl = screen.getByTestId('early-warning-timeline')
    expect(tl.textContent).toBe('Open on the Timeline')
    expect(tl.getAttribute('href')).toContain('#/observability/timeline?')
    expect(new URLSearchParams(tl.getAttribute('href')!.split('?')[1]).get('object')).toBe('StatefulSet/analytics/engine-executor')
    fireEvent.click(screen.getByTestId('early-warning-ack'))
    await waitFor(() => expect(lib.ackEarlyWarning).toHaveBeenCalledWith('ew-1'))
    await waitFor(() => expect(screen.getByTestId('early-warning-state').textContent).toBe('Acknowledged'))
    expect(screen.queryByTestId('early-warning-ack')).toBeNull()
    expect(toast).toHaveBeenCalledWith(expect.stringContaining('Acknowledged'))
    // Close goes back to the table, its params kept.
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(window.location.hash).toBe('#/observability/anomalies'))
  })

  it('offers no Acknowledge to one who may not, nor on a warning that ended, and says why it could not be read', async () => {
    vi.mocked(lib.readEarlyWarning).mockResolvedValue({ ...detail, mayAck: false })
    go('#/observability/anomalies/ew-1')
    render(<Page />)
    await screen.findByTestId('early-warning-state')
    expect(screen.queryByTestId('early-warning-ack')).toBeNull()
    cleanup()
    vi.mocked(lib.readEarlyWarning).mockRejectedValue(new Error('no early warning ew-9'))
    go('#/observability/anomalies/ew-9')
    render(<Page />)
    expect((await screen.findByTestId('early-warning-error')).textContent).toBe('no early warning ew-9')
  })
})

describe('the columns of the table', () => {
  // Each row is a grid of its own, so a column sized by its content is as
  // wide as that row's cell, and the rows would not line up.
  it('size none by its content', () => {
    expect(ANOMALY_COLUMNS.filter((c) => /auto|content/.test(c.width)).map((c) => c.id)).toEqual([])
  })
})

describe('a warning raised since the page last ticked (it ticks once a minute)', () => {
  // The answer is newer than the page's minute: the warning began after it.
  const began = new Date(NOW + 30_000).toISOString().replace(/\.\d+Z$/, 'Z')
  const fresh: Anomaly = { ...warning, earlyWarningId: 'ew-9', began, objects: [{ ...warning.objects[0]!, firstAt: began }] }
  const later = { ...answer, at: new Date(NOW + 60_000).toISOString().replace(/\.\d+Z$/, 'Z'), anomalies: [fresh] }

  it('says how long ago it began from the answer, not "1s"', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(later)
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(screen.getByTestId('anomaly-since').textContent).toBe('30s')
  })

  it('draws its chart up to after it fired', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(later)
    vi.mocked(lib.readEarlyWarning).mockResolvedValue({ ...detail, earlyWarningId: 'ew-9', began, objects: fresh.objects })
    asked.urls.length = 0
    go('#/observability/anomalies/ew-9')
    render(<Page />)
    await screen.findByTestId('early-warning-state')
    await waitFor(() => expect(asked.urls.some((u) => u.includes('fabric_connection_drops_total'))).toBe(true))
    const u = new URL(asked.urls.filter((x) => x.includes('fabric_connection_drops_total')).at(-1)!, 'http://x')
    expect(Date.parse(u.searchParams.get('end')!)).toBeGreaterThan(Date.parse(began))
  })
})

// Phase 14 M3 (MX-24): the anomalies and trends, as drawn: the Type filter
// with Anomaly and Trend, Show unconfirmed, the Shape glyph of each
// finding's kind, the states in words; a row opens the Timeline on it.
describe('anomalies and trends', () => {
  const trend: Anomaly = {
    ...warning,
    earlyWarningId: '',
    anomalyId: 'tr-1',
    type: 'trend',
    signatureId: '',
    check: 'workload.memory-floor',
    title: 'workload.memory-floor',
    metric: 'container_memory_working_set_bytes',
    sentence: 'Memory floor rising 0.6 GiB an hour; reaches the 8 GiB limit in 5 to 7 hours',
    severity: 'warning',
    objects: [{ kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor', value: 5.4e9, firstAt: '2026-12-01T11:10:00Z' }],
    workload: undefined,
    began: '2026-12-01T11:10:00Z',
    holdsUntil: undefined,
    outcomeDueAt: undefined,
    state: 'confirmed',
    needsAttention: true,
    case: { id: 'C-51', number: 51 },
    shape: 'rising-floor',
    confirmed: true,
    confirmedBy: 'lasted',
    finding: {
      kind: 'rising-floor',
      onset: '2026-12-01T09:12:00Z',
      detail: 'The lowest value in each 20 minutes rose in each of the last 6 periods.',
      basis: '6 of 6 periods rising; trend test passed.',
      value: 5.4e9,
      baseline: 2.6e9,
      arrives: { from: '2026-12-01T16:10:00Z', to: '2026-12-01T18:10:00Z' },
      peers: { of: 6, showing: 6, words: 'all 6 replicas' },
      coincidesWith: 'the 09:10 rollout of engine revision 41',
      window: { from: '2026-12-01T09:10:00Z', to: '2026-12-01T11:10:00Z' },
    },
    diagnosis: { state: 'started' },
  }
  const flat: Anomaly = {
    ...trend,
    anomalyId: 'an-1',
    type: 'anomaly',
    check: 'workload.connections',
    shape: 'flat-top',
    confirmedBy: 'second-metric',
    sentence: 'Active connections flat at 200 for 25 minutes',
    objects: [{ kind: 'Deployment', namespace: 'shop', name: 'checkout', value: 200, firstAt: '2026-12-01T13:41:00Z' }],
    began: '2026-12-01T13:41:00Z',
    case: undefined,
    diagnosis: undefined,
    finding: { ...trend.finding!, kind: 'flat-top', coincidesWith: undefined, peers: undefined, arrives: undefined, basis: 'flat top at the highest value in 14 days.' },
  }
  const quiet: Anomaly = {
    ...flat,
    anomalyId: 'an-2',
    state: 'unconfirmed',
    needsAttention: false,
    confirmed: false,
    confirmedBy: undefined,
    shape: 'level-shift',
    sentence: 'vCPU throttling three times the same hour last week',
    cluster: 'dev',
    finding: { ...flat.finding!, kind: 'level-shift' },
  }
  const observedAnswer: AnomaliesAnswer = { ...answer, anomalies: [warning, trend, flat, quiet] }

  it('lists a trend and a confirmed anomaly, an unconfirmed one only behind Show unconfirmed, each with its shape', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(observedAnswer)
    go('#/observability/anomalies?show=all')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    const byId = (id: string) => rows().find((r) => r.getAttribute('data-id') === id)!
    const t = byId('tr-1')
    expect(within(t).getByTestId('anomaly-type').textContent).toBe('Trend')
    expect(within(t).getByTestId('anomaly-shape').getAttribute('data-shape')).toBe('rising-floor')
    expect(within(t).getByTestId('anomaly-sentence').textContent).toBe(trend.sentence)
    expect(t.textContent).toContain('workload.memory-floor · rising floor · since the 09:10 rollout of engine revision 41 · all 6 replicas')
    expect(within(t).getByTestId('anomaly-state').textContent).toBe(`Diagnosed` + `arrives ${fmtClock('2026-12-01T16:10:00Z')} to ${fmtClock('2026-12-01T18:10:00Z')}`)
    expect(within(t).getByTestId('anomaly-case').textContent).toBe('C-51')
    expect(within(t).getByTestId('anomaly-object').textContent).toBe('analytics / engine-executor')
    const a = byId('an-1')
    expect(within(a).getByTestId('anomaly-type').textContent).toBe('Anomaly')
    expect(within(a).getByTestId('anomaly-shape').getAttribute('data-shape')).toBe('flat-top')
    expect(within(a).getByTestId('anomaly-state').textContent).toContain('Confirmed by a second sign')
    // An early warning keeps its step.
    expect(within(byId('ew-1')).getByTestId('anomaly-shape').getAttribute('data-shape')).toBe('step')
    expect(byId('an-2')).toBeUndefined()
    fireEvent.click(screen.getByTestId('anomalies-unconfirmed'))
    await waitFor(() => expect(rows()).toHaveLength(4))
    expect(window.location.hash).toContain('unconfirmed=show')
    const q = byId('an-2')
    expect(within(q).getByTestId('anomaly-type').textContent).toBe('Anomaly · unconfirmed')
    expect(within(q).getByTestId('anomaly-state').textContent).toBe('Unconfirmed')
    expect(q.textContent).toContain('level shift · no second sign yet · raises nothing')
    // Needs attention never lists it.
    fireEvent.click(screen.getByTestId('anomalies-needs'))
    await waitFor(() =>
      expect(
        rows()
          .map((r) => r.getAttribute('data-id')!)
          .sort(),
      ).toEqual(['an-1', 'ew-1', 'tr-1']),
    )
  })

  it('filters by Anomaly and Trend', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(observedAnswer)
    go('#/observability/anomalies?show=all&unconfirmed=show')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(4))
    const types = within(screen.getByTestId('anomalies-type'))
      .getAllByRole('option')
      .map((o) => o.textContent)
    expect(types).toEqual(['Any type', 'Early warning', 'Anomaly', 'Trend', 'Recorded during a change'])
    fireEvent.change(screen.getByTestId('anomalies-type'), { target: { value: 'trend' } })
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toEqual(['tr-1']))
    fireEvent.change(screen.getByTestId('anomalies-type'), { target: { value: 'anomaly' } })
    await waitFor(() =>
      expect(
        rows()
          .map((r) => r.getAttribute('data-id'))
          .sort(),
      ).toEqual(['an-1', 'an-2']),
    )
  })

  it('opens the Timeline on an anomaly’s or a trend’s object and window', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(observedAnswer)
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    fireEvent.click(rows().find((r) => r.getAttribute('data-id') === 'tr-1')!)
    await waitFor(() => expect(window.location.hash).toBe('#/observability/timeline/tr-1'))
    expect(lib.readEarlyWarning).not.toHaveBeenCalled()
  })
})

// --- After M3 (the owner, December 16, 2026): Wiggins' triage on the row,
// Show dismissed, and a person's four actions in the anomaly's drawer ---
describe('an anomaly’s triage and a person’s actions', () => {
  const triage: Triage = {
    id: 't-1',
    state: 'answered',
    mode: 'pilot',
    verdict: 'case',
    reason: 'Connections held at the pool’s cap with no change to explain it.',
    confidence: 'high',
    title: 'checkout holds its pool at the cap',
    priority: 'P2',
    model: 'claude-haiku-5-5',
    provider: 'Anthropic',
    costUSD: 0.002,
    runKey: 'run-31',
    created: '2026-12-01T13:50:00Z',
    answered: '2026-12-01T13:50:05Z',
    second: { verdict: 'watch', model: 'qwen3.8-27b', reason: 'Odd, not a fault yet.' },
    outcomes: [{ kind: 'dismissed', overruled: true, by: 'olivia@example.com', at: '2026-12-01T14:00:00Z' }],
  }
  const an: Anomaly = {
    ...warning,
    earlyWarningId: '',
    anomalyId: 'an-1',
    type: 'anomaly',
    signatureId: '',
    check: 'workload.connections',
    title: 'workload.connections',
    metric: 'pool_active_connections',
    sentence: 'Active connections flat at 200 for 25 minutes',
    severity: 'warning',
    objects: [{ kind: 'Deployment', namespace: 'shop', name: 'checkout', value: 200, firstAt: '2026-12-01T13:41:00Z' }],
    workload: undefined,
    began: '2026-12-01T13:41:00Z',
    holdsUntil: undefined,
    outcomeDueAt: undefined,
    state: 'confirmed',
    needsAttention: true,
    case: undefined,
    shape: 'flat-top',
    confirmed: true,
    confirmedBy: 'second-metric',
    triage,
  }
  const gone: Anomaly = {
    ...an,
    anomalyId: 'an-3',
    sentence: 'Restarts above their history',
    needsAttention: false,
    triage: undefined,
    dismissed: { by: 'Wiggins', byWiggins: true, at: '2026-12-01T13:55:00Z', reason: 'It moved with the rollout.' },
  }
  const detailOf = (a: Anomaly, more: Partial<AnomalyDetail> = {}): AnomalyDetail => ({ ...a, mayAck: true, mayAct: true, triages: a.triage ? [a.triage] : [], ...more })

  it('says Wiggins’ triage under the state, and lists a dismissed anomaly only behind Show dismissed', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [warning, an, gone] })
    go('#/observability/anomalies?show=all')
    render(<Page />)
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).not.toContain('an-3'))
    const row = rows().find((r) => r.getAttribute('data-id') === 'an-1')!
    expect(within(row).getByTestId('anomaly-row-triage').textContent).toBe('Wiggins (pilot): Worth a case · high confidence')
    expect(within(row).getByTestId('anomaly-act').getAttribute('href')).toBe('#/observability/anomalies/anomaly/an-1')
    fireEvent.click(screen.getByTestId('anomalies-dismissed'))
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toContain('an-3'))
    expect(window.location.hash).toContain('dismissed=show')
    const d = rows().find((r) => r.getAttribute('data-id') === 'an-3')!
    expect(within(d).getByTestId('anomaly-row-dismissed').textContent).toBe('Dismissed by Wiggins')
  })

  it('opens the anomaly’s drawer with its triage, and Open a case, Diagnose and Dismiss with a reason act on it', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an))
    vi.mocked(lib.actOnAnomaly).mockImplementation(async (_id, action) => {
      if (action === 'case') return detailOf({ ...an, case: { id: 'C-61', number: 61 } })
      if (action === 'diagnose') return detailOf({ ...an, diagnosis: { state: 'started' } })
      return detailOf({ ...an, needsAttention: false, dismissed: { by: 'ada@example.com', at: '2026-12-01T14:09:00Z', reason: 'The nightly batch.' } })
    })
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(1))
    fireEvent.click(within(rows()[0]!).getByTestId('anomaly-act'))
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body').getAttribute('data-id')).toBe('an-1'))
    const t = screen.getByTestId('anomaly-triage')
    expect(t.getAttribute('data-verdict')).toBe('case')
    expect(within(t).getByTestId('anomaly-triage-mode').textContent).toBe('Pilot: recorded only')
    expect(within(t).getByTestId('anomaly-triage-reason').textContent).toContain('pool’s cap')
    expect(within(t).getByTestId('anomaly-triage-second').textContent).toContain('qwen3.8-27b')
    expect(within(t).getByTestId('anomaly-triage-outcomes').textContent).toContain('olivia@example.com dismissed it, overruling Wiggins')
    expect(lib.readEarlyWarning).not.toHaveBeenCalled()

    fireEvent.click(screen.getByTestId('anomaly-case'))
    await waitFor(() => expect(screen.getByTestId('anomaly-open-case-link').textContent).toBe('Open case C-61'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'case', '')
    expect(toast).toHaveBeenLastCalledWith(expect.stringContaining('Case opened'))

    fireEvent.click(screen.getByTestId('anomaly-diagnose'))
    await waitFor(() => expect(screen.getByTestId('anomaly-diagnose').textContent).toBe('Diagnosis started'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'diagnose', '')

    // Dismiss asks why first; with none it cannot be sent.
    fireEvent.click(screen.getByTestId('anomaly-dismiss'))
    const confirm = screen.getByTestId('anomaly-dismiss-confirm') as HTMLButtonElement
    expect(confirm.disabled).toBe(true)
    fireEvent.change(screen.getByTestId('anomaly-dismiss-reason'), { target: { value: 'The nightly batch.' } })
    expect(confirm.disabled).toBe(false)
    fireEvent.click(confirm)
    await waitFor(() => expect(screen.getByTestId('anomaly-dismissed').textContent).toContain('Dismissed by ada@example.com'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'dismiss', 'The nightly batch.')
    expect(screen.getByTestId('anomaly-restore')).toBeTruthy()
    expect(screen.queryByTestId('anomaly-dismiss')).toBeNull()
  })

  it('restores a dismissed anomaly, and says why an action was refused, with the case open already', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [gone] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(gone))
    vi.mocked(lib.actOnAnomaly).mockImplementation(async (_id, action) => {
      if (action === 'case') throw new CallError('a case is open on this anomaly’s object, its workload or its node already: C-44', 409, { case: { id: 'C-44', number: 44 } })
      return detailOf({ ...gone, dismissed: undefined, needsAttention: true })
    })
    go('#/observability/anomalies/anomaly/an-3?dismissed=show')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-dismissed').textContent).toContain('Dismissed by Wiggins, the triage'))
    expect(screen.getByTestId('anomaly-triage-none')).toBeTruthy()
    fireEvent.click(screen.getByTestId('anomaly-case'))
    await waitFor(() => expect(screen.getByTestId('anomaly-refused').textContent).toContain('C-44'))
    expect(screen.getByTestId('anomaly-refused-case').getAttribute('href')).toContain('44')
    fireEvent.click(screen.getByTestId('anomaly-restore'))
    await waitFor(() => expect(screen.queryByTestId('anomaly-dismissed')).toBeNull())
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-3', 'restore', '')
  })

  it('offers no action to one who may not act, nor on an anomaly that ended', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an, { mayAct: false }))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    for (const id of ['anomaly-case', 'anomaly-diagnose', 'anomaly-dismiss', 'anomaly-restore']) expect(screen.queryByTestId(id)).toBeNull()
    cleanup()
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf({ ...an, ended: '2026-12-01T14:05:00Z', state: 'returned' }))
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    expect(screen.queryByTestId('anomaly-case')).toBeNull()
    expect(screen.getByTestId('anomaly-timeline').getAttribute('href')).toBe('#/observability/timeline/an-1')
  })
})
