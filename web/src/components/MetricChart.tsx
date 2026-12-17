import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'

// A chart of a metric over time (MX-09), the shared piece beside
// DataTable: drawn with Apache ECharts on canvas, in the app's theme
// (light or dark, read from its tokens and redrawn when it changes), with
// a table of the values behind it for those who do not see the chart, and
// a summary as its accessible name. Every chart on a page shows the same
// moment on hover; dragging across one narrows the window (onNarrow).

/** What a chart's values are. */
/** number: a figure whose unit cannot be told from the metric's name. */
export type MetricUnit = 'vcpu' | 'bytes' | 'ratio' | 'count' | 'bytes-per-s' | 'per-s' | 'seconds' | 'number'

/** How a line is drawn: the object's own figure, or a mark beside it. */
export type LineRole = 'use' | 'request' | 'limit' | 'requested' | 'allocatable' | 'size' | 'bars' | 'median'

/** One line: [seconds, "value"] points, as Prometheus writes them. */
export interface ChartLine {
  line: string
  role: LineRole
  name: string
  points: [number, string][]
}

/**
 * How far back a store's data reaches, as a chart's answer carries it:
 * where its data begins, what puts it there, and for a store that holds
 * nothing from before its start, when it started.
 */
export interface StoreReach {
  from: string
  basis: 'retention' | 'probe' | 'oldest' | 'started'
  retentionSeconds?: number
  started?: string
}

/** A short length of time: 40 s, 4 min, 3 h, 2 days. */
export function ago(seconds: number): string {
  const s = Math.max(1, Math.round(seconds))
  if (s < 60) return `${s} s`
  if (s < 2 * 3600) return `${Math.ceil(s / 60)} min`
  if (s < 2 * 86400) return `${Math.round(s / 3600)} h`
  return `${Math.round(s / 86400)} days`
}

function days(seconds: number): string {
  if (seconds >= 2 * 86400) return `${Math.floor(seconds / 86400)} days`
  if (seconds >= 86400) return '1 day'
  return ago(seconds)
}

/** A moment as a caption says it: the day for a long window, else the time. */
function fWhen(ms: number, long: boolean): string {
  return long ? new Date(ms).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) : fMoment(ms)
}

/** What puts the store's reach where it is, in words: "this source keeps 3 days". */
export function reachWhy(r: StoreReach): string {
  switch (r.basis) {
    case 'retention':
      return `this source keeps ${days(r.retentionSeconds ?? 0)}`
    case 'probe':
      return `this source holds samples from ${days(r.retentionSeconds ?? 0)} back`
    case 'started':
      return r.started ? `Prometheus started at ${fMoment(Date.parse(r.started))}` : 'Prometheus started then'
  }
  return 'the store holds nothing older'
}

/**
 * The span before the store's reach, from the window's start, with its
 * caption as MetricsStates draws it ("before Dec 1: this source keeps 3
 * days"); none where the window starts within the store's data.
 */
export function beforeReach(r: StoreReach | undefined, start: number, end: number): { from: number; caption: string } | undefined {
  if (!r) return undefined
  const from = Date.parse(r.from)
  if (!Number.isFinite(from) || from <= start || end <= start) return undefined
  return { from: Math.min(from, end), caption: `before ${fWhen(from, end - start > 36 * 3600_000)}: ${reachWhy(r)}` }
}

/**
 * Why a window of that many seconds, ending at end, cannot be filled by
 * the store: it starts before the store's reach. "" where it can.
 */
export function cannotFill(r: StoreReach | undefined, end: number, seconds: number): string {
  if (!r) return ''
  const from = Date.parse(r.from)
  if (!Number.isFinite(from) || end - seconds * 1000 >= from) return ''
  const why = reachWhy(r)
  return why.charAt(0).toUpperCase() + why.slice(1)
}

/**
 * The words of a chart that waits on a store that has just started: when
 * it started, and within what time of its start its rates draw.
 */
export function waitingWords(c: { reach?: StoreReach; waitSeconds?: number }, end: number, now: number): { head: string; line: string } {
  const started = c.reach?.started ? Date.parse(c.reach.started) : NaN
  const age = Number.isFinite(started) ? ago((end - started) / 1000) : ''
  const head = !age ? 'The store has just started' : now - end > 60_000 ? `Prometheus had started ${age} before this window ended` : `Prometheus started ${age} ago`
  const within = c.waitSeconds ? `, within about ${ago(c.waitSeconds)} of its start` : ''
  return { head, line: `Rates draw from its second scrape${within}.` }
}

