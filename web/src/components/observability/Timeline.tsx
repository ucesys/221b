// Observability › Timeline (Phase 14 M3, MX-16; decisions 27 to 30): one
// ordered view, for a cluster or an object over a window, of alerts,
// anomalies, deployments and changes to the environment, each with where
// it came from, under a chart of what moved, as drawn
// (docs/design/observability/Timeline.html): the cluster, the object, the
// window, Everything / Changes / Kubernetes / Alerts / Anomalies; the chart
// of the earliest metric moment with its moments dashed, each numbered above
// the plot as its line of the table is, the alerts and the cases among them
// (MX-51, MX-74), the span from its onset shaded and the span before the
// store's reach hatched; the table, with each line's severity (MX-75); Add
// to case; Ask Sherlock about this window (hidden with no AI provider). A
// window with no metric finding has the object's own charts in its place,
// its memory and its vCPU, the whole cluster's its own (MX-72), and says so;
// one with nothing to chart says why (MX-44, TimelineNoFinding.html). The
// charts' titles are the server's, its metric and its object (MX-76); a
// chart of one line has no legend. What was already wrong when the window
// starts is no longer said (MX-73).
// Its address is written by timelineHref and read by timelineLinkOf
// (lib/router.ts); the server answers GET /api/v1/observability/timeline.
// A line's case or object opens over the page (MX-57, MX-58).
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Me } from '../../api/types'
import { fromLocalInput, localInput } from '../../lib/asOf'
import { fmtHM, fmtShortDay, fmtTs, sameDay, serverTimes } from '../../lib/format'
import { useZone } from '../../lib/zone'
import { stayLink } from '../../lib/peek'
import { navigate, timelineHref, timelineLinkOf, type Route, type TimelineLink } from '../../lib/router'
import {
  addToCase,
  DEFAULT_WINDOW_MS,
  KIND_WORDS,
  MAX_WINDOW_MS,
  numberMarks,
  objectsOf,
  objectWords,
  readTimeline,
  SEVERITY_WORDS,
  SHOWS,
  sherlockQuestion,
  type TimelineAnswer,
  type TimelineEvent,
  type TimelineShow,
} from '../../lib/timeline'
import { ClockIcon } from '../Icons'
import { beforeReach, gridOf, MetricChart, type ChartMoment } from '../MetricChart'
import type { MetricChartAnswer } from '../MetricsTab'
import { Popover } from '../Popover'
import { AskSherlock } from '../Sherlock'

export interface TimelineProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

/** A time of day as the table says it, in the picked zone (MX-77): "16:25"; with the day, "Dec 4 16:25", in a window that crosses midnight. */
export function clock(at: string, days = false): string {
  return days && fmtShortDay(at) ? `${fmtShortDay(at)} ${fmtHM(at)}` : fmtHM(at)
}

/** The window as its button says it: "Dec 4, 09:00 to 18:00". */
export function windowText(from: string, to: string): string {
  if (Number.isNaN(Date.parse(from)) || Number.isNaN(Date.parse(to))) return ''
  return sameDay(from, to) ? `${fmtShortDay(from)}, ${clock(from)} to ${clock(to)}` : `${fmtShortDay(from)}, ${clock(from)} to ${fmtShortDay(to)}, ${clock(to)}`
}

