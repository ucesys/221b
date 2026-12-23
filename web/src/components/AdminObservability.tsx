// Administration › Observability (Phase 14, MX-36), in the place Logs had:
// each cluster's metrics source, with what detection found, its test and
// the monitors that honour their targets' labels (the drawing
// AdminObservability); the source's dialog (AdminSourceDialog); History,
// how long alerts and firings are kept (AdminHistory); Early warnings, the
// channels told and the namespaces watched (AdminEarlyWarnings, M2);
// Profiles, the nightly pass's limits and its review (AdminProfiles);
// Detection, the thresholds of what Lestrade raises (AdminDetection,
// MX-60 to MX-65). Logs
// (a later iteration) has its place, as drawn, with nothing to set yet. A
// SuperAdmin's page: Administration refuses it to anyone else, and so does
// the server.
import { Fragment, useCallback, useEffect, useState, type CSSProperties } from 'react'
import { everyText, fetchMetricSources, keepsText, type MetricSourceRow, type MetricSourcesView, type SourceState } from '../api/metricSources'
import { adminHref, navigate, observabilityHref } from '../lib/router'
import { AdminDetection } from './AdminDetection'
import { AdminEarlyWarnings } from './AdminEarlyWarnings'
import { AdminHistory } from './AdminHistory'
import { AdminProfiles } from './AdminProfiles'
import { SourceDialog } from './AdminSourceDialog'
import { InstallMonitoring } from './InstallMonitoring'
import { Loading } from './Loading'

export type ObservabilitySection = 'sources' | 'logs' | 'early-warnings' | 'history' | 'profiles' | 'detection'

const GROUPS: { label: string; sections: { id: ObservabilitySection; label: string; hint: string }[] }[] = [
  {
    label: 'Sources',
    sections: [
      { id: 'sources', label: 'Metrics sources', hint: 'Where each cluster’s metrics are read from' },
      { id: 'logs', label: 'Logs', hint: 'Pod logs to follow · a later iteration' },
    ],
  },
  {
    label: 'Watch',
    sections: [
      { id: 'early-warnings', label: 'Early warnings', hint: 'Channels that are told; namespaces whose constant metrics are watched' },
      { id: 'history', label: 'History', hint: 'How long alerts and firings are kept' },
      { id: 'profiles', label: 'Profiles', hint: 'How each metric usually moves, worked out every night' },
      { id: 'detection', label: 'Detection', hint: 'What Lestrade raises, and how it rates it' },
    ],
  },
]

const SECTIONS = GROUPS.flatMap((g) => g.sections)

/** The section an address names: #/admin/observability/history; Metrics sources by default. */
export function sectionOf(path: string[]): ObservabilitySection {
  const s = path[1] as ObservabilitySection | undefined
  return s && SECTIONS.some((x) => x.id === s) ? s : 'sources'
}

export function AdminObservability({ path, onToast }: { path: string[]; onToast: (msg: string) => void }) {
  const section = sectionOf(path)
  const label = SECTIONS.find((s) => s.id === section)!.label
  return (
    <div style={{ display: 'flex', gap: 20, flexWrap: 'wrap', alignItems: 'flex-start' }} data-testid="admin-observability" data-section={section}>
      <nav aria-label="Observability settings" style={{ flex: '0 0 200px', display: 'flex', flexDirection: 'column', gap: 2 }} className="rk-setnav">
        {GROUPS.map((g) => [
          <span key={g.label} className="rk-fhint" style={{ padding: '10px 12px 2px', fontSize: 11, fontWeight: 600, textTransform: 'uppercase', letterSpacing: 0.4 }}>
            {g.label}
          </span>,
          ...g.sections.map((s) => (
            <a
              key={s.id}
              href={adminHref('observability', s.id === 'sources' ? [] : [s.id])}
              aria-current={s.id === section ? 'page' : undefined}
              onClick={(e) => {
                e.preventDefault()
                navigate(adminHref('observability', s.id === 'sources' ? [] : [s.id]), true)
              }}
              data-testid="observability-section"
              data-section={s.id}
              style={{
                display: 'flex',
                flexDirection: 'column',
                padding: '8px 12px',
                borderRadius: 8,
                textDecoration: 'none',
                color: 'var(--fg)',
                background: s.id === section ? 'var(--surface)' : 'transparent',
                boxShadow: s.id === section ? 'inset 3px 0 0 var(--accent)' : undefined,
              }}
            >
              <span style={{ fontWeight: 600, fontSize: 13 }}>{s.label}</span>
              <span style={{ fontSize: 11.5, color: 'var(--fg3)' }}>{s.hint}</span>
            </a>
          )),
        ])}
        <p className="rk-fhint" style={{ margin: '12px 12px 0', fontSize: 11.5 }}>
          The audit log and the Toolbox’s sessions, which were under Logs, are in{' '}
          <a className="rk-link" href={observabilityHref('activity')} data-testid="admin-observability-activity">
            Observability › Activity
          </a>
          .
        </p>
      </nav>
      <section className="rk-card" style={{ flex: '1 1 480px', minWidth: 0, padding: '20px 24px 24px', display: 'flex', flexDirection: 'column', gap: 16 }} aria-labelledby="observability-heading">
        <h2 id="observability-heading" style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>
          {label}
        </h2>
        {section === 'sources' && <MetricsSources onToast={onToast} />}
        {section === 'history' && <AdminHistory />}
        {section === 'profiles' && <AdminProfiles onToast={onToast} />}
        {section === 'detection' && <AdminDetection onToast={onToast} />}
        {section === 'early-warnings' && <AdminEarlyWarnings onToast={onToast} />}
        {section === 'logs' && <LogsPlace />}
      </section>
    </div>
  )
}

