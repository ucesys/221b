// The table is an ARIA grid: rows are focusable, Enter opens one, the arrow
// keys move between rows and into a row's links, and links inside a row are
// not nested in a button (WCAG 4.1.2, checked by axe in the browser tests).
import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { columnName, type ColumnDef } from '../lib/table'
import { setRouteForTests } from '../lib/router'
import { setHighlight, tableOfRows } from '../lib/tables'
import { DataTable } from './DataTable'

interface R {
  name: string
  ns: string
}

const cols: ColumnDef<R>[] = [
  { id: 'name', label: 'Name', width: 'minmax(100px, 1fr)', min: 100, cell: (r) => <span className="rk-pname">{r.name}</span>, sortValue: (r) => r.name, export: (r) => [{ head: 'Name', cell: r.name }] },
  { id: 'ns', label: 'Namespace', width: '100px', min: 100, cell: (r) => <a href={`#/namespaces/${r.ns}`}>{r.ns}</a>, sortValue: (r) => r.ns, export: (r) => [{ head: 'Namespace', cell: r.ns }] },
]

const rows: R[] = [
  { name: 'a', ns: 'web' },
  { name: 'b', ns: 'web' },
  { name: 'c', ns: 'batch' },
]

function table(onOpen = vi.fn()) {
  const r = render(
    <DataTable<R>
      label="Things"
      rows={rows}
      cols={cols}
      rowKey={(r) => r.name}
      rowLabel={(r, open) => `${r.name}${open ? ', open' : ''}`}
      sort={{ col: 'name', dir: 'asc' }}
      onSort={() => {}}
      selected="b"
      onOpen={onOpen}
      now={0}
      empty="None"
      rowAttr="thing"
    />,
  )
  return { ...r, onOpen, row: (name: string) => r.container.querySelector<HTMLElement>(`[data-thing="${name}"]`)! }
}

afterEach(cleanup)

describe('the grid', () => {
  it('is a grid of rows and cells, with the selected row marked and the sort on the header', () => {
    const { container, getByRole } = table()
    const grid = getByRole('grid', { name: 'Things' })
    expect(grid.getAttribute('aria-rowcount')).toBe('4')
    expect(grid.getAttribute('data-total')).toBe('3')
    expect(container.querySelectorAll('[role="row"]')).toHaveLength(4)
    expect(container.querySelector('[role="columnheader"][aria-sort="ascending"]')?.textContent).toContain('Name')
    expect(container.querySelectorAll('[role="rowheader"]')).toHaveLength(3)
    expect(container.querySelectorAll('[role="gridcell"]')).toHaveLength(3)
    const b = container.querySelector('[data-thing="b"]')!
    expect(b.getAttribute('aria-selected')).toBe('true')
    expect(b.getAttribute('aria-label')).toBe('b, open')
    expect(b.getAttribute('aria-rowindex')).toBe('3')
    expect(container.querySelector('[data-thing="a"]')!.getAttribute('aria-selected')).toBe('false')
    // Rows are not buttons: a link inside one is not a nested control.
    expect(container.querySelectorAll('[role="button"]')).toHaveLength(0)
  })

  it('opens a row with Enter or a click, but not from a link inside it', () => {
    const { onOpen, row } = table()
    fireEvent.keyDown(row('a'), { key: 'Enter' })
    expect(onOpen).toHaveBeenLastCalledWith('a')
    fireEvent.click(row('c'))
    expect(onOpen).toHaveBeenLastCalledWith('c')
    fireEvent.click(row('b').querySelector('a')!)
    expect(onOpen).toHaveBeenCalledTimes(2)
  })

  it('moves between rows with the arrow keys and into a row with Right', () => {
    const { row } = table()
    row('a').focus()
    fireEvent.keyDown(row('a'), { key: 'ArrowDown' })
    expect(document.activeElement).toBe(row('b'))
    fireEvent.keyDown(row('b'), { key: 'ArrowDown' })
    expect(document.activeElement).toBe(row('c'))
    fireEvent.keyDown(row('c'), { key: 'ArrowDown' })
    expect(document.activeElement).toBe(row('c'))
    fireEvent.keyDown(row('c'), { key: 'ArrowUp' })
    expect(document.activeElement).toBe(row('b'))
    fireEvent.keyDown(row('b'), { key: 'ArrowRight' })
    const link = row('b').querySelector('a')!
    expect(document.activeElement).toBe(link)
    fireEvent.keyDown(link, { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(row('b'))
  })

  it('renders the first rows of a long table at once, also when it grows past the window threshold', () => {
    // jsdom has no layout: the window is measured as zeros, which is the case before layout in a browser.
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
        unobserve() {}
      },
    )
    const many = (n: number): R[] => Array.from({ length: n }, (_, i) => ({ name: `r${String(i).padStart(3, '0')}`, ns: 'web' }))
    const props = { label: 'Things', cols, rowKey: (r: R) => r.name, rowLabel: (r: R) => r.name, sort: { col: 'name', dir: 'asc' as const }, onSort: () => {}, now: 0, empty: 'None', rowAttr: 'thing' }
    const r = render(<DataTable<R> {...props} rows={many(150)} />)
    expect(r.container.querySelector('.rk-grid')!.getAttribute('data-total')).toBe('150')
    expect(r.container.querySelectorAll('[data-thing]').length).toBeGreaterThanOrEqual(40)
    // A table that starts short and then grows (Show all) is never blank.
    const g = render(<DataTable<R> {...props} rows={many(8)} />)
    expect(g.container.querySelectorAll('[data-thing]')).toHaveLength(8)
    g.rerender(<DataTable<R> {...props} rows={many(150)} />)
    expect(g.container.querySelector('.rk-grid')!.getAttribute('data-total')).toBe('150')
    expect(g.container.querySelectorAll('[data-thing]').length).toBeGreaterThanOrEqual(40)
  })
})