/** The window's control: a span ending now, or two moments. */
function WindowControl({ from, to, now, onSet }: { from: string; to: string; now: number; onSet: (from: number, to: number) => void }) {
  const [open, setOpen] = useState(false)
  const [a, setA] = useState('')
  const [b, setB] = useState('')
  const [err, setErr] = useState('')
  const show = () => {
    const f = fromLocalInput(a)
    const t = Math.min(fromLocalInput(b), now)
    if (Number.isNaN(f) || Number.isNaN(t) || t <= f) return setErr('The window ends after it starts.')
    if (t - f > MAX_WINDOW_MS) return setErr('A timeline covers 7 days at most.')
    setOpen(false)
    onSet(f, t)
  }
  return (
    <span style={{ position: 'relative', display: 'inline-flex' }}>
      <button
        className="rk-btn"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => {
          setA(localInput(Date.parse(from) || now - DEFAULT_WINDOW_MS))
          setB(localInput(Date.parse(to) || now))
          setErr('')
          setOpen(!open)
        }}
        data-testid="timeline-window"
      >
        <ClockIcon />
        {windowText(from, to) || 'The window'}
      </button>
      {open && (
        <Popover label="The window" onClose={() => setOpen(false)} width={300} testId="timeline-window-dialog">
          <div className="rk-seg" role="group" aria-label="The last">
            {(
              [
                ['1h', 3_600_000],
                ['6h', 6 * 3_600_000],
                ['24h', 86_400_000],
                ['7d', 7 * 86_400_000],
              ] as [string, number][]
            ).map(([label, ms]) => (
              <button
                key={label}
                aria-pressed={false}
                onClick={() => {
                  setOpen(false)
                  onSet(now - ms, now)
                }}
              >
                Last {label}
              </button>
            ))}
          </div>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }}>
            From
            <span className="rk-field">
              <input type="datetime-local" value={a} max={localInput(now)} step={60} onChange={(e) => setA(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && show()} data-testid="timeline-from" />
            </span>
          </label>
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }}>
            To
            <span className="rk-field">
              <input type="datetime-local" value={b} max={localInput(now)} step={60} onChange={(e) => setB(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && show()} data-testid="timeline-to" />
            </span>
          </label>
          {err && (
            <span role="alert" style={{ fontSize: 12, color: 'var(--err)' }}>
              {err}
            </span>
          )}
          <span style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <button className="rk-btn" data-primary="true" onClick={show} data-testid="timeline-window-show">
              Show
            </button>
          </span>
        </Popover>
      )}
    </span>
  )
}

/** Add to case: a case's number, then the list as its note and the chart as its evidence. */
function AddToCase({ link, show, onToast, initial }: { link: TimelineLink; show: TimelineShow; onToast: (m: string) => void; initial: string }) {
  const [open, setOpen] = useState(false)
  const [id, setId] = useState(initial)
  const [busy, setBusy] = useState(false)
  const add = async () => {
    const c = id.trim()
    if (!/^(c-)?\d+$/i.test(c)) return
    setBusy(true)
    try {
      const r = await addToCase(link, show, c)
      setOpen(false)
      onToast(`Added the timeline to ${r.case}: ${r.lines} lines${r.charts > 1 ? ' and its charts' : r.charts ? ' and its chart' : ''}.${r.message ? ' ' + r.message.charAt(0).toUpperCase() + r.message.slice(1) + '.' : ''}`)
    } catch (e) {
      onToast(`Not added: ${(e as Error).message}`)
    } finally {
      setBusy(false)
    }
  }
  return (
    <span style={{ position: 'relative', display: 'inline-flex' }}>
      <button className="rk-btn" aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(!open)} data-testid="timeline-add">
        {initial ? `Add to case ${initial}` : 'Add to case'}
      </button>
      {open && (
        <Popover label="Add to case" onClose={() => setOpen(false)} align="right" width={300} testId="timeline-add-dialog">
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12.5 }}>
            The case
            <span className="rk-field">
              <input value={id} placeholder="C-51" onChange={(e) => setId(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && !busy && void add()} autoFocus data-testid="timeline-add-case" />
            </span>
          </label>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>Its lines go on the case as an internal note, and what it charts is kept with the case.</span>
          <span style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <button className="rk-btn" data-primary="true" disabled={busy || !/^(c-)?\d+$/i.test(id.trim())} onClick={() => void add()} data-testid="timeline-add-go">
              Add
            </button>
          </span>
        </Popover>
      )}
    </span>
  )
}

