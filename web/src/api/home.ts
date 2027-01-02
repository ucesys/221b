// The home page's data (asked at the Phase 4 review): every cluster at a
// glance, from GET /api/v1/home, filtered by what the person may see; and
// with ?attention=1 what needs attention across them, a row for each
// problem (docs/home.md).

import { useCallback, useEffect, useRef, useState } from 'react'
import { jsonHeaders, unauthorized } from './auth'
import type { CaseAlertInput } from './casework'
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
  /** When the state became so. */
  since?: string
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

// --- What needs attention (docs/home.md, ADR-184): one row for each
// problem, made on the server as the person may see it (?attention=1). ---

/** An object a row is about. */
export interface HomeObject {
  kind: string
  namespace?: string
  name: string
}

export type HomeSeverity = 'high' | 'medium' | 'low'

/** What a row starts from, or a step is about. */
export type HomeKind = 'case' | 'proposal' | 'request' | 'alert' | 'anomaly' | 'warning' | 'connection'

/** What the person may do now: the row's one button. */
export interface HomeStep {
  do: 'review' | 'check' | 'reply' | 'take' | 'decide' | 'fix' | 'open'
  /** For a review: run, script, command or change. */
  what?: string
  kind: HomeKind
  /** The thing's id: case/C-41, proposal/PC-12, approval/…, alert/<cluster>/<key>, anomaly/…, cluster/…. */
  id: string
  ref?: string
  why?: string
  since?: string
  /** The next target of the case's clock, and which: reply or fix. */
  due?: string
  dueWhat?: string
  /** When the safety net opens a case for the alert by itself. */
  opensAt?: string
  /** What *Take it* takes: cases that are open, or alerts to open one from each. */
  cases?: string[]
  alerts?: CaseAlertInput[]
}

export interface HomeMoment {
  at: string
  kind: 'report' | 'case' | 'alert' | 'anomaly' | 'warning' | 'change' | 'proposal' | 'request' | string
  severity?: HomeSeverity
  text: string
  /** The whole of what was done, where the text is a short form of it. */
  full?: string
  link?: string
}

/** One row: one problem. */
export interface HomeProblem {
  /** Its first thing's id: a row keeps its place when a case is opened for it. */
  key: string
  /** The id of the thing it starts from, lead's and ref's: another than key's when that one is not the oldest. */
  leadKey?: string
  severity: HomeSeverity
  title: string
  lead: HomeKind
  ref?: string
  cluster?: string
  clusterName?: string
  env?: Env
  objects: HomeObject[]
  cases?: { id: string; number: number; priority: number; mine?: boolean; assignee?: string; reporter?: string }[]
  counts: { alerts?: number; anomalies?: number; warnings?: number; changes?: number }
  began: string
  new?: boolean
  step: HomeStep
  moments: HomeMoment[]
  next?: { by: string; text: string; basis?: string }
  /** By what its things belong together. */
  tied?: ('node' | 'case' | 'workload' | 'event')[]
  /** The changes its case holds: PC-12. */
  holds?: string[]
  /** Who asked, for a request that starts the row. */
  by?: string
  /** How many pods ran on the nodes that are down. */
  pods?: number
}

/** What could not be read, of a cluster or of the console. */
export interface HomeUnread {
  what: 'cluster' | 'alerts' | 'prometheus' | 'anomalies' | 'changes' | 'history' | 'cases' | 'approvals' | string
  cluster?: string
  why: string
}

export interface HomeAttention {
  view: 'clusters' | 'namespaces' | 'apps'
  problems: HomeProblem[]
  /** What is on and in no row, counted. */
  less: { what: string; count: number }[]
  urgent: number
  production: number
  new: number
  /** How many rows there are, and how many of them the answer leaves out. */
  total: number
  more: number
  /** Open cases about other people's namespaces, which the Inbox lists. */
  elsewhere?: number
  unread: HomeUnread[]
  /** Why nothing watches for anomalies. */
  noWatch?: string
  /** The person only reads: every step is Open. */
  reads?: boolean
  /** How many alerts and anomalies came and went since the person was last here. */
  cleared?: number
  /** What is to come, the soonest first. */
  coming?: HomeDue[]
  /** What the agents did since the person was last here: for who sees every namespace. */
  agents?: HomeDid[]
  /** What was spent today, in dollars; none while costs are hidden. */
  spentUSD?: number
  /** The person's apps, counted, for who sees some namespaces only. */
  apps?: { total: number; attention: number; well?: string[]; namespaces: string[] }
  /** What became of their cases, and the versions of their apps that came. */
  became?: HomeNews[]
  /** What there is to do when no row is left. */
  quiet?: HomeQuiet
}

/** A line of Since you were last here. */
export interface HomeNews {
  at: string
  text: string
  case?: string
  release?: { cluster: string; namespace: string; name: string }
}

/** An app on one cluster: its version there and what is the matter with it. */
export interface HomeCell {
  cluster: string
  clusterName: string
  env: Env
  namespace: string
  version?: string
  tone: 'ok' | 'warn' | 'err'
  why?: string
  /** 221B deployed it, so its objects can be compared with its chart. */
  drift?: boolean
}

/** A line of Your apps. */
export interface HomeApp {
  key: string
  /** HelmRelease, or the workload's kind. */
  kind: string
  name: string
  chart?: string
  cells: HomeCell[]
  bars: string
  changes: HomeMark[]
}

/** A line of Coming up. */
export interface HomeDue {
  at: string
  /** By that time, and maybe sooner. */
  by?: boolean
  text: string
  note?: string
  cluster?: string
  clusterName?: string
  kind: HomeKind | 'job' | 'cluster' | 'object'
  id?: string
  ref?: string
  object?: HomeObject
}

