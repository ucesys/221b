// Observability › Timeline (Phase 14 M3, MX-16): the answer of
// GET /api/v1/observability/timeline, one ordered view of a cluster or an
// object over a window, how it is asked, and its lines in words.

import type { StoreReach } from '../components/MetricChart'
import type { MetricChartAnswer } from '../components/MetricsTab'
import { call } from '../api/call'
import type { TimelineLink } from './router'

/** What the page shows: Everything, Changes, Kubernetes (restarts and a node's conditions), Alerts or Anomalies. */
export type TimelineShow = 'everything' | 'changes' | 'kubernetes' | 'alerts' | 'anomalies'

/** A line's kind. At the same minute they come in this order, cause before effect. */
export type TimelineKind = 'change' | 'kubernetes' | 'metric' | 'trend' | 'anomaly' | 'early-warning' | 'alert' | 'cluster-alert' | 'case'

/** Where a line comes from, as the table says it: an alert's in the two words of the Source column of Alerts, Kubernetes and Prometheus. */
export type TimelineSource = '221B record' | 'kube-state-metrics' | 'Prometheus' | 'Observability' | 'Kubernetes'

/** What a timeline or a line is about; no kind is the whole cluster. */
export interface TimelineObject {
  kind: string
  namespace?: string
  name: string
}

/** A line's severity, one scale for every kind (MX-75). */
export type TimelineSeverity = 'high' | 'medium' | 'low'

/** One line of the table, or a mark on the chart. */
export interface TimelineEvent {
  at: string
  /** Known only to within a scrape. */
  about?: boolean
  kind: TimelineKind
  text: string
  source: TimelineSource
  /** Where it opens in the console; none for none. */
  link?: string
  object?: TimelineObject
  /** High, medium or low; none for a change, a metric moment and Kubernetes' other lines. The server says it, so the page maps nothing. */
  severity?: TimelineSeverity
  /** The word it was read from: "critical (Prometheus)", "P1", "high risk". */
  severityWord?: string
}

/** The answer: the window asked for, its chart, its marks and its lines. */
export interface TimelineAnswer {
  cluster: string
  object?: TimelineObject
  from: string
  to: string
  /** The series of the earliest metric moment; with none in the window, the object's memory (a claim's space used), the whole cluster's its own (MX-72). None for none. */
  chart?: MetricChartAnswer
  /** The charts below it, where the window holds no metric finding: the object's vCPU. */
  more?: MetricChartAnswer[]
  /** What the charts show where the window holds no metric finding. */
  chartWords?: string
  /** Why there is no chart, in one line. */
  noChart?: string
  /** From the onset to the end, drawn shaded. */
  shaded?: { from: string; to: string }
  marks: TimelineEvent[]
  events: TimelineEvent[]
  /** The sources that could not be read, and why. */
  cut: string[]
  /** What it shows. */
  show?: TimelineShow
  /** How far back the cluster's store reaches: the span before it is hatched. */
  reach?: StoreReach
}

/** The page's choices, in order: a change is what someone or something did, and what Kubernetes saw by itself, a restart or a node's condition, is not one. */
export const SHOWS: [TimelineShow, string][] = [
  ['everything', 'Everything'],
  ['changes', 'Changes'],
  ['kubernetes', 'Kubernetes'],
  ['alerts', 'Alerts'],
  ['anomalies', 'Anomalies'],
]

/** A kind of line in words, and its tone, as drawn. */
export const KIND_WORDS: Record<TimelineKind, { label: string; tone: string }> = {
  change: { label: 'Change', tone: 'info' },
  kubernetes: { label: 'Kubernetes', tone: 'err' },
  metric: { label: 'Onset', tone: 'warn' },
  trend: { label: 'Trend', tone: 'warn' },
  anomaly: { label: 'Anomaly', tone: 'warn' },
  'early-warning': { label: 'Early warning', tone: 'err' },
  alert: { label: 'Alert', tone: 'err' },
  'cluster-alert': { label: 'Prometheus alert', tone: 'err' },
  case: { label: 'Case', tone: 'info' },
}

/**
 * A line's kind in words, and its tone, as drawn (MX-85). A metric line
 * linked to its anomaly or trend is where its series began to move, its
 * Onset; one with no link is a series of the object's that moved most in
 * the window, on the object's own Timeline: Moved.
 */
export function kindWords(e: Pick<TimelineEvent, 'kind' | 'link'>): { label: string; tone: string } {
  if (e.kind === 'metric' && !e.link) return { label: 'Moved', tone: KIND_WORDS.metric.tone }
  return KIND_WORDS[e.kind] ?? { label: e.kind, tone: 'info' }
}