/**
 * The span from the onset to the end, shaded over the chart's plot, as
 * drawn: MetricChart has no shaded span of its own, so it is laid over the
 * plot's canvas, which the chart leaves its grid's room around.
 */
function Shade({ shaded, start, end, marked, children }: { shaded?: { from: string; to: string }; start: number; end: number; marked: boolean; children: React.ReactNode }) {
  const box = useRef<HTMLDivElement>(null)
  const [plot, setPlot] = useState<{ left: number; top: number; width: number; height: number } | null>(null)
  useLayoutEffect(() => {
    const el = box.current
    if (!el || !shaded) return
    const measure = () => {
      const c = el.querySelector('canvas')
      if (!c) return
      const a = el.getBoundingClientRect()
      const b = c.getBoundingClientRect()
      // The chart's grid, with room above the plot where moments are marked.
      const g = gridOf(marked)
      setPlot({ left: b.left - a.left + g.left, top: b.top - a.top + g.top, width: Math.max(0, b.width - g.left - g.right), height: Math.max(0, b.height - g.top - g.bottom) })
    }
    measure()
    const t = setInterval(measure, 500)
    return () => clearInterval(t)
  }, [shaded, marked])
  const f = shaded ? Math.max(start, Date.parse(shaded.from)) : NaN
  const t = shaded ? Math.min(end, Date.parse(shaded.to)) : NaN
  const ok = plot && Number.isFinite(f) && Number.isFinite(t) && t > f && end > start
  return (
    <div ref={box} style={{ position: 'relative' }}>
      {children}
      {ok && (
        <div
          aria-hidden="true"
          data-testid="timeline-shaded"
          style={{
            position: 'absolute',
            pointerEvents: 'none',
            top: plot.top,
            height: plot.height,
            left: plot.left + ((f - start) / (end - start)) * plot.width,
            width: ((t - f) / (end - start)) * plot.width,
            background: 'var(--warn-bg, rgba(240, 180, 60, 0.16))',
            opacity: 0.6,
          }}
        />
      )}
    </div>
  )
}

/** One chart over the window, with the moments of the table dashed and numbered as its lines are. */
function WindowChart({ ch, a, moments, onMoments, shaded, testId }: { ch: MetricChartAnswer; a: TimelineAnswer; moments: ChartMoment[]; onMoments: (ms: ChartMoment[]) => void; shaded?: TimelineAnswer['shaded']; testId: string }) {
  const start = Date.parse(a.from)
  const end = Date.parse(a.to)
  return (
    <div className="rk-card" style={{ padding: '12px 14px' }}>
      <Shade shaded={shaded} start={start} end={end} marked={ch.state === 'ready' && moments.some((m) => m.at >= start && m.at <= end)}>
        <MetricChart
          title={ch.title}
          subtitle={ch.subtitle}
          unit={ch.unit}
          lines={ch.state === 'ready' ? ch.series : []}
          start={start}
          end={end}
          moments={moments}
          onMoments={onMoments}
          empty={ch.state === 'ready' ? undefined : ch.message || 'No series matched in this window'}
          waiting={ch.state === 'waiting'}
          before={beforeReach(ch.reach ?? a.reach, start, end)}
          wide
          height={220}
          testId={testId}
          state={ch.state}
          legendOfOne={false}
        />
      </Shade>
      <p style={{ margin: '6px 0 0', fontSize: 12, color: 'var(--fg3)' }}>
        {shaded ? 'The shaded span is where the series left its profile. ' : ''}
        {a.marks.length > 0 ? 'The numbers over the chart are the moments numbered in the table below: point at one to read it, click it to find its line. ' : ''}
        {ch.spread ? `${ch.spread} pods: the highest, the median and the lowest at each moment.` : ''}
      </p>
    </div>
  )
}