const TONE: Record<SourceState, string | undefined> = {
  ready: 'ok',
  'permission-missing': 'warn',
  failing: 'err',
  proposed: 'info',
  untested: undefined,
  none: undefined,
  off: undefined,
}

const STATE_LABEL: Record<SourceState, string> = {
  ready: 'Ready',
  'permission-missing': 'Permission missing',
  failing: 'Failing',
  proposed: 'Found, not confirmed',
  untested: 'Not tested',
  none: 'No source',
  off: 'Metrics off',
}

const th: CSSProperties = { textAlign: 'left', padding: '8px 10px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)', whiteSpace: 'nowrap' }
const td: CSSProperties = { padding: '10px', verticalAlign: 'top', borderBottom: '1px solid var(--line)' }

/** Where a row reads from, in words and in the mono line under them. */
function readFrom(row: MetricSourceRow): { label: string; detail: string } {
  const src = row.from === 'none' && row.proposed ? row.proposed : row.source
  const prefix = row.from === 'none' && row.proposed ? 'Proposed: ' : ''
  switch (src.kind) {
    case 'proxy':
      return { label: prefix + 'Through the API server', detail: `${src.namespace} / ${src.service} : ${src.port}${src.pathPrefix ?? ''}` }
    case 'direct': {
      const parts = [src.address ?? '']
      if (row.credentialName) parts.push(`credential ${row.credentialName}`)
      if (src.clusterLabel) parts.push(`label ${src.clusterLabel}=${src.clusterLabelValue}`)
      return { label: 'A direct address', detail: parts.join(' · ') }
    }
  }
  return { label: 'None', detail: '—' }
}

