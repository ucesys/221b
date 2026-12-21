import { useCallback, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react'
import { useDetails } from '../api/details'
import { adminHref, apiPath } from '../lib/router'
import { useZone } from '../lib/zone'
import { AppMetrics } from './AppMetrics'
import { beforeReach, cannotFill, fMoment, MetricChart, waitingWords, type ChartLine, type ChartMoment, type MetricUnit, type StoreReach } from './MetricChart'

// The Metrics tab of the node, workload, pod and volume claim drawers
// (MX-09), as drawn in docs/design/observability/ (PodMetrics,
// WorkloadMetrics, NodeMetrics, VolumeMetrics, and their states in
// MetricsStates). It asks the server only when it is open: the server
// reads the cluster's metrics source with the console's own account,
// every query narrowed to what this person may see, and keeps nothing.

/** One chart as the server answers it. */
export interface MetricChartAnswer {
  key: string
  title: string
  subtitle: string
  unit: MetricUnit
  wide?: boolean
  /** waiting: it matched nothing, and the store started too short a time ago to hold two scrapes. */
  state: 'ready' | 'empty' | 'waiting' | 'refused' | 'timeout' | 'busy' | 'failed'
  message?: string
  metrics: string[]
  series: ChartLine[]
  queries?: string[]
  cut?: string[]
  spread?: number
  /** How far back the store's data reaches, where it says. */
  reach?: StoreReach
  /** For a chart that waits: within how long of the store's start it may match nothing. */
  waitSeconds?: number
}

/** A Metrics tab as the server answers it (GET …/metrics/<kind>/…). */
export interface MetricsView {
  cluster: string
  clusterName: string
  kind: 'pod' | 'workload' | 'node' | 'claim'
  namespace?: string
  name: string
  state: 'ready' | 'off' | 'none' | 'unreachable' | 'refused' | 'empty'
  message?: string
  maySetSource?: boolean
  source?: { kind: string; stackName?: string; scrapeIntervalSeconds: number; retentionSeconds: number }
  window?: { start: string; end: string; stepSeconds: number; rateSeconds: number; span?: string }
  charts: MetricChartAnswer[]
  started?: string
  inFlight: number
}

export type MetricsKind = MetricsView['kind']

const SPANS = [
  { id: '1h', label: '1 h', seconds: 3600 },
  { id: '6h', label: '6 h', seconds: 6 * 3600 },
  { id: '24h', label: '24 h', seconds: 24 * 3600 },
  { id: '7d', label: '7 d', seconds: 7 * 24 * 3600 },
]

// The window is kept as other drawers open: one for the browser tab.
interface Kept {
  span: string
  start?: number
  end?: number
}
let kept: Kept = { span: '6h' }
const listeners = new Set<() => void>()
function keep(k: Kept) {
  kept = k
  listeners.forEach((l) => l())
}
function useKept(): Kept {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => kept,
  )
}

/** The window back to as built in, for tests. */
export function resetMetricsWindow() {
  keep({ span: '6h' })
}

// What each kind's tab charts, for the skeletons while it waits.
const TITLES: Record<MetricsKind, { key: string; title: string; subtitle: string; wide?: boolean }[]> = {
  pod: [
    { key: 'cpu', title: 'vCPU', subtitle: "in use, against the pod's request and limit" },
    { key: 'memory', title: 'Memory', subtitle: "working set, against the pod's request and limit" },
    { key: 'restarts', title: 'Restarts', subtitle: 'by container' },
    { key: 'throttling', title: 'vCPU throttling', subtitle: 'share of periods held back by the vCPU limit' },
  ],
  workload: [
    { key: 'cpu', title: 'vCPU', subtitle: "in use by each pod, against a pod's request and limit" },
    { key: 'memory', title: 'Memory', subtitle: "working set of each pod, against a pod's limit" },
    { key: 'restarts', title: 'Restarts', subtitle: 'by pod' },
    { key: 'throttling', title: 'vCPU throttling', subtitle: 'share of periods held back, by pod' },
  ],
  node: [
    { key: 'cpu', title: 'vCPU', subtitle: 'in use, against what pods request and what is allocatable' },
    { key: 'memory', title: 'Memory', subtitle: 'in use (total less available)' },
    { key: 'disk-space', title: 'Disk space', subtitle: 'used, by filesystem' },
    { key: 'disk-io', title: 'Disk I/O', subtitle: 'read and written, every disk' },
    { key: 'network', title: 'Network', subtitle: "received and sent, the node's own interfaces" },
    { key: 'network-errors', title: 'Network errors and drops', subtitle: "received and sent added, the node's own interfaces" },
    { key: 'pressure', title: 'Pressure', subtitle: "share of time some task waited, from the kernel's pressure figures", wide: true },
  ],
  claim: [
    { key: 'space', title: 'Space used', subtitle: 'reported by the kubelet of the node that mounts it', wide: true },
    { key: 'inodes', title: 'Inodes used', subtitle: "share of the filesystem's inodes" },
  ],
}

