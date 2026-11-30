// owner-4: every DataTable pages its rows, 50 a page by default, with the
// page and its size in the address. Sort, search and filters apply to every
// row before paging, and Export takes every row the filters keep.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { pageParams, pageRange, parsePage, parseSize, rangeText, clampPage } from '../lib/pager'
import { setRouteForTests } from '../lib/router'
import type { ColumnDef, SortState } from '../lib/table'
import { useTable } from '../lib/useTable'
import { filterSignature } from '../lib/usePager'
import { DataTable } from './DataTable'

interface R {
  name: string
}

const cols: ColumnDef<R>[] = [{ id: 'name', label: 'Name', width: 'minmax(100px, 1fr)', min: 100, cell: (r) => r.name, sortValue: (r) => r.name, export: (r) => [{ head: 'Name', cell: r.name }] }]

const many = (n: number): R[] => Array.from({ length: n }, (_, i) => ({ name: `r${String(i).padStart(3, '0')}` }))

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
}

function grid(rows: R[], extra: Partial<React.ComponentProps<typeof DataTable<R>>> = {}, sort: SortState = { col: 'name', dir: 'asc' }) {
  return <DataTable<R> label="Things" rows={rows} cols={cols} rowKey={(r) => r.name} rowLabel={(r) => r.name} sort={sort} onSort={() => {}} now={0} empty="None" rowAttr="thing" {...extra} />
}

const names = (c: HTMLElement) => [...c.querySelectorAll('[data-thing]')].map((e) => e.getAttribute('data-thing'))
const range = () => screen.getByTestId('pager-range').textContent
const hashParams = () => new URLSearchParams(window.location.hash.split('?')[1] ?? '')

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  go('#/pods')
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('the page helpers', () => {
  it('read the address, keep the page within the pages there are, and leave the defaults out', () => {
    expect(parseSize(null)).toBe(50)
    expect(parseSize('100')).toBe(100)
    expect(parseSize('all')).toBe('all')
    expect(parseSize('75')).toBe(50)
    expect(parsePage('3')).toBe(3)
    expect(parsePage('0')).toBe(1)
    expect(parsePage('x')).toBe(1)
    expect(clampPage(9, 120, 50)).toBe(3)
    expect(pageRange(3, 120, 50)).toEqual([100, 120])
    expect(pageRange(1, 120, 'all')).toEqual([0, 120])
    expect(rangeText(1, 1234, 50)).toBe('1–50 of 1,234')
    expect(rangeText(1, 0, 50)).toBe('0 of 0')
    expect(pageParams(1, 50)).toEqual({ page: undefined, size: undefined })
    expect(pageParams(2, 'all', { page: 'rp', size: 'rs' })).toEqual({ rp: '2', rs: 'all' })
  })

  it('count the page’s own filters, but not the pager, the open row or a pane', () => {
    const p = new URLSearchParams('status=failed&page=2&size=100&open=web/a&peek=x&pod=web/b')
    expect(filterSignature(p, { page: 'page', size: 'size' }, 'web/b')).toBe('status=failed')
  })
})

