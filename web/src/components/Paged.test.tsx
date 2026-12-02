// owner-31: the tables that are not a DataTable page as one does: 50 rows a
// page, the page and size in the address, page 1 when the sort, the search
// or a filter changes, the page of a row that opens or is highlighted.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { HistoryEntry } from '../api/automation'
import type { Event } from '../api/types'
import { groupsOnPage, SECOND_PAGE_KEYS } from '../lib/pager'
import { setRouteForTests } from '../lib/router'
import { setHighlight, tableOfRows } from '../lib/tables'
import { filterSignature, keepPage } from '../lib/usePager'
import { RunsSection } from './automation/RunsSection'
import { EventsTable } from './EventsTable'
import { Paged } from './Paged'
import { SideList, type SideGroup } from './SideList'

interface R {
  name: string
}

const many = (n: number): R[] => Array.from({ length: n }, (_, i) => ({ name: `r${String(i).padStart(3, '0')}` }))

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
}

const list = (rows: R[], extra: Partial<React.ComponentProps<typeof Paged<R>>> = {}) => (
  <Paged<R> label="Things" rows={rows} rowKey={(r) => r.name} {...extra}>
    {(shown) => (
      <ul>
        {shown.map((r) => (
          <li key={r.name}>{r.name}</li>
        ))}
      </ul>
    )}
  </Paged>
)

const names = () => screen.queryAllByRole('listitem').map((e) => e.textContent)
const range = () => screen.getByTestId('pager-range').textContent
const hashParams = () => new URLSearchParams(window.location.hash.split('?')[1] ?? '')

beforeEach(() => go('#/storage'))
afterEach(() => {
  act(() => setHighlight('none', {}))
  cleanup()
})

describe('a table that is not a DataTable (owner-31)', () => {
  it('shows 50 rows a page under the shared pager, in the address, and none while it fits on one', () => {
    const r = render(list(many(120)))
    expect(names()).toHaveLength(50)
    expect(screen.getByRole('navigation', { name: 'Things: pages' })).toBeTruthy()
    fireEvent.click(screen.getByTestId('pager-last'))
    expect(range()).toBe('101–120 of 120')
    expect(names()[0]).toBe('r100')
    expect(hashParams().get('page')).toBe('3')
    fireEvent.change(screen.getByTestId('pager-size'), { target: { value: 'all' } })
    expect(names()).toHaveLength(120)
    expect(hashParams().get('size')).toBe('all')
    r.unmount()
    go('#/storage')
    render(list(many(50)))
    expect(names()).toHaveLength(50)
    expect(screen.queryByTestId('pager')).toBeNull()
  })

  it('goes back to page 1 when a filter changes, in the address or not', () => {
    go('#/storage?page=2')
    const r = render(list(many(120), { filters: 'a' }))
    expect(range()).toBe('51–100 of 120')
    r.rerender(list(many(120), { filters: 'b' }))
    expect(range()).toBe('1–50 of 120')
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('51–100 of 120')
    act(() => go('#/storage?page=2&ns=web'))
    r.rerender(list(many(120), { filters: 'b' }))
    expect(range()).toBe('1–50 of 120')
    expect(hashParams().get('ns')).toBe('web')
  })

  it('shows the page of the row that opens, once, and of one Sherlock highlights', () => {
    const rows = many(200)
    tableOfRows.set(rows, 'paged-test')
    const r = render(list(rows))
    r.rerender(list(rows, { selected: 'r130' }))
    expect(range()).toBe('101–150 of 200')
    // Paging by hand afterwards is left alone.
    fireEvent.click(screen.getByTestId('pager-first'))
    expect(range()).toBe('1–50 of 200')
    act(() => setHighlight('paged-test', rows[175]!))
    expect(range()).toBe('151–200 of 200')
  })

  it('keeps its page to itself in a drawer', () => {
    render(list(many(120), { pageKeys: null }))
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(range()).toBe('51–100 of 120')
    expect(window.location.hash).toBe('#/storage')
  })
})

