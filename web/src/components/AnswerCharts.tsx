import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { jsonHeaders, unauthorized } from '../api/auth'
import { errorText } from '../api/details'
import { MAX_ANSWER_CHARTS, sherlockChartPath, type SherlockChart, type SherlockMsg } from '../api/sherlock'
import { beforeReach, fMoment, fUnit, MetricChart, type MetricUnit } from './MetricChart'
import { BeforeWords, WaitingWords, type MetricChartAnswer, type MetricsView } from './MetricsTab'

// The charts under one of Sherlock's answers (Phase 14, M1): each metric
// query the answer made over a window, drawn with the drawers' chart. The
// answer keeps only the query and its window; the series are asked of the
// console when the chart comes into view, which reads them as the person
// looking, never as the one who asked: on a case's or a proposed change's
// conversation, each reader is drawn what they may see (SR-19), or told the
// right they need. The states are the drawers': no series, cut off,
// refused, metrics off, no source, the source cannot be reached, waiting
// on a store that has just started; the span of the window before the
// store's data is hatched (docs/design/observability/SherlockChart).

const UNITS: MetricUnit[] = ['vcpu', 'bytes', 'ratio', 'count', 'bytes-per-s', 'per-s', 'seconds', 'number']

/**
 * The unit a chart is drawn in. One the console could not tell is drawn as
 * a plain number: vCPU's format is a number with no unit after it.
 */
function unitOf(u: string | undefined): MetricUnit {
  // A metric whose unit cannot be told is a plain number, not vCPU.
  return UNITS.includes(u as MetricUnit) ? (u as MetricUnit) : 'number'
}

function seconds(s: number): string {
  if (s >= 3600 && s % 3600 === 0) return `${s / 3600} h`
  if (s >= 60 && s % 60 === 0) return `${s / 60} min`
  return `${s} s`
}

/** The window a chart covers, in words: Dec 4, 09:00 to 15:00 · a point every 90 s. */
export function windowText(c: Pick<SherlockChart, 'start' | 'end' | 'stepSeconds'>): string {
  const start = Date.parse(c.start)
  const end = Date.parse(c.end)
  return `${fMoment(start, true)} to ${fMoment(end, end - start > 20 * 3600_000)} · a point every ${seconds(c.stepSeconds)}`
}

/** The longest title a chart's heading takes at 390 px, which does not wrap. */
const TITLE_MAX = 40

/** A chart's title as its heading shows it; the query below it says the rest. */
export function shortTitle(t: string): string {
  return t.length > TITLE_MAX ? t.slice(0, TITLE_MAX - 1).trimEnd() + '…' : t
}

/** The words of a kind of object in a link: "pod", "claim". */
function kindWord(kind: string): string {
  return kind === 'PersistentVolumeClaim' ? 'claim' : kind.toLowerCase()
}

/** What a chart that drew nothing says in its place. */
function emptyOf(c: MetricChartAnswer, inFlight: number, start: number, end: number, now: number): ReactNode {
  if (c.state === 'waiting') return <WaitingWords c={c} end={end} now={now} />
  if (c.state === 'empty' && c.reach && Date.parse(c.reach.from) >= end) return <BeforeWords reach={c.reach} start={start} end={end} />
  if (c.state === 'empty') {
    return (
      <span>
        <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>No series matched</b>
        {(c.metrics ?? []).length > 0 && (
          <span className="rk-mono" style={{ fontSize: 11.5 }}>
            {(c.metrics ?? []).join(', ')}
          </span>
        )}
        <span style={{ display: 'block', marginTop: 4 }}>In this window, or of what you may see.</span>
      </span>
    )
  }
  const head: Record<string, string> = { refused: 'You may not see these series', timeout: 'Cut off', busy: 'Waiting for a free slot', failed: 'The query failed' }
  return (
    <span>
      <b style={{ display: 'block', fontWeight: 500, color: c.state === 'refused' ? 'var(--fg2)' : 'var(--err)' }}>{head[c.state] ?? c.state}</b>
      <span>{c.message}</span>
      {c.state === 'busy' && <span style={{ display: 'block', marginTop: 4 }}>The cluster takes {inFlight} queries at a time.</span>}
    </span>
  )
}

/** What a chart says when the console asks nothing, or cannot. */
function stateText(v: MetricsView): ReactNode {
  switch (v.state) {
    case 'off':
      return (
        <span>
          <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>Metrics are off in this console</b>
          {v.message}
        </span>
      )
    case 'none':
      return (
        <span>
          <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>{v.clusterName} has no metrics source</b>A SuperAdmin sets one in Administration › Observability.
        </span>
      )
    case 'unreachable':
      return (
        <span>
          <b style={{ display: 'block', fontWeight: 500, color: 'var(--err)' }}>{v.clusterName}&apos;s metrics source cannot be reached</b>
          {v.message}
        </span>
      )
  }
  return v.message
}

interface Read {
  view: MetricsView | null
  error: string
  loading: boolean
  /** When it was read. */
  at: number
}

