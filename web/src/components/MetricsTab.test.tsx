// The drawers' Metrics tab and its chart (MX-09): each state of the tab as
// drawn (MetricsStates), each chart's own, the window, and the values
// behind a chart for those who do not see it.
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ReactElement } from 'react'
import { LiveContext, LiveStore } from '../api/live'
import { ago, beforeReach, cannotFill, fMoment, fUnit, MetricChart, newest, summary, waitingWords, type ChartLine } from './MetricChart'
import { MetricsTab, resetMetricsWindow, type MetricChartAnswer, type MetricsView } from './MetricsTab'

// The canvas is the browser's: here the chart is a stand-in that records what it was given.
const drawn: unknown[] = []
vi.mock('./echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: unknown) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

const T0 = Date.UTC(2026, 11, 4, 8, 10) / 1000
const pts = (...vs: number[]): [number, string][] => vs.map((v, i) => [T0 + i * 90, String(v)])

function chart(over: Partial<MetricChartAnswer>): MetricChartAnswer {
  return { key: 'cpu', title: 'vCPU', subtitle: "in use, against the pod's request and limit", unit: 'vcpu', state: 'ready', metrics: ['container_cpu_usage_seconds_total'], series: [], queries: [], ...over }
}

function view(over: Partial<MetricsView>): MetricsView {
  return {
    cluster: 'local',
    clusterName: 'lakehouse-prod',
    kind: 'pod',
    namespace: 'analytics',
    name: 'engine-executor-3',
    state: 'ready',
    charts: [],
    inFlight: 8,
    source: { kind: 'proxy', scrapeIntervalSeconds: 30, retentionSeconds: 3 * 86400 },
    window: { start: new Date(T0 * 1000).toISOString(), end: new Date((T0 + 6 * 3600) * 1000).toISOString(), stepSeconds: 90, rateSeconds: 120, span: '6h' },
    ...over,
  }
}

/** Rendered inside the live store the drawers have. */
function show(el: ReactElement) {
  return render(<LiveContext.Provider value={new LiveStore()}>{el}</LiveContext.Provider>)
}

let answers: MetricsView[] = []
let asked: string[] = []

beforeEach(() => {
  resetMetricsWindow()
  asked = []
  drawn.length = 0
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      asked.push(url)
      const v = answers[Math.min(asked.length - 1, answers.length - 1)]
      return new Response(JSON.stringify(v), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }),
  )
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the values of a chart', () => {
  it('of no known unit are plain numbers, three figures', () => {
    expect(fUnit(0.001234, 'number')).toBe('0.00123')
    expect(fUnit(1234567, 'number')).toBe('1,230,000')
    expect(fUnit(0.5, 'number')).toBe('0.5')
    expect(fUnit(42, 'number')).toBe('42')
  })

  it('are said in their unit', () => {
    expect(fUnit(0.8123, 'vcpu')).toBe('0.81')
    expect(fUnit(7.1 * 2 ** 30, 'bytes')).toBe('7.1 GiB')
    expect(fUnit(0.04, 'ratio')).toBe('4%')
    expect(fUnit(1.4, 'count')).toBe('1')
    expect(fUnit(96 * 2 ** 20, 'bytes-per-s')).toBe('96 MiB/s')
    expect(fUnit(0.2, 'per-s')).toBe('0.2/s')
    expect(fUnit(NaN, 'vcpu')).toBe('–')
  })

  it('say the newest of each line, summed over many pods', () => {
    const one: ChartLine[] = [
      { line: 'use', role: 'use', name: 'in use', points: pts(0.5, 0.81) },
      { line: 'request', role: 'request', name: 'request', points: pts(1.1, 1.1) },
    ]
    expect(newest(one, 'vcpu')).toBe('0.81 now')
    const pods: ChartLine[] = [
      { line: 'use', role: 'use', name: 'a-0', points: pts(1, 2) },
      { line: 'use', role: 'use', name: 'a-1', points: pts(1, 2.2) },
    ]
    expect(newest(pods, 'vcpu')).toBe('4.2 in all')
    const io: ChartLine[] = [
      { line: 'read', role: 'use', name: 'read', points: pts(1, 96 * 2 ** 20) },
      { line: 'written', role: 'use', name: 'written', points: pts(1, 214 * 2 ** 20) },
    ]
    expect(newest(io, 'bytes-per-s')).toBe('96 MiB/s · 214 MiB/s now')
    expect(summary('vCPU', one, 'vcpu')).toBe('vCPU: in use from 0.5 to 0.81, last 0.81; request 1.1.')
  })
})

