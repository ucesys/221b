// Observability › Timeline (Phase 14 M3, MX-16): the answer of
// GET /api/v1/observability/timeline, one ordered view of a cluster or an
// object over a window. Types only: the contract commit of M3 gives them,
// and the Timeline's part adds what reads and shows them.

import type { MetricChartAnswer } from '../components/MetricsTab'

/** What the page shows: Everything, Changes, Alerts or Anomalies. */
export type TimelineShow = 'everything' | 'changes' | 'alerts' | 'anomalies'

/** A line's kind. At the same minute they come in this order, cause before effect. */
export type TimelineKind = 'change' | 'kubernetes' | 'metric' | 'trend' | 'anomaly' | 'early-warning' | 'alert' | 'cluster-alert' | 'case'

/** Where a line comes from, as the table says it. */
export type TimelineSource = '221B record' | 'kube-state-metrics' | 'Prometheus' | 'Observability' | 'Observability › Alerts' | 'Prometheus alert'

/** What a timeline or a line is about; no kind is the whole cluster. */
export interface TimelineObject {
  kind: string
  namespace?: string
  name: string
}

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
}

/** The answer: the window asked for, its chart, its marks and its lines. */
export interface TimelineAnswer {
  cluster: string
  object?: TimelineObject
  from: string
  to: string
  /** The series of the earliest metric moment, or the catalogue's first chart for the object; none for none. */
  chart?: MetricChartAnswer
  /** From the onset to the end, drawn shaded. */
  shaded?: { from: string; to: string }
  marks: TimelineEvent[]
  events: TimelineEvent[]
  /** The sources that could not be read, and why. */
  cut: string[]
  // join: R's reach on the chart answer
}
