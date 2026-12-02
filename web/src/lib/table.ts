// What every table in the console shares: column definitions, sorting,
// searching with suggestions, and the exports (X-13). The tabs supply
// their columns; DataTable and TableToolbar do the rest.

import type { ReactNode } from 'react'
import { compareNatural, compareValues, fileStamp } from './format'
import type { Cell } from './xlsx'

export type SortDir = 'asc' | 'desc'

/** One exported column: Excel and CSV get the cell, JSON gets json when set. */
export interface ExportValue {
  head: string
  cell: Cell
  json?: unknown
}

export interface ColumnDef<R> {
  id: string
  label: string
  /** How the sort tooltip names the column; the label, lower-cased, when absent. */
  sortName?: string
  /** What the column shows, added to the heading's tooltip. */
  hint?: string
  /** Grid track, and a narrower one while a details panel is open. */
  width: string
  compactWidth?: string
  /** Minimum width in px, for the table's min-width. */
  min: number
  compactMin?: number
  right?: boolean
  /** Dropped while a details panel is open, as in the prototype. */
  wideOnly?: boolean
  /** Off until picked in the Columns menu. */
  hiddenByDefault?: boolean
  defaultDir?: SortDir
  /** Columns sharing a group get one heading above theirs (Services' External). */
  group?: string
  /** What the group's numbers count in, after its heading: "Memory (GB)". The column's name (columnName), its place in the Columns menu and its sort stay without it. */
  groupUnit?: string
  /**
   * The group's columns stand close together, with this many px between
   * the group's contents and those of the columns beside it, and no less
   * on a wider window: the gaps around it take of the spare width
   * (owner-43; the Nodes table). Its columns need fixed widths in px.
   */
  groupGap?: number
  /** The group's narrowest, in px, so its heading fits when few of its columns are shown (owner-43). */
  groupMin?: number
  /** Its heading and cells padded 6 px a side, not 10: for a table that must fit a laptop's width (the Nodes table, owner-22). */
  tight?: boolean
  /** The first column: always shown, and the row's accessible name. */
  sortValue: (r: R, now: number) => number | string | null
  cell: (r: R, now: number) => ReactNode
  /** Before the heading's sort button: the Nodes table's box that picks every node in view. */
  head?: () => ReactNode
  /** The export columns this column becomes; one or more. */
  export: (r: R, now: number) => ExportValue[]
}

export interface SortState {
  col: string
  dir: SortDir
}

/**
 * A column's full name, its group with its label: "Memory requested" for
 * Requested under Memory, "External IP" (owner-22). Sherlock's table
 * commands name the columns so.
 */
export function columnName<R>(c: Pick<ColumnDef<R>, 'label' | 'group'>): string {
  if (!c.group) return c.label
  const l = c.label
  return `${c.group} ${/^[A-Z][a-z]/.test(l) ? l[0]!.toLowerCase() + l.slice(1) : l}`
}

/** A column's name with what its numbers count in: "Memory requested (GB)" (owner-26, owner-27). */
export function columnNameWithUnit<R>(c: Pick<ColumnDef<R>, 'label' | 'group' | 'groupUnit'>): string {
  return c.groupUnit ? `${columnName(c)} (${c.groupUnit})` : columnName(c)
}

/** The columns on screen: the first always, then the user's choice, less the wide-only ones while a panel is open. */
export function visibleColumns<R>(cols: ColumnDef<R>[], hidden: ReadonlySet<string>, compact: boolean): ColumnDef<R>[] {
  return cols.filter((c, i) => i === 0 || (!hidden.has(c.id) && !(compact && c.wideOnly)))
}

export function defaultHidden<R>(cols: ColumnDef<R>[]): Set<string> {
  return new Set(cols.filter((c) => c.hiddenByDefault).map((c) => c.id))
}

/**
 * A heading's and its cells' left and right padding, in px. In a group
 * with a gap (groupGap) the right one is all there is between two columns:
 * it holds the sorted heading's arrow, so the headings stand over the
 * numbers, whose right edges they share (owner-43).
 */
export function columnPads<R>(c: Pick<ColumnDef<R>, 'tight' | 'groupGap'>): [number, number] {
  if (c.groupGap) return [0, 10]
  return c.tight ? [6, 6] : [10, 10]
}