/** A severity in words, and its tone (MX-75). */
export const SEVERITY_WORDS: Record<TimelineSeverity, { label: string; tone: string }> = {
  high: { label: 'High', tone: 'err' },
  medium: { label: 'Medium', tone: 'warn' },
  low: { label: 'Low', tone: 'info' },
}

/** A mark as the chart numbers it (MX-51): its number, its line of the table, if it is listed, and its kind's tone. */
export interface NumberedMark {
  n: number
  /** Its line's place in the answer's events; none for a mark the table does not list. */
  row?: number
  tone: string
  mark: TimelineEvent
}

/**
 * The marks numbered in time order, from 1, each tied to its line of the
 * table: the line with its moment, its kind and its words that no mark
 * before took. The server takes the marks from the lines it lists.
 */
export function numberMarks(marks: TimelineEvent[], events: TimelineEvent[]): NumberedMark[] {
  const used = new Set<number>()
  return marks
    .map((mark, i) => ({ mark, i, at: Date.parse(mark.at) }))
    .sort((a, b) => a.at - b.at || a.i - b.i)
    .map(({ mark }, k) => {
      const row = events.findIndex((e, j) => !used.has(j) && e.at === mark.at && e.kind === mark.kind && e.text === mark.text)
      if (row >= 0) used.add(row)
      return { n: k + 1, row: row >= 0 ? row : undefined, tone: KIND_WORDS[mark.kind]?.tone ?? 'info', mark }
    })
}

/** The longest window, and the one with none asked for. */
export const MAX_WINDOW_MS = 7 * 86_400_000
export const DEFAULT_WINDOW_MS = 6 * 3_600_000

/** The address of a timeline's answer. */
export function timelinePath(link: TimelineLink, show: TimelineShow): string {
  const q = new URLSearchParams()
  if (link.anomaly) q.set('anomaly', link.anomaly)
  else {
    q.set('cluster', link.cluster)
    const o = link.object
    if (o) q.set('object', [o.kind, ...(o.namespace ? [o.namespace] : []), o.name].join('/'))
    if (link.from !== undefined) q.set('from', String(link.from))
    if (link.to !== undefined) q.set('to', String(link.to))
  }
  if (show !== 'everything') q.set('show', show)
  return '/api/v1/observability/timeline?' + q.toString()
}

/** Reads a timeline, as the person may see it. */
export function readTimeline(link: TimelineLink, show: TimelineShow): Promise<TimelineAnswer> {
  return call<TimelineAnswer>(timelinePath(link, show), {}, true)
}

/** What Add to case answers. */
export interface AddedToCase {
  case: string
  lines: number
  charts: number
  message?: string
}

/** Adds the timeline to a case: its list as an internal note, its chart as evidence. */
export function addToCase(link: TimelineLink, show: TimelineShow, caseId: string): Promise<AddedToCase> {
  const o = link.object
  const body = link.anomaly
    ? { anomaly: link.anomaly, show, case: caseId }
    : {
        cluster: link.cluster,
        object: o ? [o.kind, ...(o.namespace ? [o.namespace] : []), o.name].join('/') : undefined,
        from: link.from !== undefined ? String(link.from) : undefined,
        to: link.to !== undefined ? String(link.to) : undefined,
        show,
        case: caseId,
      }
  return call<AddedToCase>('/api/v1/observability/timeline/case', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
}

/** An object as the page names it: "analytics / engine-executor", "node w-07". */
export function objectWords(o: TimelineObject | undefined): string {
  if (!o || !o.kind) return 'The whole cluster'
  if (o.kind === 'Node') return `node ${o.name}`
  return o.namespace ? `${o.namespace} / ${o.name}` : o.name
}

/** The kinds of object a timeline charts. */
const CHARTED = new Set(['Pod', 'StatefulSet', 'Deployment', 'DaemonSet', 'ReplicaSet', 'Job', 'CronJob', 'Node', 'PersistentVolumeClaim'])

/** The objects the lines of a whole cluster's timeline are about, each once, in the order of their first line: the ones it can be narrowed to. */
export function objectsOf(events: TimelineEvent[]): TimelineObject[] {
  const out = new Map<string, TimelineObject>()
  for (const { object: o } of events) {
    if (o && CHARTED.has(o.kind)) out.set(`${o.kind}/${o.namespace ?? ''}/${o.name}`, o)
  }
  return [...out.values()]
}

/** What Sherlock is asked about a window. */
export function sherlockQuestion(a: Pick<TimelineAnswer, 'object' | 'from' | 'to' | 'cluster'>): string {
  const what = a.object?.kind ? `${a.object.kind} ${a.object.namespace ? a.object.namespace + '/' : ''}${a.object.name}` : `the cluster ${a.cluster}`
  return `What happened to ${what} between ${a.from} and ${a.to}, and what moved first? Use the incident timeline.`
}
