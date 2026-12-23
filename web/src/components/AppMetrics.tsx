import { useState } from 'react'
import { useDetails } from '../api/details'
import { MetricChart, type MetricUnit } from './MetricChart'
import type { MetricChartAnswer, MetricsView } from './MetricsTab'

// What a pod or a workload publishes beyond the catalogue (MX-09, as drawn
// in PodMetrics and WorkloadMetrics): its metrics' names, types and help
// text, read from the source a page at a time, and a chart of one when
// asked, above the list: a counter as a rate, a gauge as it is, a
// histogram as p50, p90 and p99.

/** One metric of the list. */
export interface AppMetric {
  name: string
  type: string
  help?: string
  unit?: string
  series: number
}

/** The list as the server answers it. */
export interface AppMetricsView extends MetricsView {
  application?: { total: number; offset: number; metrics: AppMetric[]; cut?: string[] }
}

interface Props {
  /** The read of the object's metrics, without its window: "/api/v1/metrics/pods/web/shop". */
  base: string
  /** The window's parameters. */
  query: string
  /** "this pod", "its pods". */
  who: string
  /** A workload's list waits for List them. */
  folded?: boolean
  onNarrow?: (start: number, end: number) => void
}

const PAGE = 5

/** The application metrics of a pod or workload: see the top of the file. */
export function AppMetrics({ base, query, who, folded, onNarrow }: Props) {
  const [open, setOpen] = useState(!folded)
  const [offset, setOffset] = useState(0)
  const [search, setSearch] = useState('')
  const [charted, setCharted] = useState<AppMetric[]>([])
  const q = new URLSearchParams(query)
  if (offset) q.set('offset', String(offset))
  if (search) q.set('q', search)
  const url = open ? `${base}/application?${q}` : null
  const d = useDetails<AppMetricsView>(url, url ?? '')
  const list = d.data?.application
  const total = list?.total ?? 0
  const isCharted = (name: string) => charted.some((c) => c.name === name)

  return (
    <>
      {charted.map((m) => (
        <AppChart key={m.name} base={base} query={query} metric={m} onNarrow={onNarrow} onRemove={() => setCharted((cs) => cs.filter((c) => c.name !== m.name))} />
      ))}
      <section className="rk-card" aria-label="Application metrics" data-testid="app-metrics" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 10, gridColumn: '1 / -1' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px 10px' }}>
          <h3 className="rk-h">Application metrics</h3>
          <span style={{ fontSize: 12.5, color: 'var(--fg3)' }} data-testid="app-metrics-count">
            {list ? `${total} ${total === 1 ? 'metric' : 'metrics'} ${who} ${folded ? 'publish' : 'publishes'} beyond the catalogue` : `what ${who} ${folded ? 'publish' : 'publishes'} beyond the catalogue`} · their names and help text, read
            from the source
          </span>
          {!open && (
            <button className="rk-btn" style={{ marginLeft: 'auto' }} onClick={() => setOpen(true)} data-testid="app-metrics-open">
              List them
            </button>
          )}
          {open && (
            <input
              type="search"
              placeholder="Search metrics"
              aria-label="Search metrics"
              value={search}
              onChange={(e) => {
                setSearch(e.target.value)
                setOffset(0)
              }}
              style={{ marginLeft: 'auto', minWidth: 200, font: 'inherit', fontSize: 12.5, padding: '5px 9px', borderRadius: 6, border: '1px solid var(--line2)', background: 'var(--surface)', color: 'var(--fg)' }}
              data-testid="app-metrics-search"
            />
          )}
        </div>
        {open && d.error && !list && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--err)' }}>{d.error}</p>}
        {open && d.data && !list && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>{d.data.message}</p>}
        {open && !d.data && !d.error && <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>Asking the cluster's metrics source…</p>}
        {list && list.metrics.length === 0 && (
          <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>{search ? `No metric's name holds “${search}”.` : `None: ${who} ${folded ? 'publish' : 'publishes'} only what the catalogue charts.`}</p>
        )}
        {list && list.metrics.length > 0 && (
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 12.5 }}>
              <thead>
                <tr style={{ textAlign: 'left', color: 'var(--fg2)', background: 'var(--surface2)' }}>
                  <th scope="col" style={{ padding: '8px 10px', fontWeight: 600 }}>
                    Metric
                  </th>
                  <th scope="col" style={{ padding: '8px 10px', fontWeight: 600 }}>
                    Type
                  </th>
                  <th scope="col" style={{ padding: '8px 10px', fontWeight: 600 }}>
                    What it measures
                  </th>
                  <th scope="col" style={{ padding: '8px 10px', fontWeight: 600, textAlign: 'right' }}>
                    Series
                  </th>
                  <th scope="col" style={{ padding: '8px 10px' }}>
                    <span className="rk-sr">Chart</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {list.metrics.map((m) => (
                  <tr key={m.name} style={{ borderTop: '1px solid var(--line)' }} data-testid="app-metric" data-metric={m.name}>
                    <td className="rk-mono" style={{ padding: '8px 10px', overflowWrap: 'anywhere' }}>
                      {m.name}
                    </td>
                    <td style={{ padding: '8px 10px' }}>
                      <span className="rk-count">{m.type}</span>
                    </td>
                    <td style={{ padding: '8px 10px', color: 'var(--fg2)' }}>{m.help || '—'}</td>
                    <td className="rk-mono" style={{ padding: '8px 10px', textAlign: 'right' }}>
                      {m.series}
                    </td>
                    <td style={{ padding: '8px 10px', textAlign: 'right' }}>
                      {isCharted(m.name) ? (
                        <span className="rk-pill" data-tone="ok" style={{ height: 22, fontSize: 11.5 }}>
                          Charted above
                        </span>
                      ) : (
                        <button className="rk-btn" data-size="sm" onClick={() => setCharted((cs) => [...cs, m])} data-testid="app-metric-chart">
                          Chart
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {list && total > 0 && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5, color: 'var(--fg3)' }}>
            <span data-testid="app-metrics-page">
              {list.offset + 1}–{list.offset + list.metrics.length} of {total} · counters are drawn as a rate, gauges as they are, histograms as p50, p90 and p99
            </span>
            <span style={{ marginLeft: 'auto' }} />
            {list.offset > 0 && (
              <button className="rk-btn" data-size="sm" onClick={() => setOffset(Math.max(0, list.offset - PAGE))}>
                Previous {PAGE}
              </button>
            )}
            {list.offset + list.metrics.length < total && (
              <button className="rk-btn" data-size="sm" onClick={() => setOffset(list.offset + PAGE)} data-testid="app-metrics-next">
                Next {Math.min(PAGE, total - list.offset - list.metrics.length)}
              </button>
            )}
          </div>
        )}
        {list?.cut && list.cut.length > 0 && (
          <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12, display: 'block', padding: '6px 10px' }}>
            {list.cut.join('; ')}.
          </p>
        )}
      </section>
    </>
  )
}

/** One application metric, charted above the list until taken away. */
function AppChart({ base, query, metric, onRemove, onNarrow }: { base: string; query: string; metric: AppMetric; onRemove: () => void; onNarrow?: (s: number, e: number) => void }) {
  const q = new URLSearchParams(query)
  q.set('type', ['counter', 'gauge', 'histogram', 'summary'].includes(metric.type) ? metric.type : 'gauge')
  const url = `${base}/application/${encodeURIComponent(metric.name)}?${q}`
  const d = useDetails<MetricsView>(url, url)
  const c: MetricChartAnswer | undefined = d.data?.charts[0]
  const start = d.data?.window ? Date.parse(d.data.window.start) : 0
  const end = d.data?.window ? Date.parse(d.data.window.end) : 0
  const take = (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
      <span style={{ fontSize: 12, color: 'var(--fg3)' }}>From {d.data?.kind === 'workload' ? 'its pods’' : 'the pod’s'} own metrics, charted on request.</span>
      <button className="rk-btn" data-size="sm" onClick={onRemove} data-testid="app-chart-remove">
        Take the chart away
      </button>
    </div>
  )
  if (!c) {
    return (
      <MetricChart
        title={metric.name}
        subtitle={metric.type}
        unit={'count' as MetricUnit}
        lines={[]}
        start={0}
        end={0}
        empty={d.error || d.data?.message || 'Asking the cluster’s metrics source…'}
        footer={take}
        wide
        testId={`app-chart-${metric.name}`}
        state="loading"
      />
    )
  }
  return (
    <MetricChart
      title={c.title}
      subtitle={c.subtitle}
      unit={c.unit}
      lines={c.state === 'ready' ? c.series : []}
      start={start}
      end={end}
      empty={c.state === 'ready' ? undefined : c.state === 'empty' ? `No series matched ${c.metrics.join(', ')}` : c.message}
      footer={
        <>
          {c.cut && c.cut.length > 0 && (
            <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12, display: 'block', padding: '6px 10px' }}>
              {c.cut.join('; ')}.
            </p>
          )}
          {take}
        </>
      }
      wide
      onNarrow={onNarrow}
      testId={`app-chart-${metric.name}`}
      state={c.state}
    />
  )
}
