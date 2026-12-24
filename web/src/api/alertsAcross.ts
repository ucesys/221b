// Observability › Alerts across clusters (MX-34, MX-35): the alerts of
// every cluster the person may see, as they may see them there, read in
// one request from GET /api/v1/observability/alerts (a cluster= for each
// cluster shown). One reader for the page and the bar, polling while
// anything shows them. As of a past moment, the history of alerts
// answers what was active then (useAlertsAsOf), read once for each moment.

import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { call } from './call'
import { useAcksVersion, withAsked } from './acks'
import type { AlertRow } from './types'

/** One cluster's alerts as last read. */
export interface ClusterAlerts {
  /** The connection's id. */
  cluster: string
  rows: AlertRow[]
  /** True once a read answered with the alerts. */
  loaded: boolean
  /** Why the last read failed, or why what it read is not all there is; the rows of the read before stay when it failed. */
  error: string
  /** Kubernetes could not be asked what the person may see there: the rows shown are those known to be theirs, and nothing says how many others there are, or that there are none (check-28). */
  unasked?: boolean
  /** When each alert began, by its key, where the history of alerts has it open. */
  began?: Record<string, string>
  /** The cluster's own alerts, its Prometheus' firing rules (MX-27), and how they were read. */
  own?: AnsweredAlert[]
  ownState?: OwnAlertsState
}

/** How a cluster's own alerts were read (MX-27): read, off, refused, failed, or too-early for a moment before the store's reach. */
export interface OwnAlertsState {
  state: 'read' | 'off' | 'refused' | 'failed' | 'too-early'
  message?: string
  /** How far back the store's ALERTS reach. */
  since?: string
}

/** What the store says of one of the cluster's own alerts. */
export interface OwnAlert {
  rule: string
  storeSeverity?: string
  labels: Record<string, string>
  summary?: string
  description?: string
  runbookUrl?: string
  value?: string
}

/** A cluster of the answer. */
export interface AlertsCluster {
  id: string
  name?: string
  error?: string
  own?: OwnAlertsState
}

/** An alert of the answer: the history's, with asOf; the Alerts tab's row, without. */
export interface AnsweredAlert {
  id?: string
  cluster: string
  key: string
  /** prometheus is the cluster's own (MX-27). */
  kind: 'pod' | 'node' | 'pvc' | 'prometheus'
  objectKind: string
  namespace?: string
  name: string
  uid?: string
  severity: AlertRow['severity']
  reason?: string
  message?: string
  began?: string
  ended?: string
  row?: AlertRow
  own?: OwnAlert
}

/** The answer of the alerts' API. */
export interface AlertsAnswer {
  asOf?: string
  at: string
  keptDays?: number
  clusters: AlertsCluster[]
  alerts: AnsweredAlert[]
  activeNow?: number
}

/** How often the alerts are read again while shown. */
export const EVERY_MS = 15_000

/** The words of the server when Kubernetes could not be asked what the person may see (accessState). */
const UNASKED = 'Kubernetes could not be asked what you may see'

/** Whether a cluster's error says that Kubernetes could not be asked what the person may see. */
export const isUnasked = (error: string | undefined): boolean => !!error?.startsWith(UNASKED)

/** The address of the alerts of these clusters, now or as of a moment. */
export function alertsPath(clusters: string[], asOf?: string): string {
  const q = new URLSearchParams()
  for (const c of clusters) q.append('cluster', c)
  if (asOf) q.set('asOf', asOf)
  return '/api/v1/observability/alerts?' + q.toString()
}

/** Reads the alerts of these clusters, as the person may see them, now or as of a moment. */
export function readAlerts(clusters: string[], asOf?: string): Promise<AlertsAnswer> {
  return call<AlertsAnswer>(alertsPath(clusters, asOf), {}, true)
}

const read = new Map<string, ClusterAlerts>()
const wanted = new Map<symbol, string[]>()
const listeners = new Set<() => void>()
let version = 0
let timer: ReturnType<typeof setInterval> | null = null

function changed() {
  version++
  for (const fn of listeners) fn()
}