function MetricsSources({ onToast }: { onToast: (msg: string) => void }) {
  const [view, setView] = useState<MetricSourcesView | null>(null)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<MetricSourceRow | null>(null)
  // The cluster whose Install monitoring dialog is open (MX-38).
  const [installing, setInstalling] = useState<string | null>(null)
  const load = useCallback(() => {
    fetchMetricSources().then(
      (v) => {
        setView(v)
        setError('')
      },
      (e: unknown) => setError(e instanceof Error ? e.message : String(e)),
    )
  }, [])
  useEffect(load, [load])
  if (!view) {
    return error ? (
      <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }}>
        {error}
      </p>
    ) : (
      <Loading />
    )
  }
  const nothing = view.enabled ? view.clusters.filter((r) => r.source.kind === 'none' && !r.proposed && r.running) : []
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="metrics-sources">
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        221B asks each cluster’s Prometheus, or a compatible store, and does not collect. It proposes what it finds; you confirm or correct it.
      </p>
      {!view.enabled && (
        <p className="rk-callout" data-tone="warn" role="status" style={{ margin: 0 }} data-testid="metrics-off">
          Metrics are off in the chart (<code>metrics.enabled</code>): the console asks no cluster for metrics, whatever is set here. The pages that exist work as before; charts and early warnings need metrics on and a source.
        </p>
      )}
      {error && (
        <p className="rk-t" data-tone="err" role="alert" style={{ margin: 0 }}>
          {error}
        </p>
      )}
      <div style={{ overflowX: 'auto' }}>
        <table style={{ width: '100%', borderCollapse: 'collapse', minWidth: 760, fontSize: 13 }} data-testid="metrics-sources-table">
          <thead>
            <tr>
              {['Cluster', 'Read from', 'How it was found', 'Keeps', 'Scrapes every', 'State', ''].map((h, i) => (
                <th key={i} style={th}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {view.clusters.map((row) => {
              const rf = readFrom(row)
              const test = row.source.lastTest?.ok ? row.source.lastTest : undefined
              return (
                <tr key={row.cluster} data-testid="metrics-source-row" data-cluster={row.cluster} data-state={row.state}>
                  <td style={{ ...td, fontWeight: 600 }}>{row.name}</td>
                  <td style={td}>
                    <div>{rf.label}</div>
                    <div className="rk-mono" style={{ fontSize: 12, color: 'var(--fg2)', overflowWrap: 'anywhere' }} data-testid="metrics-source-where">
                      {rf.detail}
                    </div>
                  </td>
                  <td style={{ ...td, color: 'var(--fg2)' }} data-testid="metrics-source-found">
                    {row.found}
                  </td>
                  <td style={td} data-testid="metrics-source-keeps">
                    {test && test.retentionSeconds > 0 ? keepsText(test.retentionSeconds) : '—'}
                  </td>
                  <td style={td} data-testid="metrics-source-scrapes">
                    {test && test.scrapeIntervalSeconds > 0 ? everyText(test.scrapeIntervalSeconds) : '—'}
                  </td>
                  <td style={td}>
                    <span className="rk-pill" data-tone={TONE[row.state]} title={row.stateText} data-testid="metrics-source-state" style={{ fontSize: 11.5 }}>
                      {STATE_LABEL[row.state]}
                    </span>
                  </td>
                  <td style={{ ...td, textAlign: 'right' }}>
                    {/* Install monitoring (MX-38): beside Edit, for a running cluster where nothing was found. Its dialog says why where it is not offered, and shows the values to copy. */}
                    {/* Where the console may not change the cluster, the row offers the values to apply by hand, not a button that cannot install. */}
                    {view.enabled && row.state === 'none' && !row.proposed && row.running && !row.installByHand && (
                      <button className="rk-btn" data-primary="true" onClick={() => setInstalling(row.cluster)} data-testid="install-monitoring-open" data-cluster={row.cluster} style={{ marginRight: 6 }}>
                        Install monitoring
                      </button>
                    )}
                    {view.enabled && row.state === 'none' && !row.proposed && row.running && row.installByHand && (
                      <button className="rk-btn" onClick={() => setInstalling(row.cluster)} data-testid="install-monitoring-show" data-cluster={row.cluster} style={{ marginRight: 6 }}>
                        Show the values
                      </button>
                    )}
                    <button className="rk-btn" onClick={() => setEditing(row)} disabled={!view.enabled} title={view.enabled ? `The metrics source of ${row.name}` : 'Metrics are off in the chart'} data-testid="metrics-source-edit">
                      Edit
                    </button>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {nothing.map((r) => (
        <p key={r.cluster} style={{ margin: 0, fontSize: 13 }} data-testid="metrics-source-nothing">
          <strong>{r.name}</strong> has no Prometheus that the console could find. Install monitoring puts Prometheus, node exporter and kube-state-metrics there as a Helm release of its own, on one approval. Or set a direct address with
          Edit.
        </p>
      ))}
      <Monitors view={view} />
      {installing && (
        <InstallMonitoring
          cluster={installing}
          onClose={() => {
            setInstalling(null)
            load()
          }}
        />
      )}
      {editing && (
        <SourceDialog
          row={editing}
          onClose={() => setEditing(null)}
          onSaved={(row) => {
            setEditing(null)
            onToast(`The metrics source of ${row.name} is saved.`)
            load()
          }}
        />
      )}
    </div>
  )
}

/** The monitors that honour their targets' labels, by cluster (the trap "The scoping trusts the namespace label"). */
function Monitors({ view }: { view: MetricSourcesView }) {
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="label-monitors">
      <h3 style={{ margin: 0, fontSize: 14, fontWeight: 600 }}>Trusted to name their own namespace</h3>
      <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }}>
        Monitors that honour the target’s labels. Who may see a series depends on its namespace label, and a target scraped this way may name any namespace. kube-state-metrics and the kubelet are scraped so on purpose.
      </p>
      <ul style={{ margin: 0, paddingLeft: 20, display: 'flex', flexDirection: 'column', gap: 4, fontSize: 13 }}>
        {view.clusters.map((r) => (
          <li key={r.cluster} data-testid="label-monitors-cluster" data-cluster={r.cluster}>
            {r.name}:{' '}
            {r.monitorsState !== 'listed' ? (
              <span style={{ color: 'var(--fg3)' }} data-testid="label-monitors-state">
                {r.monitorsText || 'not listed.'}
              </span>
            ) : r.monitors.length === 0 ? (
              <span style={{ color: 'var(--fg3)' }}>none.</span>
            ) : (
              r.monitors.map((m, i) => (
                <Fragment key={`${m.kind}/${m.namespace}/${m.name}`}>
                  {i > 0 && ', '}
                  <span data-testid="label-monitor" data-expected={m.expected} title={monitorTitle(m)}>
                    <span className="rk-mono">{m.expected && m.exporter ? m.exporter : `${m.namespace} / ${m.name}`}</span>
                    {m.kind === 'PodMonitor' && ' (PodMonitor)'}
                    {m.expected ? ' (expected)' : ''}
                  </span>
                </Fragment>
              ))
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}

function monitorTitle(m: { kind: string; namespace: string; name: string; honouring: number; endpoints: number; targets: string[]; anyNamespace?: boolean }): string {
  const where = m.anyNamespace ? 'every namespace' : m.targets.join(', ')
  return `${m.kind} ${m.namespace}/${m.name}: ${m.honouring} of ${m.endpoints} endpoints honour labels; it scrapes ${where}`
}

/** Logs' place: a later iteration. */
function LogsPlace() {
  return (
    <p className="rk-fhint" style={{ margin: 0, fontSize: 13 }} data-testid="observability-logs">
      The logs of chosen pods, to follow beside the metrics, come in a later iteration. They will be chosen here, and shown in a tab of their own. There is nothing to set here yet.
    </p>
  )
}
