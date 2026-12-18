// Administration › Clusters (MX-59, the owner, December 18, 2026): every
// connection the console has, with its environment, address, state and
// when it was last seen and tested, and, for a SuperAdmin, Add a cluster
// and Edit, which were the home page's. The rights are those of before:
// everyone reads the connections (GET /api/v1/clusters, as the cluster
// menu and each cluster's page do), a SuperAdmin adds and edits them, and
// the server checks that again on every change.
import type { CSSProperties } from 'react'
import { ageText, AUTH_LABELS, envOf, expiryText, stateOf, useClusters, type ClusterSummary } from '../api/clusters'
import type { Me } from '../api/types'
import { fmtTs } from '../lib/format'
import { clusterHref, clusterPageHref, FIRST_TAB } from '../lib/router'
import { Loading } from './Loading'

// As Administration › Observability's table.
const th: CSSProperties = { textAlign: 'left', padding: '8px 10px', fontSize: 12, fontWeight: 600, color: 'var(--fg2)', borderBottom: '1px solid var(--line)', whiteSpace: 'nowrap' }
const td: CSSProperties = { padding: '10px', verticalAlign: 'top', borderBottom: '1px solid var(--line)' }

interface Props {
  me: Me | null
  now: number
  /** Opens the connection editor: null to add a cluster, an id to edit one. */
  onEdit?: (id: string | null) => void
}

/** When the console last saw the cluster as it is now: since its state last changed. */
function seenText(c: ClusterSummary, now: number): { text: string; tip?: string } {
  if (!c.since) return { text: '—' }
  const ago = ageText(new Date(c.since).getTime(), now)
  return { text: c.state === 'connected' ? `Connected ${ago}` : `Since ${ago}`, tip: fmtTs(c.since) }
}

export function AdminClusters({ me, now, onEdit }: Props) {
  const { clusters, loaded, error } = useClusters()
  const may = !!me?.admin && !!onEdit
  return (
    <section className="rk-card" aria-labelledby="admin-clusters-h" style={{ padding: '16px 18px', display: 'flex', flexDirection: 'column', gap: 12, minWidth: 0 }} data-testid="admin-clusters">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '8px 12px' }}>
        <h3 id="admin-clusters-h" style={{ margin: 0, fontSize: 15, fontWeight: 600 }}>
          Clusters
        </h3>
        {loaded && <span style={{ fontSize: 12.5, color: 'var(--fg3)' }}>{clusters.length === 1 ? '1 connection' : `${clusters.length} connections`}</span>}
        <span style={{ flex: '1 1 auto' }} />
        {may && (
          <button className="rk-btn" data-primary="true" onClick={() => onEdit!(null)} style={{ height: 30 }} data-testid="home-add">
            Add a cluster
          </button>
        )}
      </div>
      <p className="rk-fhint" style={{ margin: 0 }}>
        {may ? 'The clusters this console manages, and how it reaches each. Each one’s own page has its last test and its health.' : 'The clusters this console manages, and how it reaches each. A SuperAdmin adds and edits them.'}
      </p>
      {error && (
        <p style={{ margin: 0, fontSize: 13, color: 'var(--err)' }} role="alert">
          {error}
        </p>
      )}
      {!loaded ? (
        <Loading />
      ) : clusters.length === 0 ? (
        <p style={{ margin: 0, fontSize: 13, color: 'var(--fg2)' }} data-testid="admin-clusters-none">
          {may ? 'No cluster yet. Add one with a token or a kubeconfig.' : 'No cluster yet. A SuperAdmin adds them here.'}
        </p>
      ) : (
        <div style={{ overflowX: 'auto' }}>
          <table style={{ width: '100%', borderCollapse: 'collapse', minWidth: 860, fontSize: 13 }} data-testid="admin-clusters-table">
            <thead>
              <tr>
                <th scope="col" style={th}>
                  Name
                </th>
                <th scope="col" style={th}>
                  Environment
                </th>
                <th scope="col" style={th}>
                  API server
                </th>
                <th scope="col" style={th}>
                  State
                </th>
                <th scope="col" style={th}>
                  Last seen
                </th>
                <th scope="col" style={th}>
                  Sign-in
                </th>
                <th scope="col" style={th}>
                  Access
                </th>
                <th scope="col" style={th}>
                  Last tested
                </th>
                {may && (
                  <th scope="col" style={th}>
                    <span className="rk-sr">Edit</span>
                  </th>
                )}
              </tr>
            </thead>
            <tbody>
              {clusters.map((c) => {
                const env = envOf(c.env)
                const s = stateOf(c)
                const seen = seenText(c, now)
                const expiry = c.cred.expires ? expiryText(c.cred, now) : ''
                return (
                  <tr key={c.id} data-testid="admin-cluster" data-cluster={c.id}>
                    <td style={td}>
                      <a
                        className="rk-mono"
                        href={clusterPageHref(c.id)}
                        style={{ display: 'inline-flex', alignItems: 'center', minHeight: 24, color: 'var(--accent)', fontWeight: 600 }}
                        title={`The connection to ${c.name}`}
                        data-testid="admin-cluster-page"
                      >
                        {c.name}
                      </a>
                      {c.local && <span style={{ color: 'var(--fg3)' }}> (this console’s own)</span>}
                      {c.held && (
                        <div style={{ fontSize: 12, color: 'var(--warn)' }} data-testid="admin-cluster-held">
                          {c.held}
                        </div>
                      )}
                    </td>
                    <td style={td}>
                      <span className="rk-tag" data-tone={env.tone}>
                        {env.label}
                      </span>
                    </td>
                    <td className="rk-mono" style={{ ...td, overflowWrap: 'anywhere', fontSize: 12 }}>
                      {c.server}
                    </td>
                    <td style={td}>
                      <span className="rk-pill" data-tone={s.tone} title={c.message || undefined} data-testid="admin-cluster-state">
                        <span className="rk-dot" />
                        {s.text}
                      </span>
                    </td>
                    <td style={td} title={seen.tip}>
                      {seen.text}
                    </td>
                    <td style={td}>
                      {AUTH_LABELS[c.auth]}
                      {expiry && <div style={{ fontSize: 12, color: c.expired ? 'var(--err)' : c.expiring ? 'var(--warn)' : 'var(--fg3)' }}>{expiry}</div>}
                    </td>
                    <td style={td}>{c.mode === 'write' ? 'Read and change' : 'Read only'}</td>
                    <td style={td} title={c.lastTested ? fmtTs(c.lastTested) : undefined}>
                      {c.lastTested ? ageText(new Date(c.lastTested).getTime(), now) : 'Not yet'}
                    </td>
                    {may && (
                      <td style={{ ...td, whiteSpace: 'nowrap', textAlign: 'right' }}>
                        <a className="rk-btn" href={clusterHref(c.id, FIRST_TAB)} style={{ height: 28, marginRight: 6 }} title={`Open ${c.name}`}>
                          Open
                        </a>
                        <button className="rk-btn" onClick={() => onEdit!(c.id)} style={{ height: 28 }} title={`Edit the connection to ${c.name}`} data-testid="home-edit">
                          Edit
                        </button>
                      </td>
                    )}
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