/** A line of What the agents did; kind and id are the run that failed. */
export interface HomeDid {
  agent: string
  text: string
  failed?: boolean
  kind?: 'run' | 'anomalies' | string
  id?: string
}

/** What a quiet day has: the oldest cases of P3 and P4, and releases with a newer image published. */
export interface HomeQuiet {
  cases: { id: string; number: number; title: string; priority: number; cluster?: string; object?: HomeObject; created: string }[]
  images: { cluster: string; namespace: string; release: string; image: string; runs: string; newer: string }[]
}

export interface HomeAnswer {
  clusters: HomeCluster[]
  attention?: HomeAttention
}

export async function fetchHome(attention = false, since = ''): Promise<HomeAnswer> {
  const q = attention ? '?attention=1' + (since ? '&since=' + encodeURIComponent(since) : '') : ''
  const res = await fetch('/api/v1/home' + q, { headers: jsonHeaders(true) })
  if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
  if (!res.ok) throw new Error(`The console answered ${res.status}.`)
  const body = (await res.json()) as Partial<HomeAnswer>
  return { clusters: body.clusters ?? [], attention: body.attention }
}

/** A change of the day, under a line's bars. */
export interface HomeMark {
  at: string
  /** A few words, and the whole of it where they are its short form. */
  text: string
  full?: string
}

/** A cluster's or a namespace's last day: a letter for each half hour, e errors, w warnings, o healthy, - not watched. */
export interface HomeLine {
  /** The cluster's id or the namespace; '' is what is in no namespace. */
  key: string
  bars: string
  changes: HomeMark[]
  /** What a namespace has now, the acknowledged left out; for '' the nodes, running the ones that are ready. */
  now?: { errors: number; warnings: number; total: number; running: number }
}

/** GET /api/v1/home/day: the table of the last 24 hours. */
export interface HomeDay {
  from: string
  to: string
  by: string
  cluster?: string
  lines: HomeLine[]
  /** What has no line: nothing was wrong there, and nothing changed. */
  rest?: { nodes: number; namespaces: number }
  /** Part of the day was not watched. */
  gaps?: boolean
  cut: string[]
  /** The apps, for who sees some namespaces only. */
  apps?: HomeApp[]
}

export async function fetchHomeDay(by: string, cluster = ''): Promise<HomeDay> {
  const res = await fetch('/api/v1/home/day?by=' + by + (cluster ? '&cluster=' + encodeURIComponent(cluster) : ''), { headers: jsonHeaders(true) })
  if (unauthorized(res)) throw new Error('Your session has ended; sign in again.')
  if (!res.ok) throw new Error(`The console answered ${res.status}.`)
  const body = (await res.json()) as HomeDay
  return { ...body, lines: body.lines ?? [], cut: body.cut ?? [] }
}

interface Polled<T> {
  value?: T
  loaded: boolean
  error: string
  /** Asks again now; done once an answer to it, or to a later question, came. */
  reload: () => Promise<void>
}

/**
 * An answer asked again while the page is open. A hidden tab asks nothing,
 * and asks at once when it is seen again. A question that failed keeps the
 * last answer beside its error.
 */
function usePolled<T>(ask: (() => Promise<T>) | null, every: number): Polled<T> {
  const [state, setState] = useState<Omit<Polled<T>, 'reload'>>({ loaded: false, error: '' })
  const [turn, setTurn] = useState(0)
  const turns = useRef(0)
  const waiting = useRef<{ turn: number; done: () => void }[]>([])
  const reload = useCallback(
    () =>
      new Promise<void>((done) => {
        const t = ++turns.current
        waiting.current.push({ turn: t, done })
        setTurn(t)
      }),
    [],
  )
  useEffect(() => {
    if (!ask) return
    let stop = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let asking = false
    const load = async () => {
      clearTimeout(timer)
      if (asking || document.visibilityState === 'hidden') return
      asking = true
      try {
        const value = await ask()
        if (!stop) {
          setState({ value, loaded: true, error: '' })
          // An answer asked before a reload does not count as its own.
          const due = waiting.current.filter((w) => w.turn <= turn)
          waiting.current = waiting.current.filter((w) => w.turn > turn)
          for (const w of due) w.done()
        }
      } catch (e) {
        if (!stop) setState((s) => ({ ...s, loaded: true, error: e instanceof Error ? e.message : String(e) }))
      }
      asking = false
      if (!stop) timer = setTimeout(() => void load(), every)
    }
    const seen = () => void load()
    void load()
    document.addEventListener('visibilitychange', seen)
    return () => {
      stop = true
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', seen)
    }
  }, [ask, every, turn])
  return { ...state, reload }
}

export interface HomeState {
  clusters: HomeCluster[]
  attention?: HomeAttention
  loaded: boolean
  error: string
  /** Reads it again now, after a person did something on the page; done once it was read. */
  reload: () => Promise<void>
}

/** Every cluster at a glance: every few seconds for the clusters alone, every 15 s with what needs attention. */
export function useHome(attention = false, since = '', every = attention ? 15_000 : 5_000): HomeState {
  const ask = useCallback(() => fetchHome(attention, since), [attention, since])
  const { value, ...rest } = usePolled(ask, every)
  return { clusters: value?.clusters ?? NONE, attention: value?.attention, ...rest }
}
const NONE: HomeCluster[] = []

/** The table of the last day, every two minutes; by is '' while the page does not know yet what its lines are. */
export function useHomeDay(by: string, cluster: string): Polled<HomeDay> {
  const ask = useCallback(() => fetchHomeDay(by, cluster), [by, cluster])
  return usePolled(by ? ask : null, 120_000)
}