describe('grouped and tight columns (owner-22)', () => {
  it('says what a group’s numbers count in, in its heading and in the column headings’ names, not in the columns’ names (owner-26, owner-27)', () => {
    const grouped: ColumnDef<R>[] = [cols[0]!, { ...cols[1]!, id: 'req', label: 'Requested', group: 'Memory', groupUnit: 'GB' }, { ...cols[1]!, id: 'free', label: 'Free', group: 'Memory', groupUnit: 'GB' }]
    const { container } = render(<DataTable<R> label="Things" rows={rows} cols={grouped} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'name', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" />)
    expect([...container.querySelectorAll('.rk-ghg .rk-thl')].map((g) => g.textContent)).toEqual(['Memory (GB)'])
    expect(container.querySelector('.rk-gh [data-col="req"]')!.getAttribute('aria-label')).toBe('Memory requested (GB): sort')
    expect(columnName(grouped[1]!)).toBe('Memory requested')
  })

  it('pads a tight column 6 px a side, under its group, and names it in full for screen readers', () => {
    const grouped: ColumnDef<R>[] = [cols[0]!, { ...cols[1]!, id: 'req', label: 'Requested', group: 'Memory', tight: true }, { ...cols[1]!, id: 'free', label: 'Free', group: 'Memory', tight: true }]
    const { container } = render(<DataTable<R> label="Things" rows={rows} cols={grouped} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'name', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" />)
    const group = container.querySelector<HTMLElement>('.rk-ghg .rk-thl')!
    expect(group.textContent).toBe('Memory')
    expect(group.style.gridColumn).toBe('2 / 4')
    expect(group.style.margin).toBe('6px 6px 0px')
    const head = container.querySelector<HTMLElement>('.rk-gh [data-col="req"]')!
    expect(head.textContent).toContain('Requested')
    expect(head.getAttribute('aria-label')).toBe('Memory requested: sort')
    expect([head.style.paddingLeft, head.style.paddingRight]).toEqual(['6px', '6px'])
    const cells = container.querySelector('[data-thing="a"]')!.children
    expect((cells[0] as HTMLElement).style.paddingLeft).toBe('')
    expect([(cells[1] as HTMLElement).style.paddingLeft, (cells[2] as HTMLElement).style.paddingRight]).toEqual(['6px', '6px'])
  })

  it('stands a group with a gap apart: an empty grid column each side, its line and its numbers under its own columns (owner-43)', () => {
    const apart = { groupGap: 30, right: true, width: '50px', min: 50 }
    const grouped: ColumnDef<R>[] = [cols[0]!, { ...cols[1]!, ...apart, id: 'req', label: 'Requested', group: 'vCPU' }, { ...cols[1]!, ...apart, id: 'free', label: 'Free', group: 'vCPU' }, { ...cols[1]!, id: 'last' }]
    const { container } = render(<DataTable<R> label="Things" rows={rows} cols={grouped} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'req', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" />)
    const group = container.querySelector<HTMLElement>('.rk-ghg .rk-thl')!
    expect(group.textContent).toBe('vCPU')
    expect(group.style.gridColumn).toBe('3 / 5')
    expect(group.style.margin).toBe('6px 10px 0px 0px')
    expect([...container.querySelectorAll<HTMLElement>('.rk-gh > [role="columnheader"]')].map((h) => h.style.gridColumn)).toEqual(['1', '3', '4', '6'])
    const cells = [...container.querySelector('[data-thing="a"]')!.children] as HTMLElement[]
    expect(cells).toHaveLength(4)
    expect(cells.map((c) => c.style.gridColumn)).toEqual(['1', '3', '4', '6'])
    expect([cells[1]!.style.paddingLeft, cells[1]!.style.paddingRight]).toEqual(['0px', '10px'])
    // The arrow is those 10 px, sorted or not, so the heading ends where the numbers do.
    const head = container.querySelector<HTMLElement>('.rk-gh [data-col="req"]')!
    expect([head.style.paddingLeft, head.style.paddingRight, head.style.gap]).toEqual(['0px', '0px', '0px'])
    for (const id of ['req', 'free']) expect((container.querySelector(`.rk-gh [data-col="${id}"] .rk-arrow`) as HTMLElement).style.minWidth).toBe('10px')
  })

  it('is as before without a gap: no grid column for it, and no place given to a cell (Services’ External)', () => {
    const grouped: ColumnDef<R>[] = [cols[0]!, { ...cols[1]!, id: 'ip', label: 'IP', group: 'External' }]
    const { container } = render(<DataTable<R> label="Things" rows={rows} cols={grouped} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'name', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" />)
    expect((container.querySelector('.rk-gh > [role="columnheader"]') as HTMLElement).style.gridColumn).toBe('')
    expect((container.querySelector('[data-thing="a"]')!.children[1] as HTMLElement).getAttribute('style')).toBe(null)
    expect(container.querySelector<HTMLElement>('.rk-ghg .rk-thl')!.style.margin).toBe('6px 10px 0px')
  })
})

describe('a long table', () => {
  afterEach(() => vi.unstubAllGlobals())

  // Past the 900px breakpoint the pane stops scrolling and the window does.
  it('follows the scroller when it changes at a breakpoint', () => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    )
    const many = Array.from({ length: 300 }, (_, i) => ({ name: `n${i}`, ns: 'web' }))
    // Every row on one page, as before the pager (owner-4).
    window.history.replaceState(null, '', '#/pods?size=all')
    setRouteForTests('#/pods?size=all')
    const { container } = render(
      <div className="pane" style={{ overflowY: 'auto' }}>
        <div className="rk-card">
          <DataTable<R> label="Things" rows={many} cols={cols} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'name', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" rowHeight={30} />
        </div>
      </div>,
    )
    const row = (name: string) => container.querySelector(`[data-thing="${name}"]`)
    expect(row('n0')).not.toBeNull()
    expect(row('n250')).toBeNull()
    const pane = container.querySelector<HTMLElement>('.pane')!
    pane.style.overflowY = 'visible'
    fireEvent(window, new Event('resize'))
    // The window scrolled down: the table's top is far above the view.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ top: -7500 } as DOMRect)
    fireEvent.scroll(window)
    vi.restoreAllMocks()
    expect(row('n250')).not.toBeNull()
  })
})

describe('a row Sherlock highlights (P6U-05)', () => {
  afterEach(() => {
    setHighlight('none', {})
    vi.unstubAllGlobals()
  })

  // A live table's rows are new objects each time the cluster's list
  // changes; the row stays marked for its few seconds all the same.
  it('stays marked when the rows are refreshed as new objects', () => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    )
    vi.stubGlobal('scrollBy', () => {})
    const draw = (list: R[]) => <DataTable<R> label="Things" rows={list} cols={cols} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={{ col: 'name', dir: 'asc' }} onSort={() => {}} now={0} empty="None" rowAttr="thing" />
    const first = rows.map((r) => ({ ...r }))
    tableOfRows.set(first, 'things')
    const { container, rerender } = render(draw(first))
    const marked = () => [...container.querySelectorAll('[data-highlight="true"]')].map((e) => e.getAttribute('data-thing'))
    act(() => setHighlight('things', first[1]!))
    expect(marked()).toEqual(['b'])
    const refreshed = rows.map((r) => ({ ...r }))
    tableOfRows.set(refreshed, 'things')
    rerender(draw(refreshed))
    expect(marked()).toEqual(['b'])
  })
})