function seconds(s: number): string {
  if (s % 86400 === 0) return `${s / 86400} ${s === 86400 ? 'day' : 'days'}`
  if (s % 3600 === 0) return `${s / 3600} h`
  if (s % 60 === 0) return `${s / 60} min`
  return `${s} s`
}

function hoursOf(ms: number): string {
  const h = ms / 3600_000
  if (h >= 48) return `${Math.round(h / 24)} days`
  return h === 1 ? 'hour' : `${Math.round(h)} hours`
}

interface Props {
  kind: MetricsKind
  /** The cluster, when not the one open now. */
  cluster?: string
  namespace?: string
  name: string
  /** A workload's resource: deployments, statefulsets… */
  workloadKind?: string
  /** A node's address, which its note names. */
  address?: string
  /** Beside a claim's charts: the figure its Overview shows. */
  aside?: ReactNode
}

/** The path of a tab's read, without its window. */
function pathOf(p: Props): string | null {
  const e = encodeURIComponent
  switch (p.kind) {
    case 'pod':
      return `metrics/pods/${e(p.namespace ?? '')}/${e(p.name)}`
    case 'workload':
      return p.workloadKind ? `metrics/workloads/${e(p.workloadKind)}/${e(p.namespace ?? '')}/${e(p.name)}` : null
    case 'node':
      return `metrics/nodes/${e(p.name)}`
    case 'claim':
      return `metrics/claims/${e(p.namespace ?? '')}/${e(p.name)}`
  }
}