/** How much of the spare width each gap around a group takes, as a column that wide would (grow in columns/nodes.tsx). */
const GAP_SHARE = 60

/** The gap between two columns beside each other, or null for none: a group's (groupGap), less their own padding. */
function gapBetween<R>(a: ColumnDef<R>, b: ColumnDef<R>): number | null {
  const want = Math.max(a.groupGap ?? 0, b.groupGap ?? 0)
  if (!want || a.group === b.group) return null
  return Math.max(0, want - columnPads(a)[1] - columnPads(b)[0])
}

/**
 * The grid's columns, and the least width they take. A group with a gap
 * has an empty grid column on each side, which is no cell, so `place` says
 * which grid column each table column is in; it is undefined where they
 * are the same, as in every table without such a group.
 */
export function gridTemplate<R>(cols: ColumnDef<R>[], compact: boolean): { template: string; minWidth: number; place?: number[] } {
  const minOf = (c: ColumnDef<R>) => (compact ? (c.compactMin ?? c.min) : c.min)
  const tracks: string[] = []
  const place: number[] = []
  let minWidth = 0
  cols.forEach((c, i) => {
    const gap = i > 0 ? gapBetween(cols[i - 1]!, c) : null
    if (gap !== null) {
      tracks.push(`minmax(${gap}px, ${GAP_SHARE}fr)`)
      minWidth += gap
    }
    let min = minOf(c)
    let width = compact ? (c.compactWidth ?? c.width) : c.width
    // The first column shown of a group too narrow for its heading takes what is missing.
    if (c.groupMin && cols[i - 1]?.group !== c.group) {
      let sum = 0
      for (let k = i; cols[k]?.group === c.group; k++) sum += minOf(cols[k]!)
      if (sum < c.groupMin) {
        min += c.groupMin - sum
        width = `${min}px`
      }
    }
    minWidth += min
    place.push(tracks.length + 1)
    tracks.push(width)
  })
  // A group that ends the table has its gap too, so it does not move to the edge.
  if (cols[cols.length - 1]?.groupGap) tracks.push(`minmax(0px, ${GAP_SHARE}fr)`)
  return { template: tracks.join(' '), minWidth, place: tracks.length > cols.length ? place : undefined }
}

/** Sorts by a column; empty values last, ties in natural order of the first column. */
export function sortRows<R>(rows: R[], cols: Pick<ColumnDef<R>, 'sortValue' | 'id'>[], sort: SortState, now: number): R[] {
  const col = cols.find((c) => c.id === sort.col) ?? cols[0]
  const first = cols[0]
  if (!col || !first) return rows
  const sign = sort.dir === 'asc' ? 1 : -1
  const keyed = rows.map((r) => ({ r, v: col.sortValue(r, now), n: String(first.sortValue(r, now) ?? '') }))
  keyed.sort((a, b) => {
    const an = a.v == null || a.v === ''
    const bn = b.v == null || b.v === ''
    if (an !== bn) return an ? 1 : -1
    const c = an ? 0 : compareValues(a.v as number | string, b.v as number | string)
    return c ? c * sign : compareNatural(a.n, b.n)
  })
  return keyed.map((k) => k.r)
}

/** Toggles a sort: the same column reverses, another starts in its default direction. */
export function nextSort<R>(cols: Pick<ColumnDef<R>, 'id' | 'defaultDir'>[], sort: SortState, col: string): SortState {
  if (sort.col === col) return { col, dir: sort.dir === 'asc' ? 'desc' : 'asc' }
  return { col, dir: cols.find((c) => c.id === col)?.defaultDir ?? 'asc' }
}

// ---- search ----

/** A term the search box matches and suggests: "label", "key=value". */
export interface Term {
  kind: string
  text: string
}

export interface Suggestion extends Term {
  count: number
}

/** Splits a query into the words that must all match. */
export function queryWords(query: string): string[] {
  return query.trim().toLowerCase().split(/\s+/).filter(Boolean)
}

/** A row matches when every word of the query is found in one of its terms. */
export function matchesQuery(terms: Term[], words: string[]): boolean {
  if (!words.length) return true
  // A term that is not text (a lookup that found something else, web-lib#6) matches nothing rather than taking the page down.
  return words.every((w) => terms.some((t) => typeof t.text === 'string' && t.text.toLowerCase().includes(w)))
}

