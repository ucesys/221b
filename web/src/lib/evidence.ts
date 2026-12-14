// A case's evidence snapshot (Phase 14 M3, MX-28): the answer of
// GET /api/v1/aiops/cases/{id}/evidence, the charts a case keeps of the
// series that explain it, so that it shows them after the store has
// forgotten the data. Types only: the contract commit of M3 gives them,
// and the snapshot's part adds what reads and shows them.

import type { MetricUnit } from '../components/MetricChart'

/** Why a chart was taken: when an early warning, a trend or an anomaly opened or joined the case, a person's Add to case on the Timeline, or extended at the case's completion. */
export type EvidenceReason = 'early-warning' | 'trend' | 'anomaly' | 'timeline' | 'completed'

/** How a line is drawn: the series, its limit or its request. */
export type EvidenceRole = 'main' | 'limit' | 'request'

/** A line of a chart: [seconds, "value"] points, as Prometheus writes them. */
export interface EvidenceSeries {
  name: string
  role: EvidenceRole
  points: [number, string][]
}

/** A chart of the snapshot, with the lines the reader may see. */
export interface EvidenceChart {
  id: string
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