/** A drawer's Metrics tab: see the top of the file. */
export function MetricsTab(p: Props) {
  const win = useKept()
  const [byContainer, setByContainer] = useState(false)
  const [asked, setAsked] = useState(0)
  const path = pathOf(p)
  const q = new URLSearchParams()
  if (win.start && win.end) {
    q.set('start', new Date(win.start).toISOString().replace(/\.\d+Z$/, 'Z'))
    q.set('end', new Date(win.end).toISOString().replace(/\.\d+Z$/, 'Z'))
  } else q.set('window', win.span)
  const windowQuery = q.toString()
  if (p.kind === 'pod' && byContainer) q.set('by', 'container')
  const base = path ? (p.cluster ? apiPath(path, p.cluster) : apiPath(path)) : null
  const url = base ? `${base}?${q}` : null
  // Asked again only when the window or the object changes, or on Try again.
  const d = useDetails<MetricsView>(url, `${url}#${asked}`)
  const v = d.data
  const again = useCallback(() => setAsked((n) => n + 1), [])
  const narrow = useCallback((start: number, end: number) => keep({ span: kept.span, start, end }), [])
  const source = v?.source
  const retention = source?.retentionSeconds ?? 0
  const start = v?.window ? Date.parse(v.window.start) : 0
  const end = v?.window ? Date.parse(v.window.end) : 0
  // Every chart of a tab reads one store, and carries its reach.
  const reach = v?.charts.find((c) => c.reach)?.reach
  // A pod's start, where it falls in the window: a new array only with a new answer, or a new zone for its time (MX-77).
  const zone = useZone()
  const moments = useMemo<ChartMoment[]>(() => {
    const t = v?.started ? Date.parse(v.started) : NaN
    const from = v?.window ? Date.parse(v.window.start) : 0
    const to = v?.window ? Date.parse(v.window.end) : 0
    return Number.isFinite(t) && t > from && t <= to ? [{ at: t, text: `${fMoment(t)} started` }] : []
  }, [v, zone]) // eslint-disable-line react-hooks/exhaustive-deps
  const where = v ? `${v.clusterName}'s Prometheus` : ''
  const how = source ? (source.kind === 'proxy' ? ', through the API server' : ', at a direct address') : ''

  const toolbar = (
    <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 10 }}>
      <div className="rk-seg" role="group" aria-label="Window">
        {SPANS.map((s) => {
          // A window the store cannot fill is off, with the reason; the
          // shortest stays, since it shows what a young store holds.
          const why = retention > 0 && s.seconds > retention ? `This source keeps ${seconds(retention)}` : s.id === '1h' ? '' : cannotFill(reach, end, s.seconds)
          return (
            <button key={s.id} aria-pressed={!win.start && win.span === s.id} disabled={why !== ''} title={why || undefined} onClick={() => keep({ span: s.id })} data-testid={`metrics-window-${s.id}`}>
              {s.label}
            </button>
          )
        })}
      </div>
      {v?.window && (
        <span className="rk-mono" style={{ fontSize: 12, color: 'var(--fg2)' }} data-testid="metrics-window">
          {fMoment(start, true)} to {fMoment(end, end - start > 20 * 3600_000)}
        </span>
      )}
      {win.start && (
        <button className="rk-btn" data-size="sm" onClick={() => keep({ span: win.span })} data-testid="metrics-window-back">
          Back to {SPANS.find((s) => s.id === win.span)?.label}
        </button>
      )}
      {p.kind === 'pod' && (
        <div className="rk-seg" role="group" aria-label="Show">
          <button aria-pressed={!byContainer} onClick={() => setByContainer(false)} data-testid="metrics-by-pod">
            Pod
          </button>
          <button aria-pressed={byContainer} onClick={() => setByContainer(true)} data-testid="metrics-by-container">
            By container
          </button>
        </div>
      )}
      {v?.window && (
        <span style={{ marginLeft: 'auto', textAlign: 'right', fontSize: 12.5, color: 'var(--fg3)' }} data-testid="metrics-source">
          One point every {seconds(v.window.stepSeconds)} · {where}
          {how}
          {source && source.scrapeIntervalSeconds > 0 && ` · scrapes every ${seconds(source.scrapeIntervalSeconds)}`}
          {retention > 0 && `, keeps ${seconds(retention)}`}
        </span>
      )}
    </div>
  )

  let body: ReactNode
  if (!url) {
    body = <Notice title="No charts for this object">Only the workloads that run pods have charts.</Notice>
  } else if (d.error && !v) {
    body = (
      <Notice tone="err" title={d.forbidden ? 'You may not see these series' : 'The charts could not be read'} testId="metrics-state-error">
        {d.error}{' '}
        <button className="rk-btn" data-size="sm" onClick={again}>
          Try again
        </button>
      </Notice>
    )
  } else if (!v || d.loading) {
    body = <Waiting kind={p.kind} />
  } else {
    body = (
      <States
        v={v}
        p={p}
        again={again}
        moments={moments}
        narrow={narrow}
        start={start}
        end={end}
        app={base && (p.kind === 'pod' || p.kind === 'workload') ? <AppMetrics base={base} query={windowQuery} who={p.kind === 'pod' ? 'this pod' : 'its pods'} folded={p.kind === 'workload'} onNarrow={narrow} /> : null}
      />
    )
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="metrics-tab" data-state={v && !d.loading ? v.state : 'loading'}>
      {toolbar}
      {body}
      {v?.state === 'ready' && (
        <p style={{ margin: 0, fontSize: 12.5, color: 'var(--fg3)' }}>
          Hover shows one moment on every chart. Drag across a chart to narrow the window; the window is kept as you open other drawers. The dashed lines are the marks listed in their legends.
        </p>
      )}
    </div>
  )
}

