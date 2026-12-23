// The home page's data (asked at the Phase 4 review): every cluster at a
// glance, from GET /api/v1/home, filtered by what the person may see; and
// since MX-59 what needs attention across them, with ?attention=1.

import { useEffect, useState } from 'react'
import { jsonHeaders, unauthorized } from './auth'
import type { ClusterSummary, Env } from './clusters'

export interface HomeUse {
  /** CPU in millicores, memory in bytes. */
  capacity?: number
  allocatable: number
  requested: number
  /** What metrics-server reports, over usedNodes nodes. */
  used: number
  usedNodes: number
}

export interface HomeCluster {
  id: string
  name: string
  /** Whether Sherlock can answer about it now, for the person asking. */
  sherlock?: boolean
  env: Env
  description?: string
  local?: boolean
  state: ClusterSummary['state']
  message?: string
  version?: string
  expiring?: boolean
  expired?: boolean
  synced: boolean
  metrics?: 'available' | 'unavailable' | 'unknown' | string
  refreshedAt?: string
  nodes: { total: number; ready: number; controlPlane: number; cordoned: number; errors: number; warnings: number }
  cpu: HomeUse
  memory: HomeUse
  /**
   * ready, unready, pending, failing and completed add up to total; running
   * is every pod on a node that has not finished; unknown pods, on a node
   * that stopped reporting, are among the unready.
   */
  pods: { total: number; running: number; capacity: number; notReady: number; failing: number; ready: number; unready: number; pending: number; completed: number; unknown: number }
  namespaces: number
  services: number
  /** The Storage tab's claims, how many are bound, and its rows under Needs attention, errors the red ones. */
  storage: { claims: number; bound: number; attention: number; errors: number }
  /** nodesDown are nodes not ready; nodeErrors the ready ones with an error, so that no node counts twice. */
  alerts: { failed: number; unknown: number; pending: number; nodesDown: number; nodeErrors: number; nodeWarnings: number; volumes: number; acknowledged: number; recovered: number }
}

// --- The dashboard (MX-59): what needs attention across the clusters, for
// the person looking, counted on the server (?attention=1). ---

/** A section's state: read, not part of the console or not set up (off), or not read (failed). */
export type HomeSectionState = 'ready' | 'off' | 'failed'

/** An object an item is about. */
export interface HomeObject {
  kind: string
  namespace?: string
  name: string
}

/** One line of a section. */
export interface HomeItem {
  cluster: string
  clusterName?: string
  /** An anomaly's or a warning's alert_history_id, a proposed change's id, an alert's key. */
  id?: string
  /** What people call it: A-12, C-7, PC-3. */
  ref?: string
  /** A case's number. */
  number?: number
  /** An anomaly's type (anomaly, trend, early-warning), or an alert's source (kubernetes, prometheus). */
  type?: string
  tone?: 'err' | 'warn'
  /** A risk (high, medium, low), or a case's priority (P1). */
  level?: string
  text: string
  detail?: string
  object?: HomeObject
  /** How many objects it is about, where more than one. */
  objects?: number
  at?: string
  /** Where a change's record opens. */
  link?: string
  /** A case assigned to the person. */
  mine?: boolean
  /** An anomaly that ended and still needs attention, rated high, until a person dismisses it (MX-70); an anomaly's or a warning's item without it holds now. */
  past?: boolean
}

export interface HomeSection {
  state: HomeSectionState
  message?: string
  count: number
  /** The count by tone (err, warn), risk (high, medium, low, none) or whose (mine). */
  by?: Record<string, number>
  /** The first few; count says how many there are. */
  items: HomeItem[]
  /** What could not be read: what it would add is not known, and is not none. */
  cut?: string[]
}

/** Today's spend: the agents' for a SuperAdmin, the jobs' for who sees AIOps › Jobs. */
export interface HomeSpend {
  state: HomeSectionState
  message?: string
  /** The day counted, in UTC. */
  day: string
  aiUSD?: number
  aiAsked?: number
  jobsUSD?: number
  jobs?: number
}

/** The dashboard's sections; one left out is one the person may not see. */
export interface HomeAttention {
  alerts: HomeSection
  anomalies: HomeSection
  warnings: HomeSection
  cases?: HomeSection
  proposals?: HomeSection
  changes: HomeSection
  spend?: HomeSpend
}

export interface HomeAnswer {
  clusters: HomeCluster[]
  attention?: HomeAttention
}

export async function fetchHome(attention = false): Promise<HomeAnswer> {
  const res = await fetch('/api/v1/home' + (attention ? '?attention=1' : ''), { headers: jsonHeaders(true) })
  if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
  if (!res.ok) throw new Error(`The console answered ${res.status}.`)
  const body = (await res.json()) as Partial<HomeAnswer>
  return { clusters: body.clusters ?? [], attention: body.attention }
}

export interface HomeState {
  clusters: HomeCluster[]
  attention?: HomeAttention
  loaded: boolean
  error: string
}

/**
 * Every cluster at a glance, asked again while the page is open: every few
 * seconds for the clusters alone, every 15 s with the dashboard's sections,
 * which read more (as often as Observability › Alerts reads its alerts).
 */
export function useHome(attention = false, every = attention ? 15_000 : 5_000): HomeState {
  const [state, setState] = useState<HomeState>({ clusters: [], loaded: false, error: '' })
  useEffect(() => {
    let stop = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = async () => {
      try {
        const answer = await fetchHome(attention)
        if (!stop) setState({ clusters: answer.clusters, attention: answer.attention, loaded: true, error: '' })
      } catch (e) {
        if (!stop) setState((s) => ({ ...s, loaded: true, error: e instanceof Error ? e.message : String(e) }))
      }
      if (!stop) timer = setTimeout(() => void load(), every)
    }
    void load()
    return () => {
      stop = true
      clearTimeout(timer)
    }
  }, [attention, every])
  return state
}