describe('two tables on one page', () => {
  it('page apart, without one’s page counting as a filter of the other', () => {
    go('#/networks')
    render(
      <>
        <section data-testid="first">{list(many(120))}</section>
        <section data-testid="second">{list(many(120), { label: 'Others', pageKeys: SECOND_PAGE_KEYS.nodes })}</section>
      </>,
    )
    const ranges = () => screen.getAllByTestId('pager-range').map((e) => e.textContent)
    fireEvent.click(screen.getAllByTestId('pager-next')[0]!)
    expect(ranges()).toEqual(['51–100 of 120', '1–50 of 120'])
    fireEvent.click(screen.getAllByTestId('pager-last')[1]!)
    expect(ranges()).toEqual(['51–100 of 120', '101–120 of 120'])
    fireEvent.click(screen.getAllByTestId('pager-last')[0]!)
    expect(ranges()).toEqual(['101–120 of 120', '101–120 of 120'])
  })

  it('count no pager’s keys as filters, but a page’s own use of them', () => {
    const p = new URLSearchParams('page=2&size=100&nodepage=3&livesize=all&q=x')
    expect(filterSignature(p, { page: 'page', size: 'size' }, null)).toBe('q=x')
    expect(filterSignature(p, SECOND_PAGE_KEYS.nodes, null)).toBe('q=x')
    expect(filterSignature(p, null, null)).toBe('q=x')
    // Mycroft's wiki: ?page= is the page read, and the table's keys are its own.
    expect(filterSignature(new URLSearchParams('page=runbooks/dns&rows=2'), { page: 'rows', size: 'per' }, null)).toBe('page=runbooks/dns')
  })
})

describe('a row whose address is a path of its own', () => {
  it('keeps the table’s page and size as it opens and closes', () => {
    go('#/aiops/mycroft/fixes?page=3&size=100&q=x')
    expect(keepPage('#/aiops/mycroft/fixes/F-12')).toBe('#/aiops/mycroft/fixes/F-12?page=3&size=100')
    expect(keepPage('#/aiops/jobs/runs?by=me')).toBe('#/aiops/jobs/runs?by=me&page=3&size=100')
    go('#/aiops/mycroft/fixes')
    expect(keepPage('#/aiops/mycroft/fixes/F-12')).toBe('#/aiops/mycroft/fixes/F-12')
  })
})

describe('the tables that page now', () => {
  it('Automation’s Run history reaches its 200 runs a page at a time, from the first for each search and state', () => {
    go('#/run-history')
    const entries = Array.from({ length: 120 }, (_, i) => ({
      kind: 'run',
      state: 'succeeded',
      at: new Date(Date.UTC(2026, 10, 1) - i * 60_000).toISOString(),
      run: { id: 500 - i, script: 'patch', version: 1, cluster: 'local', fleet: 'web', by: { name: 'ann' }, state: 'succeeded', nodes: [], started: new Date(Date.UTC(2026, 10, 1) - i * 60_000).toISOString() },
    })) as unknown as HistoryEntry[]
    render(<RunsSection entries={entries} now={Date.UTC(2026, 10, 2)} onOpen={() => {}} />)
    expect(screen.getAllByTestId('run-row')).toHaveLength(50)
    fireEvent.click(screen.getByTestId('pager-last'))
    expect(screen.getAllByTestId('run-row')).toHaveLength(20)
    expect(hashParams().get('page')).toBe('3')
    fireEvent.change(screen.getByTestId('runs-state'), { target: { value: 'succeeded' } })
    expect(range()).toBe('1–50 of 120')
    fireEvent.click(screen.getByTestId('pager-next'))
    fireEvent.change(screen.getByTestId('runs-search'), { target: { value: 'ann' } })
    expect(range()).toBe('1–50 of 120')
  })

  it('a details drawer’s events are paged, its page kept out of the address', () => {
    go('#/pods?page=2')
    const events = Array.from({ length: 60 }, (_, i) => ({ type: 'Normal', reason: `Reason${i}`, message: 'm', count: 1, source: 'kubelet' })) as unknown as Event[]
    render(<EventsTable events={events} now={0} />)
    expect(screen.getAllByText(/^Reason\d+$/)).toHaveLength(50)
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(screen.getAllByText(/^Reason\d+$/)).toHaveLength(10)
    expect(window.location.hash).toBe('#/pods?page=2')
  })
})

