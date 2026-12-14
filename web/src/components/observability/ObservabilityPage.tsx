// The Observability area (Phase 14, MX-33): the fourth area, before AIOps,
// across clusters, working with no AI provider. Its tabs are in the top
// bar; this is the page under it. Each tab shows what the person may see
// elsewhere: the alerts are read from each cluster as the person, and
// Activity is a SuperAdmin's.
import { useEffect, useMemo } from 'react'
import type { Me } from '../../api/types'
import { ME_UNREAD, useMeRead } from '../../api/auth'
import { useAlertsAcross } from '../../api/alertsAcross'
import { isSuperAdmin } from '../../lib/adminAccess'
import { observabilityTabOf, useObservedClusters } from '../../lib/observability'
import { navigate, OBSERVABILITY_TABS, withParams, type Route } from '../../lib/router'
import { AlertsTab } from '../AlertsTab'
import { Loading } from '../Loading'
import { ActivityTab } from './ActivityTab'
import { Anomalies } from './Anomalies'
import { Signatures } from './Signatures'
import { Timeline } from './Timeline'

interface Props {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
}

export function ObservabilityPage({ route, me, now, onToast }: Props) {
  const meRead = useMeRead()
  const tab = observabilityTabOf(route.path[0])
  const label = OBSERVABILITY_TABS.find((t) => t.id === tab)!.label
  const clusters = useObservedClusters()
  const ids = useMemo(() => clusters.map((c) => c.id), [clusters])
  const alerts = useAlertsAcross(tab === 'alerts' ? ids : [])
  // An address of before (#/alerts, #/admin/logs/…) shows the page it
  // opens, and the address bar is put right, as Administration's are (CU-19).
  const canonical = withParams(route, {})
  useEffect(() => {
    if (location.hash !== canonical) navigate(canonical, true)
  }, [canonical, route])
  const chosen = route.params.get('cluster') ?? ''
  return (
    <main className="rk-main" style={{ flex: '1 1 auto', display: 'flex', alignItems: 'stretch', minWidth: 0 }} aria-label="Observability" data-testid="observability-page" data-tab={tab}>
      <h1 className="rk-sr">Observability: {label}</h1>
      {tab === 'alerts' && <AlertsTab route={route} now={now} onToast={onToast} clusters={clusters} alerts={alerts} chosen={chosen} onChoose={(c) => navigate(withParams(route, { cluster: c || undefined, open: undefined }), true)} />}
      {tab === 'anomalies' && <Anomalies route={route} me={me} now={now} onToast={onToast} clusters={clusters} />}
      {tab === 'timeline' && <Timeline route={route} me={me} now={now} onToast={onToast} clusters={clusters} />}
      {tab === 'signatures' && <Signatures route={route} me={me} now={now} onToast={onToast} clusters={clusters} />}
      {tab === 'activity' &&
        (me === null ? (
          meRead ? (
            <p className="tb-hint" style={{ padding: '20px 24px' }}>
              {ME_UNREAD}
            </p>
          ) : (
            <Loading />
          )
        ) : isSuperAdmin(me) ? (
          <ActivityTab route={route} me={me} now={now} onToast={onToast} clusters={clusters} />
        ) : (
          <section className="rk-card" aria-label="Activity, not available" style={{ margin: '20px 24px', padding: '20px 24px', display: 'flex', flexDirection: 'column', gap: 8, alignSelf: 'flex-start' }} data-testid="activity-refusal">
            <h2 style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>Activity is for SuperAdmins</h2>
            <p style={{ margin: 0, color: 'var(--fg2)' }}>Your role does not include this page. Roles and Permissions show what each role may do; ask a SuperAdmin if you need a change.</p>
          </section>
        ))}
    </main>
  )
}