/** A moment marked on the chart: a pod started, a warning fired. */
export interface ChartMoment {
  at: number
  text: string
}

/** The usual range of the chart's own figure: a shaded band with dashed edges, named in the legend (MX-45). */
export interface ChartBand {
  low: number
  high: number
  /** Its words in the legend, before its two values: "usual range". */
  name: string
}

/** A band in words: "usual range 1.8 GiB to 2.5 GiB". */
function bandText(b: ChartBand, unit: MetricUnit): string {
  return b.low === b.high ? `${b.name} ${fUnit(b.low, unit)}` : `${b.name} ${fUnit(b.low, unit)} to ${fUnit(b.high, unit)}`
}

interface Props {
  title: string
  /** The title is a metric's name, written as it is. */
  code?: boolean
  subtitle?: string
  unit: MetricUnit
  lines: ChartLine[]
  /** The window, in milliseconds. */
  start: number
  end: number
  moments?: ChartMoment[]
  /** The usual range of the figure, shaded behind the lines. */
  band?: ChartBand
  /** Said in the middle of the plot, in place of lines: "No series matched". */
  empty?: ReactNode
  /** The place of a chart that waits for the store's scrapes, drawn as waiting is: its words under it. */
  waiting?: boolean
  /** The span before the store's reach, drawn hatched with its caption. */
  before?: { from: number; caption: string }
  /** What the corner says beside the title; the newest values when not given. */
  now?: string
  /** The legend's note, after the swatches. */
  note?: ReactNode
  /** Under the legend: a cut answer, a retry. */
  footer?: ReactNode
  wide?: boolean
  height?: number
  onNarrow?: (start: number, end: number) => void
  testId?: string
  state?: string
}

const GROUP = '221b-metrics'

/** Where the plot sits in its box, which the span before the store's reach is drawn over. */
const GRID = { left: 48, right: 12, top: 18, bottom: 22 }

/** A value in its unit, short: 0.81, 7.1 GiB, 4%, 96 MiB/s. */
export function fUnit(v: number, unit: MetricUnit): string {
  if (!Number.isFinite(v)) return '–'
  switch (unit) {
    case 'vcpu':
      return trim(v < 10 ? v.toFixed(2) : v.toFixed(1))
    case 'bytes':
      return fSize(v)
    case 'bytes-per-s':
      return fSize(v) + '/s'
    case 'ratio': {
      const p = v * 100
      return trim(p < 10 && p !== 0 ? p.toFixed(1) : p.toFixed(0)) + '%'
    }
    case 'count':
      return String(Math.round(v))
    case 'seconds':
      return v < 1 ? trim((v * 1000).toFixed(v < 0.01 ? 1 : 0)) + ' ms' : trim(v.toFixed(v < 10 ? 2 : 0)) + ' s'
    case 'per-s':
      return trim(v < 10 ? v.toFixed(2) : v.toFixed(0)) + '/s'
    case 'number':
      return Number(v.toPrecision(3)).toLocaleString('en-US', { maximumSignificantDigits: 3 })
  }
}

function trim(s: string): string {
  return s.includes('.') ? s.replace(/\.?0+$/, '') : s
}

function fSize(b: number): string {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let i = 0
  let v = Math.abs(b)
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  const n = v < 10 && i > 0 ? v.toFixed(1) : v.toFixed(0)
  return `${b < 0 ? '-' : ''}${trim(n)} ${units[i]}`
}

/** A moment as the charts' axes and tables say it: 14:10, or Dec 4 for a long window. */
export function fMoment(ms: number, long = false): string {
  const d = new Date(ms)
  return long ? d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ', ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }) : d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
}

/** The values of a line: [milliseconds, number]; a count is a whole number. */
function valuesOf(l: ChartLine, unit: MetricUnit): [number, number][] {
  return l.points.map(([t, v]) => {
    const n = Number(v)
    return [t * 1000, unit === 'count' ? Math.round(n) : n]
  })
}

