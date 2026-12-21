import { unauthorized } from './auth'
import { call, post } from './call'
import type { Fleet, NodeRow, Snapshot } from './types'
import { savingFleets } from '../lib/heldFleets'
import { apiPath } from '../lib/router'
import { serverTimes } from '../lib/format'

/** What a kubelet is configured to keep from pods, as it says now. */
export interface KubeletConfig {
  systemReserved?: Record<string, string>
  kubeReserved?: Record<string, string>
  reservedSystemCPUs?: string
  evictionHard?: Record<string, string>
  enforceNodeAllocatable?: string[]
  maxPods?: number
}

/** A node's kubelet, or why it could not be read. */
export interface KubeletView {
  config?: KubeletConfig
  note?: string
}

export async function fetchKubelet(cluster: string, node: string): Promise<KubeletView> {
  const res = await fetch(apiPath(`nodes/${encodeURIComponent(node)}/kubelet`, cluster))
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return (await res.json()) as KubeletView
}

/**
 * Replaces a cluster's fleets on the server (P4-01), which keeps them with
 * the console's settings; every open console sees the change, and this one
 * at once (lib/heldFleets). Rejects with the server's message.
 */
export async function saveFleets(cluster: string, fleets: Fleet[]): Promise<Fleet[]> {
  const answered = savingFleets(cluster)
  let res: Response
  try {
    res = await fetch(apiPath('fleets', cluster), {
      method: 'PUT',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: JSON.stringify({ fleets }),
    })
  } catch {
    throw new Error('The server could not be reached.')
  }
  if (!res.ok) {
    if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
    let msg = `The server answered ${res.status}.`
    try {
      const body = (await res.json()) as { error?: string }
      if (body.error) msg = serverTimes(body.error)
    } catch {
      // Not JSON: keep the status.
    }
    throw new Error(msg)
  }
  const saved = ((await res.json()) as { fleets: Fleet[] }).fleets
  answered(saved)
  return saved
}

/** A cluster's nodes and fleets, as they are now: what a fleet copied to it is made beside (owner-57). */
export async function fetchClusterFleets(cluster: string, background = false): Promise<{ nodes: NodeRow[]; fleets: Fleet[] }> {
  const snap = await call<Snapshot>(apiPath('snapshot', cluster) + '?views=nodes', {}, background)
  if (!snap.cluster?.synced || !snap.views.nodes) throw new Error('The cluster’s nodes are not read yet. Try again in a moment.')
  return { nodes: snap.views.nodes.rows as NodeRow[], fleets: snap.settings?.fleets?.[cluster] ?? [] }
}

/**
 * Adds a copy of another cluster's fleet to a cluster (owner-57). The
 * server adds it to the fleets there are when it is saved, so one saved
 * meanwhile stays, and refuses a name one of them has. It gives it its id,
 * and records what it is a copy of.
 */
export async function copyFleet(cluster: string, fleet: Fleet, from: { cluster: string; fleet: string }): Promise<Fleet> {
  const answered = savingFleets(cluster)
  const { fleets, added } = await call<{ fleets: Fleet[]; added: Fleet }>(apiPath('fleets/copy', cluster), post({ fleet, from }))
  answered(
    fleets,
    fleets.filter((f) => f.id !== added.id),
  )
  return added
}