describe('rows in groups (check-26)', () => {
  const group = (id: string, from: number, n: number) => ({ id, rows: Array.from({ length: n }, (_, i) => from + i) })
  const on = (groups: { id: string; rows: number[] }[], range: [number, number]) => groupsOnPage(groups, range).map(({ group: g, rows }) => [g.id, rows[0], rows.length])

  it('a page has each group’s rows there, again where it goes on, and an empty group where its rows would be', () => {
    const groups = [group('none0', 0, 0), group('a', 0, 60), group('none1', 60, 0), group('b', 60, 40), group('none2', 100, 0)]
    expect(on(groups, [0, 50])).toEqual([
      ['none0', undefined, 0],
      ['a', 0, 50],
    ])
    expect(on(groups, [50, 100])).toEqual([
      ['a', 50, 10],
      ['none1', undefined, 0],
      ['b', 60, 40],
      ['none2', undefined, 0],
    ])
    expect(on(groups, [0, 100])).toHaveLength(5)
    // Between two pages, it is on the second alone.
    const even = [group('a', 0, 50), group('none', 50, 0), group('b', 50, 50)]
    expect(on(even, [0, 50]).map(([id]) => id)).toEqual(['a'])
    expect(on(even, [50, 100]).map(([id]) => id)).toEqual(['none', 'b'])
    expect(on([group('none', 0, 0)], [0, 0])).toEqual([['none', undefined, 0]])
  })

  const items = (prefix: string, n: number, open = '') => Array.from({ length: n }, (_, i) => ({ key: `${prefix}${i}`, name: `${prefix}${i}`, href: `#/services?ns=${prefix}${i}`, current: open === `${prefix}${i}` }))
  const side = (groups: SideGroup[], query = '') => <SideList label="Namespaces" title="Namespaces" query={query} onQuery={() => undefined} placeholder="Filter" groups={groups} empty="None." unread={{ loaded: true }} />
  const links = () => screen.getAllByRole('link').map((a) => a.textContent)

  it('the list beside a page is paged, with its counts and All on each page, and stays as one opens', () => {
    const groups = (open = ''): SideGroup[] => [
      { title: '', items: [{ key: '*', name: 'All namespaces', href: '#/services', current: !open }] },
      { title: 'Applications', items: items('app', 70, open) },
      { title: 'Kubernetes', items: items('kube', 10, open) },
    ]
    const r = render(side(groups()))
    expect(links()).toHaveLength(51)
    expect(range()).toBe('1–50 of 80')
    expect(screen.queryByRole('heading', { name: 'Kubernetes' })).toBeNull()
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(links()[0]).toBe('All namespaces')
    expect(links()[1]).toBe('app50')
    expect(screen.getByRole('heading', { name: 'Applications' }).parentElement!.textContent).toBe('Applications70')
    // Opening one changes the address, and not the list's page.
    act(() => go('#/services?ns=kube3'))
    r.rerender(side(groups('kube3')))
    expect(range()).toBe('51–80 of 80')
    // Opened from elsewhere, its page shows.
    act(() => go('#/services?ns=app2'))
    r.rerender(side(groups('app2')))
    expect(range()).toBe('1–50 of 80')
    fireEvent.click(screen.getByTestId('pager-next'))
    r.rerender(side(groups('app2'), 'app'))
    expect(range()).toBe('1–50 of 80')
  })

  it('a list that nothing in the address filters stays where it is as the address changes', () => {
    go('#/pods')
    const r = render(list(many(120), { pageKeys: null, own: true }))
    fireEvent.click(screen.getByTestId('pager-next'))
    act(() => go('#/pods?node=n1'))
    r.rerender(list(many(120), { pageKeys: null, own: true }))
    expect(range()).toBe('51–100 of 120')
    r.rerender(list(many(120), { pageKeys: null, own: true, filters: 'a' }))
    expect(range()).toBe('1–50 of 120')
  })
})
