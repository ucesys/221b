// What a pod or a workload publishes beyond the catalogue (MX-09): listed
// a page at a time with the source's help text, searched, and charted
// above the list when asked, until taken away.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { LiveContext, LiveStore } from '../api/live'
import { AppMetrics } from './AppMetrics'

vi.mock('./echartsParts', () => ({
  init: () => ({ group: '', setOption: () => {}, on: () => {}, dispatchAction: () => {}, resize: () => {}, dispose: () => {} }),
  connect: () => {},
}))

const T0 = Date.UTC(2026, 11, 4, 8, 10) / 1000
const win = { start: new Date(T0 * 1000).toISOString(), end: new Date((T0 + 3600) * 1000).toISOString(), stepSeconds: 30, rateSeconds: 120, span: '1h' }
const base = { cluster: 'local', clusterName: 'lakehouse-prod', kind: 'pod', namespace: 'analytics', name: 'engine-executor-3', state: 'ready', charts: [], inFlight: 8, window: win }
const names = ['engine_spill_bytes_total', 'engine_task_duration_seconds', 'engine_tasks_running', 'fabric_connection_drops_total', 'jvm_memory_used_bytes', 'orders_count', 'rpc_latency_seconds']

let asked: string[] = []

function answer(url: string): unknown {
  const u = new URL(url, 'http://x')
  if (u.pathname.endsWith('/application')) {
    const offset = Number(u.searchParams.get('offset') ?? 0)
    const q = u.searchParams.get('q') ?? ''
    const all = names.filter((n) => n.includes(q))
    return { ...base, application: { total: all.length, offset, metrics: all.slice(offset, offset + 5).map((n) => ({ name: n, type: n.endsWith('_total') ? 'counter' : 'gauge', help: `help of ${n}`, series: 2 })) } }
  }
  const metric = decodeURIComponent(u.pathname.split('/').pop()!)
  return {
    ...base,
    charts: [
      {
        key: `app:${metric}`,
        title: metric,
        subtitle: 'counter · a second, the series added',
        unit: 'per-s',
        wide: true,
        state: 'ready',
        metrics: [metric],
        series: [
          {
            line: 'rate',
            role: 'use',
            name: 'a second',
            points: [
              [T0, '0'],
              [T0 + 30, '1'],
            ],
          },
        ],
      },
    ],
  }
}

function show(el: ReactElement) {
  return render(<LiveContext.Provider value={new LiveStore()}>{el}</LiveContext.Provider>)
}

beforeEach(() => {
  asked = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      asked.push(url)
      return new Response(JSON.stringify(answer(url)), { status: 200 })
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

const rows = () => screen.queryAllByTestId('app-metric').map((r) => r.dataset.metric)

describe('AppMetrics', () => {
  it('lists a page with the help text, pages and searches, and charts one above the list until taken away', async () => {
    show(<AppMetrics base="/api/v1/metrics/pods/analytics/engine-executor-3" query="window=1h" who="this pod" />)
    await waitFor(() => expect(rows()).toHaveLength(5))
    expect(asked).toEqual(['/api/v1/metrics/pods/analytics/engine-executor-3/application?window=1h'])
    expect(screen.getByTestId('app-metrics-count').textContent).toContain('7 metrics this pod publishes beyond the catalogue')
    expect(screen.getByTestId('app-metrics-page').textContent).toContain('1–5 of 7')
    expect(screen.getAllByTestId('app-metric')[3]!.textContent).toContain('help of fabric_connection_drops_total')
    fireEvent.click(screen.getByTestId('app-metrics-next'))
    await waitFor(() => expect(rows()).toEqual(['orders_count', 'rpc_latency_seconds']))
    expect(asked.at(-1)).toBe('/api/v1/metrics/pods/analytics/engine-executor-3/application?window=1h&offset=5')
    fireEvent.change(screen.getByTestId('app-metrics-search'), { target: { value: 'fabric' } })
    await waitFor(() => expect(rows()).toEqual(['fabric_connection_drops_total']))
    fireEvent.click(screen.getByTestId('app-metric-chart'))
    const chart = await screen.findByTestId('app-chart-fabric_connection_drops_total')
    await waitFor(() => expect(chart.dataset.state).toBe('ready'))
    expect(asked.at(-1)).toBe('/api/v1/metrics/pods/analytics/engine-executor-3/application/fabric_connection_drops_total?window=1h&type=counter')
    expect(screen.getByTestId('app-metric').textContent).toContain('Charted above')
    fireEvent.click(screen.getByTestId('app-chart-remove'))
    expect(screen.queryByTestId('app-chart-fabric_connection_drops_total')).toBeNull()
    expect(screen.getByTestId('app-metric-chart')).toBeTruthy()
  })

  it("asks for a workload's only when listed", async () => {
    show(<AppMetrics base="/api/v1/metrics/workloads/statefulsets/analytics/engine-executor" query="window=6h" who="its pods" folded />)
    expect(screen.getByTestId('app-metrics-count').textContent).toContain('what its pods publish beyond the catalogue')
    expect(asked).toEqual([])
    fireEvent.click(screen.getByTestId('app-metrics-open'))
    await waitFor(() => expect(rows()).toHaveLength(5))
    expect(asked).toEqual(['/api/v1/metrics/workloads/statefulsets/analytics/engine-executor/application?window=6h'])
  })
})