describe('the pager (owner-4)', () => {
  it('shows a long table 50 rows a page, with first, previous, next and last, in the address', () => {
    const { container } = render(grid(many(120)))
    expect(range()).toBe('1–50 of 120')
    expect(names(container)).toHaveLength(50)
    expect(container.querySelector('.rk-grid')!.getAttribute('data-total')).toBe('120')
    expect(screen.getByTestId<HTMLButtonElement>('pager-first').disabled).toBe(true)
    expect(screen.getByTestId<HTMLButtonElement>('pager-prev').disabled).toBe(true)
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(hashParams().get('page')).toBe('2')
    expect(range()).toBe('51–100 of 120')
    expect(names(container)[0]).toBe('r050')
    // Rows keep their place in the whole table for assistive technology.
    expect(container.querySelector('[data-thing="r050"]')!.getAttribute('aria-rowindex')).toBe('52')
    fireEvent.click(screen.getByTestId('pager-last'))
    expect(range()).toBe('101–120 of 120')
    expect(names(container)).toHaveLength(20)
    expect(screen.getByTestId<HTMLButtonElement>('pager-next').disabled).toBe(true)
    fireEvent.click(screen.getByTestId('pager-prev'))
    expect(range()).toBe('51–100 of 120')
    fireEvent.click(screen.getByTestId('pager-first'))
    expect(range()).toBe('1–50 of 120')
    expect(hashParams().has('page')).toBe(false)
  })

  it('takes 100, 200 or all rows a page, and keeps the first row on screen in view', () => {
    const { container } = render(grid(many(450)))
    fireEvent.click(screen.getByTestId('pager-next'))
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('101–150 of 450')
    fireEvent.change(screen.getByTestId('pager-size'), { target: { value: '200' } })
    expect(hashParams().get('size')).toBe('200')
    expect(range()).toBe('1–200 of 450')
    fireEvent.change(screen.getByTestId('pager-size'), { target: { value: '100' } })
    expect(range()).toBe('1–100 of 450')
    fireEvent.change(screen.getByTestId('pager-size'), { target: { value: 'all' } })
    expect(range()).toBe('1–450 of 450')
    expect(hashParams().get('size')).toBe('all')
    // All is the windowed table of before: the first screenful is rendered.
    expect(names(container).length).toBeGreaterThanOrEqual(40)
    expect(names(container).length).toBeLessThan(450)
  })

  it('opens the page and size the address names, and shows the last page for one past the end', () => {
    go('#/pods?page=2&size=100')
    const { container, unmount } = render(grid(many(450)))
    expect(range()).toBe('101–200 of 450')
    expect(names(container)[0]).toBe('r100')
    unmount()
    go('#/pods?page=9')
    render(grid(many(120)))
    expect(range()).toBe('101–120 of 120')
    // The address is left as it was: rows that arrive later can still fill page 9.
    expect(hashParams().get('page')).toBe('9')
  })

  it('shows no pager for a table that fits on one page', () => {
    render(grid(many(50)))
    expect(screen.queryByTestId('pager')).toBeNull()
  })

  it('goes back to page 1 when the sort or a filter in the address changes, not when a row opens', () => {
    go('#/pods?page=2')
    const r = render(grid(many(120)))
    expect(range()).toBe('51–100 of 120')
    // A row opened in the address keeps the page.
    act(() => go('#/pods?page=2&open=r060'))
    r.rerender(grid(many(120), { selected: 'r060' }))
    expect(hashParams().get('page')).toBe('2')
    // A filter of the page's own: page 1.
    act(() => go('#/pods?page=2&open=r060&status=failed'))
    r.rerender(grid(many(120), { selected: 'r060' }))
    expect(hashParams().has('page')).toBe(false)
    act(() => go('#/pods?page=3&status=failed'))
    r.rerender(grid(many(120)))
    expect(range()).toBe('101–120 of 120')
    r.rerender(grid(many(120), {}, { col: 'name', dir: 'desc' }))
    expect(hashParams().has('page')).toBe(false)
  })

  it('goes back to page 1 when a filter of the page’s own that is not in the address changes (check-10)', () => {
    go('#/pods?page=2')
    const inAddress = render(grid(many(120), { filters: 'any' }))
    expect(range()).toBe('51–100 of 120')
    inAddress.rerender(grid(many(120), { filters: 'any' }))
    expect(range()).toBe('51–100 of 120')
    inAddress.rerender(grid(many(120), { filters: 'failed' }))
    expect(range()).toBe('1–50 of 120')
    expect(hashParams().has('page')).toBe(false)
    inAddress.unmount()
    // A table in a drawer, which keeps its page to itself.
    const own = render(grid(many(120), { filters: 'any', pageKeys: null }))
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('51–100 of 120')
    own.rerender(grid(many(120), { filters: 'failed', pageKeys: null }))
    expect(range()).toBe('1–50 of 120')
  })

  it('shows the page of a row opened from outside the table', () => {
    go('#/pods?open=r130')
    render(grid(many(200), { selected: 'r130' }))
    expect(hashParams().get('page')).toBe('3')
    expect(range()).toBe('101–150 of 200')
  })

  it('keeps its page to itself with no address keys, and under the keys a page names', () => {
    go('#/aiops/mycroft/wiki?page=runbooks/dns')
    const own = render(grid(many(120), { pageKeys: { page: 'rows', size: 'per' } }))
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(hashParams().get('rows')).toBe('2')
    expect(hashParams().get('page')).toBe('runbooks/dns')
    own.unmount()
    go('#/pods')
    render(grid(many(120), { pageKeys: null }))
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('51–100 of 120')
    expect(window.location.hash).toBe('#/pods')
  })
})

describe('a paged table with its search and export (owner-4)', () => {
  function Page({ rows }: { rows: R[] }) {
    const t = useTable<R>({ id: 'pager-test', columns: cols, rows, terms: (r) => [{ kind: 'name', text: r.name }], now: 0, defaultSort: { col: 'name', dir: 'asc' } })
    return (
      <>
        <input data-testid="q" value={t.query} onChange={(e) => t.setQuery(e.target.value)} />
        <button data-testid="csv" onClick={() => t.exportRows('csv', undefined, 'things', () => {})} />
        {grid(t.shown, {}, t.sort)}
      </>
    )
  }

  it('searches every row before paging, goes back to page 1 on a new search, and exports every row it keeps', async () => {
    const blobs: Blob[] = []
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: (b: Blob) => (blobs.push(b), 'blob:x'), revokeObjectURL: () => {} }))
    const { container } = render(<Page rows={many(300)} />)
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('51–100 of 300')
    // r1xx: 100 rows, from the second page of the whole table and the ones after it.
    fireEvent.change(screen.getByTestId('q'), { target: { value: 'r1' } })
    expect(range()).toBe('1–50 of 100')
    expect(names(container)[0]).toBe('r100')
    fireEvent.click(screen.getByTestId('csv'))
    const csv = await blobs[0]!.text()
    expect(csv.trim().split(/\r?\n/)).toHaveLength(101)
  })
})