/** One line of the table; numbered: its marker's number on the chart, where it has one; days: its time says the day, the window crossing midnight. */
function Line({ e, numbered, n, lit, days }: { e: TimelineEvent; numbered: boolean; n?: number; lit: boolean; days: boolean }) {
  const k = KIND_WORDS[e.kind] ?? { label: e.kind, tone: 'info' }
  const sev = e.severity ? SEVERITY_WORDS[e.severity] : undefined
  return (
    <div className="rk-gr rk-top" role="row" data-testid="timeline-line" data-kind={e.kind} data-lit={lit || undefined} tabIndex={n === undefined ? undefined : -1}>
      {numbered && (
        <span role="cell">
          {n !== undefined && (
            <span className="rk-tag rk-marker" data-tone={k.tone} title={`Marked ${n} on the chart`} data-testid="timeline-mark">
              {n}
            </span>
          )}
        </span>
      )}
      <span className="rk-num" role="cell" title={(e.about ? 'Within a scrape of ' : '') + fmtTs(e.at, { seconds: true })} data-testid="timeline-time">
        {clock(e.at, days)}
      </span>
      <span role="cell">
        <span className="rk-tag" data-tone={k.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }}>
          {k.label}
        </span>
      </span>
      {/* Pointing at it shows the word it was read from, which a screen reader is told too. */}
      <span role="cell" data-testid="timeline-severity" data-severity={e.severity} data-tip={(sev && e.severityWord) || undefined}>
        {sev && (
          <span className="rk-tag" data-tone={sev.tone} style={{ fontSize: 11, padding: '2px 8px', whiteSpace: 'nowrap' }}>
            {sev.label}
            {e.severityWord && <span className="rk-sr">: {e.severityWord}</span>}
          </span>
        )}
      </span>
      <span className="rk-wrap" role="cell" data-testid="timeline-text">
        {e.link ? (
          <a className="rk-link" {...stayLink(e.link)}>
            {serverTimes(e.text)}
          </a>
        ) : (
          serverTimes(e.text)
        )}
      </span>
      <span role="cell" style={{ color: 'var(--fg3)' }} data-testid="timeline-source">
        {e.source}
      </span>
    </div>
  )
}

