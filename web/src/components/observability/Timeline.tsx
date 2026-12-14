// Observability › Timeline (Phase 14 M3, MX-16): one ordered view, for a
// cluster or an object over a window, of alerts, anomalies, deployments
// and changes to the environment, each with where it came from, under a
// chart of what moved (docs/design/observability/Timeline.html).
//
// The contract commit of M3 routes the tab here; until the Timeline is
// built (part D) it says what it will hold, as M1's tabs did. It takes the
// props the area's other tabs take, so that building it changes this file
// alone. Its address is written by timelineHref (lib/router.ts).
import type { Me } from '../../api/types'
import { isSuperAdmin } from '../../lib/adminAccess'
import type { Route } from '../../lib/router'
import { Planned } from './Planned'

export interface TimelineProps {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** The clusters the area shows, as Alerts has them. */
  clusters: { id: string; name: string }[]
}

/** Observability › Timeline: see the top of the file. */
export function Timeline(props: TimelineProps) {
  return <Planned tab="timeline" superAdmin={isSuperAdmin(props.me)} />
}
