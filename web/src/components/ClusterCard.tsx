// A cluster's health and use, in one card (asked at the Phase 4 review):
// its health in a word and why, its nodes, pods, alerts and claims, and
// bars for the vCPU and memory requested and in use and the pods placed.
// It was the home page's until the dashboard took its place (MX-59); it
// is the cluster's connection page's now, which says how the cluster is
// beside how the console reaches it.
import { envOf } from '../api/clusters'
import type { HomeCluster } from '../api/home'
import { activeAlerts, alertTone, healthOf, nodeTone, podLine, podsReady, podTone, resourceLine, storageTone, type UseLine } from '../lib/home'
import { alertsHref, clusterHref, clusterPageHref, FIRST_TAB } from '../lib/router'
import { SherlockIcon } from './Icons'

/** How to read the bars, on hover (asked at the Phase 6 review, in place of a note under them). */
const BAR_LEGEND = 'Light bar: requested, of what is allocatable. Solid bar: in use, of the whole machines. The percentage is what is requested.'

/** One bar of how much is taken; Home's card of one cluster has the same. */
export function Bar({ line, testid, note }: { line: UseLine; testid: string; note?: string }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: '64px minmax(0, 1fr)', alignItems: 'center', gap: '4px 10px' }} data-testid={testid} data-tip={[line.tip, line.reqPct > 0 ? BAR_LEGEND : '', note ?? ''].filter(Boolean).join('\n\n')}>
      <span style={{ fontSize: 12, color: 'var(--fg2)' }}>{line.label}</span>
      <span className="rk-bar" style={{ height: 8, borderRadius: 4, width: '100%' }} role="img" aria-label={`${line.label}: ${line.text}`}>
        {line.reqPct > 0 && <span className="rk-req" style={{ width: `${Math.min(100, line.reqPct).toFixed(1)}%` }} />}
        {line.usePct !== null && <span className="rk-use" data-tone={line.useTone} style={{ width: `${Math.min(100, line.usePct).toFixed(1)}%` }} />}
      </span>
      <span />
      <span className="rk-num" style={{ fontSize: 11.5, color: 'var(--fg3)' }} data-testid={`${testid}-text`}>
        {line.text}
      </span>
    </div>
  )
}

function Stat({ label, value, tip, tone, href, testid }: { label: string; value: string | number; tip?: string; tone?: string; href: string; testid: string }) {
  return (
    <a className="rk-card rk-tile rk-homestat" data-tone={tone} href={href} title={tip} style={{ padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 2, textDecoration: 'none', color: 'inherit' }} data-testid={testid}>
      <span className="rk-num" style={{ fontSize: 20, fontWeight: 600, lineHeight: 1.1 }}>
        {value}
      </span>
      <span style={{ fontSize: 12, color: 'var(--fg2)' }}>{label}</span>
    </a>
  )
}