/** One chart of an answer: asked when it comes into view, and again on Try again. */
function AnswerChart({ c, url, link, testId }: { c: SherlockChart; url: string; link: (url: string, label: string) => ReactNode | null; testId: string }) {
  const box = useRef<HTMLDivElement>(null)
  const [seen, setSeen] = useState(() => typeof IntersectionObserver === 'undefined')
  const [asked, setAsked] = useState(0)
  const [read, setRead] = useState<Read>({ view: null, error: '', loading: true, at: 0 })
  const again = useCallback(() => {
    setRead((r) => ({ ...r, loading: true }))
    setAsked((n) => n + 1)
  }, [])

  // A long conversation asks only for the charts someone scrolls to.
  useEffect(() => {
    const el = box.current
    if (seen || !el) return
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setSeen(true)
      },
      { rootMargin: '200px' },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [seen])

  useEffect(() => {
    if (!seen) return
    let stale = false
    fetch(url, { headers: jsonHeaders(true) })
      .then(async (r) => {
        if (stale || unauthorized(r)) return
        if (!r.ok) {
          const error = await errorText(r)
          if (!stale) setRead({ view: null, error, loading: false, at: Date.now() })
          return
        }
        const view = (await r.json()) as MetricsView
        if (!stale) setRead({ view, error: '', loading: false, at: Date.now() })
      })
      .catch(() => {
        if (!stale) setRead({ view: null, error: 'Could not reach the server.', loading: false, at: Date.now() })
      })
    return () => {
      stale = true
    }
  }, [seen, url, asked])

  const start = Date.parse(c.start)
  const end = Date.parse(c.end)
  const unit = unitOf(c.unit)
  const v = read.view
  const a = v?.charts?.[0]
  const ready = !read.loading && a?.state === 'ready'
  const lines = ready ? a.series : []
  // A number of no known unit: the newest value of one series, or how many there are.
  const now = ready && !c.unit && lines.length > 1 ? `${lines.length} series` : ready && !c.unit && lines.length === 1 ? fUnit(Number(lines[0]!.points.at(-1)?.[1]), unit) : undefined
  let empty: ReactNode = undefined
  let state = 'loading'
  if (read.loading) empty = "Asking the cluster's metrics source…"
  else if (read.error) {
    state = 'error'
    empty = (
      <span>
        <b style={{ display: 'block', fontWeight: 500, color: 'var(--err)' }}>The chart could not be read</b>
        {read.error}
      </span>
    )
  } else if (v && !a) {
    state = v.state
    empty = stateText(v)
  } else if (a && v) {
    state = a.state
    if (!ready) empty = emptyOf(a, v.inFlight, start, end, read.at)
  }
  const retry = !read.loading && (read.error || v?.state === 'unreachable' || a?.state === 'failed' || a?.state === 'timeout' || a?.state === 'busy')
  const object = c.object
    ? link(`221b://${c.object.kind}/${c.object.namespace ? c.object.namespace + '/' : ''}${c.object.name}?tab=metrics`, `Open ${kindWord(c.object.kind)} ${c.object.namespace ? c.object.namespace + '/' : ''}${c.object.name} →`)
    : null
  const footer = (
    <>
      {ready && a.cut && a.cut.length > 0 && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12, display: 'block', padding: '6px 10px' }} data-testid={`${testId}-cut`}>
          {a.cut.join('; ')}.
        </p>
      )}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '4px 12px', fontSize: 12 }}>
        {object && (
          <span className="rk-refbtn" data-testid={`${testId}-object`}>
            {object}
          </span>
        )}
        <details style={{ minWidth: 0, flex: '1 1 200px' }} data-testid={`${testId}-query`}>
          <summary style={{ color: 'var(--fg3)', cursor: 'pointer' }}>The query</summary>
          <code className="rk-mono" style={{ display: 'block', marginTop: 4, fontSize: 11.5, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', color: 'var(--fg2)' }}>
            {c.query}
          </code>
        </details>
        {retry && (
          <button className="rk-btn" data-size="sm" style={{ marginLeft: 'auto' }} onClick={again} data-testid={`${testId}-again`}>
            Try again
          </button>
        )}
      </div>
    </>
  )
  return (
    <div ref={box} style={{ minWidth: 0 }}>
      <MetricChart
        title={shortTitle(c.title)}
        subtitle={[c.about, windowText(c)].filter(Boolean).join(' · ')}
        unit={unit}
        lines={lines}
        start={start}
        end={end}
        empty={ready ? undefined : empty}
        waiting={!read.loading && a?.state === 'waiting'}
        before={ready ? beforeReach(a.reach, start, end) : undefined}
        now={now}
        footer={footer}
        height={150}
        testId={testId}
        state={state}
      />
    </div>
  )
}

/**
 * The charts under an answer: see the top of the file. shared is a shared
 * conversation's address, whose charts are read under it.
 */
export function AnswerCharts({ m, cluster, shared, link }: { m: SherlockMsg; cluster: string; shared?: string; link: (url: string, label: string) => ReactNode | null }) {
  const charts = (m.charts ?? []).slice(0, MAX_ANSWER_CHARTS)
  const left = m.chartsLeft ?? 0
  if (charts.length === 0 && left === 0) return null
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }} data-testid="sherlock-charts">
      {charts.map((c, i) => (
        <AnswerChart key={`${m.id}/${i}`} c={c} url={sherlockChartPath(cluster, m.id, i, shared)} link={link} testId={`sherlock-chart-${i}`} />
      ))}
      {left > 0 && (
        <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }} data-testid="sherlock-charts-left">
          {left === 1 ? 'One more query' : `${left} more queries`} of this answer {left === 1 ? 'is' : 'are'} not drawn: an answer draws {MAX_ANSWER_CHARTS} charts, and says what the others showed.
        </p>
      )}
    </div>
  )
}