describe('MetricsTab', () => {
  it('steps a count by whole numbers, so that 0 to 1 does not read 0, 0, 0, 1, 1, 1', async () => {
    answers = [
      view({
        charts: [chart({ key: 'drops', title: 'Drops', unit: 'count', series: [{ line: 'drops', role: 'use', name: 'drops', points: pts(0, 0, 1) }] })],
      }),
    ]
    show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    const steps = drawn
      .map((o) => (o as { yAxis?: { minInterval?: number } }).yAxis)
      .filter(Boolean)
      .map((y) => y!.minInterval)
    expect(steps.length).toBeGreaterThan(0)
    expect(steps.every((s) => s === 1)).toBe(true)
  })

  it('asks the server once when opened, for the window, and draws each chart with the values behind it', async () => {
    answers = [
      view({
        started: new Date((T0 + 3600) * 1000).toISOString(),
        charts: [
          chart({
            series: [
              { line: 'use', role: 'use', name: 'in use', points: pts(0.5, 0.8, 0.81) },
              { line: 'limit', role: 'limit', name: 'limit', points: pts(2.1, 2.1, 2.1) },
            ],
            cut: ['the step was widened from 90s to 2m'],
          }),
          chart({ key: 'throttling', title: 'vCPU throttling', unit: 'ratio', state: 'empty', metrics: ['container_cpu_cfs_throttled_periods_total', 'container_cpu_cfs_periods_total'], message: 'No series matched' }),
          chart({ key: 'memory', title: 'Memory', unit: 'bytes', state: 'timeout', message: 'Cut off after 20s: the store took too long to answer' }),
          chart({ key: 'restarts', title: 'Restarts', unit: 'count', series: [{ line: 'restarts', role: 'bars', name: 'app', points: pts(0, 0, 0) }] }),
        ],
      }),
    ]
    show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    await waitFor(() => expect(screen.getByTestId('metrics-tab').dataset.state).toBe('ready'))
    // The tab once, and the pod's application metrics beside it: those are
    // asked for once the charts are drawn, an effect after the tab is ready
    // (CI, December 22, 2026).
    await waitFor(() => expect(asked).toEqual(['/api/v1/metrics/pods/analytics/engine-executor-3?window=6h', '/api/v1/metrics/pods/analytics/engine-executor-3/application?window=6h']))
    expect(screen.getByTestId('metrics-source').textContent).toBe("One point every 90 s · lakehouse-prod's Prometheus, through the API server · scrapes every 30 s, keeps 3 days")
    // A chart with series: its newest value, its legend, what the limits cut.
    const cpu = screen.getByTestId('metric-chart-cpu')
    expect(screen.getByTestId('metric-chart-cpu-now').textContent).toBe('0.81 now')
    expect(cpu.textContent).toContain('in use')
    expect(cpu.textContent).toContain('limit')
    expect(screen.getByTestId('metric-chart-cpu-cut').textContent).toBe('the step was widened from 90s to 2m.')
    expect(screen.getByTestId('metric-chart-cpu-plot').getAttribute('aria-label')).toBe('vCPU: in use from 0.5 to 0.81, last 0.81; limit 2.1.')
    // Each chart's state, in words.
    expect(screen.getByTestId('metric-chart-throttling').textContent).toContain('No series matchedcontainer_cpu_cfs_throttled_periods_total, container_cpu_cfs_periods_total for engine-executor-3')
    expect(screen.getByTestId('metric-chart-throttling').textContent).toContain('No vCPU limit')
    expect(screen.getByTestId('metric-chart-memory').textContent).toContain('Cut off after 20s')
    expect(screen.getByTestId('metric-chart-memory').textContent).toContain('A shorter window asks less of it.')
    expect(screen.getByTestId('metric-chart-restarts').dataset.state).toBe('quiet')
    expect(screen.getByTestId('metric-chart-restarts').textContent).toContain('No restarts in these 6 hours')
    // Drawn on the canvas, with the pod's start marked.
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    expect(JSON.stringify(drawn[0])).toContain('started')
    // The values, for those who do not see the chart.
    const values = screen.getByTestId('metric-chart-cpu-values')
    ;(values as HTMLDetailsElement).open = true
    fireEvent(values, new Event('toggle'))
    const table = await screen.findByRole('region', { name: 'vCPU: the values' })
    expect(table.querySelectorAll('tbody tr')).toHaveLength(3)
    expect(table.querySelector('thead')!.textContent).toBe('Timein uselimit')
    // Try again asks again, the same window.
    fireEvent.click(screen.getByText('Try again'))
    await waitFor(() => expect(asked).toHaveLength(3))
    expect(asked[2]).toBe('/api/v1/metrics/pods/analytics/engine-executor-3?window=6h')
  })

  it('keeps the window as other drawers open, and offers no window the source does not keep', async () => {
    answers = [view({ charts: [chart({ series: [{ line: 'use', role: 'use', name: 'in use', points: pts(1, 1) }] })] })]
    const first = show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    await waitFor(() => expect(screen.getByTestId('metrics-tab').dataset.state).toBe('ready'))
    expect((screen.getByTestId('metrics-window-7d') as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByTestId('metrics-window-7d').title).toBe('This source keeps 3 days')
    fireEvent.click(screen.getByTestId('metrics-window-1h'))
    await waitFor(() => expect(asked.at(-1)).toBe('/api/v1/metrics/pods/analytics/engine-executor-3?window=1h'))
    fireEvent.click(screen.getByTestId('metrics-by-container'))
    await waitFor(() => expect(asked.at(-1)).toBe('/api/v1/metrics/pods/analytics/engine-executor-3?window=1h&by=container'))
    first.unmount()
    show(<MetricsTab kind="node" cluster="dev" name="w-07" address="192.0.2.17" />)
    await waitFor(() => expect(asked.at(-1)).toBe('/api/v1/clusters/dev/metrics/nodes/w-07?window=1h'))
  })

  it('says each state of the tab as drawn', async () => {
    const cases: [Partial<MetricsView>, string, string, string[]][] = [
      [{ state: 'none', maySetSource: true }, 'metrics-state-none', 'lakehouse-prod has no metrics source', ['Set a source', 'Install monitoring']],
      [{ state: 'none' }, 'metrics-state-none', 'a SuperAdmin sets it in Administration › Observability', []],
      [{ state: 'off' }, 'metrics-state-off', 'Metrics are off in this console', []],
      [{ state: 'unreachable', maySetSource: true, message: 'Forbidden: the console may not get services/proxy' }, 'metrics-state-unreachable', "lakehouse-prod's metrics source cannot be reached", ['Open the source', 'Try again']],
      [
        { state: 'refused', kind: 'node', message: 'The series of node_cpu_seconds_total describe the cluster, not a namespace; only people who may list nodes read them' },
        'metrics-state-refused',
        'Node charts are for people who may list nodes',
        [],
      ],
      [{ state: 'empty' }, 'metrics-state-empty', "lakehouse-prod's Prometheus has no series for engine-executor-3", []],
      [{ state: 'empty', started: new Date((T0 + 6 * 3600 - 20) * 1000).toISOString() }, 'metrics-state-empty', 'It started 20 s ago, and the first scrape comes within 30 s.', []],
    ]
    for (const [over, id, words, buttons] of cases) {
      answers = [view({ ...over, charts: [] })]
      asked = []
      show(<MetricsTab kind={over.kind ?? 'pod'} namespace="analytics" name="engine-executor-3" />)
      const box = await screen.findByTestId(id)
      expect(box.textContent).toContain(words)
      for (const b of buttons) expect(box.textContent).toContain(b)
      if (over.state === 'none' && !over.maySetSource) expect(screen.queryByTestId('metrics-set-source')).toBeNull()
      cleanup()
    }
  })

  it('shows each chart waiting while the store is asked', async () => {
    let release: (r: Response) => void = () => {}
    vi.stubGlobal(
      'fetch',
      vi.fn(() => new Promise<Response>((r) => (release = r))),
    )
    show(<MetricsTab kind="node" name="w-07" />)
    const waiting = screen.getByTestId('metrics-state-loading')
    expect([...waiting.querySelectorAll('h3')].map((h) => h.textContent)).toEqual(['vCPU', 'Memory', 'Disk space', 'Disk I/O', 'Network', 'Network errors and drops', 'Pressure'])
    await act(async () => release(new Response(JSON.stringify(view({ kind: 'node', state: 'empty' })), { status: 200 })))
    await screen.findByTestId('metrics-state-empty')
  })
})

// The store's reach (MX-09): the span of the window before the store's
// data hatched, with its caption; the windows it cannot fill off, saying
// why; a chart that waits on a store that has just started.
describe("the store's reach", () => {
  const end = (T0 + 6 * 3600) * 1000
  const from = end - 2 * 3600_000

  it("hatches the span from the window's start to the reach, with its caption, and keeps the x axis the whole window", async () => {
    const reach = { from: new Date(from).toISOString(), basis: 'started' as const, started: new Date(from - 20_000).toISOString() }
    answers = [
      view({
        source: { kind: 'proxy', scrapeIntervalSeconds: 30, retentionSeconds: 15 * 86400 },
        charts: [
          chart({
            reach,
            series: [
              {
                line: 'use',
                role: 'use',
                name: 'in use',
                points: [
                  [from / 1000, '0.5'],
                  [end / 1000, '0.6'],
                ],
              },
            ],
          }),
          chart({ key: 'memory', title: 'Memory', unit: 'bytes', state: 'waiting', reach, waitSeconds: 210 }),
        ],
      }),
    ]
    show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    const span = await screen.findByTestId('metric-chart-cpu-before-reach')
    expect(span.textContent).toBe(`before ${fMoment(from)}: Prometheus started at ${fMoment(from - 20_000)}`)
    // Two thirds of the plot's width: four of the window's six hours.
    expect(span.style.width.replace(/\s/g, '')).toMatch(/^calc\((0\.6666666666666666\*\(100%-60px\)|\(100%-60px\)\*0\.6666666666666666)\)$/)
    expect(span.style.left).toBe('48px')
    expect(screen.getByTestId('metric-chart-cpu-plot').getAttribute('aria-label')).toContain(`Nothing is held before ${fMoment(from)}`)
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
    const axis = (drawn.at(-1) as { xAxis: { min: number; max: number } }).xAxis
    expect([axis.min, axis.max]).toEqual([T0 * 1000, end])
    // A chart with no lines has no span to hatch.
    expect(screen.queryByTestId('metric-chart-memory-before-reach')).toBeNull()
  })

  it('turns off the window buttons the store cannot fill, with the reason on hover; the hour stays', async () => {
    const reach = { from: new Date(from).toISOString(), basis: 'started' as const, started: new Date(from).toISOString() }
    answers = [view({ source: { kind: 'proxy', scrapeIntervalSeconds: 30, retentionSeconds: 15 * 86400 }, charts: [chart({ reach, series: [{ line: 'use', role: 'use', name: 'in use', points: pts(1, 1) }] })] })]
    show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    await waitFor(() => expect(screen.getByTestId('metrics-tab').dataset.state).toBe('ready'))
    for (const id of ['6h', '24h', '7d']) {
      const b = screen.getByTestId(`metrics-window-${id}`) as HTMLButtonElement
      expect(b.disabled).toBe(true)
      expect(b.title).toBe(`Prometheus started at ${fMoment(from)}`)
    }
    expect((screen.getByTestId('metrics-window-1h') as HTMLButtonElement).disabled).toBe(false)
    // By the store's retention, as a Prometheus that keeps three days says.
    const kept = { from: new Date(end - 3 * 86400_000).toISOString(), basis: 'retention' as const, retentionSeconds: 3 * 86400 }
    expect(cannotFill(kept, end, 7 * 86400)).toBe('This source keeps 3 days')
    expect(cannotFill(kept, end, 86400)).toBe('')
    expect(cannotFill({ ...kept, basis: 'probe', retentionSeconds: 86400 }, end, 7 * 86400)).toBe('This source holds samples from 1 day back')
    expect(cannotFill(undefined, end, 7 * 86400)).toBe('')
    expect(beforeReach(kept, end - 7 * 86400_000, end)?.caption).toMatch(/^before .+: this source keeps 3 days$/)
    expect(beforeReach(kept, end - 86400_000, end)).toBeUndefined()
  })

  it('says a chart waits on a store that has just started, and when its rates draw, not "No series matched"', async () => {
    const started = new Date(end - 40_000).toISOString()
    const reach = { from: started, basis: 'started' as const, started }
    answers = [
      view({
        charts: [
          chart({ state: 'waiting', reach, waitSeconds: 210, message: 'Prometheus started 40 s ago and holds nothing older' }),
          chart({ key: 'memory', title: 'Memory', unit: 'bytes', reach, series: [{ line: 'use', role: 'use', name: 'working set', points: [[end / 1000, String(2 ** 30)]] }] }),
        ],
      }),
    ]
    show(<MetricsTab kind="pod" namespace="analytics" name="engine-executor-3" />)
    const cpu = await screen.findByTestId('metric-chart-cpu')
    expect(cpu.dataset.state).toBe('waiting')
    expect(cpu.textContent).toContain('Prometheus started 40 s ago')
    expect(cpu.textContent).toContain('Rates draw from its second scrape, within about 4 min of its start.')
    expect(cpu.textContent).not.toContain('No series matched')
    // A gauge in the same answer draws.
    expect(screen.getByTestId('metric-chart-memory').dataset.state).toBe('ready')
    expect(screen.getByTestId('metric-chart-memory-plot')).toBeTruthy()
  })

  it('says the words of waiting for a past window, and lengths of time short', () => {
    const c = { reach: { from: '', basis: 'started' as const, started: new Date(end - 40_000).toISOString() }, waitSeconds: 150 }
    expect(waitingWords(c, end, end)).toEqual({ head: 'Prometheus started 40 s ago', line: 'Rates draw from its second scrape, within about 3 min of its start.' })
    expect(waitingWords(c, end, end + 3600_000).head).toBe('Prometheus had started 40 s before this window ended')
    expect([ago(40), ago(210), ago(3 * 3600), ago(3 * 86400)]).toEqual(['40 s', '4 min', '3 h', '3 days'])
  })

  it("draws no hatched span where the window starts within the store's data", () => {
    show(
      <MetricChart
        title="vCPU"
        unit="vcpu"
        lines={[{ line: 'use', role: 'use', name: 'in use', points: pts(1, 2) }]}
        start={T0 * 1000}
        end={end}
        before={beforeReach({ from: new Date(T0 * 1000 - 60_000).toISOString(), basis: 'oldest' }, T0 * 1000, end)}
        testId="c"
      />,
    )
    expect(screen.queryByTestId('c-before-reach')).toBeNull()
  })
})
