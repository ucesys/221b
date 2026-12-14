// A case's evidence snapshot (Phase 14 M3, MX-28): the answer of
// GET /api/v1/aiops/cases/{id}/evidence, the charts a case keeps of the
// series that explain it, so that it shows them after the store has
// forgotten the data. The contract commit of M3 gave the types; this file
// reads the answer and says it in words for CaseEvidence.

import { call } from '../api/call'
import type { ChartLine, LineRole, MetricUnit } from '../components/MetricChart'
import { fmtTs } from './format'

/** Why a chart was taken: when an early warning, a trend or an anomaly opened or joined the case, a person's Add to case on the Timeline, or extended at the case's completion. */
export type EvidenceReason = 'early-warning' | 'trend' | 'anomaly' | 'timeline' | 'completed'

/** How a line is drawn: the series itself (main), or the drawers' marks beside it. */
export type EvidenceRole = 'main' | 'limit' | 'request' | 'requested' | 'allocatable' | 'size' | 'bars'

/** A line of a chart: [seconds, "value"] points, as Prometheus writes them. */
export interface EvidenceSeries {
  name: string
  role: EvidenceRole
  points: [number, string][]
}

/** A chart of the snapshot, with the lines the reader may see. */
export interface EvidenceChart {
  id: string
  /** The cluster it was taken on. */
  cluster?: string
  title: string
  unit: MetricUnit
  metric: string
  /** The query as the catalogue or the finding writes it, never narrowed. */
  query: string
  object: { kind: string; namespace?: string; name: string }
  from: string
  to: string
  stepSeconds: number
  reason: EvidenceReason
  takenAt: string
  takenBy: string
  /** When it was extended to the case's completion; none since. */
  refreshedAt?: string
  series: EvidenceSeries[]
  /** What was left out for the reader, in words: the lines of namespaces they may not see. */
  cut?: string[]
}

/** The answer. */
export interface EvidenceAnswer {
  charts: EvidenceChart[]
}

/** The address of a case's evidence. */
export function evidencePath(caseId: string): string {
  return `/api/v1/aiops/cases/${encodeURIComponent(caseId)}/evidence`
}

/** A case's evidence, as the person may see it. */
export function caseEvidence(caseId: string): Promise<EvidenceAnswer> {
  return call<EvidenceAnswer>(evidencePath(caseId))
}

/** The roles the chart draws: main is the series itself, the drawers' "use". */
const ROLES: Record<EvidenceRole, LineRole> = { main: 'use', limit: 'limit', request: 'request', requested: 'requested', allocatable: 'allocatable', size: 'size', bars: 'bars' }

/** A chart's lines as MetricChart draws them. */
export function chartLines(c: EvidenceChart): ChartLine[] {
  return c.series.map((s, i) => ({ line: `${s.role}-${i}`, role: ROLES[s.role] ?? 'use', name: s.name, points: s.points }))
}

/** What a chart is about: "StatefulSet analytics/engine-executor", "Node w-07". */
export function objectWords(o: EvidenceChart['object']): string {
  if (!o.kind && !o.name) return 'the cluster'
  const name = o.namespace ? `${o.namespace}/${o.name}` : o.name
  return o.kind && o.kind !== 'Cluster' ? `${o.kind} ${name}`.trim() : name || 'the cluster'
}

/** Why it was taken, in words. */
export function reasonWords(c: Pick<EvidenceChart, 'reason' | 'takenBy'>): string {
  switch (c.reason) {
    case 'early-warning':
      return 'taken when the early warning was raised'
    case 'trend':
      return 'taken when the trend was raised'
    case 'anomaly':
      return 'taken when the anomaly joined the case'
    case 'timeline':
      return c.takenBy ? `taken from the Timeline by ${c.takenBy}` : 'taken from the Timeline'
    case 'completed':
      return "taken at the case's completion"
  }
  return 'taken'
}

/** A step in words: "every 61 s", "every 2 m 25 s", "every 1 h". */
export function stepWords(seconds: number): string {
  const s = Math.max(1, Math.round(seconds))
  if (s < 60) return `every ${s} s`
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const r = s % 60
  return 'every ' + [h ? `${h} h` : '', m ? `${m} m` : '', r ? `${r} s` : ''].filter(Boolean).join(' ')
}

/** The line under a chart: its window and step, when and by whom it was taken, and its extension to the case's close. */
export function takenWords(c: EvidenceChart): string {
  const parts = [`From ${fmtTs(c.from)} to ${fmtTs(c.to)}, ${stepWords(c.stepSeconds)}`, `taken ${fmtTs(c.takenAt)}${c.takenBy ? ` by ${c.takenBy}` : ''}`]
  if (c.refreshedAt) parts.push(`extended to the case's close ${fmtTs(c.refreshedAt)}`)
  return parts.join(' · ')
}