/** Observability › Timeline: see the top of the file. */
export function Timeline({ route, now, onToast, clusters }: TimelineProps) {
  const link = useMemo(() => timelineLinkOf(route), [route])
  const showParam = route.params.get('show')
  const show: TimelineShow = SHOWS.some(([s]) => s === showParam) ? (showParam as TimelineShow) : 'everything'
  const caseParam = route.params.get('case') ?? ''
  // With no cluster named, the first the person may see.
  const cluster = link.cluster && clusters.some((c) => c.id === link.cluster) ? link.cluster : (clusters[0]?.id ?? link.cluster)
  const asked: TimelineLink = useMemo(() => ({ ...link, cluster }), [link, cluster])
  // An anomaly's is read by its id alone: the address's cluster, which an
  // object opened over the page moves (MX-58), changes nothing in it.
  const key = JSON.stringify([link.anomaly ? { anomaly: link.anomaly } : asked, show])
  const [state, setState] = useState<{ key: string; answer?: TimelineAnswer; error?: string }>({ key: '' })
  useEffect(() => {
    let live = true
    readTimeline(asked, show).then(
      (answer) => live && setState({ key, answer }),
      (e: unknown) => live && setState({ key, error: e instanceof Error ? e.message : String(e) }),
    )
    return () => {
      live = false
    }
  }, [key]) // eslint-disable-line react-hooks/exhaustive-deps
  const current = state.key === key ? state : undefined
  const a = current?.answer
  const go = (l: TimelineLink, s: TimelineShow = show) => {
    const href = timelineHref(l)
    const q = new URLSearchParams(href.split('?')[1] ?? '')
    if (s !== 'everything') q.set('show', s)
    if (caseParam) q.set('case', caseParam)
    const base = href.split('?')[0]
    navigate(q.toString() ? `${base}?${q}` : base!, true)
  }
  // The address the page is on now, kept whole when the window or Show
  // change: an anomaly's opens on its object and window, which the answer
  // names.
  const here = (): TimelineLink => (a ? { cluster: a.cluster, object: a.object, from: a.from, to: a.to } : asked)
  const objects = useMemo(() => {
    const out: { value: string; label: string; object?: TimelineLink['object'] }[] = []
    if (a?.object) out.push({ value: 'object', label: objectWords(a.object), object: a.object })
    out.push({ value: 'cluster', label: 'The whole cluster' })
    // The whole cluster's: what its lines are about, each a timeline of its own, with its charts (MX-44).
    if (a && !a.object)
      for (const o of objectsOf(a.events))
        out.push({ value: `${o.kind}/${o.namespace ?? ''}/${o.name}`, label: `${objectWords(o)}${o.kind === 'Node' ? '' : ` (${o.kind === 'PersistentVolumeClaim' ? 'volume claim' : o.kind})`}`, object: o })
    return out
  }, [a])
  // The marks, numbered as the chart and the table show them (MX-51); one array for each answer, so the chart is drawn once.
  const numbered = useMemo(() => (a ? numberMarks(a.marks, a.events) : []), [a])
  // Its times are in the picked zone, so a new zone draws them again (MX-77).
  const zone = useZone()
  const moments = useMemo<ChartMoment[]>(() => numbered.map((x) => ({ at: Date.parse(x.mark.at), text: `${clock(x.mark.at)} ${serverTimes(x.mark.text)}`, n: x.n, tone: x.tone })), [numbered, zone]) // eslint-disable-line react-hooks/exhaustive-deps
  const numberOfRow = useMemo(() => new Map(numbered.flatMap((x) => (x.row === undefined ? [] : [[x.row, x.n] as const]))), [numbered])
  const rowOfNumber = useMemo(() => new Map(numbered.flatMap((x) => (x.row === undefined ? [] : [[x.n, x.row] as const]))), [numbered])
  const table = useRef<HTMLDivElement>(null)
  const [lit, setLit] = useState<Set<number>>(() => new Set())
  const unlit = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(unlit.current), [])
  // A marker clicked: its lines, found, scrolled to and lit for a moment; the first takes the focus.
  const find = (ms: ChartMoment[]) => {
    const rows = ms.flatMap((m) => {
      const r = m.n === undefined ? undefined : rowOfNumber.get(m.n)
      return r === undefined ? [] : [r]
    })
    if (rows.length === 0) return
    const el = table.current?.querySelectorAll<HTMLElement>('[data-testid="timeline-line"]')[Math.min(...rows)]
    el?.focus({ preventScroll: true })
    el?.scrollIntoView?.({ block: 'center', behavior: window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
    setLit(new Set(rows))
    clearTimeout(unlit.current)
    unlit.current = setTimeout(() => setLit(new Set()), 2500)
  }
  // The table numbers its lines where the chart has their markers.
  const numbers = !!a?.chart && a.chart.state === 'ready' && numberOfRow.size > 0
  return (
    <section
      className="rk-pane"
      aria-label="Timeline"
      aria-busy={!current || undefined}
      style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }}
      data-testid="observability-timeline"
    >
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Timeline</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Alerts, anomalies, deployments and changes to the environment, in the order they happened</span>
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Cluster
          <span className="rk-field" style={{ width: 180 }}>
            {/* An anomaly's Timeline is of its own cluster, whichever the address names. */}
            <select value={link.anomaly && a ? a.cluster : cluster} onChange={(e) => go({ cluster: e.target.value, from: a?.from, to: a?.to })} aria-label="Cluster" data-testid="timeline-cluster">
              {clusters.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </span>
        </label>
        <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
          Object
          <span className="rk-field" style={{ width: 240 }}>
            <select
              value={a?.object ? 'object' : 'cluster'}
              onChange={(e) => {
                const o = objects.find((x) => x.value === e.target.value)
                go({ ...here(), object: o?.object })
              }}
              aria-label="Object"
              data-testid="timeline-object"
            >
              {objects.map((o) => (
                <option key={o.value} value={o.value}>
                  {o.label}
                </option>
              ))}
            </select>
          </span>
        </label>
        <WindowControl from={a?.from ?? ''} to={a?.to ?? ''} now={now} onSet={(f, t) => go({ ...here(), from: f, to: t })} />
        <div className="rk-seg" role="group" aria-label="Show">
          {SHOWS.map(([s, label]) => (
            <button key={s} aria-pressed={show === s} onClick={() => go(here(), s)} data-show={s}>
              {label}
            </button>
          ))}
        </div>
        <span style={{ flex: '1 1 auto' }} />
        {a && <AddToCase link={here()} show={show} onToast={onToast} initial={caseParam} />}
        {a && <AskSherlock question={sherlockQuestion(a)} label="Ask Sherlock about this window" testId="timeline-ask" />}
      </div>
      {current?.error && (
        <p className="rk-callout" data-tone="warn" role="alert" style={{ margin: 0, fontSize: 12.5 }} data-testid="timeline-error">
          The timeline could not be read: {current.error}
        </p>
      )}
      {a && a.cut.length > 0 && (
        <p className="rk-callout" data-tone="info" style={{ margin: 0, fontSize: 12.5 }} data-testid="timeline-cut">
          Not read: {a.cut.join(' · ')}
        </p>
      )}
      {a?.chart && a.chartWords && (
        <p style={{ margin: 0, fontSize: 13 }} data-testid="timeline-chart-words">
          {a.chartWords}
        </p>
      )}
      {a?.chart && <WindowChart ch={a.chart} a={a} moments={moments} onMoments={find} shaded={a.shaded} testId="timeline-chart" />}
      {a?.chart && (a.more ?? []).map((m) => <WindowChart key={m.key} ch={m} a={a} moments={moments} onMoments={find} testId={`timeline-chart-${m.key}`} />)}
      {a && !a.chart && a.noChart && (
        <p style={{ margin: 0, fontSize: 13, color: 'var(--fg2)' }} data-testid="timeline-no-chart">
          {serverTimes(a.noChart)}
        </p>
      )}
      {a && (
        <div className="rk-card" style={{ overflowX: 'auto' }}>
          <div
            ref={table}
            className="rk-grid"
            role="table"
            aria-label="What happened"
            style={{ ['--cols' as string]: numbers ? '48px 80px 130px 90px minmax(320px, 1fr) 180px' : '80px 130px 90px minmax(320px, 1fr) 180px', minWidth: numbers ? 848 : 800 }}
            data-testid="timeline-table"
          >
            <div className="rk-gh" role="row">
              {numbers && (
                <span role="columnheader" style={{ padding: '9px 10px' }}>
                  <span aria-hidden="true">#</span>
                  <span className="rk-sr">On the chart</span>
                </span>
              )}
              {['Time', 'Kind', 'Severity', 'What happened', 'From'].map((h) => (
                <span key={h} role="columnheader" style={{ padding: '9px 10px' }}>
                  {h}
                </span>
              ))}
            </div>
            {a.events.map((e, i) => (
              <Line key={i} e={e} numbered={numbers} n={numbers ? numberOfRow.get(i) : undefined} lit={lit.has(i)} days={!sameDay(a.from, a.to)} />
            ))}
          </div>
          {a.events.length === 0 && (
            <p style={{ margin: 0, padding: '14px 16px', fontSize: 13, color: 'var(--fg3)' }} data-testid="timeline-empty">
              Nothing happened in this window that you may see.
            </p>
          )}
        </div>
      )}
      {!current && <p style={{ margin: 0, fontSize: 13, color: 'var(--fg3)' }}>Reading the timeline…</p>}
    </section>
  )
}
