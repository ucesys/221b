// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raises, in one table for every object, as the screens
// Anomalies and EarlyWarning draw them (docs/design/observability/). Until
// it is built it says what it will hold, as M1 showed it.
import type { Me } from '../../api/types'
import { isSuperAdmin } from '../../lib/adminAccess'
import type { Route } from '../../lib/router'
import { PlannedPane, type Plan } from './Planned'

export interface AnomaliesProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

const PLAN: Plan = {
  title: 'Anomalies',
  sub: 'Everything that comes from metrics, for nodes, workloads and applications, across clusters',
  holds: [
    'Early warnings from signatures, metric anomalies, confirmed or not, and trends, for nodes, workloads and applications, in one table for every object.',
    'Early warnings, confirmed anomalies and trends arriving within a day need someone. Unconfirmed anomalies and firings recorded during a planned change are listed here and raise nothing.',
    'Each row carries the name of its signature or test, its chart, and for an early warning the sentence that matters. An early warning here and its case in AIOps › Inbox link to each other.',
  ],
  needs: 'It needs a metrics source on each cluster it watches, and the watch that raises them (Lestrade, with no AI).',
}

export function Anomalies({ me }: AnomaliesProps) {
  return <PlannedPane tab="anomalies" plan={PLAN} superAdmin={isSuperAdmin(me)} />
}
