import { useEffect, useRef, useState } from 'react'
import { envOf, fetchClusters, type ClusterSummary } from '../api/clusters'
import { copyFleet, fetchClusterFleets } from '../api/fleets'
import type { Fleet, NodeRow } from '../api/types'
import { isList } from '../lib/fleets'
import { FleetDrawer } from './FleetDrawer'
import { FleetEditor, type EditorSeed } from './FleetEditor'

/** How often the nodes and fleets of the cluster it goes to are read again while the copy is made. */
const REFRESH_MS = 10_000

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** Why a fleet cannot be copied to a cluster now, or "". A read-only connection takes one: no node changes. */
const offText = (c: ClusterSummary) => (c.state === 'connected' ? '' : 'not connected')

/**
 * Copies a fleet to another cluster (owner-57). It asks for the cluster,
 * then opens the fleet editor for that cluster, filled in, with its nodes
 * and fleets: the copy is a new fleet there, and no link to this one is
 * kept but the audit record's. A list's hosts are its own cluster's, and
 * are picked again there.
 */
export function FleetCopy({ fleet, from, onClose, onToast }: { fleet: Fleet; from: string; onClose: () => void; onToast: (msg: string) => void }) {
  const [clusters, setClusters] = useState<ClusterSummary[] | null>(null)
  const [to, setTo] = useState('')
  const [there, setThere] = useState<{ nodes: NodeRow[]; fleets: Fleet[]; seed: EditorSeed } | null>(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const select = useRef<HTMLSelectElement>(null)
  const nameOf = (id: string) => clusters?.find((c) => c.id === id)?.name ?? id
  const others = (clusters ?? []).filter((c) => c.id !== from)

  useEffect(() => {
    let gone = false
    fetchClusters().then(
      (list) => !gone && setClusters(list),
      (e: unknown) => !gone && setErr(errText(e)),
    )
    return () => {
      gone = true
    }
  }, [])
  useEffect(() => {
    if (clusters) select.current?.focus()
  }, [clusters])

  // What is shown of the cluster it goes to follows it.
  const open = there !== null
  useEffect(() => {
    if (!open) return
    let gone = false
    const t = setInterval(() => {
      fetchClusterFleets(to, true).then(
        (now) => !gone && setThere((was) => was && { ...was, ...now }),
        () => undefined,
      )
    }, REFRESH_MS)
    return () => {
      gone = true
      clearInterval(t)
    }
  }, [open, to])

  const next = async () => {
    setBusy(true)
    setErr('')
    try {
      const now = await fetchClusterFleets(to)
      const list = isList(fleet)
      setThere({
        ...now,
        seed: {
          fleet: null,
          name: fleet.name,
          desc: fleet.desc,
          color: fleet.color,
          ...(list ? { kind: 'nodes' as const } : { labels: fleet.labels, taints: fleet.taints, deploy: fleet.deploy }),
          copy: { fleet: fleet.name, from: nameOf(from), to: nameOf(to) },
        },
      })
    } catch (e) {
      setErr(errText(e))
    } finally {
      setBusy(false)
    }
  }

  if (there)
    return (
      <FleetEditor
        seed={there.seed}
        fleets={there.fleets}
        nodes={there.nodes}
        now={0}
        onClose={onClose}
        onSave={async (f) => {
          const added = await copyFleet(to, f, { cluster: from, fleet: fleet.name })
          onToast(`Copied the fleet “${fleet.name}” to ${nameOf(to)}, as “${added.name}”.`)
          onClose()
        }}
        onDelete={async () => undefined}
      />
    )
  return (
    <FleetDrawer
      kindLine={`Copy to another cluster${clusters ? `, from ${nameOf(from)}` : ''}`}
      title={fleet.name}
      label={`Copy “${fleet.name}” to another cluster`}
      testId="fleet-copy-drawer"
      closeLabel="Close the copy"
      onClose={onClose}
      footer={
        <>
          <button className="rk-btn" data-on="true" onClick={() => void next()} disabled={busy || !to} style={{ height: 34, padding: '0 16px' }} data-testid="fleet-copy-next">
            Continue
          </button>
          <button className="rk-btn" onClick={onClose} style={{ height: 34 }}>
            Cancel
          </button>
          {err && (
            <span className="rk-t" data-tone="err" role="alert" style={{ fontSize: 12 }} data-testid="fleet-copy-error">
              {err}
            </span>
          )}
        </>
      }
    >
      <section className="rk-card" style={{ padding: '14px 16px', display: 'flex', flexDirection: 'column', gap: 12 }}>
        <p className="rk-fhint" style={{ margin: 0 }}>
          Makes a new fleet like this one on another cluster. The two stay apart: a later change of one never touches the other. You see which of its nodes match before you save.
        </p>
        {clusters && others.length === 0 ? (
          <p style={{ margin: 0, fontSize: 12.5 }} role="status" data-testid="fleet-copy-none">
            This console is connected to no other cluster.
          </p>
        ) : (
          <label style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12, color: 'var(--fg3)' }}>
            Copy to
            <span className="rk-field">
              <select
                ref={select}
                value={to}
                disabled={!clusters || busy}
                onChange={(e) => {
                  setTo(e.target.value)
                  setErr('')
                }}
                data-testid="fleet-copy-to"
              >
                <option value="">Pick a cluster</option>
                {others.map((c) => (
                  <option key={c.id} value={c.id} disabled={!!offText(c)}>
                    {c.name} ({[envOf(c.env).label, offText(c)].filter(Boolean).join(', ')})
                  </option>
                ))}
              </select>
            </span>
          </label>
        )}
      </section>
    </FleetDrawer>
  )
}
