// The charts under Sherlock's answers (Phase 14): each read by the answer
// and its place, as the person looking, when it comes into view; drawn with
// the drawers' chart and its states; the window, the query and a link to
// the object. Every name and value is made up.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import type { SherlockChart, SherlockMsg, SherlockState } from '../api/sherlock'
import { AnswerCharts, shortTitle, windowText } from './AnswerCharts'
import type { MetricChartAnswer, MetricsView } from './MetricsTab'
import { SherlockPane } from './Sherlock'

const drawn: unknown[] = []
vi.mock('./echartsParts', () => ({
  init: () => ({ group: '', setOption: (o: unknown) => drawn.push(o), on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

const T0 = Date.UTC(2026, 11, 4, 9, 0) / 1000
const pts = (...vs: number[]): [number, string][] => vs.map((v, i) => [T0 + i * 90, String(v)])

function made(over: Partial<SherlockChart>): SherlockChart {
  return { title: 'app_requests_total', query: 'sum by (namespace) (rate(app_requests_total[5m]))', start: new Date(T0 * 1000).toISOString(), end: new Date((T0 + 6 * 3600) * 1000).toISOString(), stepSeconds: 90, unit: 'per-s', ...over }
}

function answer(charts: SherlockChart[], over: Partial<SherlockMsg> = {}): SherlockMsg {
  return { id: 7, role: 'sherlock', text: 'The requests doubled at noon.', status: 'done', at: new Date(T0 * 1000).toISOString(), charts, ...over }
}

function drawnChart(over: Partial<MetricChartAnswer>): MetricChartAnswer {
  return { key: 'answer', title: 'app_requests_total', subtitle: '', unit: 'per-s', wide: true, state: 'ready', metrics: ['app_requests_total'], series: [], queries: ['sum by (namespace) (rate(app_requests_total[5m]))'], ...over }
}

function view(over: Partial<MetricsView>): MetricsView {
  return { cluster: 'prod', clusterName: 'lakehouse-prod', kind: 'answer' as MetricsView['kind'], name: 'app_requests_total', state: 'ready', charts: [], inFlight: 8, ...over }
}

// What the server answers each address, and what was asked.
let answers: Record<string, { status: number; body: unknown }> = {}
let asked: string[] = []

beforeEach(() => {
  asked = []
  answers = {}
  drawn.length = 0
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      asked.push(url)
      const a = answers[url] ?? { status: 404, body: { error: 'no such chart' } }
      return new Response(JSON.stringify(a.body), { status: a.status, headers: { 'Content-Type': 'application/json' } })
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

const link = (url: string, label: string): ReactNode => (
  <a href={url.replace('221b://', '#/')} data-cite={url}>
    {label}
  </a>
)

describe('AnswerCharts', () => {
  it('reads each chart by its answer and place, and draws it in the states of the drawers', async () => {
    const base = '/api/v1/clusters/prod/sherlock/charts/7/'
    answers[base + '0'] = {
      status: 200,
      body: view({
        charts: [
          drawnChart({
            series: [
              { line: 'value', role: 'use', name: 'namespace=shop', points: pts(0.5, 1, 1.2) },
              { line: 'value', role: 'use', name: 'namespace=web', points: pts(0.2, 0.3, 0.3) },
            ],
            cut: ['10 of 14 series: the answer was cut to 10, the highest first'],
          }),
        ],
      }),
    }
    answers[base + '1'] = { status: 200, body: view({ state: 'refused', message: 'You may not see the namespace kube-system', charts: [drawnChart({ state: 'refused', message: 'You may not see the namespace kube-system', queries: [] })] }) }
    answers[base + '2'] = { status: 200, body: view({ state: 'empty', charts: [drawnChart({ state: 'empty' })] }) }
    answers[base + '3'] = { status: 502, body: { error: 'what you may see cannot be asked now' } }
    const charts = [
      made({ object: { kind: 'Pod', namespace: 'shop', name: 'api-0' } }),
      made({ title: 'app_requests_total', about: 'pod kube-system/dns', query: 'rate(app_requests_total{namespace="kube-system",pod="dns"}[5m])' }),
      made({ title: 'nothing_total' }),
      made({ title: 'node_load1', unit: undefined }),
    ]
    render(<AnswerCharts m={answer(charts, { chartsLeft: 2 })} cluster="prod" link={link} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-0').dataset.state).toBe('ready'))
    expect(asked.sort()).toEqual([0, 1, 2, 3].map((i) => base + i))
    // The window it covers, the newest values, its legend and what was cut.
    const first = screen.getByTestId('sherlock-chart-0')
    expect(first.textContent).toContain(windowText(charts[0]!))
    expect(screen.getByTestId('sherlock-chart-1').textContent).toContain('pod kube-system/dns · ' + windowText(charts[1]!))
    expect(windowText(charts[0]!)).toMatch(/to .* · a point every 90 s$/)
    expect(screen.getByTestId('sherlock-chart-0-now').textContent).toBe('1.5/s in all')
    expect(first.textContent).toContain('namespace=shop')
    expect(screen.getByTestId('sherlock-chart-0-cut').textContent).toBe('10 of 14 series: the answer was cut to 10, the highest first.')
    // The object it names opens its drawer; the query is there to read.
    expect(screen.getByTestId('sherlock-chart-0-object').querySelector('a')!.getAttribute('data-cite')).toBe('221b://Pod/shop/api-0?tab=metrics')
    expect(screen.getByTestId('sherlock-chart-0-object').textContent).toBe('Open pod shop/api-0 →')
    expect(screen.getByTestId('sherlock-chart-0-query').textContent).toContain('sum by (namespace) (rate(app_requests_total[5m]))')
    expect(screen.queryByTestId('sherlock-chart-1-object')).toBeNull()
    // Refused, empty, and a read that failed, each in words.
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-1').dataset.state).toBe('refused'))
    expect(screen.getByTestId('sherlock-chart-1').textContent).toContain('You may not see these series')
    expect(screen.getByTestId('sherlock-chart-1').textContent).toContain('You may not see the namespace kube-system')
    expect(screen.getByTestId('sherlock-chart-2').dataset.state).toBe('empty')
    expect(screen.getByTestId('sherlock-chart-2').textContent).toContain('No series matchedapp_requests_total')
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-3').dataset.state).toBe('error'))
    expect(screen.getByTestId('sherlock-chart-3').textContent).toContain('what you may see cannot be asked now')
    // Try again asks that chart again, and only it.
    answers[base + '3'] = { status: 200, body: view({ charts: [drawnChart({ unit: 'vcpu', series: [{ line: 'value', role: 'use', name: 'value', points: pts(0.25, 0.001234) }] })] }) }
    fireEvent.click(screen.getByTestId('sherlock-chart-3-again'))
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-3').dataset.state).toBe('ready'))
    expect(asked.filter((u) => u === base + '3')).toHaveLength(2)
    expect(asked).toHaveLength(5)
    // A number of no known unit: its newest value, plain, not as vCPU (0).
    expect(screen.getByTestId('sherlock-chart-3-now').textContent).toBe('0.00123')
    // The queries after the fourth are said, not drawn.
    expect(screen.getByTestId('sherlock-charts-left').textContent).toBe('2 more queries of this answer are not drawn: an answer draws 4 charts, and says what the others showed.')
    await waitFor(() => expect(drawn.length).toBeGreaterThan(0))
  })

  it("reads a shared conversation's charts under its address", async () => {
    const scope = '/api/v1/aiops/cases/12/sherlock'
    answers[scope + '/charts/7/0'] = { status: 200, body: view({ charts: [drawnChart({ series: [{ line: 'value', role: 'use', name: 'value', points: pts(1, 2) }] })] }) }
    render(<AnswerCharts m={answer([made({})])} cluster="prod" shared={scope} link={link} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-0').dataset.state).toBe('ready'))
    expect(asked).toEqual([scope + '/charts/7/0'])
  })

  it('says why nothing is drawn: metrics off, no source, the source away', async () => {
    const base = '/api/v1/sherlock/charts/7/'
    answers[base + '0'] = { status: 200, body: view({ state: 'off', message: "metrics are off: the chart's metrics.enabled is false" }) }
    answers[base + '1'] = { status: 200, body: view({ state: 'none', message: 'this cluster has no metrics source' }) }
    answers[base + '2'] = { status: 200, body: view({ state: 'unreachable', message: 'dial tcp 192.0.2.9:9090: connection refused' }) }
    render(<AnswerCharts m={answer([made({}), made({}), made({})])} cluster="local" link={link} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-2').dataset.state).toBe('unreachable'))
    expect(screen.getByTestId('sherlock-chart-0').textContent).toContain('Metrics are off in this console')
    expect(screen.getByTestId('sherlock-chart-1').textContent).toContain('lakehouse-prod has no metrics source')
    expect(screen.getByTestId('sherlock-chart-2').textContent).toContain('connection refused')
    expect(screen.getByTestId('sherlock-chart-2-again')).toBeTruthy()
    expect(screen.queryByTestId('sherlock-chart-0-again')).toBeNull()
  })

  it('keeps a long title to what its heading holds', () => {
    expect(shortTitle('node_load1')).toBe('node_load1')
    expect(shortTitle('container_memory_working_set_bytes and container_spec_memory_limit_bytes')).toBe('container_memory_working_set_bytes and…')
  })

  it('shows nothing for an answer without charts', () => {
    render(<AnswerCharts m={answer([])} cluster="local" link={link} />)
    expect(screen.queryByTestId('sherlock-charts')).toBeNull()
    expect(asked).toHaveLength(0)
  })
})

describe("Sherlock's answer", () => {
  const conv = (status: SherlockMsg['status']) =>
    ({
      status: { enabled: true, available: true, admin: false },
      conv: { id: 'c1', busy: status !== 'done', rev: 3, messages: [{ id: 6, role: 'user', text: 'Show me the requests', at: '2026-12-04T15:00:00Z' }, answer([made({})], { status })] },
    }) as unknown as SherlockState

  it('draws its charts under its text once it is done, and not while it is written', async () => {
    answers['/api/v1/clusters/prod/sherlock/charts/7/0'] = { status: 200, body: view({ charts: [drawnChart({ series: [{ line: 'value', role: 'use', name: 'value', points: pts(1, 2) }] })] }) }
    const { rerender } = render(<SherlockPane cluster="prod" clusterName="prod" state={conv('answering')} onToast={() => undefined} />)
    expect(screen.queryByTestId('sherlock-charts')).toBeNull()
    rerender(<SherlockPane cluster="prod" clusterName="prod" state={conv('done')} onToast={() => undefined} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-0').dataset.state).toBe('ready'))
    const ans = screen.getByTestId('sherlock-answer')
    // Under the text.
    expect(ans.querySelector('[data-testid="sherlock-text"] ~ [data-testid="sherlock-charts"]')).not.toBeNull()
    expect(asked.filter((u) => u.includes('/charts/'))).toEqual(['/api/v1/clusters/prod/sherlock/charts/7/0'])
  })

  it("on a case's conversation, reads them under the case's address", async () => {
    const scope = '/api/v1/aiops/cases/12/sherlock'
    answers[scope + '/charts/7/0'] = { status: 200, body: view({ charts: [drawnChart({ series: [{ line: 'value', role: 'use', name: 'value', points: pts(1, 2) }] })] }) }
    const shared = { ask: () => Promise.resolve(), scope, stop: () => Promise.resolve(), sub: 'The conversation on C-12', empty: '' }
    render(<SherlockPane cluster="prod" clusterName="prod" state={conv('done')} onToast={() => undefined} shared={shared} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-0').dataset.state).toBe('ready'))
    expect(asked.filter((u) => u.includes('/charts/'))).toEqual([scope + '/charts/7/0'])
  })
})

// Sherlock's chart in R1's states: waiting on a store that has just
// started, and the span before the store's reach hatched.
describe("an answer's chart and the store's reach", () => {
  it('waits on a store that has just started, and hatches the span before its data', async () => {
    const end = (T0 + 6 * 3600) * 1000
    const base = '/api/v1/sherlock/charts/7/'
    const started = new Date(end - 40_000).toISOString()
    answers[base + '0'] = { status: 200, body: view({ charts: [drawnChart({ state: 'waiting', reach: { from: started, basis: 'started', started }, waitSeconds: 210 })] }) }
    const from = new Date(end - 3600_000).toISOString()
    answers[base + '1'] = {
      status: 200,
      body: view({
        charts: [
          drawnChart({
            reach: { from, basis: 'oldest' },
            series: [
              {
                line: 'value',
                role: 'use',
                name: 'value',
                points: [
                  [end / 1000 - 3600, '1'],
                  [end / 1000, '2'],
                ],
              },
            ],
          }),
        ],
      }),
    }
    render(<AnswerCharts m={answer([made({}), made({})])} cluster="local" link={link} />)
    await waitFor(() => expect(screen.getByTestId('sherlock-chart-0').dataset.state).toBe('waiting'))
    expect(screen.getByTestId('sherlock-chart-0').textContent).toContain('Rates draw from its second scrape, within about 4 min of its start.')
    expect(screen.getByTestId('sherlock-chart-0').textContent).not.toContain('No series matched')
    const span = await screen.findByTestId('sherlock-chart-1-before-reach')
    expect(span.textContent).toMatch(/^before .+: the store holds nothing older$/)
  })
})
