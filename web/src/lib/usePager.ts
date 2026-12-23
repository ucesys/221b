import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { clampPage, DEFAULT_PAGE_KEYS, DEFAULT_PAGE_SIZE, groupsOnPage, pageCount, pageOf, pageParams, pageRange, PAGER_KEYS, parsePage, parseSize, showsPager, type PageKeys, type PageSize } from './pager'
import { currentRoute, navigate, useRoute, withParams, type View } from './router'
import { currentHighlight, highlightIndex, onHighlight, tableOfRows } from './tables'

export interface Pager {
  /** The page on screen, from 1, within the pages there are. */
  page: number
  size: PageSize
  pages: number
  /** The slice of the rows the page shows, as [first, end). */
  range: [number, number]
  /** Whether the pager is drawn: the table is longer than the smallest page. */
  shown: boolean
  setPage: (page: number) => void
  setSize: (size: PageSize) => void
}

/** The views whose address withParams rewrites; a table elsewhere keeps its page to itself. */
const ADDRESS_VIEWS = new Set<View>(['tabs', 'admin', 'aiops', 'observability', 'home'])

/** Address keys that open something over the table rather than filter it: changing them keeps the page. */
const NOT_FILTERS = new Set(['open', 'peek', 'ask'])

/**
 * What the page's own filters in the address are, for the pager to go back
 * to page 1 when one changes: every key but the pagers' (the page's other
 * table's too, and for a table in a drawer those of the page under it), and
 * those that open a row or a pane (the key whose value is the open row's,
 * and `open`, `peek` and `ask`).
 */
export function filterSignature(params: URLSearchParams, keys: PageKeys | null, selected: string | null): string {
  // A page that names its own keys uses `page` for something else.
  const ownKeys = keys && !PAGER_KEYS.has(keys.page) ? new Set([keys.page, keys.size]) : PAGER_KEYS
  const out: string[] = []
  for (const [k, v] of params.entries()) {
    if (ownKeys.has(k)) continue
    if (NOT_FILTERS.has(k) || (selected !== null && v === selected)) continue
    out.push(`${k}=${v}`)
  }
  return out.sort().join('&')
}

/**
 * The page a table shows (owner-4). With `keys` it is kept in the address,
 * so a link or a reload opens the same page; with null (a table in a
 * drawer, under a page's own table) it is kept here. `filters` is what the
 * rows were sorted and filtered by: when it changes the table goes back to
 * page 1. A page past the end shows the last, without rewriting the address,
 * so a page asked for before the rows arrive is shown once they do.
 */
