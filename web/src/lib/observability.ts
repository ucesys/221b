// Who is offered which tab of the Observability area (MX-33), shared by the
// top bar and the page: everyone has Alerts, Anomalies, Timeline and
// Signatures, each showing what the person may see elsewhere; Activity is
// a SuperAdmin's (MX-37). None of it needs an AI provider.
import { useMemo } from 'react'
import { useClusters } from '../api/clusters'
import type { Me } from '../api/types'
import { isSuperAdmin } from './adminAccess'
import { OBSERVABILITY_TABS, type ObservabilityTab } from './router'

/** The tabs this person is offered, in the bar's order. */
export function observabilityTabsFor(me: Me | null): ObservabilityTab[] {
  return OBSERVABILITY_TABS.map((t) => t.id).filter((t) => t !== 'activity' || isSuperAdmin(me))
}

/** The tab an address asks for, Alerts when it names none or one that does not exist. */
export function observabilityTabOf(asked: string | undefined): ObservabilityTab {
  return OBSERVABILITY_TABS.some((t) => t.id === asked) ? (asked as ObservabilityTab) : 'alerts'
}

/** The clusters the area lists, by id and name, in the cluster menu's order. */
export function useObservedClusters(): { id: string; name: string }[] {
  const { clusters } = useClusters()
  const key = clusters.map((c) => c.id + '\t' + c.name).join('\n')
  // eslint-disable-next-line react-hooks/exhaustive-deps
  return useMemo(() => clusters.map((c) => ({ id: c.id, name: c.name })), [key])
}
