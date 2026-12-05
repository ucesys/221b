// Observability › Signatures (Phase 14 M2, MX-17, MX-19, MX-20): the
// early-warning rules, each with the metric it watches, its backtest and
// its score, as the screens Signatures and Signature draw them
// (docs/design/observability/). Until it is built it says what it will
// hold, as M1 showed it.
import type { Me } from '../../api/types'
import { isSuperAdmin } from '../../lib/adminAccess'
import type { Route } from '../../lib/router'
import { PlannedPane, type Plan } from './Planned'

export interface SignaturesProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

const PLAN: Plan = {
  title: 'Signatures',
  sub: 'Early-warning rules: what a metric does, what it predicts, and how often it has been right',
  holds: [
    'The early-warning rules, each with the metric it watches, its backtest and its score. A signature that cannot be evaluated on a cluster says so in its row, with the reason.',
    'A signature is a rule about a metric: its name is the rule’s own, the metric is what it watches. A pilot fires silently and is scored. One SuperAdmin makes a signature live.',
    'Nothing lowers a signature or turns it off without a person; a poor one is put in a SuperAdmin’s Inbox.',
  ],
  needs: 'It needs a metrics source on each cluster a signature is to be evaluated on.',
}

export function Signatures({ me }: SignaturesProps) {
  return <PlannedPane tab="signatures" plan={PLAN} superAdmin={isSuperAdmin(me)} />
}