/**
 * The terms that complete the last word typed, with how many rows carry
 * each, most common first: names, labels, taints, namespaces and statuses
 * as the table's terms say.
 */
export function suggestions<R>(rows: R[], terms: (r: R) => Term[], query: string, limit = 8): Suggestion[] {
  const words = queryWords(query)
  const last = query.endsWith(' ') ? '' : (words[words.length - 1] ?? '')
  if (!last) return []
  const before = query.endsWith(' ') ? words : words.slice(0, -1)
  const counts = new Map<string, Suggestion>()
  for (const r of rows) {
    const ts = terms(r)
    if (!matchesQuery(ts, before)) continue
    const seen = new Set<string>()
    for (const t of ts) {
      const lower = t.text.toLowerCase()
      if (lower === last || !lower.includes(last) || seen.has(lower)) continue
      seen.add(lower)
      const k = t.kind + '\0' + lower
      const s = counts.get(k)
      if (s) s.count++
      else counts.set(k, { kind: t.kind, text: t.text, count: 1 })
    }
  }
  const out = [...counts.values()]
  out.sort((a, b) => {
    // Prefix matches first, then the common ones, then alphabetically.
    const ap = a.text.toLowerCase().startsWith(last) ? 0 : 1
    const bp = b.text.toLowerCase().startsWith(last) ? 0 : 1
    return ap - bp || b.count - a.count || compareNatural(a.text, b.text)
  })
  return out.slice(0, limit)
}

/** Replaces the last word of a query with a suggestion. */
export function applySuggestion(query: string, s: Suggestion): string {
  if (query.endsWith(' ') || !query.trim()) return query + s.text + ' '
  const words = query.trimEnd().split(/\s+/)
  words[words.length - 1] = s.text
  return words.join(' ') + ' '
}

// ---- exports ----

export type ExportFormat = 'xlsx' | 'csv' | 'json'

export const EXPORT_FORMATS: { id: ExportFormat; label: string; ext: string; mime: string }[] = [
  { id: 'xlsx', label: 'Excel', ext: '.xlsx', mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' },
  { id: 'csv', label: 'CSV', ext: '.csv', mime: 'text/csv;charset=utf-8' },
  { id: 'json', label: 'JSON', ext: '.json', mime: 'application/json' },
]

/** The export table: a header row and one row per screen row, column by column. */
export function exportTable<R>(rows: R[], cols: ColumnDef<R>[], now: number): { head: string[]; rows: Cell[][]; json: Record<string, unknown>[] } {
  const head: string[] = []
  const first = rows[0]
  const sample = first === undefined ? [] : cols.flatMap((c) => c.export(first, now))
  for (const v of sample) head.push(v.head)
  const out: Cell[][] = []
  const json: Record<string, unknown>[] = []
  for (const r of rows) {
    const values = cols.flatMap((c) => c.export(r, now))
    if (!head.length) for (const v of values) head.push(v.head)
    out.push(values.map((v) => v.cell))
    json.push(Object.fromEntries(values.map((v) => [v.head, v.json !== undefined ? v.json : v.cell])))
  }
  return { head, rows: out, json }
}

function csvField(c: Cell): string {
  if (c == null) return ''
  let s = typeof c === 'string' ? c : String(c)
  // Text that a spreadsheet would run as a formula, such as an event
  // message that starts with =HYPERLINK(: a leading ' keeps it text.
  // Numbers, negative ones too, and a lone dash stay as they are.
  if (typeof c === 'string' && /^[=+\-@\t\r]/.test(s) && s !== '-' && !/^[-+]?\d[\d.,]*%?$/.test(s)) s = "'" + s
  return /[",\r\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s
}

/** CSV with a byte-order mark and CRLF line ends, so Excel opens it as UTF-8. */
export function csvText(head: string[], rows: Cell[][]): string {
  const lines = [head, ...rows].map((r) => r.map(csvField).join(','))
  return '﻿' + lines.join('\r\n') + '\r\n'
}

/** A file name: cluster-nodes-20261013-1403.xlsx. */
export function exportFileName(cluster: string | undefined, what: string, format: ExportFormat): string {
  const name = (cluster || 'cluster')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '')
  const ext = EXPORT_FORMATS.find((f) => f.id === format)?.ext ?? ''
  return `${name}-${what}-${fileStamp()}${ext}`
}