/** What the answer says of each cluster asked for. */
export function byCluster(asked: string[], a: AlertsAnswer): ClusterAlerts[] {
  const rows = new Map<string, AlertRow[]>()
  const began = new Map<string, Record<string, string>>()
  const own = new Map<string, AnsweredAlert[]>()
  for (const e of a.alerts) {
    if (e.kind === 'prometheus') own.set(e.cluster, [...(own.get(e.cluster) ?? []), e])
    if (!e.row) continue
    rows.set(e.cluster, [...(rows.get(e.cluster) ?? []), e.row])
    if (e.began) began.set(e.cluster, { ...began.get(e.cluster), [e.key]: e.began })
  }
  return asked.map((id) => {
    const c = a.clusters.find((x) => x.id === id)
    if (!c) return { cluster: id, rows: [], loaded: false, error: 'This cluster is not connected now.' }
    const error = c.error ?? ''
    const unasked = isUnasked(error)
    // A connection that is not running answers no rows: the read before stays.
    const failed = !!error && !unasked
    const had = read.get(id)
    return {
      cluster: id,
      rows: failed ? (had?.rows ?? []) : (rows.get(id) ?? []),
      loaded: failed ? (had?.loaded ?? false) : !unasked,
      error,
      unasked,
      began: failed ? had?.began : began.get(id),
      // Nor does one whose Prometheus did not answer this time.
      own: failed || c.own?.state === 'failed' ? had?.own : (own.get(id) ?? []),
      ownState: failed ? had?.ownState : c.own,
    }
  })
}

function every(): string[] {
  return [...new Set([...wanted.values()].flat())]
}

let reading = 0
/** The request each cluster's alerts shown are from: an older one's late answer does not replace them. */
const shownBy = new Map<string, number>()
/** The requests not answered yet, with when each was sent. */
const waiting = new Map<number, number>()
/** How long a request may go unanswered before the next is sent beside it. */
const PATIENCE_MS = 60_000

function readAll() {
  const asked = every()
  if (asked.length === 0) return
  const mine = ++reading
  waiting.set(mine, Date.now())
  // The clusters no later request has answered for.
  const mineToShow = () => {
    if (!waiting.delete(mine)) return []
    const ids = asked.filter((id) => mine > (shownBy.get(id) ?? 0))
    for (const id of ids) shownBy.set(id, mine)
    return ids
  }
  readAlerts(asked).then(
    (a) => {
      const ids = mineToShow()
      if (ids.length === 0) return
      for (const c of byCluster(ids, a)) read.set(c.cluster, c)
      changed()
    },
    (e: unknown) => {
      const ids = mineToShow()
      if (ids.length === 0) return
      const error = e instanceof Error ? e.message : String(e)
      // All that was read before stays, the cluster's own alerts too.
      for (const id of ids) read.set(id, { rows: [], loaded: false, ...read.get(id), cluster: id, error, unasked: undefined })
      changed()
    },
  )
}

/** Reads the alerts again, unless the answer to a request sent lately is still awaited: a cluster slower than EVERY_MS is asked as fast as it answers. */
function readAgain() {
  const last = Math.max(0, ...waiting.values())
  if (Date.now() - last < PATIENCE_MS) return
  readAll()
}

/** For tests: forgets what was read and stops reading. */
export function resetAlertsAcrossForTests(): void {
  read.clear()
  wanted.clear()
  listeners.clear()
  if (timer) clearInterval(timer)
  timer = null
  version = 0
  shownBy.clear()
  waiting.clear()
}

/**
 * Registers what a part of the page shows; the first starts the reading,
 * the last to go stops it. A cluster not read before is read at once,
 * with the others. Returns the function that unregisters it.
 */
function want(clusters: string[]): () => void {
  const id = Symbol('alerts')
  const before = new Set(every())
  wanted.set(id, clusters)
  if (clusters.some((c) => !before.has(c))) readAll()
  if (!timer) timer = setInterval(readAgain, EVERY_MS)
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

/** The alerts that were active at a past moment, as the history of alerts answers. */
export interface AlertsAsOf {
  /** The answer, once read. */
  answer?: AlertsAnswer
  /** Why it could not be read. */
  error: string
}

/** The alerts of the given clusters that were active at a moment (RFC 3339); nothing is read without one. */
export function useAlertsAsOf(clusters: string[], asOf: string): AlertsAsOf {
  const key = clusters.join('\n')
  const [state, setState] = useState<{ key: string; got: AlertsAsOf }>({ key: '', got: { error: '' } })
  const want = key && asOf ? key + '\n@' + asOf : ''
  useEffect(() => {
    if (!want) return
    let live = true
    readAlerts(key.split('\n'), asOf).then(
      (answer) => live && setState({ key: want, got: { answer, error: '' } }),
      (e: unknown) => live && setState({ key: want, got: { error: e instanceof Error ? e.message : String(e) } }),
    )
    return () => {
      live = false
    }
  }, [want, key, asOf])
  return state.key === want ? state.got : { error: '' }
}
