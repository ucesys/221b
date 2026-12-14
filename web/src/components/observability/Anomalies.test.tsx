// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): the rows
// Lestrade raised, in the drawn table, the toggles filtering what the
// server answered; a row opens its early warning over the table.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as lib from '../../lib/anomalies'
import type { Anomaly, AnomaliesAnswer, EarlyWarningDetail } from '../../lib/anomalies'
import { fmtClock } from '../../lib/format'
import { setRouteForTests, useRoute } from '../../lib/router'
import { ANOMALY_COLUMNS, Anomalies } from './Anomalies'

vi.mock('../../lib/anomalies', async (original) => ({
  ...(await original<typeof import('../../lib/anomalies')>()),
  readAnomalies: vi.fn(),
  readEarlyWarning: vi.fn(),
  ackEarlyWarning: vi.fn(),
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
