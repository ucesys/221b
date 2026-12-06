// The tables on screen, by their id, so Sherlock can read and set their
// sort, search text and columns (P6U-01), and the row it highlights. Every
// table built with useTable registers here while it is mounted. Nothing
// here changes how a table behaves when nobody drives it.

import type { SortState } from './table'

export interface TableHandle {
  id: string
  /** What can be driven: a table that only holds column choices for others drives nothing else. */
  drives: ReadonlySet<'sort' | 'search' | 'columns'>
  columns: { id: string; label: string; first: boolean }[]
  sort(): SortState
  setSort(s: SortState): void
  query(): string
  setQuery(q: string): void
  hidden(): ReadonlySet<string>
  /** Sherlock's column choice, kept until reload or the person's own (P6U-11); null for none. */
  override(): ReadonlySet<string> | null
  setOverride(h: Set<string> | null): void
  shown(): number
  total(): number
  /** The names of the first rows shown: the first column, with the namespace where the table has one. */
  names(n: number): string[]
  /** The row shown with this name, if any. */
  find(name: string): object | null
}

const tables = new Map<string, TableHandle>()
/** Every mounted table of an id, the latest last: when it unmounts, the one before it is the id's again (web-lib-cut-9). */
const mounted = new Map<string, TableHandle[]>()
const order: string[] = []

// A search Sherlock asked of a table that is not on screen yet: the page
// view_admin opened mounts it a moment later (SR-12).
const queued = new Map<string, { q: string; until: number }>()
const QUEUE_MS = 5000

/** Sets a table's search text now, or when it mounts within a few seconds. */
export function queueQuery(id: string, q: string): void {
  const t = tables.get(id)
  if (t) {
    drive(() => t.setQuery(q))
    return
  }
  queued.set(id, { q, until: Date.now() + QUEUE_MS })
}

/** Registers a table while it is mounted; the latest one with an id wins. */
export function registerTable(h: TableHandle): () => void {
  tables.set(h.id, h)
  mounted.set(h.id, [...(mounted.get(h.id) ?? []), h])
  const ask = queued.get(h.id)
  if (ask) {
    queued.delete(h.id)
    if (ask.until > Date.now()) setTimeout(() => drive(() => h.setQuery(ask.q)), 0)
  }
  const i = order.indexOf(h.id)
  if (i >= 0) order.splice(i, 1)
  order.push(h.id)
  return () => {
    const left = (mounted.get(h.id) ?? []).filter((x) => x !== h)
    if (left.length) mounted.set(h.id, left)
    else mounted.delete(h.id)
    if (tables.get(h.id) !== h) return
    const prev = left[left.length - 1]
    if (prev) {
      tables.set(h.id, prev)
      return
    }
    tables.delete(h.id)
    const j = order.indexOf(h.id)
    if (j >= 0) order.splice(j, 1)
  }
}

/** The tables on screen, in the order they mounted. */
export function tableHandles(): TableHandle[] {
  return order.map((id) => tables.get(id)).filter((t): t is TableHandle => !!t)
}

export function tableHandle(id: string): TableHandle | undefined {
  return tables.get(id)
}

// ---- who changed the view ----

let driving = 0
let drivenAt = 0
const userListeners = new Set<() => void>()

/** Runs a change Sherlock makes, so it does not count as the person's. */
export function drive<T>(fn: () => T): T {
  driving++
  drivenAt = Date.now()
  try {
    return fn()
  } finally {
    driving--
  }
}

/** Whether Sherlock changed the view a moment ago: what opens then does not take focus (P6U-09). */
export function drivenRecently(ms = 1500): boolean {
  return Date.now() - drivenAt < ms
}

/** Whether a change now is Sherlock's. */
export function isDriving(): boolean {
  return driving > 0
}

/** A table the person sorted, searched or changed the columns of. */
export function noteUserChange(): void {
  if (driving) return
  for (const fn of userListeners) fn()
}

export function onUserChange(fn: () => void): () => void {
  userListeners.add(fn)
  return () => userListeners.delete(fn)
}

// ---- the highlighted row (view_highlight) ----

export interface Highlight {
  table: string
  row: object
  /** A new highlight of the same row scrolls to it again. */
  seq: number
}

let highlight: Highlight | null = null
let seq = 0
let clearTimer: ReturnType<typeof setTimeout> | undefined
const highlightListeners = new Set<() => void>()

/** The rows array a table shows, by its table id, so DataTable knows which table it draws. */
export const tableOfRows = new WeakMap<object, string>()

/** The search text that left a table's rows, so the pager goes back to page 1 when it changes (owner-4). */
export const queryOfRows = new WeakMap<object, string>()

export const HIGHLIGHT_MS = 4000

export function setHighlight(table: string, row: object): void {
  highlight = { table, row, seq: ++seq }
  clearTimeout(clearTimer)
  clearTimer = setTimeout(() => {
    highlight = null
    for (const fn of highlightListeners) fn()
  }, HIGHLIGHT_MS)
  for (const fn of highlightListeners) fn()
}

/**
 * Where the highlighted row is in a table's rows, or -1. The row is the
 * object the table showed when Sherlock marked it; a live table's rows are
 * new objects whenever the cluster's list changes, so it is found again
 * by the table's own key, and stays marked for its few seconds.
 */
export function highlightIndex<R>(rows: readonly R[], hl: Highlight | null, table: string | undefined, key?: (r: R) => string): number {
  if (!hl || !table || hl.table !== table) return -1
  const i = rows.indexOf(hl.row as R)
  if (i >= 0 || !key) return i
  const k = key(hl.row as R)
  return rows.findIndex((r) => key(r) === k)
}

export function currentHighlight(): Highlight | null {
  return highlight
}

export function onHighlight(fn: () => void): () => void {
  highlightListeners.add(fn)
  return () => highlightListeners.delete(fn)
}
