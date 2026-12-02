import { useRef, type ReactNode } from 'react'
import { usePageTop } from '../lib/scroll'
import { usePagedRows, type PagedOptions, type PagedRows } from '../lib/usePager'
import { Pager } from './Pager'

/** The pager under a table that usePagedRows pages, right after the table or the box it scrolls in, or last in the box of its rows (`inside`); nothing while it fits on one page. */
export function PagedFoot({ label, list, inside = false }: { label: string; list: Pick<PagedRows<unknown>, 'pager' | 'total'>; inside?: boolean }) {
  const nav = useRef<HTMLElement>(null)
  usePageTop(list.pager.page, () => (inside ? nav.current?.parentElement : nav.current?.previousElementSibling))
  return list.pager.shown ? <Pager label={label} total={list.total} pager={list.pager} navRef={nav} /> : null
}

/**
 * A table or a list that is not a DataTable, a page at a time with the
 * pager under it (owner-31): `children` draws the rows it is given. The
 * rows come sorted and filtered, as a DataTable's do. For a table whose
 * page needs to know the rows on screen, see usePagedRows.
 */
export function Paged<R>({ label, rows, children, ...options }: PagedOptions<R> & { label: string; rows: R[]; children: (rows: R[]) => ReactNode }) {
  const list = usePagedRows(rows, options)
  return (
    <>
      {children(list.rows)}
      <PagedFoot label={label} list={list} />
    </>
  )
}