/** The newest value of each of the object's own lines, summed where a line has a series for each pod. */
export function newest(lines: ChartLine[], unit: MetricUnit): string {
  const own = lines.filter((l) => l.role === 'use' || l.role === 'bars')
  if (own.length === 0) return ''
  const byLine = new Map<string, ChartLine[]>()
  for (const l of own) byLine.set(l.line, [...(byLine.get(l.line) ?? []), l])
  const parts: string[] = []
  let all = false
  for (const ls of byLine.values()) {
    const lasts = ls.map((l) => Number(l.points[l.points.length - 1]?.[1])).filter((v) => Number.isFinite(v))
    if (lasts.length === 0) continue
    if (ls.length === 1) {
      parts.push(fUnit(lasts[0] ?? NaN, unit))
    } else if (unit === 'ratio' || unit === 'count') {
      return `${ls.length} series`
    } else {
      all = true
      parts.push(
        fUnit(
          lasts.reduce((a, b) => a + b, 0),
          unit,
        ),
      )
    }
  }
  return parts.length ? parts.join(' · ') + (all ? ' in all' : ' now') : ''
}

/** The words a screen reader says for the chart: each line's range and last value. */
export function summary(title: string, lines: ChartLine[], unit: MetricUnit): string {
  if (lines.length === 0) return `${title}: no values`
  const parts = lines.slice(0, 12).map((l) => {
    const vs = valuesOf(l, unit)
      .map(([, v]) => v)
      .filter(Number.isFinite)
    if (vs.length === 0) return `${l.name}: no values`
    const lo = Math.min(...vs)
    const hi = Math.max(...vs)
    const last = vs[vs.length - 1] ?? NaN
    return lo === hi ? `${l.name} ${fUnit(last, unit)}` : `${l.name} from ${fUnit(lo, unit)} to ${fUnit(hi, unit)}, last ${fUnit(last, unit)}`
  })
  return `${title}: ${parts.join('; ')}${lines.length > 12 ? `; and ${lines.length - 12} more` : ''}.`
}

// The tokens the charts are drawn with, read from the app's theme.
interface Ink {
  fg2: string
  fg3: string
  line: string
  line2: string
  surface: string
  err: string
  font: string
  series: string[]
}

function inkOf(el: Element): Ink {
  const cs = getComputedStyle(el)
  const v = (name: string, fallback: string) => cs.getPropertyValue(name).trim() || fallback
  return {
    fg2: v('--fg2', '#3f4651'),
    fg3: v('--fg3', '#5b636e'),
    line: v('--line', '#e1e4e8'),
    line2: v('--line2', '#c9cfd6'),
    surface: v('--surface', '#ffffff'),
    err: v('--err', '#b52c22'),
    font: v('--font', 'sans-serif'),
    series: [v('--accent', '#0a6e69'), v('--info', '#1f5dbd'), v('--warn', '#975300'), v('--y-bool', '#7b3ba8'), v('--ok', '#19703a'), v('--fg3', '#5b636e'), v('--y-key', '#0b5a86'), v('--err', '#b52c22')],
  }
}

/** The colour and dash of each line, for the plot and its legend. */
export function looks(lines: ChartLine[], ink: Pick<Ink, 'series' | 'fg3' | 'err'>): { color: string; dash: number[] | null }[] {
  let n = 0
  return lines.map((l) => {
    switch (l.role) {
      case 'request':
      case 'requested':
        return { color: ink.fg3, dash: [3, 3] }
      case 'median':
        return { color: ink.fg3, dash: [8, 4, 2, 4] }
      case 'limit':
      case 'allocatable':
      case 'size':
        return { color: ink.err, dash: [6, 4] }
    }
    return { color: ink.series[n++ % ink.series.length] ?? ink.fg3, dash: null }
  })
}