/** One cluster's card; onEdit, offered to a SuperAdmin, opens its connection editor; onItsPage leaves out the link to the page it is on. */
export function ClusterCard({ c, onEdit, onItsPage }: { c: HomeCluster; onEdit?: () => void; onItsPage?: boolean }) {
  const env = envOf(c.env)
  const health = healthOf(c)
  const up = c.state === 'connected' && c.synced
  const metrics = c.metrics === 'available'
  const active = activeAlerts(c)
  const pods = podsReady(c)
  const trouble = health.tone !== 'ok'
  const at = (tab: Parameters<typeof clusterHref>[1], params: Record<string, string> = {}) => clusterHref(c.id, tab, [], params)
  const noUsage = metrics ? undefined : `No usage figures: metrics-server ${c.metrics === 'unavailable' ? 'does not answer' : 'has not answered yet'}, so the bars show only what is requested.`
  return (
    <section className="rk-card" style={{ padding: 16, display: 'flex', flexDirection: 'column', gap: 14, minWidth: 0 }} aria-labelledby={`home-${c.id}`} data-testid="home-card" data-cluster={c.id} data-health={health.tone}>
      <header style={{ display: 'flex', alignItems: 'flex-start', gap: 10, minWidth: 0 }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, flex: '1 1 auto' }}>
          <h2 id={`home-${c.id}`} style={{ margin: 0, fontSize: 15, fontWeight: 600, display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <a href={at(FIRST_TAB)} style={{ color: 'var(--accent)', textDecoration: 'none' }} className="rk-homename" title={`Open ${c.name}`} data-testid="home-open">
              {c.name}
              <span aria-hidden="true"> →</span>
            </a>
            <span className="rk-tag" data-tone={env.tone}>
              {env.label}
            </span>
          </h2>
          <span style={{ fontSize: 12, color: 'var(--fg3)' }}>{[c.version, c.local ? 'the console’s own cluster' : ''].filter(Boolean).join(' · ')}</span>
        </div>
        <span className="rk-pill" data-tone={health.tone} title={health.reasons.map((r) => r.text).join('\n') || undefined} data-testid="home-health">
          {health.text}
        </span>
      </header>
      {health.reasons.length > 0 && (
        <ul style={{ margin: 0, paddingLeft: 18, fontSize: 12.5, color: 'var(--fg2)', display: 'flex', flexDirection: 'column', gap: 2 }} data-testid="home-reasons">
          {health.reasons.slice(0, 4).map((r) => (
            <li key={r.text} style={r.tone ? { color: `var(--${r.tone})` } : undefined}>
              {r.alerts ? (
                // What needs attention leads into Observability › Alerts with this cluster chosen (MX-34).
                <a href={alertsHref(c.id)} style={{ color: 'inherit', display: 'inline-flex', alignItems: 'center', minHeight: 24 }} data-testid="home-reason-link">
                  {r.text}
                </a>
              ) : (
                r.text
              )}
            </li>
          ))}
        </ul>
      )}
      {up ? (
        <>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(min(96px, 100%), 1fr))', gap: 8 }}>
            {/* The figures only (asked at the second Toolbox review); the tabs have the details. */}
            <Stat label="Nodes ready" value={`${c.nodes.ready}/${c.nodes.total}`} tone={nodeTone(c)} href={at('nodes')} testid="home-nodes" />
            <Stat label="Pods ready" value={pods.value} tip={pods.tip} tone={podTone(c)} href={at('pods')} testid="home-pods" />
            <Stat label={active === 1 ? 'Alert' : 'Alerts'} value={active} tone={alertTone(c)} href={alertsHref(c.id)} testid="home-alerts" />
            <Stat label="Claims bound" value={`${c.storage.bound}/${c.storage.claims}`} tip="Persistent volume claims bound to a volume, of all of them" tone={storageTone(c)} href={at('storage')} testid="home-storage" />
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} aria-label="Resources">
            <Bar line={resourceLine('vCPU', c.cpu, metrics)} testid="home-cpu" note={noUsage} />
            <Bar line={resourceLine('Memory', c.memory, metrics)} testid="home-memory" note={noUsage} />
            <Bar line={podLine(c)} testid="home-podroom" />
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
            {c.sherlock && (
              // With errors or warnings, Sherlock troubleshoots them; with
              // none, it audits the setup.
              <a
                className="rk-btn rk-ask"
                href={at(FIRST_TAB, { ask: trouble ? 'troubleshoot' : 'review' })}
                style={{ alignSelf: 'flex-start', height: 30, textDecoration: 'none' }}
                title={
                  trouble
                    ? `Sherlock finds why ${c.name} has ${health.tone === 'err' ? 'errors' : 'warnings'} and how to fix each, most severe first`
                    : `Sherlock reviews ${c.name} for gaps in its Kubernetes setup: probes, limits, disruption budgets, security, and more, with what to change first`
                }
                data-testid="home-review"
                data-ask={trouble ? 'troubleshoot' : 'review'}
              >
                <span className="rk-avatar" style={{ width: 18, height: 18 }} aria-hidden="true">
                  <SherlockIcon size={10} />
                </span>
                {trouble ? 'Troubleshoot' : 'Audit'}
              </a>
            )}
            {onEdit && (
              <button className="rk-btn" onClick={onEdit} style={{ height: 30 }} title={`Edit the connection to ${c.name}`} data-testid="home-edit">
                Edit cluster
              </button>
            )}
          </div>
        </>
      ) : (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
          {!onItsPage && (
            <a className="rk-btn" href={clusterPageHref(c.id)} style={{ height: 30 }}>
              See its connection
            </a>
          )}
          {onEdit && (
            <button className="rk-btn" onClick={onEdit} style={{ height: 30 }} title={`Edit the connection to ${c.name}`} data-testid="home-edit">
              Edit cluster
            </button>
          )}
        </div>
      )}
    </section>
  )
}
