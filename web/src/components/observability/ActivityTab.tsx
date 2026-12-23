// Observability › Activity (MX-37): who did what, the audit log and the
// Toolbox's sessions, moved from Administration › Logs. A SuperAdmin's; the
// page refuses anyone else, as Logs did.
import type { ClusterInfo, Me } from '../../api/types'
import { navigate, observabilityHref, withParams, type Route } from '../../lib/router'
import { AdminAudit } from '../AdminAudit'
import { AdminSessions } from '../toolbox/AdminToolbox'

export type Log = 'audit' | 'sessions'

interface Props {
  route: Route
  me: Me | null
  now: number
  onToast: (msg: string) => void
  /** Every cluster the console is connected to. */
  clusters: { id: string; name: string }[]
}

/** The part of Activity an address opens: the audit log unless it names the sessions. */
export function logOf(route: Route): Log {
  return route.path[1] === 'sessions' ? 'sessions' : 'audit'
}

export function ActivityTab({ route, me, now, onToast, clusters }: Props) {
  const log = logOf(route)
  const lead = (
    <div className="rk-seg" role="group" aria-label="Log">
      {(
        [
          ['audit', 'Audit log'],
          ['sessions', 'Toolbox sessions'],
        ] as const
      ).map(([id, label]) => (
        // Each keeps its own filters: the other's are not carried over.
        <button key={id} type="button" aria-pressed={log === id} onClick={() => navigate(observabilityHref('activity', [id]), true)} data-testid={`logs-${id}`}>
          {label}
        </button>
      ))}
    </div>
  )
  // The sessions are a cluster's (TB-08): those of the cluster chosen, or of the one the dock is on.
  const chosen = route.params.get('cluster') || route.cluster
  const name = clusters.find((c) => c.id === chosen)?.name ?? chosen
  return (
    <section className="rk-pane" aria-label="Activity" style={{ padding: '20px 24px 32px', display: 'flex', flexDirection: 'column', gap: 14, flex: '1 1 auto', minWidth: 0 }} data-testid="admin-logs">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: '4px 10px' }}>
        <h1 style={{ margin: 0, fontSize: 18, fontWeight: 600, letterSpacing: '-0.01em' }}>Activity</h1>
        <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>Who did what: every recorded action of people, agents and the console. SuperAdmin only.</span>
      </div>
      {log === 'audit' ? (
        <AdminAudit route={route} me={me} now={now} cluster={null} onToast={onToast} lead={lead} clusters={clusters} />
      ) : (
        <>
          <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '10px 12px' }}>
            {lead}
            <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: 12.5, color: 'var(--fg3)' }}>
              Cluster
              <span className="rk-field" style={{ width: 180 }}>
                <select value={chosen} onChange={(e) => navigate(withParams(route, { cluster: e.target.value, page: undefined, livepage: undefined }), true)} aria-label="Cluster" data-testid="sessions-cluster">
                  {!clusters.some((c) => c.id === chosen) && <option value={chosen}>{name}</option>}
                  {clusters.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </span>
            </label>
          </div>
          <AdminSessions key={chosen} route={{ ...route, cluster: chosen }} me={me} now={now} cluster={{ name } as ClusterInfo} onToast={onToast} />
        </>
      )}
      <p style={{ margin: 0, fontSize: 12, color: 'var(--fg3)' }}>Moved here from Administration › Logs; the addresses of before open this tab. Pod logs, when they are added, get a tab of their own.</p>
    </section>
  )
}
