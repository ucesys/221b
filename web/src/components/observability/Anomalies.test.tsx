// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): the rows
// Lestrade raised, in the drawn table, the toggles filtering what the
// server answered; a row opens its early warning over the table.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as lib from '../../lib/anomalies'
import type { Anomaly, AnomaliesAnswer, AnomalyChart, AnomalyDetail, EarlyWarningDetail, Triage } from '../../lib/anomalies'
import { CallError } from '../../api/call'
import { fmtClock } from '../../lib/format'
import { setRouteForTests, useRoute } from '../../lib/router'
import { onShowToast, type ToastMessage } from '../../lib/toast'
import { ANOMALY_COLUMNS, Anomalies } from './Anomalies'

vi.mock('../../lib/anomalies', async (original) => ({
  ...(await original<typeof import('../../lib/anomalies')>()),
  readAnomalies: vi.fn(),
  readEarlyWarning: vi.fn(),
  ackEarlyWarning: vi.fn(),
  readAnomaly: vi.fn(),
  readAnomalyChart: vi.fn(),
  actOnAnomaly: vi.fn(),
}))
// The canvas is the browser's: here the chart records what it was given.
const drawn = vi.hoisted(() => [] as { series: { name: string; markArea?: { data: unknown }; markLine?: { data: unknown; label?: unknown } }[] }[])
vi.mock('../echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: (typeof drawn)[number]) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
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

const GiB = 1024 ** 3
const chartAnswer: AnomalyChart = {
  state: 'ready',
  metric: 'container_memory_working_set_bytes',
  line: 'the median across its pods',
  quantity: 'level',
  unit: 'bytes',
  window: { from: '2026-12-01T11:41:00Z', to: '2026-12-01T14:09:31Z' },
  onset: '2026-12-01T13:41:00Z',
  points: [
    [Date.parse('2026-12-01T12:00:00Z') / 1000, String(2 * GiB)],
    [Date.parse('2026-12-01T14:00:00Z') / 1000, String(3 * GiB)],
  ],
  usual: { low: 1.5 * GiB, high: 2.5 * GiB, median: 2 * GiB, kind: 'oscillating', words: 'oscillating, from 14 days', historyStart: '2026-11-17T00:00:00Z', historyEnd: '2026-12-01T00:00:00Z' },
  limit: { value: 4 * GiB, text: 'the memory limit' },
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
  vi.mocked(lib.readAnomalyChart).mockResolvedValue(chartAnswer)
  drawn.length = 0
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
    // Its tag, Active, and what it says now (MX-70).
    expect(within(r).getByTestId('anomaly-phase').textContent).toBe('Active')
    expect(within(r).getByTestId('anomaly-state').textContent).toContain('Until ')
    // No channel switched on: told to nobody, and it says so (decision 3).
    expect(within(r).getByTestId('anomaly-state').textContent).toContain('told nobody')
    expect(within(r).getByTestId('anomaly-state').getAttribute('title')).toContain('Waiting for the outcome')
    expect(within(r).getByTestId('anomaly-state').getAttribute('title')).toContain('told nobody: no channel is switched on for early warnings')
    // Its case and its object open over the page (MX-57, MX-58).
    expect(within(r).getByTestId('anomaly-case').getAttribute('href')).toBe('#/observability/anomalies?peek=case%3A52')
    expect(within(r).getByTestId('anomaly-case').getAttribute('data-peek')).toBe('case:52')
    const pod = within(r).getByTestId('anomaly-object-name-link')
    expect(pod.getAttribute('href')).toBe('#/observability/anomalies?peek=pod%3Aanalytics%2Fengine-executor-3')
    expect(pod.getAttribute('data-peek')).toBe('pod:analytics/engine-executor-3')
    expect(pod.getAttribute('data-peek-cluster')).toBeNull()
    expect(screen.getByTestId('anomalies-needs').textContent).toBe('Needs attention 1')
    expect(screen.getByTestId('anomalies-all').textContent).toBe('All 3')
    fireEvent.click(screen.getByTestId('anomalies-all'))
    await waitFor(() => expect(rows()).toHaveLength(3))
    // An object of another cluster than the address's opens in its own: the page moves to it, the same.
    const other = within(rows()[2]!).getByTestId('anomaly-object-name-link')
    expect(other.getAttribute('href')).toBe('#/c/dev/observability/anomalies?show=all&peek=pod%3Abatch%2Frunner-1')
    expect(other.getAttribute('data-peek-cluster')).toBe('dev')
    // A click on it opens nothing else: the table's row stays closed.
    fireEvent.click(other)
    expect(screen.queryByTestId('early-warning')).toBeNull()
    expect(rows().map((x) => within(x).getByTestId('anomaly-state').getAttribute('data-state'))).toEqual(['waiting', 'held', 'recorded'])
    expect(rows().map((x) => within(x).getByTestId('anomaly-phase').textContent)).toEqual(['Active', 'Past', 'Active'])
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
    // Its case, its pod and the objects of the warning open over the page (MX-57, MX-58).
    expect(screen.getByTestId('early-warning-case').getAttribute('href')).toBe('#/observability/anomalies/ew-1?peek=case%3A52')
    expect(screen.getByTestId('early-warning-signature').getAttribute('href')).toContain('#/observability/signatures?open=sig-1')
    expect(screen.getByTestId('early-warning-object').textContent).toBe('Open pod')
    expect(screen.getByTestId('early-warning-object').getAttribute('href')).toBe('#/observability/anomalies/ew-1?peek=pod%3Aanalytics%2Fengine-executor-3')
    expect(within(drawer).getByTestId('early-warning-object-name-link').getAttribute('data-peek')).toBe('pod:analytics/engine-executor-3')
    expect(within(drawer).getByTestId('early-warning-object-node-link').getAttribute('data-peek')).toBe('node:w-07')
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
// finding's kind, the states in words; a row opens its drawer (MX-45).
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
    expect(t.textContent).toContain('workload.memory-floor · rising floor · since the 09:10 rollout of engine revision 41 · 6 of 6 pods')
    expect(within(t).getByTestId('anomaly-state').textContent).toMatch(/^ActiveArrives \S+( \S+)? to \S+ \S+$/)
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
    expect(within(q).getByTestId('anomaly-state').textContent).toBe('ActiveUnconfirmed')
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

  // MX-52: the Shape is the row's own series, as Lestrade kept it, not one sketch a kind.
  const sketched: Anomaly = {
    ...trend,
    sketch: {
      // 09:00 to 11:10, every 10 minutes: flat at 2.2 GB, then up to 5.4 GB.
      points: Array.from({ length: 14 }, (_, i) => [Date.parse('2026-12-01T09:00:00Z') / 1000 + i * 600, String(i < 2 ? 2.2e9 : 2.2e9 + (i - 1) * 0.25e9)] as [number, string]),
      usual: { low: 1.8e9, high: 2.6e9 },
    },
  }

  it("draws a row's own points: its line, its usual range as a band, a tick at its onset, named by its kind (MX-52)", async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [sketched, flat] })
    go('#/observability/anomalies?show=all')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(2))
    const t = rows().find((r) => r.getAttribute('data-id') === 'tr-1')!
    const svg = within(t).getByTestId('anomaly-shape')
    expect(svg.getAttribute('data-drawn')).toBe('points')
    expect(svg.getAttribute('data-shape')).toBe('rising-floor')
    // Its line: one vertex a point, the first at the left edge, the last at the right, rising.
    const xy = within(t)
      .getByTestId('anomaly-shape-line')
      .getAttribute('points')!
      .split(' ')
      .map((p) => {
        const [x = NaN, y = NaN] = p.split(',').map(Number)
        return { x, y }
      })
    expect(xy).toHaveLength(14)
    const none = { x: NaN, y: NaN }
    const [first = none, second = none] = xy
    const last = xy[13] ?? none
    expect(first.x).toBe(1)
    expect(last.x).toBe(71)
    expect(first.y).toBe(second.y)
    expect(last.y).toBeLessThan(first.y)
    // The usual range is a band behind it, from 2.6 GB down to 1.8 GB on the line's scale.
    const band = within(t).getByTestId('anomaly-shape-usual')
    const top = Number(band.getAttribute('y'))
    const bottom = top + Number(band.getAttribute('height'))
    expect(bottom).toBe(20)
    expect(top).toBeGreaterThan(last.y)
    expect(top).toBeLessThan(first.y)
    // The onset, 09:12, is a tick at its moment: 12 minutes of 130 across 70 pixels.
    const tick = within(t).getByTestId('anomaly-shape-onset')
    expect(Number(tick.getAttribute('x1'))).toBeCloseTo(1 + (12 / 130) * 70, 0)
    // The kind is its name, and in its tip.
    expect(within(t).getByRole('img', { name: 'rising floor' })).toBe(svg)
    expect(within(t).getByTestId('anomaly-shape-tip').getAttribute('title')).toMatch(/^Rising floor: its own values from .+ to .+; the band is its usual range; the tick its onset$/)
  })

  it("keeps its kind's sketch without points, and an early warning its step; the column still sorts by kind (MX-52)", async () => {
    const noRange: Anomaly = { ...sketched, anomalyId: 'tr-2', sketch: { points: sketched.sketch!.points } }
    const one: Anomaly = { ...sketched, anomalyId: 'tr-3', sketch: { points: sketched.sketch!.points.slice(0, 1) } }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [warning, flat, noRange, one] })
    go('#/observability/anomalies?show=all')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(4))
    const byId = (id: string) => rows().find((r) => r.getAttribute('data-id') === id)!
    const f = within(byId('an-1')).getByTestId('anomaly-shape')
    expect(f.getAttribute('data-drawn')).toBe('kind')
    expect(f.getAttribute('data-shape')).toBe('flat-top')
    expect(within(byId('an-1')).getByRole('img', { name: 'flat top' })).toBe(f)
    expect(within(byId('an-1')).getByTestId('anomaly-shape-tip').getAttribute('title')).toBe('Flat top, sketched: its drawer charts its values')
    expect(within(byId('an-1')).queryByTestId('anomaly-shape-line')).toBeNull()
    const w = within(byId('ew-1')).getByTestId('anomaly-shape')
    expect([w.getAttribute('data-drawn'), w.getAttribute('data-shape')]).toEqual(['kind', 'step'])
    // Points with no usual range draw no band; one point draws no line.
    expect(within(byId('tr-2')).getByTestId('anomaly-shape').getAttribute('data-drawn')).toBe('points')
    expect(within(byId('tr-2')).queryByTestId('anomaly-shape-usual')).toBeNull()
    expect(within(byId('tr-3')).getByTestId('anomaly-shape').getAttribute('data-drawn')).toBe('kind')
    // Sorted by the kind, points or none.
    const shape = ANOMALY_COLUMNS.find((c) => c.id === 'shape')!
    expect([sketched, flat, warning].map((a) => shape.sortValue({ a, clusterName: 'lakehouse-prod' }, NOW))).toEqual(['rising-floor', 'flat-top', ''])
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

  // MX-45 (the owner, December 17, 2026) changed decision 30 of M3: the row opened the Timeline.
  it('opens a trend’s drawer from its row, over the table, with the Timeline a link in both', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue(observedAnswer)
    vi.mocked(lib.readAnomaly).mockResolvedValue({ ...trend, mayAck: true, mayAct: true, triages: [], warnings: [] })
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    fireEvent.click(rows().find((r) => r.getAttribute('data-id') === 'tr-1')!)
    await waitFor(() => expect(window.location.hash).toBe('#/observability/anomalies/anomaly/tr-1'))
    expect(lib.readEarlyWarning).not.toHaveBeenCalled()
    const drawer = await screen.findByRole('dialog', { name: 'Trend' })
    expect((await within(drawer).findByTestId('anomaly-timeline')).getAttribute('href')).toBe('#/observability/timeline/tr-1')
    // A trend has no triage and no action of its own: its case and its diagnosis are the watch's.
    expect(within(drawer).queryByTestId('anomaly-triage-none')).toBeNull()
    expect(within(drawer).queryByTestId('anomaly-case')).toBeNull()
    // The rows carry the same link; an early warning's has none, its page has it.
    const link = (id: string) => within(rows().find((r) => r.getAttribute('data-id') === id)!).queryByTestId('anomaly-row-timeline')
    expect(link('tr-1')!.getAttribute('href')).toBe('#/observability/timeline/tr-1')
    expect(link('an-1')!.getAttribute('aria-label')).toBe('Timeline of shop / checkout')
    expect(link('ew-1')).toBeNull()
    // Close goes back to the table; so does its own row.
    fireEvent.click(within(drawer).getAllByRole('button', { name: 'Close' })[0]!)
    await waitFor(() => expect(window.location.hash).toBe('#/observability/anomalies'))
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
    expect(within(row).getByTestId('anomaly-row-triage').textContent).toBe('Wiggins: Worth a case · pilot')
    // Every word is in the cell's tip, and in the drawer the row opens.
    expect(within(row).getByTestId('anomaly-state').getAttribute('title')).toContain('Wiggins (pilot): Worth a case · high confidence: Connections held')
    expect(within(row).queryByTestId('anomaly-act')).toBeNull()
    fireEvent.click(screen.getByTestId('anomalies-dismissed'))
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toContain('an-3'))
    expect(window.location.hash).toContain('dismissed=show')
    const d = rows().find((r) => r.getAttribute('data-id') === 'an-3')!
    expect(within(d).getByTestId('anomaly-row-dismissed').textContent).toBe('Dismissed by Wiggins')
  })

  // MX-87 (the owner, December 22, 2026): a past anomaly rated high waits in Needs attention for a
  // person to decide (MX-70), so its drawer offers Open a case and Diagnose, not Dismiss alone.
  it('offers Open a case and Diagnose on an anomaly that ended (MX-87)', async () => {
    const past: Anomaly = { ...an, state: 'returned', ended: '2026-12-01T15:00:00Z', active: false, peakRisk: 'high', needsAttention: true, triage: undefined }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [past] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(past))
    vi.mocked(lib.actOnAnomaly).mockResolvedValue(detailOf({ ...past, case: { id: 'C-62', number: 62 } }))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body').getAttribute('data-id')).toBe('an-1'))
    expect(screen.getByTestId('anomaly-diagnose')).toBeTruthy()
    expect(screen.getByTestId('anomaly-dismiss')).toBeTruthy()
    fireEvent.click(screen.getByTestId('anomaly-case'))
    await waitFor(() => expect(screen.getByTestId('anomaly-open-case-link').textContent).toBe('Open case C-62'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'case', undefined)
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
    fireEvent.click(rows()[0]!)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body').getAttribute('data-id')).toBe('an-1'))
    const t = screen.getByTestId('anomaly-triage')
    expect(t.getAttribute('data-verdict')).toBe('case')
    expect(within(t).getByTestId('anomaly-triage-mode').textContent).toBe('Pilot: recorded only')
    expect(within(t).getByTestId('anomaly-triage-reason').textContent).toContain('pool’s cap')
    expect(within(t).getByTestId('anomaly-triage-second').textContent).toContain('qwen3.8-27b')
    expect(within(t).getByTestId('anomaly-triage-outcomes').textContent).toContain('olivia@example.com dismissed it, overruling Wiggins')
    expect(lib.readEarlyWarning).not.toHaveBeenCalled()

    // Its object is a link, with its kind (MX-58).
    const obj = within(screen.getByTestId('anomaly-objects')).getByTestId('anomaly-object')
    expect(obj.textContent).toBe('Deployment shop / checkout')
    expect(obj.getAttribute('data-kind')).toBe('Deployment')
    expect(within(obj).getByRole('link').getAttribute('href')).toBe('#/observability/anomalies/anomaly/an-1?peek=object%3ADeployment%2Fshop%2Fcheckout')

    // Open a case: the person stays here, and the toast links the case over the page (MX-57).
    const toasts: ToastMessage[] = []
    const stop = onShowToast((m) => toasts.push(m))
    fireEvent.click(screen.getByTestId('anomaly-case'))
    await waitFor(() => expect(screen.getByTestId('anomaly-open-case-link').textContent).toBe('Open case C-61'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'case', undefined)
    expect(toasts).toEqual([{ text: 'Case C-61 opened, with the anomaly’s chart. The audit log names you.', link: { label: 'Open C-61', href: '#/observability/anomalies/anomaly/an-1?peek=case%3A61', 'data-peek': 'case:61' } }])
    stop()
    expect(window.location.hash).toBe('#/observability/anomalies/anomaly/an-1')
    expect(screen.getByTestId('anomaly-open-case-link').getAttribute('data-peek')).toBe('case:61')

    fireEvent.click(screen.getByTestId('anomaly-diagnose'))
    await waitFor(() => expect(screen.getByTestId('anomaly-diagnose').textContent).toBe('Diagnosis started'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'diagnose', undefined)

    // Dismiss asks why first, in a dialog that says what it does; another reason needs words.
    fireEvent.click(screen.getByTestId('anomaly-dismiss'))
    const dialog = screen.getByRole('alertdialog', { name: 'Dismiss this anomaly?' })
    expect(within(dialog).getByTestId('anomaly-dismiss-does').textContent).toContain('It leaves the list for everyone')
    const confirm = within(dialog).getByTestId('confirm-ok') as HTMLButtonElement
    // Expected for this workload is chosen to begin with (MX-68).
    expect((within(dialog).getByTestId('anomaly-dismiss-normal') as HTMLInputElement).checked).toBe(true)
    expect(confirm.disabled).toBe(false)
    fireEvent.click(within(dialog).getByTestId('anomaly-dismiss-other'))
    expect(confirm.disabled).toBe(true)
    fireEvent.change(within(dialog).getByTestId('anomaly-dismiss-reason'), { target: { value: ' The nightly batch. ' } })
    expect(confirm.disabled).toBe(false)
    fireEvent.click(confirm)
    await waitFor(() => expect(screen.getByTestId('anomaly-dismissed').textContent).toContain('Dismissed by ada@example.com'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'dismiss', { kind: 'other', reason: 'The nightly batch.' })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByTestId('anomaly-restore')).toBeTruthy()
    expect(screen.queryByTestId('anomaly-dismiss')).toBeNull()
  })

  it('says what each reason to dismiss does, Expected for this workload first and chosen, and why it was refused, over the drawer (MX-46, MX-68)', async () => {
    const it1: Anomaly = { ...an, number: 123, risk: { level: 'medium', reason: 'More than 20% above its usual range.' } }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [it1] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(it1))
    vi.mocked(lib.actOnAnomaly).mockRejectedValue(new CallError('this anomaly is dismissed already', 409, {}))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    expect((await screen.findByTestId('anomaly-drawer-id')).textContent).toBe('A-123')
    expect(screen.getByTestId('anomaly-drawer-risk').textContent).toBe('Medium risk')
    expect(screen.getByTestId('anomaly-risk-why').textContent).toBe('Medium. More than 20% above its usual range.')
    fireEvent.click(screen.getByTestId('anomaly-dismiss'))
    const dialog = screen.getByRole('alertdialog', { name: 'Dismiss A-123?' })
    const confirm = within(dialog).getByTestId('confirm-ok') as HTMLButtonElement
    // The reasons in their order, the first chosen, each saying what it does.
    const kinds = within(dialog).getAllByRole('radio') as HTMLInputElement[]
    expect(kinds.map((k) => k.getAttribute('data-testid'))).toEqual(['anomaly-dismiss-normal', 'anomaly-dismiss-accepted', 'anomaly-dismiss-too-small', 'anomaly-dismiss-other'])
    expect(kinds.map((k) => k.checked)).toEqual([true, false, false, false])
    expect(kinds[0]!.closest('label')!.textContent).toContain('Expected for this workload')
    expect(within(dialog).getByTestId('anomaly-dismiss-does-normal').textContent).toContain('sets its risk to low, and its profile counts these hours in its usual range from the next nightly pass')
    for (const k of ['accepted', 'too-small', 'other']) expect(within(dialog).getByTestId(`anomaly-dismiss-does-${k}`).textContent).toContain('Only hides it')
    expect(within(dialog).getByTestId('anomaly-dismiss-does-other').textContent).toContain('In your own words')
    expect(within(dialog).getByTestId('anomaly-dismiss-learns').textContent).toContain('Its risk is set to low')
    expect(within(dialog).queryByText(/Normal for this workload/)).toBeNull()
    for (const k of ['accepted', 'too-small']) {
      fireEvent.click(within(dialog).getByTestId(`anomaly-dismiss-${k}`))
      expect(confirm.disabled).toBe(false)
      expect(within(dialog).queryByTestId('anomaly-dismiss-learns')).toBeNull()
    }
    fireEvent.click(within(dialog).getByTestId('anomaly-dismiss-normal'))
    expect(within(dialog).getByTestId('anomaly-dismiss-learns').textContent).toContain('If this is a slow leak, that accepts the leak too')
    fireEvent.click(confirm)
    await waitFor(() => expect(within(dialog).getByRole('alert').textContent).toBe('this anomaly is dismissed already'))
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-1', 'dismiss', { kind: 'normal', reason: '' })
    expect(screen.queryByTestId('anomaly-refused')).toBeNull()
    fireEvent.click(within(dialog).getByText('Cancel'))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy()
  })

  // MX-64: N of M pods, a leak's stage, what the other metric did, and the others of its cluster event.
  const leaking: Anomaly = {
    ...an,
    anomalyId: 'an-7',
    number: 207,
    shape: 'leak',
    event: 'an-6',
    objects: [{ kind: 'StatefulSet', namespace: 'shop', name: 'cart', value: 7.9e9, firstAt: '2026-12-01T05:00:00Z' }],
    finding: {
      kind: 'leak',
      onset: '2026-12-01T05:00:00Z',
      detail: '',
      basis: '',
      value: 7.9e9,
      baseline: 3e9,
      window: { from: '2026-12-01T05:00:00Z', to: '2026-12-01T14:00:00Z' },
      peers: { of: 6, showing: 2, words: '2 of 6 pods' },
      leak: { stage: 'at-ceiling', climbSeconds: 9 * 3600, restarts: 2, ceiling: 7.9e9, pods: 2, podsOf: 6, followsVcpu: false },
      together: { other: 'vCPU', change: 0.02, same: false },
    },
  }
  const first: Anomaly = { ...an, anomalyId: 'an-6', number: 206, event: 'an-6', objects: [{ kind: 'StatefulSet', namespace: 'shop', name: 'orders', value: 1, firstAt: '2026-12-01T05:01:00Z' }] }
  const third: Anomaly = { ...an, anomalyId: 'an-8', number: 208, event: 'an-6', objects: [{ kind: 'StatefulSet', namespace: 'shop', name: 'basket', value: 1, firstAt: '2026-12-01T05:03:00Z' }] }

  it('says a leak’s stage, what the other metric did, N of M pods and the others of its cluster event, each opening over the page (MX-64)', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [first, leaking, third, an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(
      detailOf(leaking, {
        eventOthers: [
          { anomalyId: 'an-6', number: 206, cluster: 'local', kind: 'StatefulSet', namespace: 'shop', name: 'orders', onset: '2026-12-01T05:01:00Z', state: 'confirmed' },
          { anomalyId: 'an-8', number: 208, cluster: 'local', kind: 'StatefulSet', namespace: 'shop', name: 'basket', onset: '2026-12-01T05:03:00Z', state: 'confirmed' },
        ],
      }),
    )
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(4))
    // The table marks the three rows of one event; the one alone has no mark.
    const mark = (id: string) => within(rows().find((r) => r.getAttribute('data-id') === id)!).queryByTestId('anomaly-event')
    expect(mark('an-7')!.textContent).toBe('1 of 3')
    expect(mark('an-6')!.getAttribute('data-event')).toBe('an-6')
    expect(mark('an-8')).toBeTruthy()
    expect(mark('an-1')).toBeNull()
    const row = rows().find((r) => r.getAttribute('data-id') === 'an-7')!
    expect(within(row).getByTestId('anomaly-says').textContent).toContain('leak at its ceiling · 2 of 6 pods · vCPU rose 2% meanwhile')

    fireEvent.click(row)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body').getAttribute('data-id')).toBe('an-7'))
    expect(screen.getByTestId('anomaly-pods').textContent).toBe('2 of 6 pods show it')
    expect(screen.getByTestId('anomaly-leak').textContent).toBe('at its ceiling, after climbing 9 hours on 2 of 6 pods · 2 restarts · vCPU did not follow')
    expect(screen.getByTestId('anomaly-together').textContent).toBe('vCPU rose 2% meanwhile')
    const others = screen.getByTestId('anomaly-event-others')
    expect(within(others).getByTestId('anomaly-event-words').textContent).toContain('2 other workloads')
    const links = within(others).getAllByTestId('anomaly-event-other')
    expect(links.map((l) => l.textContent)).toEqual(['A-206 · shop / orders', 'A-208 · shop / basket'])
    // On the Anomalies page a link opens the other's drawer here.
    expect(links[0]!.getAttribute('href')).toBe('#/observability/anomalies/anomaly/an-6')
  })

  it('names the past cases it resembles, with their cause and fix (MX-30)', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(
      detailOf(an, {
        lessSensitive: {
          cluster: 'local',
          clusterName: '',
          check: 'workload.memory-floor',
          title: 'Memory floor',
          kind: 'StatefulSet',
          namespace: 'analytics',
          name: 'engine',
          dismissed: 3,
          of: 3,
          last: '2026-12-01T00:00:00Z',
          least: '1.2 GiB',
          waits: false,
        },
        similarCases: [
          {
            case: 'C-41',
            title: 'The engine is killed for memory',
            cause: 'Release 41 keeps every result.',
            fix: 'Rolled back.',
            closedAt: '2026-11-20T12:00:00Z',
            score: 0.83,
            shared: [{ check: 'workload.memory-floor', title: 'Memory floor' }],
          },
        ],
      }),
    )
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    const c = await screen.findByTestId('anomaly-similar-case')
    expect(c.textContent).toContain('Cause: Release 41 keeps every result.')
    expect(c.textContent).toContain('Fix: Rolled back.')
    expect(c.textContent).toContain('Moved the same way before it: Memory floor')
    expect(screen.getByTestId('anomaly-less-sensitive').textContent).toBe('People dismissed 3 of 3 in 30 days: only a move of 1.2 GiB or more is raised.')
    expect(screen.getByTestId('anomaly-similar').textContent).toContain('That does not say the cause is the same.')
  })

  it('opens the others of a cluster event over any other page (MX-64)', async () => {
    const { AnomalyDrawer } = await import('./AnomalyDrawer')
    vi.mocked(lib.readAnomaly).mockResolvedValue(
      detailOf(leaking, { eventOthers: [{ anomalyId: 'an-6', number: 206, cluster: 'dev', kind: 'StatefulSet', namespace: 'shop', name: 'orders', onset: '2026-12-01T05:01:00Z', state: 'confirmed' }] }),
    )
    go('#/home')
    render(<AnomalyDrawer id="an-7" clusterName={(c) => (c === 'dev' ? 'lakehouse-dev' : c)} onClose={() => {}} onToast={toast} />)
    const link = await screen.findByTestId('anomaly-event-other')
    expect(link.getAttribute('data-peek')).toBe('anomaly:an-6')
    expect(link.getAttribute('href')).toContain('peek=anomaly%3Aan-6')
    expect(screen.getByTestId('anomaly-event-others').textContent).toContain('on lakehouse-dev')
  })

  it('has no one-click button, on the row or in the drawer; Dismiss as Expected says what it did, and the drawer says the conclusion beside the risk (MX-68)', async () => {
    const it1: Anomaly = { ...an, number: 123 }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [it1, warning] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(it1))
    const marked = detailOf({
      ...it1,
      needsAttention: false,
      risk: { level: 'low', reason: 'Expected for this workload: marked by ada@example.com at 14:09.', expected: 'marked by ada@example.com at 14:09.' },
      dismissed: { by: 'ada@example.com', at: '2026-12-01T14:09:00Z', reason: 'Expected for this workload.', reasonKind: 'normal' },
    })
    vi.mocked(lib.actOnAnomaly).mockResolvedValue(marked)
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(ANOMALY_COLUMNS.map((c) => c.id)).not.toContain('normal')
    expect(screen.queryByTestId('anomaly-row-normal')).toBeNull()
    expect(document.body.textContent).not.toContain('Normal for this workload')

    fireEvent.click(rows().find((r) => r.getAttribute('data-id') === 'an-1')!)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body').getAttribute('data-id')).toBe('an-1'))
    expect(screen.queryByTestId('anomaly-normal')).toBeNull()
    expect(screen.queryByTestId('anomaly-risk-expected')).toBeNull()
    fireEvent.click(screen.getByTestId('anomaly-dismiss'))
    fireEvent.click(within(screen.getByRole('alertdialog')).getByTestId('confirm-ok'))
    await waitFor(() => expect(lib.actOnAnomaly).toHaveBeenCalledWith('an-1', 'dismiss', { kind: 'normal', reason: '' }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.stringContaining('A-123 dismissed as Expected for this workload: its risk is low')))
    // The conclusion beside the risk: who marked it and when.
    await waitFor(() => expect(screen.getByTestId('anomaly-risk-expected').textContent).toBe('Expected for this workload: marked by ada@example.com at 14:09.'))
    expect(screen.getByTestId('anomaly-risk-why').textContent).toBe('Low. Expected for this workload: marked by ada@example.com at 14:09.')
    expect(screen.getByTestId('anomaly-dismissed').textContent).toContain('Expected for this workload.')

    // The app's own conclusion is said the same way (MX-69).
    cleanup()
    vi.mocked(lib.readAnomaly).mockResolvedValue(
      detailOf({
        ...it1,
        risk: {
          level: 'low',
          reason: 'Expected for this workload: it changed with Helm release shop revision 15 at 14:02, and nothing was harmed.',
          expected: 'it changed with Helm release shop revision 15 at 14:02, and nothing was harmed.',
        },
      }),
    )
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-risk-expected').textContent).toBe('Expected for this workload: it changed with Helm release shop revision 15 at 14:02, and nothing was harmed.'))
  })

  it('shows each row’s number and risk, hides the low ones until asked, and says how many (MX-46)', async () => {
    const low: Anomaly = { ...an, anomalyId: 'an-4', number: 124, risk: { level: 'low', reason: 'Inside its usual range.' } }
    const high: Anomaly = { ...an, anomalyId: 'an-5', number: 125, risk: { level: 'high', reason: 'On course to reach the memory limit within 24 hours.' } }
    const medium: Anomaly = { ...an, number: 123, risk: { level: 'medium', reason: 'More than 20% above its usual range.' } }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [low, medium, high, recorded] })
    go('#/observability/anomalies?show=all')
    render(<Page />)
    const ids = () => rows().map((r) => within(r).getByTestId('anomaly-id').textContent)
    // One with no risk, recorded during a change, is never hidden by it.
    await waitFor(() => expect(ids().sort()).toEqual(['A-123', 'A-125', '—']))
    expect(screen.getByTestId('anomalies-hidden').textContent).toBe('1 low-risk hidden · Show it')
    expect(screen.getByTestId('anomalies-all').textContent).toBe('All 3')
    expect(
      within(rows().find((r) => r.textContent!.includes('A-125'))!)
        .getByTestId('anomaly-risk')
        .getAttribute('title'),
    ).toContain('within 24 hours')
    fireEvent.change(screen.getByTestId('anomalies-risk'), { target: { value: 'high' } })
    await waitFor(() => expect(ids().sort()).toEqual(['A-125', '—']))
    expect(screen.getByTestId('anomalies-hidden').textContent).toContain('2 of medium or low risk hidden')
    fireEvent.click(screen.getByTestId('anomalies-show-hidden'))
    await waitFor(() => expect(ids()).toHaveLength(4))
    expect(window.location.hash).toContain('risk=any')
    expect(screen.queryByTestId('anomalies-hidden')).toBeNull()
    fireEvent.change(screen.getByTestId('anomalies-search'), { target: { value: 'a-124' } })
    await waitFor(() => expect(ids()).toEqual(['A-124']))
  })

  it('charts its series with the usual range of its profile, in words too (MX-45)', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    expect((await screen.findByTestId('anomaly-chart-usual')).textContent).toBe('The band is its usual range, the 1st to the 99th percentile of its profile: oscillating, from 14 days.')
    expect(lib.readAnomalyChart).toHaveBeenCalledWith('an-1')
    const chart = screen.getByTestId('anomaly-chart')
    expect(screen.getByTestId('anomaly-chart-band').textContent).toBe('usual range 1.5 GiB to 2.5 GiB')
    for (const words of ['the median across its pods', 'usual median', 'the memory limit']) expect(chart.textContent).toContain(words)
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    const series = drawn.at(-1)!.series
    expect(series.map((s) => s.name)).toEqual(['the median across its pods', 'usual median', 'the memory limit', 'usual range'])
    expect(series[3]!.markArea!.data).toEqual([[{ yAxis: 1.5 * GiB }, { yAxis: 2.5 * GiB }]])
    // The onset, marked: its line light and wordless, its marker above the plot saying when it began (MX-51).
    expect(series[0]!.markLine!.data).toEqual([{ name: `began ${fmtClock(chartAnswer.onset)}`, xAxis: Date.parse(chartAnswer.onset) }])
    expect(series[0]!.markLine!.label).toEqual({ show: false })
    const marker = within(chart).getByTestId('anomaly-chart-marker')
    expect(marker.getAttribute('aria-label')).toBe(`Moment: began ${fmtClock(chartAnswer.onset)}`)
    expect(marker.dataset.tip).toBe(`began ${fmtClock(chartAnswer.onset)}`)
    expect(marker.textContent).toBe('')
  })

  it('says what a counter’s band is, why there is none, and opens with the store away (MX-45)', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an))
    const show = async (c: AnomalyChart | Error) => {
      cleanup()
      if (c instanceof Error) vi.mocked(lib.readAnomalyChart).mockRejectedValue(c)
      else vi.mocked(lib.readAnomalyChart).mockResolvedValue(c)
      go('#/observability/anomalies/anomaly/an-1')
      render(<Page />)
      await screen.findByTestId('anomaly-drawer-body')
      await waitFor(() => expect(screen.getByTestId('anomaly-chart').textContent).not.toContain('Reading its series'))
      return screen.getByTestId('anomaly-chart').textContent ?? ''
    }
    const counter = await show({ ...chartAnswer, unit: 'count', quantity: 'hourly-increase', line: 'its increase over each hour', usual: { ...chartAnswer.usual!, low: 0, high: 12, median: undefined }, limit: undefined })
    expect(counter).toContain('The band is what it usually rises by in an hour, 0 to 12')
    expect(counter).not.toContain('usual median')
    const young = await show({ ...chartAnswer, usual: undefined, noUsual: 'Its usual range is not known: 1 day of history, and a profile needs 3.' })
    expect(young).toContain('1 day of history')
    expect(screen.queryByTestId('anomaly-chart-band')).toBeNull()
    // With the store away: why, the usual range in words, and every other part of the drawer.
    const away = await show({ ...chartAnswer, state: 'unreachable', message: 'The metrics store did not answer.', points: [] })
    expect(away).toContain('The metrics store did not answer.')
    expect(away).toContain('Its usual range is 1.5 GiB to 2.5 GiB, the 1st to the 99th percentile')
    expect(screen.getByTestId('anomaly-triage')).toBeTruthy()
    expect(screen.getByTestId('anomaly-case')).toBeTruthy()
    expect(await show(new Error('the console did not answer'))).toContain('the console did not answer')
    expect(screen.getByTestId('anomaly-triage')).toBeTruthy()
  })

  it('lists the early warnings beside it, each with a link to its page (MX-45)', async () => {
    const beside = {
      earlyWarningId: 'ew-7',
      title: 'Fabric connection drop between executors',
      check: 'engine.fabric-drop',
      sentence: 'rose by 3',
      severity: 'error',
      object: 'Pod shop/checkout-5c9',
      objects: 2,
      began: '2026-12-01T13:30:00Z',
      state: 'waiting',
    } as const
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an, { warnings: [beside, { ...beside, earlyWarningId: 'ew-8', objects: 1, state: 'held', ended: '2026-12-01T13:59:00Z' }] }))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    const list = await screen.findAllByTestId('anomaly-warning')
    expect(list.map((r) => r.getAttribute('data-id'))).toEqual(['ew-7', 'ew-8'])
    expect(within(list[0]!).getByRole('link', { name: beside.title }).getAttribute('href')).toBe('#/observability/anomalies/ew-7')
    // Its object opens over the page, with its kind; the warning lists the rest (MX-58).
    expect(list[0]!.textContent).toContain('Pod shop / checkout-5c9 and 1 more')
    expect(within(list[0]!).getByTestId('anomaly-warning-object-link').getAttribute('data-peek')).toBe('pod:shop/checkout-5c9')
    expect(within(list[0]!).getByTestId('anomaly-warning-more').getAttribute('href')).toBe('#/observability/anomalies/ew-7')
    expect(within(list[1]!).queryByTestId('anomaly-warning-more')).toBeNull()
    expect(list[0]!.textContent).toContain('Waiting for the outcome')
    expect(list[1]!.textContent).toContain('Ended: hold time passed')
    expect(screen.getByTestId('anomaly-warnings-words').textContent).toContain('from 30 minutes before it began until now')
    cleanup()
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an, { warnings: [], warningsUnread: 'the history cannot be read' }))
    render(<Page />)
    expect((await screen.findByTestId('anomaly-warnings-words')).textContent).toBe('They could not be read: the history cannot be read')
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
    expect(lib.actOnAnomaly).toHaveBeenLastCalledWith('an-3', 'restore', undefined)
  })

  it('offers no action to one who may not act, and on an anomaly that ended Dismiss, Open a case and Diagnose (MX-70, MX-87)', async () => {
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [an] })
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf(an, { mayAct: false }))
    go('#/observability/anomalies/anomaly/an-1')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    for (const id of ['anomaly-case', 'anomaly-diagnose', 'anomaly-dismiss', 'anomaly-restore']) expect(screen.queryByTestId(id)).toBeNull()
    cleanup()
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf({ ...an, ended: '2026-12-01T14:05:00Z', state: 'returned', active: false }))
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    // A person decides on it: Open a case and Diagnose are offered (MX-87).
    expect(screen.getByTestId('anomaly-case')).toBeTruthy()
    expect(screen.getByTestId('anomaly-diagnose')).toBeTruthy()
    // Its header says Past; Dismiss is offered, so one rated high leaves Needs attention.
    expect(screen.getByTestId('anomaly-drawer-phase').textContent).toBe('Past')
    expect(screen.getByTestId('anomaly-dismiss')).toBeTruthy()
    expect(screen.getByTestId('anomaly-timeline').getAttribute('href')).toBe('#/observability/timeline/an-1')
    // Wiggins dismissed it, and it still needs a person: a person dismisses it still, or restores it.
    cleanup()
    const byWiggins = { by: 'Wiggins', byWiggins: true, at: '2026-12-01T14:06:00Z', reason: 'A rollout.' }
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf({ ...an, ended: '2026-12-01T14:05:00Z', state: 'returned', active: false, peakRisk: 'high', dismissed: byWiggins }))
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    expect(screen.getByTestId('anomaly-dismiss')).toBeTruthy()
    expect(screen.getByTestId('anomaly-restore')).toBeTruthy()
    cleanup()
    vi.mocked(lib.readAnomaly).mockResolvedValue(detailOf({ ...an, ended: '2026-12-01T14:05:00Z', state: 'returned', active: false, needsAttention: false, dismissed: byWiggins }))
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('anomaly-drawer-body')).toBeTruthy())
    expect(screen.queryByTestId('anomaly-dismiss')).toBeNull()
    expect(screen.getByTestId('anomaly-restore')).toBeTruthy()
  })

  // MX-70: a past anomaly rated high stays in Needs attention, after the rows that hold; All
  // lists by the table's sort; each row's State says Active or Past.
  it('lists the active rows first in Needs attention, then the past ones waiting for a dismissal', async () => {
    const past: Anomaly = { ...an, anomalyId: 'an-7', sentence: 'Memory at its ceiling', began: '2026-12-01T14:00:00Z', ended: '2026-12-01T14:05:00Z', state: 'returned', active: false, peakRisk: 'high', triage: undefined }
    vi.mocked(lib.readAnomalies).mockResolvedValue({ ...answer, anomalies: [past, an] })
    go('#/observability/anomalies')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(rows().map((r) => r.getAttribute('data-id'))).toEqual(['an-1', 'an-7'])
    expect(rows().map((r) => within(r).getByTestId('anomaly-phase').textContent)).toEqual(['Active', 'Past'])
    expect(within(rows()[1]!).getByTestId('anomaly-state').textContent).toBe(`PastBack to usual at ${fmtClock(past.ended)}`)
    fireEvent.click(screen.getByTestId('anomalies-all'))
    await waitFor(() => expect(rows().map((r) => r.getAttribute('data-id'))).toEqual(['an-7', 'an-1']))
  })
})
