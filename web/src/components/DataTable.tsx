import { memo, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { columnNameWithUnit, columnPads, gridTemplate, type ColumnDef, type SortState } from '../lib/table'
import { DEFAULT_PAGE_KEYS, pageOf, type PageKeys } from '../lib/pager'
import { useRoute } from '../lib/router'
import { useLoading } from '../lib/loading'
import { useZone } from '../lib/zone'
import { currentHighlight, highlightIndex, onHighlight, queryOfRows, tableOfRows } from '../lib/tables'
import { scrollParent, usePageTop } from '../lib/scroll'
import { filterSignature, useOpenedRow, usePager } from '../lib/usePager'
import { Caps } from './Caps'
import { Pager } from './Pager'

interface Props<R> {
  /** Names the table for assistive technology: "Nodes", "Pods". */
  label: string
  rows: R[]
  cols: ColumnDef<R>[]
  rowKey: (r: R) => string
  /** The row's accessible name: what the first cell says, plus its state. */
  rowLabel: (r: R, open: boolean) => string
  sort: SortState
  onSort: (col: string) => void
  selected?: string | null
  onOpen?: (key: string) => void
  compact?: boolean
  now: number
  /** Shown instead of rows when there are none; '' while the first rows load, which says nothing of them and shows as loading (owner-54). */
  empty: string
  /** A data attribute on each row, for tests: data-<rowAttr>=key. */
  rowAttr?: string
  /** A data-testid on each row, for a table that had one on its rows before it was a DataTable. */
  rowTestId?: string
  /** A fixed row height in px; rows must not wrap. */
  rowHeight?: number
  /** Rendered after the rows, inside the card. */
  footer?: ReactNode
  /**
   * The address keys the pager keeps the page and its size under (owner-4):
   * ?page=&size= by default. A page that uses one of them for its own names
   * others; null keeps them in the table, for a table in a drawer.
   */
  pageKeys?: PageKeys | null
  /**
   * The page's own filters that are not in the address (a Select's or a
   * switch's state), as one string: the table goes back to its first page
   * when it changes, as it does for those in the address (check-10).
   */
  filters?: string
}

/** Rows above and below the visible range that are rendered anyway. */
const OVERSCAN = 12

/** The fewest rows rendered, so a table scrolled to is never blank. */
const MIN_WINDOW = 40

/** Tables up to this many rows are rendered whole; longer ones are windowed. */
const WINDOW_FROM = 100

/**
 * Renders only the rows in view plus a margin, so a table of 15,000 pods
 * costs what a screenful does. Rows have a fixed height, so the position
 * of any row is known without rendering the ones above it. A count of 0
 * turns it off.
 */
function useWindow(count: number, rowHeight: number, container: React.RefObject<HTMLDivElement | null>): [number, number] {
  const [range, setRange] = useState<[number, number]>([0, Math.min(count, MIN_WINDOW)])
  useEffect(() => {
    const el = container.current
    if (!el || count === 0) return
    let sp = scrollParent(el)
    const update = () => {
      const viewTop = sp === window ? 0 : (sp as HTMLElement).getBoundingClientRect().top
      const viewHeight = sp === window ? window.innerHeight : (sp as HTMLElement).clientHeight
      const top = el.getBoundingClientRect().top - viewTop
      const first = Math.max(0, Math.floor(-top / rowHeight) - OVERSCAN)
      const last = Math.min(count, Math.max(first + MIN_WINDOW, Math.ceil((viewHeight - top) / rowHeight) + OVERSCAN))
      setRange((r) => (r[0] === first && r[1] === last ? r : [first, last]))
    }
    // Measured at once, and again after layout settles: a browser that
    // delays animation frames (WebKit, headless) must not show no rows.
    update()
    const frame = requestAnimationFrame(update)
    sp.addEventListener('scroll', update, { passive: true })
    // Across the narrow-screen breakpoint the pane stops scrolling and the
    // window does, or the other way round: the listener follows.
    const resized = () => {
      const next = scrollParent(el)
      if (next !== sp) {
        sp.removeEventListener('scroll', update)
        sp = next
        sp.addEventListener('scroll', update, { passive: true })
      }
      update()
    }
    window.addEventListener('resize', resized)
    const ro = new ResizeObserver(resized)
    ro.observe(el)
    return () => {
      cancelAnimationFrame(frame)
      sp.removeEventListener('scroll', update)
      window.removeEventListener('resize', resized)
      ro.disconnect()
    }
  }, [container, count, rowHeight])
  let first = Math.min(range[0], count)
  let last = Math.min(range[1], count)
  if (last <= first && count > 0) {
    // Before the first measurement (a table that just grew past the
    // window threshold started from an empty range): the first rows.
    first = 0
    last = Math.min(count, MIN_WINDOW)
  }
  return [first, last]
}

/** The links and buttons in a row, in order. */
function focusables(row: HTMLElement): HTMLElement[] {
  return Array.from(row.querySelectorAll<HTMLElement>('a[href], button:not(:disabled), input:not(:disabled)'))
}

/** The rendered row next to this one in the given direction, if any. */
function neighbour(row: HTMLElement, dir: 1 | -1): HTMLElement | null {
  const el = dir > 0 ? row.nextElementSibling : row.previousElementSibling
  return el instanceof HTMLElement && el.classList.contains('rk-gr') ? el : null
}

/** A cell's padding where it is not the usual (a tight column, owner-22; a group with a gap, owner-43), and its grid column where the table has gaps. */
function cellStyle<R>(c: ColumnDef<R>, at?: number): React.CSSProperties | undefined {
  if (!c.tight && !c.groupGap && !at) return undefined
  const [left, right] = columnPads(c)
  return { ...(c.tight || c.groupGap ? { paddingLeft: left, paddingRight: right } : {}), gridColumn: at }
}

/** The arrow's place, as wide as it is in every browser (9.6 px, or 10 where widths are rounded), so sorting moves no heading. */
const ARROW: React.CSSProperties = { minWidth: 10 }

/** A heading's padding. In a group with a gap the sorted heading's arrow (ARROW px wide) is the padding at its right. */
function headStyle<R>(c: ColumnDef<R>): React.CSSProperties | undefined {
  const pad = c.groupGap ? { paddingLeft: 0, paddingRight: 0, gap: 0 } : cellStyle(c)
  return c.head ? { ...pad, paddingLeft: 4 } : pad
}

const Row = memo(function Row<R>({
  r,
  cols,
  cellStyles,
  rowKey,
  index,
  label,
  selected,
  onOpen,
  onJump,
  now,
  rowAttr,
  rowTestId,
  style,
  highlighted = false,
}: {
  highlighted?: boolean
  r: R
  cols: ColumnDef<R>[]
  cellStyles: (React.CSSProperties | undefined)[]
  rowKey: string
  index: number
  label: string
  selected: boolean
  onOpen?: (key: string) => void
  onJump: (edge: 'first' | 'last') => void
  now: number
  rowAttr?: string
  rowTestId?: string
  style?: React.CSSProperties
}) {
  // A row is drawn again only when its props change, or the zone of its times does (MX-77).
  useZone()
  const attrs: Record<string, string> = rowAttr ? { [`data-${rowAttr}`]: rowKey } : {}
  if (rowTestId) attrs['data-testid'] = rowTestId
  return (
    <div
      className="rk-gr"
      role="row"
      aria-rowindex={index + 2}
      aria-label={label}
      aria-selected={onOpen ? selected : undefined}
      tabIndex={onOpen ? 0 : -1}
      data-sel={selected}
      data-key={rowKey}
      data-open={onOpen ? 'true' : undefined}
      data-highlight={highlighted ? 'true' : undefined}
      aria-description={highlighted ? 'Highlighted by Sherlock' : undefined}
      style={style}
      onClick={(e) => {
        // Links and buttons inside a cell act on their own.
        if ((e.target as HTMLElement).closest('a, button, input')) return
        onOpen?.(rowKey)
      }}
      onKeyDown={(e) => {
        const row = e.currentTarget
        const target = e.target as HTMLElement
        switch (e.key) {
          case 'Enter':
          case ' ':
            if (onOpen && target === row) {
              e.preventDefault()
              onOpen(rowKey)
            }
            break
          case 'ArrowDown':
          case 'ArrowUp': {
            const next = neighbour(row, e.key === 'ArrowDown' ? 1 : -1)
            if (next) {
              e.preventDefault()
              next.focus()
            }
            break
          }
          case 'Home':
          case 'End':
            e.preventDefault()
            onJump(e.key === 'Home' ? 'first' : 'last')
            break
          case 'ArrowRight': {
            // Into the row's links and buttons, one at a time.
            const f = focusables(row)
            const i = target === row ? -1 : f.indexOf(target)
            if (i < f.length - 1 && f[i + 1]) {
              e.preventDefault()
              f[i + 1]!.focus()
            }
            break
          }
          case 'ArrowLeft': {
            const f = focusables(row)
            const i = f.indexOf(target)
            if (i >= 0) {
              e.preventDefault()
              ;(i === 0 ? row : f[i - 1]!).focus()
            }
            break
          }
        }
      }}
      {...attrs}
    >
      {cols.map((c, i) => (
        <span key={c.id} role={i === 0 ? 'rowheader' : 'gridcell'} aria-colindex={i + 1} className={c.right ? 'rk-r rk-cell' : 'rk-cell'} style={cellStyles[i]}>
          {c.cell(r, now)}
        </span>
      ))}
    </div>
  )
}) as <R>(props: {
  r: R
  cols: ColumnDef<R>[]
  cellStyles: (React.CSSProperties | undefined)[]
  rowKey: string
  index: number
  label: string
  selected: boolean
  onOpen?: (key: string) => void
  onJump: (edge: 'first' | 'last') => void
  now: number
  rowAttr?: string
  rowTestId?: string
  style?: React.CSSProperties
  highlighted?: boolean
}) => ReactNode

/**
 * A sortable grid of rows with a fixed height each. Rows are focusable: Enter
 * opens one, the arrow keys move between rows and into a row's links, and
 * Home and End jump to the ends of the page. A table longer than 50 rows is
 * paged (owner-4): the rows are sorted and filtered first, and a page is a
 * slice of them. Only the rows in view are rendered.
 */
export function DataTable<R>({
  label,
  rows,
  cols,
  rowKey,
  rowLabel,
  sort,
  onSort,
  selected = null,
  onOpen,
  compact = false,
  now,
  empty,
  rowAttr,
  rowTestId,
  rowHeight = 37,
  footer,
  pageKeys = DEFAULT_PAGE_KEYS,
  filters: own = '',
}: Props<R>) {
  const container = useRef<HTMLDivElement>(null)
  const loading = rows.length === 0 && !empty
  useLoading(loading)
  const { template, minWidth, place } = useMemo(() => gridTemplate(cols, compact), [cols, compact])
  const cellStyles = useMemo(() => cols.map((c, i) => cellStyle(c, place?.[i])), [cols, place])
  const route = useRoute()
  // The sort, the search and the page's own filters, in the address or not:
  // when one changes, the table goes back to its first page.
  const filters = `${sort.col}:${sort.dir}\n${queryOfRows.get(rows as object) ?? ''}\n${filterSignature(route.params, pageKeys, selected)}\n${own}`
  const pager = usePager(rows.length, pageKeys, filters)
  const [start, end] = pager.range
  const all = rows
  const paged = useMemo(() => (start === 0 && end === all.length ? all : all.slice(start, end)), [all, start, end])
  const windowed = paged.length > WINDOW_FROM
  const [winFirst, winLast] = useWindow(windowed ? paged.length : 0, rowHeight, container)
  const [first, last] = windowed ? [winFirst, winLast] : [0, paged.length]
  const groups = useMemo(() => {
    const out: { label: string; unit?: string; start: number; end: number; first: ColumnDef<R> }[] = []
    cols.forEach((c, i) => {
      if (!c.group) return
      const g = out[out.length - 1]
      if (g && g.label === c.group && g.end === i - 1) g.end = i
      else out.push({ label: c.group, unit: c.groupUnit, start: i, end: i, first: c })
    })
    return out
  }, [cols])
  const shown = paged.slice(first, last)
  const above = first * rowHeight
  const below = Math.max(0, paged.length - last) * rowHeight

  // Scrolls the first or last row into view, then focuses it once it is
  // rendered. The latest rows are read through a ref, so the callback is
  // stable and rows are not re-rendered for it.
  const latest = useRef({ rows: paged, rowKey, rowHeight })
  useEffect(() => {
    latest.current = { rows: paged, rowKey, rowHeight }
  })
  const jump = useCallback((edge: 'first' | 'last') => {
    const { rows, rowKey, rowHeight } = latest.current
    const el = container.current
    const row = rows[edge === 'first' ? 0 : rows.length - 1]
    if (!el || !row) return
    const key = rowKey(row)
    const index = edge === 'first' ? 0 : rows.length - 1
    const sp = scrollParent(el)
    const viewTop = sp === window ? 0 : (sp as HTMLElement).getBoundingClientRect().top
    const viewHeight = sp === window ? window.innerHeight : (sp as HTMLElement).clientHeight
    const rowTop = el.getBoundingClientRect().top + index * rowHeight - viewTop
    const by = rowTop < 0 ? rowTop - 8 : rowTop + rowHeight > viewHeight ? rowTop + rowHeight - viewHeight + 8 : 0
    if (by) sp.scrollBy({ top: by })
    const focus = (tries: number) => {
      const target = el.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`)
      if (target) target.focus()
      else if (tries > 0) requestAnimationFrame(() => focus(tries - 1))
    }
    requestAnimationFrame(() => focus(6))
  }, [])

  // A row Sherlock highlights (P6U-05): its page opened, scrolled into view
  // and marked for a few seconds, without taking focus (P6U-09).
  const hl = useSyncExternalStore(onHighlight, currentHighlight, () => null)
  const tableId = tableOfRows.get(rows as object)
  const hlIndex = highlightIndex(rows, hl, tableId, rowKey)
  const hlKey = hlIndex >= 0 ? rowKey(rows[hlIndex]!) : null
  const hlSeq = hlIndex >= 0 ? hl!.seq : 0
  useEffect(() => {
    if (!hlSeq) return
    const el = container.current
    if (!el) return
    const { rowHeight } = latest.current
    const hlPage = pageOf(hlIndex, pager.size)
    if (hlPage !== pager.page) pager.setPage(hlPage)
    const onPage = pager.size === 'all' ? hlIndex : hlIndex - (hlPage - 1) * pager.size
    const sp = scrollParent(el)
    const viewTop = sp === window ? 0 : (sp as HTMLElement).getBoundingClientRect().top
    const viewHeight = sp === window ? window.innerHeight : (sp as HTMLElement).clientHeight
    const rowTop = el.getBoundingClientRect().top + onPage * rowHeight - viewTop
    if (rowTop < 0 || rowTop + rowHeight > viewHeight) sp.scrollBy({ top: rowTop - viewHeight / 3 })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hlSeq])

  usePageTop(pager.page, () => container.current?.closest('.rk-card'))
  useOpenedRow(rows, rowKey, selected, pager)

  return (
    <div className="rk-card" style={{ overflowX: 'auto' }}>
      <div className="rk-grid" style={{ ['--cols' as string]: template, minWidth }} role="grid" aria-label={label} aria-rowcount={rows.length + 1} aria-colcount={cols.length} aria-busy={loading || undefined} data-total={rows.length}>
        {groups.length > 0 && (
          <div className="rk-ghg" aria-hidden="true">
            {groups.map((g) => (
              <span
                key={g.label}
                className="rk-thl"
                style={{
                  gridColumn: `${place?.[g.start] ?? g.start + 1} / ${(place?.[g.end] ?? g.end + 1) + 1}`,
                  fontSize: 11,
                  fontWeight: 600,
                  letterSpacing: '.05em',
                  textTransform: 'uppercase',
                  color: 'var(--fg3)',
                  borderBottom: '1px solid var(--line2)',
                  // Its line starts and ends with its columns' contents.
                  margin: `6px ${columnPads(g.first)[1]}px 0 ${columnPads(g.first)[0]}px`,
                  padding: '0 0 4px',
                }}
              >
                <Caps text={g.unit ? `${g.label} (${g.unit})` : g.label} />
              </span>
            ))}
          </div>
        )}
        <div className="rk-gh" role="row" aria-rowindex={1}>
          {cols.map((c, i) => {
            const on = c.id === sort.col
            const name = c.sortName ?? c.label.toLowerCase()
            return (
              <div key={c.id} role="columnheader" aria-colindex={i + 1} aria-sort={on ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none'} className="rk-thc" style={place && { gridColumn: place[i] }}>
                {c.head?.()}
                <button
                  className={c.right ? 'rk-th rk-r' : 'rk-th'}
                  style={headStyle(c)}
                  data-active={on}
                  data-col={c.id}
                  title={(on ? 'Sorted by ' : 'Sort by ') + name + (c.hint ? '\n\n' + c.hint : '')}
                  aria-label={`${columnNameWithUnit(c)}: ${on ? `sorted ${sort.dir === 'asc' ? 'ascending' : 'descending'}` : 'sort'}`}
                  onClick={() => onSort(c.id)}
                >
                  {c.label}
                  <span className="rk-arrow" aria-hidden="true" style={c.groupGap ? ARROW : undefined}>
                    {on ? (sort.dir === 'asc' ? '↑' : '↓') : ''}
                  </span>
                </button>
              </div>
            )
          })}
        </div>
        <div ref={container} data-testid="rows" role="rowgroup">
          {above > 0 && <div style={{ height: above }} aria-hidden="true" />}
          {shown.map((r, i) => {
            const k = rowKey(r)
            return (
              <Row<R>
                key={k}
                r={r}
                cols={cols}
                cellStyles={cellStyles}
                rowKey={k}
                index={start + first + i}
                label={rowLabel(r, selected === k)}
                selected={selected === k}
                onOpen={onOpen}
                onJump={jump}
                now={now}
                rowAttr={rowAttr}
                rowTestId={rowTestId}
                style={{ height: rowHeight }}
                highlighted={k === hlKey}
              />
            )
          })}
          {below > 0 && <div style={{ height: below }} aria-hidden="true" />}
        </div>
      </div>
      {rows.length === 0 && <p style={{ margin: 0, padding: '28px 16px', textAlign: 'center', fontSize: 12.5, color: 'var(--fg3)' }}>{empty || '\u00a0'}</p>}
      {pager.shown && <Pager label={label} total={rows.length} pager={pager} />}
      {footer}
    </div>
  )
}
