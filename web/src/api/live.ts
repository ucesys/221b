import { createContext, useContext, useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { countOf } from '../lib/alerts'
import { holdStream, withHeldFleets } from '../lib/heldFleets'
import { sayWaiting } from '../lib/waiting'
import { checkSession } from './auth'
import type { AlertCount, AlertRow, ClusterInfo, Counts, MetaEvent, RefreshEvent, RowsEvent, Settings, Snapshot, Usage } from './types'

/** The browser's own connection to the 221B server. */
export type StreamState = 'connecting' | 'open' | 'reconnecting'

/** One view's rows as the browser holds them, keyed by the row's key. */
export interface ViewState<R = unknown> {
  version: number
  rows: Map<string, R>
  usage: Map<string, Usage>
  /** True once a snapshot carried this view. */
  loaded: boolean
}

export interface LiveState {
  views: Map<string, ViewState>
  cluster: ClusterInfo | null
  settings: Settings | null
  unscheduled: number
  counts: Counts
  /** The alerts' count where a page shows it and not the alerts (check-29); null while none is asked for, or it is not known. */
  alertCount: AlertCount | null
  /** When the server last published a change. */
  updatedAt: Date | null
  /** When the server last refreshed: every browser gets this at the same moment. */
  refreshedAt: Date | null
  /** Counts refresh ticks, so details can be fetched again on each. */
  tick: number
  stream: StreamState
  /** Why nothing is shown: Kubernetes could not be asked what this person may see (P3-02); "" otherwise. */
  accessError: string
  /** The stream failed, and has not opened since: what it has not brought yet is not being loaded (owner-54). */
  failed: boolean
}

export const initialState: LiveState = {
  views: new Map(),
  cluster: null,
  settings: null,
  unscheduled: 0,
  counts: {},
  alertCount: null,
  updatedAt: null,
  refreshedAt: null,
  tick: 0,
  stream: 'connecting',
  accessError: '',
  failed: false,
}

/** The cluster's first lists are still to come: the rows there are not all it has (owner-54). */
const unlisted = (s: LiveState) => s.cluster?.synced === false

/** What is still to come may not: the stream failed, or the cluster cannot be reached, as its banner says (owner-54). */
const stopped = (s: LiveState) => s.failed || (unlisted(s) && s.cluster?.state === 'disconnected')

/** How many alerts there are is not known: the cluster is still listing, or Kubernetes could not be asked what the person may see (P3-02). */
const uncounted = (s: LiveState) => unlisted(s) || !!s.accessError

/** The key of a row: nodes are keyed by name, everything else by key. */
export function rowKey(row: unknown): string {
  const r = row as { key?: string; name?: string }
  return r.key ?? r.name ?? ''
}

function emptyView(): ViewState {
  return { version: 0, rows: new Map(), usage: new Map(), loaded: false }
}

/** Replaces the views the snapshot carries; others are kept as they were. */
export function applySnapshot(state: LiveState, snap: Snapshot): LiveState {
  const views = new Map(state.views)
  for (const [name, v] of Object.entries(snap.views)) {
    const rows = new Map<string, unknown>()
    for (const r of v.rows) rows.set(rowKey(r), r)
    const usage = new Map<string, Usage>(Object.entries(v.usage ?? {}))
    views.set(name, { version: v.version, rows, usage, loaded: true })
  }
  return {
    ...state,
    views,
    cluster: snap.cluster,
    settings: snap.settings ?? null,
    unscheduled: snap.unscheduled,
    counts: snap.counts ?? state.counts,
    alertCount: snap.alerts ?? null,
    updatedAt: snap.at ? new Date(snap.at) : null,
    refreshedAt: snap.refreshedAt ? new Date(snap.refreshedAt) : null,
  }
}

/**
 * Applies a change to a view. Changes the view already has are ignored; a
 * gap returns null, which means the stream must be reopened for a new
 * snapshot.
 */
export function applyRows(state: LiveState, e: RowsEvent): LiveState | null {
  const v = state.views.get(e.view) ?? emptyView()
  if (e.version <= v.version) return state
  if (e.version !== v.version + 1) return null
  let rows = v.rows
  if (e.upserts?.length || e.removes?.length) {
    rows = new Map(v.rows)
    for (const k of e.removes ?? []) rows.delete(k)
    for (const r of e.upserts ?? []) rows.set(rowKey(r), r)
  }
  let usage = v.usage
  if (e.usage || e.usageRemoves?.length) {
    usage = new Map(v.usage)
    for (const k of e.usageRemoves ?? []) usage.delete(k)
    for (const [k, u] of Object.entries(e.usage ?? {})) usage.set(k, u)
  }
  const views = new Map(state.views)
  views.set(e.view, { version: e.version, rows, usage, loaded: true })
  return { ...state, views, updatedAt: e.at ? new Date(e.at) : state.updatedAt }
}

export function applyMeta(state: LiveState, m: MetaEvent): LiveState {
  return {
    ...state,
    cluster: m.cluster ?? state.cluster,
    settings: m.settings ?? state.settings,
    unscheduled: m.unscheduled ?? state.unscheduled,
    counts: m.counts ?? state.counts,
    alertCount: m.alerts ?? state.alertCount,
    updatedAt: m.at ? new Date(m.at) : state.updatedAt,
  }
}

/**
 * Notes a refresh. The server sends the versions of the views subscribed,
 * so a browser that missed a change finds out at the next refresh: null
 * means reopen.
 */
export function applyRefresh(state: LiveState, r: RefreshEvent): LiveState | null {
  for (const [name, version] of Object.entries(r.versions)) {
    const v = state.views.get(name)
    if (v && v.loaded && v.version !== version) return null
  }
  return { ...state, refreshedAt: r.at ? new Date(r.at) : state.refreshedAt, tick: state.tick + 1 }
}

type Listener = () => void

/**
 * Follows the server's event stream for the views the open screens show.
 * One stream serves every screen: when the set of views changes the stream
 * is reopened with the new set, and the views no screen shows are dropped.
 */
export class LiveStore {
  state: LiveState = initialState
  private listeners = new Set<Listener>()
  private wanted = new Map<string, number>()
  /** How many screens show the alerts' count and not the alerts (check-29). */
  private counting = 0
  /** Whether the stream carries that count now. */
  private counted = false
  private es: EventSource | null = null
  private open = false
  private failures = 0
  private reopenTimer: ReturnType<typeof setTimeout> | undefined
  /** A connect is waiting for the page's load event. */
  private awaitingLoad = false
  private views: string[] = []
  /** The settings as the server last sent them; the state's may hold fleets just saved. */
  private served: Settings | null = null

  constructor(readonly url = '/api/v1/events') {}

  subscribe = (fn: Listener): (() => void) => {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  getState = (): LiveState => this.state

  private commit(next: LiveState) {
    this.state = next
    for (const fn of this.listeners) fn()
  }

  /** Takes the settings a message brought, if any. */
  private withSettings(next: LiveState, sent: Settings | null | undefined): LiveState {
    if (sent === undefined) return next
    this.served = sent
    return { ...next, settings: withHeldFleets(sent) }
  }

  /** Starts the stream once the screens have said what they show; returns a function that stops it. */
  start(): () => void {
    this.open = true
    this.schedule()
    const leave = holdStream({
      served: () => this.served,
      show: (take) => {
        const settings = withHeldFleets(this.served)
        if (take) this.served = settings
        if (settings !== this.state.settings) this.commit({ ...this.state, settings })
      },
    })
    return () => {
      leave()
      this.open = false
      clearTimeout(this.pending)
      clearTimeout(this.reopenTimer)
      this.es?.close()
      this.es = null
    }
  }

  /** A screen says it shows a view; the returned function says it stopped. */
  want(view: string): () => void {
    this.wanted.set(view, (this.wanted.get(view) ?? 0) + 1)
    this.schedule()
    return () => {
      const n = (this.wanted.get(view) ?? 1) - 1
      if (n <= 0) this.wanted.delete(view)
      else this.wanted.set(view, n)
      this.schedule()
    }
  }

  /** A screen says it shows how many alerts there are, and not the alerts (check-29); the returned function says it stopped. */
  wantAlertCount = (): (() => void) => {
    this.counting++
    this.schedule()
    return () => {
      this.counting--
      this.schedule()
    }
  }

  /** The views the stream carries now. */
  current(): string[] {
    return this.views
  }

  private wantedViews(): string[] {
    return [...this.wanted.keys()].sort()
  }

  /** Whether the stream is to carry the alerts' count: not beside the alerts, which are counted here. */
  private wantsCount(views: string[]): boolean {
    return this.counting > 0 && !views.includes('alerts')
  }

  /** Whether the open screens wait for a view's first rows, and they may still come (owner-54). */
  waiting = (): boolean => {
    if (!this.open || stopped(this.state)) return false
    return unlisted(this.state) || this.wantedViews().some((name) => !this.state.views.get(name)?.loaded)
  }

  private pending: ReturnType<typeof setTimeout> | undefined

  /** Opens the stream, or reopens it, once the screens have settled on their views. */
  private schedule() {
    clearTimeout(this.pending)
    this.pending = setTimeout(() => {
      if (!this.open) return
      const next = this.wantedViews()
      const count = this.wantsCount(next)
      if (this.es && next.join(',') === this.views.join(',') && count === this.counted) return
      // Views no screen shows are dropped; the rest keep their rows until
      // the new snapshot replaces them.
      const views = new Map(this.state.views)
      const alerts = views.get('alerts') as ViewState<AlertRow> | undefined
      for (const name of views.keys()) if (!next.includes(name)) views.delete(name)
      // A page that counts the alerts goes on from those of the page before it, and the other way round, so the count does not leave the bar meanwhile.
      const had = alerts?.loaded ? countOf([...alerts.rows.values()]) : this.state.alertCount
      const alertCount = this.counting && (count || !views.get('alerts')?.loaded) ? had : null
      this.commit({ ...this.state, views, alertCount, failed: false })
      this.failures = 0
      this.reopen(0)
    }, 20)
  }

  private connect() {
    if (!this.open) return
    // A stream opened while the page is still loading keeps some browsers
    // (Firefox) from ever firing the load event; wait for it first.
    // One wait is enough: the connect then opens the views wanted by then,
    // and a second listener would open a second stream nothing closes.
    if (typeof document !== 'undefined' && document.readyState !== 'complete') {
      if (this.awaitingLoad) return
      this.awaitingLoad = true
      window.addEventListener(
        'load',
        () => {
          this.awaitingLoad = false
          this.connect()
        },
        { once: true },
      )
      return
    }
    this.views = this.wantedViews()
    this.counted = this.wantsCount(this.views)
    // views= is always there: without it, the server sends the nodes.
    const url = `${this.url}?views=${encodeURIComponent(this.views.join(','))}${this.counted ? '&count=alerts' : ''}`
    const es = new EventSource(url)
    this.es = es
    const current = () => this.state
    // A stream says it when Kubernetes cannot be asked what the person may
    // see, and nothing when it can: its first snapshot then ends what an
    // earlier stream said.
    let begun = false
    let told = false
    es.addEventListener('open', () => {
      this.failures = 0
      this.commit({ ...current(), stream: 'open', failed: false })
    })
    es.addEventListener('error', (e) => {
      if (es !== this.es) return
      this.commit({ ...current(), stream: current().updatedAt ? 'reconnecting' : 'connecting', failed: true })
      // EventSource retries a dropped connection by itself (the server asks
      // for 3 seconds), but gives up for good on an HTTP error such as a
      // 503 from a busy server or a 502 from a proxy: reopen it then,
      // waiting longer after each failure, up to 30 seconds.
      if ((e.target as EventSource).readyState === EventSource.CLOSED) {
        this.failures++
        checkSession()
        this.reopen(Math.min(30_000, 1000 * 2 ** Math.min(this.failures, 5)) * (0.75 + Math.random() / 2))
      }
    })
    es.addEventListener('snapshot', (e) => {
      const snap = JSON.parse((e as MessageEvent<string>).data) as Snapshot
      const accessError = begun || told ? current().accessError : ''
      begun = true
      this.commit({ ...this.withSettings(applySnapshot(current(), snap), snap.settings ?? null), stream: 'open', failed: false, accessError })
    })
    es.addEventListener('rows', (e) => {
      const next = applyRows(current(), JSON.parse((e as MessageEvent<string>).data) as RowsEvent)
      if (next === null) this.reopen(100)
      else if (next !== current()) this.commit(next)
    })
    es.addEventListener('meta', (e) => {
      const m = JSON.parse((e as MessageEvent<string>).data) as MetaEvent
      this.commit(this.withSettings(applyMeta(current(), m), m.settings ?? undefined))
    })
    es.addEventListener('access', (e) => {
      const a = JSON.parse((e as MessageEvent<string>).data) as { error?: string }
      told = true
      this.commit({ ...current(), accessError: a.error ?? '' })
    })
    // What waits for approval changed (IN-13); the event says no more.
    es.addEventListener('waiting', () => sayWaiting())
    es.addEventListener('refresh', (e) => {
      const next = applyRefresh(current(), JSON.parse((e as MessageEvent<string>).data) as RefreshEvent)
      if (next === null) this.reopen(100)
      else this.commit(next)
    })
  }

  private reopen(delay: number) {
    this.es?.close()
    this.es = null
    clearTimeout(this.reopenTimer)
    this.reopenTimer = setTimeout(() => this.connect(), delay)
  }
}

export const LiveContext = createContext<LiveStore | null>(null)

function useStore(): LiveStore {
  const store = useContext(LiveContext)
  if (!store) throw new Error('LiveContext is missing')
  return store
}

/** The cluster details, settings and stream state. */
export function useLiveMeta(): LiveState {
  const store = useStore()
  return useSyncExternalStore(store.subscribe, store.getState, store.getState)
}

const EMPTY_VIEW: ViewState = { version: 0, rows: new Map(), usage: new Map(), loaded: false }

/**
 * The rows of a view, kept current while the component is mounted. The
 * array is rebuilt only when the view's version changes. Until they are
 * loaded, nothing may be said of them, that there are none least of all;
 * waiting says they may still come, so a page leaves them blank, and once
 * the stream failed or the cluster cannot be reached, a page may say that
 * it waits for them (owner-54). unasked: Kubernetes could not be asked
 * about all that the person may see, as the banner says. The rows there
 * are theirs and show, but nothing may be said of those that are not, nor
 * how many there are: they are not loaded (check-28).
 */
export function useView<R>(name: string | null): { rows: R[]; usage: Map<string, Usage>; version: number; loaded: boolean; waiting: boolean; unasked: boolean } {
  const store = useStore()
  useEffect(() => (name ? store.want(name) : undefined), [store, name])
  const view = useSyncExternalStore(
    store.subscribe,
    () => (name ? ((store.getState().views.get(name) as ViewState<R> | undefined) ?? (EMPTY_VIEW as ViewState<R>)) : (EMPTY_VIEW as ViewState<R>)),
    () => EMPTY_VIEW as ViewState<R>,
  )
  const rows = useMemo(() => [...view.rows.values()], [view.rows])
  const listed = useSyncExternalStore(
    store.subscribe,
    () => !unlisted(store.getState()),
    () => true,
  )
  const coming = useSyncExternalStore(
    store.subscribe,
    () => !stopped(store.getState()),
    () => true,
  )
  const refused = useSyncExternalStore(
    store.subscribe,
    () => !!store.getState().accessError,
    () => false,
  )
  const unasked = view.loaded && listed && refused
  const loaded = view.loaded && listed && !refused
  return { rows, usage: view.usage, version: view.version, loaded, waiting: !!name && !loaded && !unasked && coming, unasked }
}

/**
 * How many alerts are going on, for a screen that shows that and not the
 * alerts (check-29); null while it is off, or not known yet. Where another
 * part of the page loads the alerts, as a case's drawer does, they are
 * counted here.
 */
export function useAlertCount(on: boolean): AlertCount | null {
  const store = useStore()
  useEffect(() => (on ? store.wantAlertCount() : undefined), [store, on])
  const rows = useSyncExternalStore(
    store.subscribe,
    () => (on && !uncounted(store.getState()) ? (store.getState().views.get('alerts') as ViewState<AlertRow> | undefined) : undefined),
    () => undefined,
  )
  const sent = useSyncExternalStore(
    store.subscribe,
    () => (on && !uncounted(store.getState()) ? store.getState().alertCount : null),
    () => null,
  )
  const counted = useMemo(() => (rows?.loaded ? countOf([...rows.rows.values()]) : null), [rows])
  return counted ?? sent
}

/** Whether the screens open wait for their first rows (LiveStore.waiting). */
export function useLiveWaiting(): boolean {
  const store = useStore()
  return useSyncExternalStore(store.subscribe, store.waiting, () => false)
}

/** Increments on every refresh tick; details screens fetch again on it. */
export function useRefreshTick(): number {
  const store = useStore()
  return useSyncExternalStore(
    store.subscribe,
    () => store.getState().tick,
    () => 0,
  )
}

/** A store per stream URL: a new one when another cluster is opened; tests pass their own. */
export function useLiveStore(url?: string): LiveStore {
  const [store, setStore] = useState(() => new LiveStore(url))
  if (store.url !== (url ?? '/api/v1/events')) setStore(new LiveStore(url))
  useEffect(() => store.start(), [store])
  return store
}