function optionOf(p: Props, ink: Ink, long: boolean) {
  const look = looks(p.lines, ink)
  return {
    animation: false,
    textStyle: { fontFamily: ink.font },
    grid: { ...GRID },
    tooltip: {
      trigger: 'axis',
      confine: true,
      backgroundColor: ink.surface,
      borderColor: ink.line2,
      textStyle: { color: ink.fg2, fontSize: 12 },
      valueFormatter: (v: unknown) => fUnit(Number(v), p.unit),
    },
    brush: p.onNarrow ? { xAxisIndex: 0, brushType: 'lineX', brushMode: 'single', transformable: false, brushStyle: { color: 'rgba(120,130,140,0.15)', borderColor: ink.line2 } } : undefined,
    xAxis: {
      type: 'time',
      min: p.start,
      max: p.end,
      axisLine: { lineStyle: { color: ink.line2 } },
      axisTick: { show: false },
      axisLabel: { color: ink.fg3, fontSize: 10.5, hideOverlap: true, formatter: (v: number) => (long ? new Date(v).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) : fMoment(v)) },
      splitLine: { show: false },
    },
    yAxis: {
      type: 'value',
      min: 0,
      max: p.unit === 'ratio' ? (v: { max: number }) => (v.max > 1 ? v.max : Math.max(v.max * 1.2, 0.05)) : undefined,
      // A count is whole: ticks at 0.2 would read 0, 0, 0, 1, 1, 1.
      minInterval: p.unit === 'count' ? 1 : undefined,
      axisLabel: { color: ink.fg3, fontSize: 10.5, formatter: (v: number) => fUnit(v, p.unit) },
      splitLine: { lineStyle: { color: ink.line } },
    },
    series: [
      ...p.lines.map((l, i) => {
        const data = valuesOf(l, p.unit)
        const lk = look[i] ?? { color: ink.fg3, dash: null }
        const base = { name: l.name, data, color: lk.color }
        if (l.role === 'bars') return { ...base, type: 'bar', stack: 'bars', barMaxWidth: 6 }
        return {
          ...base,
          type: 'line',
          showSymbol: false,
          connectNulls: false,
          lineStyle: { width: lk.dash ? 1.3 : 1.6, type: lk.dash ?? 'solid', color: lk.color },
          ...(i === 0 && p.moments?.length
            ? {
                markLine: {
                  silent: true,
                  symbol: 'none',
                  lineStyle: { color: ink.fg3, type: [4, 3], width: 1 },
                  // Along its line, as it always was; with a band, above the chart, where no line crosses its words.
                  label: { color: ink.fg3, fontSize: 10.5, formatter: (m: { name: string }) => m.name, position: p.band ? 'end' : 'insideEndTop' },
                  data: p.moments.map((m) => ({ name: m.text, xAxis: m.at, ...(p.band ? { label: { align: m.at > (p.start + p.end) / 2 ? 'right' : 'left' } } : {}) })),
                },
              }
            : {}),
        }
      }),
      ...(p.band ? [bandSeries(p.band, p.start, ink)] : []),
    ],
  }
}

/**
 * The band: a shaded area between its two values, with dashed edges. Its
 * two points widen the value axis to hold it; they lie well before the
 * window, so the tooltip, which names the nearest points, never finds them.
 */
function bandSeries(b: ChartBand, start: number, ink: Ink) {
  const color = ink.series[1] ?? ink.fg3
  return {
    name: b.name,
    type: 'line',
    data: [
      [start - 86_400_000, b.low],
      [start - 86_400_000, b.high],
    ],
    silent: true,
    showSymbol: false,
    lineStyle: { width: 0, opacity: 0 },
    z: 1,
    markArea: { silent: true, label: { show: false }, itemStyle: { color, opacity: 0.16 }, data: [[{ yAxis: b.low }, { yAxis: b.high }]] },
    markLine: {
      silent: true,
      symbol: 'none',
      label: { show: false },
      lineStyle: { color, type: [2, 3], width: 1 },
      data: b.low === b.high ? [{ yAxis: b.low }] : [{ yAxis: b.low }, { yAxis: b.high }],
    },
  }
}