function Notice({ title, tone = 'info', children, testId }: { title: ReactNode; tone?: 'info' | 'err' | 'plain'; children?: ReactNode; testId?: string }) {
  return (
    <div className={tone === 'plain' ? 'rk-card' : 'rk-callout'} data-tone={tone === 'plain' ? undefined : tone} role="status" data-testid={testId} style={{ display: 'block', padding: '12px 16px' }}>
      <p style={{ margin: 0, fontWeight: 600, fontSize: 13, color: tone === 'err' ? 'var(--err)' : tone === 'info' ? 'var(--info)' : 'var(--fg)' }}>{title}</p>
      {children && <div style={{ margin: '6px 0 0', fontSize: 12.5, color: 'var(--fg2)', display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center' }}>{children}</div>}
    </div>
  )
}

/** Each chart's place while the store is asked. */
function Waiting({ kind }: { kind: MetricsKind }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))', gap: 16 }} aria-busy="true" data-testid="metrics-state-loading">
      {TITLES[kind].map((c) => (
        <section key={c.key} className="rk-card" aria-label={c.title} style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 8, gridColumn: c.wide ? '1 / -1' : undefined }}>
          <div style={{ display: 'flex', gap: 10, alignItems: 'baseline' }}>
            <h3 className="rk-h">{c.title}</h3>
            <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>{c.subtitle}</span>
          </div>
          <div style={{ height: 120, borderRadius: 6, background: 'var(--sunken)' }} />
          <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Asking the cluster's metrics source…</span>
        </section>
      ))}
    </div>
  )
}

/** The tab's state: as drawn in MetricsStates. */
function States({ v, p, again, moments, narrow, start, end, app }: { v: MetricsView; p: Props; again: () => void; moments: ChartMoment[]; narrow: (s: number, e: number) => void; start: number; end: number; app: ReactNode }) {
  const thing = p.kind === 'claim' ? 'volume claim' : p.kind
  const sourceHref = adminHref('observability')
  switch (v.state) {
    case 'off':
      return (
        <Notice tone="plain" title="Metrics are off in this console" testId="metrics-state-off">
          Its chart sets <code className="rk-mono">metrics.enabled</code> to false, so 221B asks no cluster for metrics. What the {thing} uses now is on its first tab, from metrics-server.
        </Notice>
      )
    case 'none':
      return v.maySetSource ? (
        <Notice title={`${v.clusterName} has no metrics source`} testId="metrics-state-none">
          <span>Charts over time need one: 221B asks the cluster's Prometheus, or a compatible store, and keeps nothing. What the {thing} uses now is on its first tab, from metrics-server.</span>
          <a className="rk-btn" data-on="true" href={sourceHref} data-testid="metrics-set-source">
            Set a source
          </a>
          <a className="rk-btn" href={sourceHref}>
            Install monitoring
          </a>
        </Notice>
      ) : (
        <Notice title={`${v.clusterName} has no metrics source`} testId="metrics-state-none">
          Charts over time need one, and a SuperAdmin sets it in Administration › Observability. What the {thing} uses now is on its first tab, from metrics-server.
        </Notice>
      )
    case 'unreachable':
      return (
        <Notice tone="err" title={`${v.clusterName}'s metrics source cannot be reached`} testId="metrics-state-unreachable">
          <span>{v.message}</span>
          {v.maySetSource && (
            <a className="rk-btn" data-size="sm" href={sourceHref}>
              Open the source
            </a>
          )}
          <button className="rk-btn" data-size="sm" onClick={again}>
            Try again
          </button>
        </Notice>
      )
    case 'refused':
      return (
        <Notice tone="plain" title={p.kind === 'node' ? 'Node charts are for people who may list nodes' : 'You may not see these series'} testId="metrics-state-refused">
          {v.message}
        </Notice>
      )
    case 'empty': {
      // A pod just started: its first scrape may not have come yet.
      const age = v.started ? Math.round((end - Date.parse(v.started)) / 1000) : NaN
      const scrape = v.source?.scrapeIntervalSeconds || 30
      return (
        <Notice tone="plain" title={`${v.clusterName}'s Prometheus has no series for ${v.name}`} testId="metrics-state-empty">
          {age >= 0 && age < 5 * scrape && (
            <span>
              It started {seconds(Math.max(age, 1))} ago, and the first scrape comes within {seconds(scrape)}.
            </span>
          )}
          {p.kind === 'claim'
            ? 'The kubelet reports a claim only while a pod mounts it, and only where its volume statistics (kubelet_volume_stats_*) are scraped. The figure now is on Overview.'
            : p.kind === 'node'
              ? "Node exporter's series are found by the node's address; if it stays empty, node exporter may not run or not be scraped on this node: the source's test lists what answers."
              : "If it stays empty, the kubelet's container figures (cAdvisor) or kube-state-metrics may not be scraped on this cluster: the source's test lists what answers."}
          {v.maySetSource && (
            <a className="rk-btn" data-size="sm" href={sourceHref}>
              Open the source
            </a>
          )}
        </Notice>
      )
    }
  }
  return (
    <>
      {p.kind === 'node' && (
        <p className="rk-card" style={{ margin: 0, padding: '10px 14px', fontSize: 12.5, color: 'var(--fg2)' }}>
          Node exporter's series for <b>{v.name}</b> are those whose <code className="rk-mono">instance</code> is the node's address{p.address ? <> ({p.address})</> : null}. Shown to people who may list nodes. <i>Requested by pods</i> and{' '}
          <i>allocatable</i> are kube-state-metrics' figures; <i>requested by pods</i> counts the pods you may see.
        </p>
      )}
      {p.kind === 'workload' && (
        <p className="rk-card" style={{ margin: 0, padding: '10px 14px', fontSize: 12.5, color: 'var(--fg2)' }}>
          One line for each of its pods, those it had earlier in the window included, for as long as they ran. With more than 10 pods, three lines: the highest, the median and the lowest.
        </p>
      )}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))', gap: 16 }}>
        {v.charts.map((c) => (
          <OneChart key={c.key} c={c} v={v} p={p} again={again} moments={moments} narrow={narrow} start={start} end={end} />
        ))}
        {p.aside}
        {app}
      </div>
    </>
  )
}

