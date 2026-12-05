// Observability › Alerts across clusters (MX-34): each cluster's alerts,
// as the person may see them there, read from that cluster's own snapshot
// for now. One reader for the page and the bar, polling while anything
// shows them.
//
// The place for what comes next (Phase 14 wave 2): an endpoint that answers
// for every cluster at once, and *As of* a past moment from the history of
// alerts (MX-35). readCluster is then replaced by one request that takes
// the moment; nothing else here, nor the page, needs to change shape.

import { useCallback, useMemo, useSyncExternalStore } from 'react'
import { call } from './call'
import { useAcksVersion, withAsked } from './acks'
import type { AlertRow, Snapshot } from './types'
import { apiPath } from '../lib/router'

/** One cluster's alerts as last read. */
export interface ClusterAlerts {
  /** The connection's id. */
  cluster: string
  rows: AlertRow[]
  /** True once a read answered with the alerts. */
  loaded: boolean
  /** Why the last read failed, if it did; the rows of the read before stay. */
  error: string
}

/** How often the alerts are read again while shown. */
export const EVERY_MS = 15_000

const read = new Map<string, ClusterAlerts>()
const wanted = new Map<symbol, string[]>()
const listeners = new Set<() => void>()
let version = 0
let timer: ReturnType<typeof setInterval> | null = null

function changed() {
  version++
  for (const fn of listeners) fn()
}

/** Reads one cluster's alerts, as the person may see them there. */
export async function readCluster(cluster: string): Promise<AlertRow[]> {
  const snap = await call<Snapshot>(apiPath('snapshot', cluster) + '?views=alerts', {}, true)
  const view = snap.views?.alerts
  if (!view) throw new Error('The cluster’s alerts are not read yet.')
  return view.rows as AlertRow[]
}

function readOne(cluster: string) {
  readCluster(cluster).then(
    (rows) => {
      read.set(cluster, { cluster, rows, loaded: true, error: '' })
      changed()
    },
    (e: unknown) => {
      const had = read.get(cluster)
      read.set(cluster, { cluster, rows: had?.rows ?? [], loaded: had?.loaded ?? false, error: e instanceof Error ? e.message : String(e) })
      changed()
    },
  )
}

function every(): string[] {
  return [...new Set([...wanted.values()].flat())]
}

function readAll() {
  for (const c of every()) readOne(c)
}

/** For tests: forgets what was read and stops reading. */
export function resetAlertsAcrossForTests(): void {
  read.clear()
  wanted.clear()
  listeners.clear()
  if (timer) clearInterval(timer)
  timer = null
  version = 0
}

/**
 * Registers what a part of the page shows; the first starts the reading,
 * the last to go stops it. Returns the function that unregisters it.
 */
function want(clusters: string[]): () => void {
  const id = Symbol('alerts')
  const before = new Set(every())
  wanted.set(id, clusters)
  for (const c of clusters) if (!before.has(c)) readOne(c)
  if (!timer) timer = setInterval(readAll, EVERY_MS)
  return () => {
    wanted.delete(id)
    if (wanted.size === 0 && timer) {
      clearInterval(timer)
      timer = null
    }
  }
}

/**
 * The alerts of the given clusters, in their order, with what this browser
 * just acknowledged shown at once (as useAlerts does for one cluster). An
 * empty list reads nothing.
 */
export function useAlertsAcross(clusters: string[]): ClusterAlerts[] {
  const key = clusters.join('\n')
  // One subscription for as long as the clusters stay the same.
  const subscribe = useCallback(
    (fn: () => void) => {
      listeners.add(fn)
      const stop = key ? want(key.split('\n')) : () => undefined
      return () => {
        listeners.delete(fn)
        stop()
      }
    },
    [key],
  )
  const v = useSyncExternalStore(subscribe, () => version)
  const acks = useAcksVersion()
  return useMemo(
    () =>
      (key ? key.split('\n') : []).map((c) => {
        const r = read.get(c) ?? { cluster: c, rows: [], loaded: false, error: '' }
        return { ...r, rows: withAsked(r.rows, c) }
      }),
    [key, v, acks], // eslint-disable-line react-hooks/exhaustive-deps
  )
}