/** A chart of a metric over a window: see the top of the file. */
export function MetricChart(p: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [failed, setFailed] = useState('')
  const [showValues, setShowValues] = useState(false)
  const long = p.end - p.start > 36 * 3600_000
  const look = useMemo(() => looks(p.lines, { series: ['var(--accent)', 'var(--info)', 'var(--warn)', 'var(--y-bool)', 'var(--ok)', 'var(--fg3)', 'var(--y-key)', 'var(--err)'], fg3: 'var(--fg3)', err: 'var(--err)' }), [p.lines])
  const plotted = p.lines.length > 0 && !p.empty
  const { onNarrow } = p
  const props = useRef(p)
  useEffect(() => {
    props.current = p
  })

  useEffect(() => {
    const el = box.current
    if (!el || !plotted) return
    let chart: import('./echartsParts').ECharts | null = null
    let gone = false
    let observer: ResizeObserver | null = null
    let themes: MutationObserver | null = null
    import('./echartsParts')
      .then((ec) => {
        if (gone || !box.current) return
        chart = ec.init(el, undefined, { renderer: 'canvas' })
        chart.group = GROUP
        ec.connect(GROUP)
        const draw = () => chart?.setOption(optionOf(props.current, inkOf(el), long), { notMerge: true })
        draw()
        if (onNarrow) {
          chart.dispatchAction({ type: 'takeGlobalCursor', key: 'brush', brushOption: { brushType: 'lineX', brushMode: 'single' } })
          chart.on('brushEnd', (e: unknown) => {
            const range = (e as { areas?: { coordRange?: [number, number] }[] }).areas?.[0]?.coordRange
            chart?.dispatchAction({ type: 'brush', areas: [] })
            if (range && range[1] - range[0] > 60_000) onNarrow(Math.round(range[0]), Math.round(range[1]))
          })
        }
        observer = new ResizeObserver(() => chart?.resize())
        observer.observe(el)
        // The theme is an attribute of the app's root: redraw in its colours.
        const root = el.closest('.rk')
        if (root) {
          themes = new MutationObserver(draw)
          themes.observe(root, { attributes: true, attributeFilter: ['data-theme', 'data-accent'] })
        }
      })
      .catch((err: unknown) => {
        if (!gone) setFailed(err instanceof Error ? err.message : String(err))
      })
    return () => {
      gone = true
      observer?.disconnect()
      themes?.disconnect()
      chart?.dispose()
    }
  }, [plotted, long, onNarrow, p.lines, p.start, p.end, p.moments, p.band])

  const now = p.now ?? (plotted ? newest(p.lines, p.unit) : '')
  const label = summary(p.title, plotted ? p.lines : [], p.unit) + (plotted && p.band ? ` The ${bandText(p.band, p.unit)}.` : '') + (plotted && p.before ? ` Nothing is held ${p.before.caption}.` : '')
  const height = p.height ?? 170
  return (
    <section className="rk-card" aria-label={p.title} data-testid={p.testId} data-state={p.state} style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 8, minWidth: 0, gridColumn: p.wide ? '1 / -1' : undefined }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h3 className={p.code ? 'rk-mono' : 'rk-h'} style={p.code ? { margin: 0, fontSize: 12.5, fontWeight: 600, overflowWrap: 'anywhere', minWidth: 0 } : { whiteSpace: 'nowrap' }}>
          {p.title}
        </h3>
        {p.subtitle && <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>{p.subtitle}</span>}
        {now && (
          <span className="rk-mono" style={{ marginLeft: 'auto', fontSize: 12, color: 'var(--fg3)', whiteSpace: 'nowrap' }} data-testid={p.testId ? `${p.testId}-now` : undefined}>
            {now}
          </span>
        )}
      </div>
      {plotted ? (
        <div style={{ position: 'relative', height, width: '100%' }}>
          <div ref={box} role="img" aria-label={label} style={{ position: 'absolute', inset: 0 }} data-testid={p.testId ? `${p.testId}-plot` : undefined} />
          {p.before && p.end > p.start && (
            <div
              data-testid={p.testId ? `${p.testId}-before-reach` : undefined}
              style={{
                position: 'absolute',
                top: GRID.top,
                bottom: GRID.bottom,
                left: GRID.left,
                width: `calc((100% - ${GRID.left + GRID.right}px) * ${Math.max(0, Math.min(1, (p.before.from - p.start) / (p.end - p.start)))})`,
                pointerEvents: 'none',
                // As MetricsStates draws it: light lines over the sunken ground.
                backgroundColor: 'var(--sunken)',
                backgroundImage: 'repeating-linear-gradient(135deg, var(--line) 0 2px, transparent 2px 6px)',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                overflow: 'hidden',
              }}
            >
              <span style={{ fontSize: 11, color: 'var(--fg2)', textAlign: 'center', padding: '0 6px' }}>{p.before.caption}</span>
            </div>
          )}
        </div>
      ) : p.waiting ? (
        <div role="img" aria-label={label} style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div style={{ height: height - 40, borderRadius: 6, background: 'var(--sunken)' }} />
          <div style={{ fontSize: 12.5, color: 'var(--fg3)' }}>{p.empty}</div>
        </div>
      ) : (
        <div
          role="img"
          aria-label={label}
          style={{ height, display: 'flex', alignItems: 'center', justifyContent: 'center', textAlign: 'center', fontSize: 12.5, color: 'var(--fg3)', border: '1px dashed var(--line)', borderRadius: 8, padding: 12 }}
        >
          {p.empty ?? 'No values in this window'}
        </div>
      )}
      {failed && <p style={{ margin: 0, fontSize: 12, color: 'var(--err)' }}>The chart could not be drawn: {failed}. Its values are in the table below.</p>}
      {(plotted || p.note) && (
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '4px 14px', fontSize: 11.5, color: 'var(--fg2)' }}>
          {plotted &&
            p.lines.slice(0, 12).map((l, i) => (
              <span key={`${l.line}/${l.name}/${i}`} style={{ whiteSpace: 'nowrap' }}>
                <span aria-hidden="true" style={{ display: 'inline-block', width: 14, height: 0, borderTop: `2px ${look[i]?.dash ? 'dashed' : 'solid'} ${look[i]?.color ?? 'var(--fg3)'}`, verticalAlign: 'middle', marginRight: 5 }} />
                {l.name}
              </span>
            ))}
          {plotted && p.lines.length > 12 && <span>and {p.lines.length - 12} more</span>}
          {plotted && p.band && (
            <span style={{ whiteSpace: 'nowrap' }} data-testid={p.testId ? `${p.testId}-band` : undefined}>
              <span
                aria-hidden="true"
                style={{
                  display: 'inline-block',
                  width: 14,
                  height: 9,
                  border: '1px dashed var(--info)',
                  background: 'color-mix(in srgb, var(--info) 16%, transparent)',
                  verticalAlign: '-1px',
                  marginRight: 5,
                }}
              />
              {bandText(p.band, p.unit)}
            </span>
          )}
          {p.note && <span style={{ color: 'var(--fg3)' }}>{p.note}</span>}
        </div>
      )}
      {p.footer}
      {plotted && (
        <details onToggle={(e) => setShowValues((e.target as HTMLDetailsElement).open)} data-testid={p.testId ? `${p.testId}-values` : undefined}>
          <summary style={{ fontSize: 12, color: 'var(--fg3)', cursor: 'pointer' }}>The values</summary>
          {showValues && <ValuesTable title={p.title} lines={p.lines} unit={p.unit} long={long} />}
        </details>
      )}
    </section>
  )
}