/** The legend's note of a chart, as the drawings have them. */
function noteOf(c: MetricChartAnswer, v: MetricsView, kind: MetricsKind): ReactNode {
  const rate = v.window ? seconds(v.window.rateSeconds) : ''
  switch (`${kind}/${c.key}`) {
    case 'pod/cpu':
    case 'workload/cpu':
    case 'node/cpu':
      return `vCPU · counters read as rates over ${rate}`
    case 'pod/throttling':
    case 'workload/throttling':
      return 'Only containers with a vCPU limit can be throttled'
    case 'workload/restarts':
      return 'A pod made again by a rollout is a new pod, not a restart'
    case 'node/disk-io':
      return 'Device-mapper volumes are left out, so a disk is not counted twice'
    case 'node/network':
    case 'node/network-errors':
      return "Loopback and the pods' virtual interfaces are left out"
    case 'claim/space':
      return 'The kubelet reports a claim only while a pod mounts it: a gap is a time it was not mounted'
  }
  return undefined
}

/**
 * What a chart that waits on a young store says, as the drawing has it;
 * now is when it was read (a drawer's window ends then).
 */
export function WaitingWords({ c, end, now }: { c: Pick<MetricChartAnswer, 'reach' | 'waitSeconds'>; end: number; now: number }) {
  const w = waitingWords(c, end, now)
  return (
    <span>
      <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>{w.head}</b>
      {w.line}
    </span>
  )
}

/** What a chart whose window ends before the store's data begins says. */
export function BeforeWords({ reach, start, end }: { reach: StoreReach; start: number; end: number }) {
  return (
    <span>
      <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>This window is before the store&apos;s data</b>
      {beforeReach(reach, start, Math.max(end, Date.parse(reach.from)))?.caption.replace(/^before/, 'It holds nothing before')}
    </span>
  )
}

