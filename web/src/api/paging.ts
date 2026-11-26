// The kept histories are paged on the server (owner-4): ?limit=&offset=,
// answered with total, the rows the filters keep. The console's tables
// read every page, a few large ones, and page them on screen: the sets are
// small (400 runs, 2,000 events), and sorting and searching need every row.

/** The most pages read for one list: a bound in case a server answers the same page again. */
const MOST_PAGES = 50

/**
 * Every row of a paged list: the first page, then the pages after it while
 * the rows read are fewer than the total. A server before 0.14 ignores the
 * offset and answers the first page again; reading stops at a page that
 * adds nothing new, or is empty.
 */
export async function readAllPages<P extends { total?: number }, T>(get: (offset: number) => Promise<P>, rowsOf: (page: P) => T[] | null | undefined): Promise<{ first: P; rows: T[] }> {
  const first = await get(0)
  const rows = [...(rowsOf(first) ?? [])]
  const total = first.total ?? rows.length
  const head = rows.length ? JSON.stringify(rows[0]) : ''
  for (let n = 1; rows.length < total && n < MOST_PAGES; n++) {
    const more = rowsOf(await get(rows.length)) ?? []
    if (more.length === 0 || JSON.stringify(more[0]) === head) break
    rows.push(...more)
  }
  return { first, rows }
}