/** The values behind a chart, a row for each moment. */
function ValuesTable({ title, lines, unit, long }: { title: string; lines: ChartLine[]; unit: MetricUnit; long: boolean }) {
  const rows = useMemo(() => {
    const at = new Map<number, (number | undefined)[]>()
    lines.forEach((l, i) => {
      for (const [t, v] of valuesOf(l, unit)) {
        const row = at.get(t) ?? new Array<number | undefined>(lines.length).fill(undefined)
        row[i] = v
        at.set(t, row)
      }
    })
    return [...at.entries()].sort((a, b) => a[0] - b[0])
  }, [lines, unit])
  return (
    <div style={{ maxHeight: 240, overflow: 'auto', marginTop: 6 }} tabIndex={0} role="region" aria-label={`${title}: the values`}>
      <table style={{ fontSize: 12, width: '100%', borderCollapse: 'collapse' }}>
        <caption className="rk-sr">{title}</caption>
        <thead>
          <tr>
            <th scope="col" style={{ textAlign: 'left' }}>
              Time
            </th>
            {lines.map((l, i) => (
              <th key={`${l.line}/${l.name}/${i}`} scope="col" style={{ textAlign: 'right' }}>
                {l.name}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(([t, vs]) => (
            <tr key={t}>
              <th scope="row" className="rk-mono" style={{ textAlign: 'left', fontWeight: 400 }}>
                {fMoment(t, long)}
              </th>
              {vs.map((v, i) => (
                <td key={i} className="rk-mono" style={{ textAlign: 'right' }}>
                  {v === undefined ? '' : fUnit(v, unit)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