export function usePager(total: number, keys: PageKeys | null, filters: string): Pager {
  const route = useRoute()
  const inAddress = keys !== null && ADDRESS_VIEWS.has(route.view)
  const [local, setLocal] = useState<{ page: number; size: PageSize }>({ page: 1, size: DEFAULT_PAGE_SIZE })
  const asked = inAddress ? { page: parsePage(route.params.get(keys.page)), size: parseSize(route.params.get(keys.size)) } : local
  const size = asked.size
  const page = clampPage(asked.page, total, size)
  const write = useCallback(
    (p: number, s: PageSize) => {
      if (inAddress) navigate(withParams(currentRoute(), pageParams(p, s, keys)), true)
      else setLocal({ page: p, size: s })
    },
    // keys is compared by its names, so a literal passed each render is stable.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [inAddress, keys?.page, keys?.size],
  )
  const setPage = useCallback((p: number) => write(clampPage(p, total, size), size), [write, total, size])
  // A new size keeps the first row on screen in view.
  const setSize = useCallback(
    (s: PageSize) => {
      const first = pageRange(page, total, size)[0]
      write(s === 'all' ? 1 : Math.floor(first / s) + 1, s)
    },
    [write, page, total, size],
  )

  // Back to page 1 when the filters change: kept here, at once; in the
  // address, once the change is drawn.
  const [seen, setSeen] = useState(filters)
  if (seen !== filters) {
    setSeen(filters)
    if (!inAddress && local.page !== 1) setLocal({ page: 1, size: local.size })
  }
  const last = useRef(filters)
  const askedPage = asked.page
  useEffect(() => {
    if (last.current === filters) return
    last.current = filters
    if (inAddress && askedPage !== 1) navigate(withParams(currentRoute(), pageParams(1, size, keys)), true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filters, inAddress, askedPage, size])

  return { page, size, pages: pageCount(total, size), range: pageRange(page, total, size), shown: showsPager(total), setPage, setSize }
}

/**
 * Shows the page of a row opened from outside the table (a link, the
 * address, a search elsewhere), once, when the rows that hold it are in.
 * Paging by hand afterwards is left alone.
 */
export function useOpenedRow<R>(rows: R[], rowKey: ((r: R) => string) | undefined, selected: string | null, pager: Pager) {
  const opening = useRef<string | null>(selected)
  useEffect(() => {
    opening.current = selected
  }, [selected])
  useEffect(() => {
    const want = opening.current
    if (want === null || !rowKey || rows.length === 0) return
    opening.current = null
    if (pager.size === 'all') return
    const i = rows.findIndex((r) => rowKey(r) === want)
    const [start, end] = pager.range
    if (i < 0 || (i >= start && i < end)) return
    pager.setPage(pageOf(i, pager.size))
  })
}

/** How a table that is not a DataTable is paged; the same as a DataTable's. */
export interface PagedOptions<R> {
  /** The address keys of its page and size; null keeps them here, for a table in a drawer. `?page=&size=` by default. */
  pageKeys?: PageKeys | null
  /** What else the rows are sorted and filtered by, outside the address, or what the list is of: page 1 when it changes. */
  filters?: string
  /**
   * Nothing in the address filters it, only `filters`: a list beside a
   * page's table, such as what narrows it, where ticking a row changes
   * the address and must leave the list where it is (check-26).
   */
  own?: boolean
  /** The row open, by its rowKey: its page is shown when it opens. */
  selected?: string | null
  rowKey?: (r: R) => string
}

export interface PagedRows<R> {
  /** The rows of the page on screen. */
  rows: R[]
  /** Every row there is, on all the pages. */
  total: number
  pager: Pager
}

/**
 * The page of a table that is not a DataTable, such as a plain one with
 * rows of several lines (owner-31), by a DataTable's rules: 50 rows by
 * default, the page and size in the address, page 1 when the sort, the
 * search or a filter changes, and the page of a row that opens or that
 * Sherlock highlights. `rows` are sorted and filtered already; PagedFoot
 * draws the pager. With All, every row is drawn.
 */
export function usePagedRows<R>(rows: R[], { pageKeys = DEFAULT_PAGE_KEYS, filters = '', own = false, selected = null, rowKey }: PagedOptions<R> = {}): PagedRows<R> {
  const route = useRoute()
  const pager = usePager(rows.length, pageKeys, `${own ? '' : filterSignature(route.params, pageKeys, selected)}\n${filters}`)
  const [start, end] = pager.range
  const shown = useMemo(() => (start === 0 && end === rows.length ? rows : rows.slice(start, end)), [rows, start, end])
  useOpenedRow(rows, rowKey, selected, pager)
  const hl = useSyncExternalStore(onHighlight, currentHighlight, () => null)
  const table = tableOfRows.get(rows as object)
  const hlIndex = highlightIndex(rows, hl, table, rowKey ?? undefined)
  const hlSeq = hlIndex >= 0 ? hl!.seq : 0
  useEffect(() => {
    if (hlSeq) pager.setPage(pageOf(hlIndex, pager.size))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hlSeq])
  return { rows: shown, total: rows.length, pager }
}

/**
 * usePagedRows for rows in groups, one group after another (check-26):
 * the groups on the page, each with its rows there (groupsOnPage).
 */
export function usePagedGroups<G extends { rows: unknown[] }>(groups: G[], options: PagedOptions<G['rows'][number]> = {}): { groups: { group: G; rows: G['rows'] }[]; total: number; pager: Pager } {
  const rows = useMemo(() => groups.flatMap((g): G['rows'][number][] => g.rows), [groups])
  const { pager, total } = usePagedRows(rows, options)
  return { groups: groupsOnPage(groups, pager.range), total, pager }
}

/**
 * A link to a row of a table, or back to its list, with the table's page
 * and size kept: opening a row and closing it leaves the table where it
 * was, where the address of a row is a path of its own.
 */
export function keepPage(to: string, keys: PageKeys = DEFAULT_PAGE_KEYS): string {
  const now = currentRoute().params
  const [path = '', query = ''] = to.split('?', 2)
  const params = new URLSearchParams(query)
  for (const k of [keys.page, keys.size]) {
    const v = now.get(k)
    if (v && !params.has(k)) params.set(k, v)
  }
  const q = params.toString()
  return q ? `${path}?${q}` : path
}
