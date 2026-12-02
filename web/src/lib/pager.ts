// The pager every DataTable shows (owner-4): pages of 50 rows by default,
// or 100, 200 or all of them, kept in the address as ?page=&size= so a
// link opens the same page. The rows are sorted, filtered and searched
// before they are paged: a page is a slice of what the table holds.

/** A page size: a number of rows, or every row (the windowed scrolling of before). */
export type PageSize = 50 | 100 | 200 | 'all'

export const PAGE_SIZES: PageSize[] = [50, 100, 200, 'all']

export const DEFAULT_PAGE_SIZE: PageSize = 50

/** The fewest rows a page holds: a table with no more shows no pager. */
export const SMALLEST_PAGE = 50

/** The address keys a table keeps its page and size under; a page that uses `page` for its own (Mycroft's wiki) names others. */
export interface PageKeys {
  page: string
  size: string
}

export const DEFAULT_PAGE_KEYS: PageKeys = { page: 'page', size: 'size' }

/**
 * The keys of a page's second table, by what it lists. A page with two
 * tables gives the second one's here, so paging one is not taken for a
 * filter of the other (filterSignature).
 */
export const SECOND_PAGE_KEYS = {
  /** Networks' nodes, under its routes. */
  nodes: { page: 'nodepage', size: 'nodesize' },
  /** Administration › Sessions' open sessions, over its history. */
  live: { page: 'livepage', size: 'livesize' },
  /** Access' Who can, over its bindings and roles. */
  who: { page: 'whopage', size: 'whosize' },
  /** The second of two Policies tables on one page. */
  policies: { page: 'nextpage', size: 'nextsize' },
  /** The Fleets grid's columns, beside its rows. */
  columns: { page: 'colpage', size: 'colsize' },
} satisfies Record<string, PageKeys>

/** Every address key a pager may hold, but those of a page that names its own because it uses `page` for something else. */
export const PAGER_KEYS: ReadonlySet<string> = new Set([DEFAULT_PAGE_KEYS, ...Object.values(SECOND_PAGE_KEYS)].flatMap((k) => [k.page, k.size]))

/** A size from the address: one of the sizes, else the default. */
export function parseSize(v: string | null | undefined): PageSize {
  if (v === 'all') return 'all'
  const n = Number(v)
  return n === 50 || n === 100 || n === 200 ? n : DEFAULT_PAGE_SIZE
}

/** A page number from the address, from 1; anything else is 1. */
export function parsePage(v: string | null | undefined): number {
  const n = Number(v)
  return Number.isInteger(n) && n >= 1 ? n : 1
}

/** How many pages `total` rows fill; at least 1. */
export function pageCount(total: number, size: PageSize): number {
  if (size === 'all' || total <= 0) return 1
  return Math.max(1, Math.ceil(total / size))
}

/** The page asked for, kept within the pages there are: a page past the end shows the last. */
export function clampPage(page: number, total: number, size: PageSize): number {
  return Math.min(Math.max(1, page), pageCount(total, size))
}

/** The rows of a page as [first, end): the slice of the table's rows it shows. */
export function pageRange(page: number, total: number, size: PageSize): [number, number] {
  if (size === 'all') return [0, total]
  const p = clampPage(page, total, size)
  return [(p - 1) * size, Math.min(total, p * size)]
}

/** The page a row at `index` is on. */
export function pageOf(index: number, size: PageSize): number {
  return size === 'all' ? 1 : Math.floor(Math.max(0, index) / size) + 1
}

/** Whether a table of `total` rows shows the pager: one longer than the smallest page. */
export function showsPager(total: number): boolean {
  return total > SMALLEST_PAGE
}

const count = new Intl.NumberFormat('en-US')

/** What a list's Select all covers, where its rows are on more than one page: all of them (check-26). */
export function allText(total: number): string | undefined {
  return showsPager(total) ? `All ${count.format(total)}, on every page` : undefined
}

/** "1–50 of 1,234": the rows on screen and how many there are. */
export function rangeText(page: number, total: number, size: PageSize): string {
  const [first, end] = pageRange(page, total, size)
  if (total === 0) return '0 of 0'
  return `${count.format(first + 1)}–${count.format(end)} of ${count.format(total)}`
}

/** The address values for a page and size: the default ones are left out, so an address without them reads as before. */
export function pageParams(page: number, size: PageSize, keys: PageKeys = DEFAULT_PAGE_KEYS): Record<string, string | undefined> {
  return {
    [keys.page]: page > 1 ? String(page) : undefined,
    [keys.size]: size === DEFAULT_PAGE_SIZE ? undefined : String(size),
  }
}

/**
 * The groups of rows a page shows, as [first, end) of the rows of all the
 * groups, one group after another: each with those of its rows that are on
 * the page. A group that goes on from the page before is there again, and
 * one with no rows is on the page its rows would be on.
 */
export function groupsOnPage<G extends { rows: unknown[] }>(groups: G[], [first, end]: [number, number]): { group: G; rows: G['rows'] }[] {
  const total = groups.reduce((n, g) => n + g.rows.length, 0)
  const out: { group: G; rows: G['rows'] }[] = []
  let at = 0
  for (const group of groups) {
    const n = group.rows.length
    if (n === 0) {
      if (at >= first && (at < end || (at === total && end === total))) out.push({ group, rows: [] })
      continue
    }
    const from = Math.max(first, at)
    const to = Math.min(end, at + n)
    if (from < to) out.push({ group, rows: n === to - from ? group.rows : group.rows.slice(from - at, to - at) })
    at += n
  }
  return out
}
