// Administration › Observability (Phase 14, MX-01 to MX-04, MX-36): each
// cluster's metrics source, what detection found, its test in steps, the
// monitors that honour their targets' labels, the Role a proxy source
// needs (applied through Watson where the connection takes changes), and
// what History's option sets. A SuperAdmin's alone; nothing here changes a
// cluster but the Watson card, which waits for its approval.

import { call } from './call'
import type { WatsonItem } from './watson'

export type SourceKind = 'proxy' | 'direct' | 'none'

/** What the last test of a source found and kept. */
export interface LastTest {
  testedAt: string
  testedBy?: string
  ok: boolean
  failedStep?: string
  error?: string
  retentionSeconds: number
  scrapeIntervalSeconds: number
}

/** A cluster's metrics source: a row of metric_sources. */
export interface MetricSource {
  metricSourceId?: string
  cluster: string
  kind: SourceKind
  namespace?: string
  service?: string
  port?: number
  pathPrefix?: string
  address?: string
  credentialId?: string
  clusterLabel?: string
  clusterLabelValue?: string
  detectedStack?: string
  confirmedBy?: string
  confirmedAt?: string
  version: number
  lastTest?: LastTest
}

/** A store detection found, with its stack's name. */
export interface MetricCandidate extends MetricSource {
  stackName: string
  instances?: number
}

/** A ServiceMonitor or PodMonitor whose targets may name their own labels, the namespace among them. */
export interface LabelMonitor {
  kind: 'ServiceMonitor' | 'PodMonitor'
  namespace: string
  name: string
  endpoints: number
  honouring: number
  targets: string[]
  anyNamespace?: boolean
  exporter?: string
  /** kube-state-metrics or the kubelet, scraped so on purpose in the exporters' namespaces. */
  expected: boolean
}

/** States of a row: off, none, proposed, untested, ready, permission-missing, failing. */
export type SourceState = 'off' | 'none' | 'proposed' | 'untested' | 'ready' | 'permission-missing' | 'failing'

export interface MetricSourceRow {
  cluster: string
  name: string
  environment?: string
  local?: boolean
  running: boolean
  source: MetricSource
  from: 'saved' | 'chart' | 'none'
  credentialName?: string
  found: string
  proposed?: MetricCandidate
  candidates: MetricCandidate[]
  state: SourceState
  stateText: string
  manifest?: string
  monitors: LabelMonitor[]
  monitorsState: 'off' | 'listing' | 'listed' | 'absent' | 'refused' | 'not-running'
  monitorsText?: string
  /** Apply through Watson may be offered for the Role; applyRefused says why not. */
  mayApply: boolean
  applyRefused?: string
  /** Install monitoring would only show the values to apply by hand: the console may not change the cluster. */
  installByHand?: boolean
}

export interface MetricSourcesView {
  /** The chart's metrics.enabled. */
  enabled: boolean
  clusters: MetricSourceRow[]
}

/** One step of a test: ok, warn, err, or muted when not reached. */
export interface TestStep {
  k: 'service' | 'address' | 'access' | 'prometheus' | 'retention' | 'interval'
  tone: 'ok' | 'warn' | 'err' | 'muted'
  t: string
}

export interface MetricTest {
  steps: TestStep[]
  ok: boolean
  summary: string
  failedStep?: string
  error?: string
  version?: string
  retentionSeconds: number
  scrapeIntervalSeconds: number
  manifest?: string
  recorded: boolean
}

/** What the dialog saves, tests or applies the Role of. */
export interface SourceInput {
  kind: SourceKind
  namespace?: string
  service?: string
  port?: number
  pathPrefix?: string
  address?: string
  credentialId?: string
  clusterLabel?: string
  clusterLabelValue?: string
}

const base = '/api/v1/admin/metrics/sources'
const of = (cluster: string) => `${base}/${encodeURIComponent(cluster)}`
const json = (method: string, body: unknown): RequestInit => ({ method, body: JSON.stringify(body) })

export const fetchMetricSources = () => call<MetricSourcesView>(base)
export const fetchMetricSource = (cluster: string) => call<MetricSourceRow>(of(cluster))
/** Saves the source over the version it was read at (0 for none): saving confirms it. */
export const saveMetricSource = (cluster: string, src: SourceInput, version: number) => call<MetricSourceRow>(of(cluster), json('PUT', { ...src, version }))
/** Saves what detection proposed, as found. */
export const confirmMetricSource = (cluster: string, version: number) => call<MetricSourceRow>(`${of(cluster)}/confirm`, json('POST', { version }))
/** Tests the dialog's source before it is saved, or the cluster's own without one. */
export const testMetricSource = (cluster: string, src?: SourceInput) => call<MetricTest>(`${of(cluster)}/test`, src ? json('POST', src) : { method: 'POST' })
/** Asks Watson for the card that applies the Role the source needs. */
export const applyMetricsRole = (cluster: string, src: SourceInput) => call<WatsonItem>(`${of(cluster)}/role`, json('POST', src))

/** How far back one cluster can be looked at (History). */
export interface HistoryCluster {
  cluster: string
  name: string
  asOfFrom?: string
  bound?: 'days' | 'since' | 'connected'
  store: 'kept' | 'untested' | 'none' | 'off'
  storeSeconds?: number
  storeFrom?: string
}

export interface HistoryKept {
  kinds: { kind: string; rows: number; oldest?: string }[]
  clusters: { cluster: string; rows: number; oldest: string }[]
  oldest?: string
  since?: string
  /** The newest daily sweep: when it ran, what it deleted older than, how many rows. */
  lastSweep?: { at: string; before: string; deleted: number }
}

export interface HistoryView {
  at: string
  days?: number
  daysError?: string
  kept?: HistoryKept
  clusters: HistoryCluster[]
}

export const fetchHistory = () => call<HistoryView>('/api/v1/admin/observability/history')

/** Days, or hours under two days, as the test says it. */
export function keepsText(sec: number): string {
  if (sec >= 2 * 86400) return `${Math.floor(sec / 86400)} days`
  if (sec >= 86400) return '1 day'
  if (sec >= 7200) return `${Math.floor(sec / 3600)} hours`
  return `${Math.round(sec / 60)} min`
}

/** An interval: "30 s", "2 min". */
export function everyText(sec: number): string {
  return sec >= 60 && sec % 60 === 0 ? `${sec / 60} min` : `${sec} s`
}
