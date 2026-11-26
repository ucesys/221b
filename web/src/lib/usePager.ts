import { useCallback, useEffect, useRef, useState } from 'react'
import { clampPage, DEFAULT_PAGE_SIZE, pageCount, pageParams, pageRange, parsePage, parseSize, showsPager, type PageKeys, type PageSize } from './pager'
import { currentRoute, navigate, useRoute, withParams, type View } from './router'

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
const ADDRESS_VIEWS = new Set<View>(['tabs', 'admin', 'aiops', 'home'])

/** Address keys that open something over the table rather than filter it: changing them keeps the page. */
const NOT_FILTERS = new Set(['open', 'peek', 'ask'])

/**
 * What the page's own filters in the address are, for the pager to go back
 * to page 1 when one changes: every key but the pager's, and those that open
 * a row or a pane (the key whose value is the open row's, and `open`, `peek`
 * and `ask`).
 */
export function filterSignature(params: URLSearchParams, keys: PageKeys | null, selected: string | null): string {
  const out: string[] = []
  for (const [k, v] of params.entries()) {
    if (keys && (k === keys.page || k === keys.size)) continue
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