/** What a chart with no series says in its place. */
function emptyOf(c: MetricChartAnswer, v: MetricsView, kind: MetricsKind, start: number, end: number): ReactNode {
  if (c.state === 'waiting') return <WaitingWords c={c} end={end} now={end} />
  if (c.state === 'empty' && c.reach && Date.parse(c.reach.from) >= end) return <BeforeWords reach={c.reach} start={start} end={end} />
  if (c.state === 'empty') {
    const hint =
      kind === 'node' && c.key === 'pressure'
        ? `The kernel of ${v.name} does not report pressure (PSI), or node exporter's pressure collector is off.`
        : c.key === 'throttling'
          ? 'No vCPU limit: a container without one is never throttled.'
          : kind === 'claim'
            ? "The kubelet's volume statistics are not scraped here, or no pod mounts the claim."
            : ''
    return (
      <span>
        <b style={{ display: 'block', fontWeight: 500, color: 'var(--fg2)' }}>No series matched</b>
        <span className="rk-mono" style={{ fontSize: 11.5 }}>
          {c.metrics.join(', ')} for {v.name}
        </span>
        {hint && <span style={{ display: 'block', marginTop: 4 }}>{hint}</span>}
      </span>
    )
  }
  const head: Record<string, string> = { refused: 'You may not see these series', timeout: 'Cut off', busy: 'Waiting for a free slot', failed: 'The query failed' }
  return (
    <span>
      <b style={{ display: 'block', fontWeight: 500, color: c.state === 'refused' ? 'var(--fg2)' : 'var(--err)' }}>{head[c.state] ?? c.state}</b>
      <span>{c.message}</span>
      {c.state === 'timeout' && <span style={{ display: 'block', marginTop: 4 }}>A shorter window asks less of it.</span>}
      {c.state === 'busy' && <span style={{ display: 'block', marginTop: 4 }}>The cluster takes {v.inFlight} queries at a time.</span>}
    </span>
  )
}

function OneChart({ c, v, p, again, moments, narrow, start, end }: { c: MetricChartAnswer; v: MetricsView; p: Props; again: () => void; moments: ChartMoment[]; narrow: (s: number, e: number) => void; start: number; end: number }) {
  const ready = c.state === 'ready'
  // A restarts chart whose bars are all zero says so.
  const quiet = ready && c.key === 'restarts' && c.series.every((s) => s.points.every(([, x]) => Math.round(Number(x)) === 0))
  const footer = (
    <>
      {c.spread ? <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>{c.spread} series: the highest, the median and the lowest at each moment.</p> : null}
      {c.cut && c.cut.length > 0 && (
        <p className="rk-callout" data-tone="warn" style={{ margin: 0, fontSize: 12, display: 'block', padding: '6px 10px' }} data-testid={`metric-chart-${c.key}-cut`}>
          {c.cut.join('; ')}.
        </p>
      )}
      {(c.state === 'failed' || c.state === 'timeout' || c.state === 'busy') && (
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>Asked for the window to {fMoment(end)}.</span>
          <button className="rk-btn" data-size="sm" style={{ marginLeft: 'auto' }} onClick={again}>
            Try again
          </button>
        </div>
      )}
    </>
  )
  return (
    <MetricChart
      title={c.title}
      subtitle={c.subtitle}
      unit={c.unit}
      lines={ready ? c.series : []}
      start={start}
      end={end}
      moments={p.kind === 'pod' ? moments : undefined}
      empty={ready ? (quiet ? `No restarts in these ${hoursOf(end - start)}` : undefined) : emptyOf(c, v, p.kind, start, end)}
      waiting={c.state === 'waiting'}
      before={ready ? beforeReach(c.reach, start, end) : undefined}
      note={noteOf(c, v, p.kind)}
      footer={footer}
      wide={c.wide}
      onNarrow={narrow}
      testId={`metric-chart-${c.key}`}
      state={quiet ? 'quiet' : c.state}
    />
  )
}
