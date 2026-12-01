// The Fleets grid, a page of its nodes at a time, and of its columns where
// there are very many (check-26).
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { FleetRow, Me, NodeRow } from '../api/types'
import { setPickedNodes } from '../lib/fleets'
import { setRouteForTests, useRoute } from '../lib/router'
import { row } from '../test/rows'
import { COLUMNS_WHOLE, FleetsTab } from './FleetsTab'

const state = vi.hoisted(() => ({ nodes: [] as unknown[], fleets: [] as unknown[] }))
vi.mock('../api/live', () => ({
  useView: (view: string) => ({ rows: view === 'nodes' ? state.nodes : view === 'fleets' ? state.fleets : [], loaded: true, waiting: false, unasked: false }),
  useLiveMeta: () => ({ settings: { fleets: { local: [] } } }),
}))
vi.mock('../api/automation', async (original) => ({ ...(await original<typeof import('../api/automation')>()), fetchFleets: () => Promise.resolve({ conflicts: [] }) }))
vi.mock('../api/fleets', () => ({ saveFleets: vi.fn() }))

const stats = { nodes: 0, cpu: 0, memory: 0, cpuReq: 0, memoryReq: 0, pods: 0, cordoned: 0, errors: 0, warnings: 0 }
const name = (i: number) => `n${String(i).padStart(5, '0')}`
const fleet = (id: string, order: number, members: string[]): FleetRow => ({ key: `fleet:${id}`, kind: 'fleet', id, name: id, color: 0, labels: [`fleet=${id}`], taints: [], order, members, stats })
const none = (members: string[]): FleetRow => ({ key: 'none', kind: 'none', color: 0, labels: [], taints: [], order: 999, members, stats })

/** n nodes: the first 60 in the fleet web, the next 10 in db, none in idle, the rest in none. */
function cluster(n: number, labels: (i: number) => Record<string, string> = () => ({ zone: 'a' })) {
  const nodes: NodeRow[] = Array.from({ length: n }, (_, i) => row(name(i), { labels: labels(i) }))
  const names = nodes.map((x) => x.name)
  state.nodes = nodes
  state.fleets = [fleet('web', 0, names.slice(0, 60)), fleet('idle', 1, []), fleet('db', 2, names.slice(60, 70)), none(names.slice(70))]
}

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
}
const Page = () => {
  const route = useRoute()
  return <FleetsTab cluster={null} now={0} onToast={() => undefined} route={route} me={{ admin: true } as Me} />
}
const show = (hash = '#/fleets') => {
  go(hash)
  return render(<Page />)
}
const grid = () => screen.getByTestId('fleet-matrix')
const shown = () => [...grid().querySelectorAll('[data-node]')].map((r) => r.getAttribute('data-node'))
const groups = () => [...grid().querySelectorAll('[data-group]')].map((g) => [g.getAttribute('data-group'), g.querySelectorAll('[data-node]').length])
const rows = () => within(screen.getByRole('navigation', { name: 'Nodes against labels and taints: pages' }))
const range = () => rows().getByTestId('pager-range').textContent
const address = () => new URLSearchParams(window.location.hash.split('?')[1] ?? '')

afterEach(() => {
  cleanup()
  setPickedNodes('local', [])
  act(() => go('#/'))
})

describe('the Fleets grid is paged (check-26)', () => {
  it('50 nodes a page under their fleets, with each fleet’s whole count', () => {
    cluster(130)
    show()
    expect(range()).toBe('1–50 of 130')
    expect(groups()).toEqual([['fleet:web', 50]])
    fireEvent.click(rows().getByTestId('pager-next'))
    expect(address().get('page')).toBe('2')
    // web goes on, idle is where its nodes would be, and what is on no page before comes after.
    expect(groups()).toEqual([
      ['fleet:web', 10],
      ['fleet:idle', 0],
      ['fleet:db', 10],
      ['none', 30],
    ])
    expect(grid().querySelector('[data-group="fleet:web"]')!.textContent).toContain('60 nodes')
    fireEvent.change(rows().getByTestId('pager-size'), { target: { value: 'all' } })
    expect(shown()).toHaveLength(130)
    expect(address().get('size')).toBe('all')
  })

  it('has no pager while it fits on one page, and shows empty fleets then too', () => {
    cluster(50)
    state.fleets = [
      fleet(
        'web',
        0,
        (state.nodes as NodeRow[]).map((n) => n.name),
      ),
      fleet('idle', 1, []),
    ]
    show()
    expect(screen.queryByTestId('pager')).toBeNull()
    expect(groups()).toEqual([
      ['fleet:web', 50],
      ['fleet:idle', 0],
    ])
  })

  it('a link opens its page, also of one fleet, and a dot picked keeps it', () => {
    cluster(130)
    show('#/fleets?fleet=web&page=2')
    expect(range()).toBe('51–60 of 60')
    expect(shown()[0]).toBe(name(50))
    fireEvent.click(screen.getByRole('button', { name: `${name(50)} has zone=a` }))
    expect(address().get('pl')).toBe('zone=a')
    expect(range()).toBe('51–60 of 60')
    expect(screen.getByTestId('fleet-pickbar').textContent).toContain('Picked 60 nodes')
  })

  it('a link waits for the fleets, then opens its page of the one it names', () => {
    cluster(130)
    const fleets = state.fleets
    state.fleets = []
    const { rerender } = show('#/fleets?fleet=web&page=2')
    state.fleets = fleets
    rerender(<Page />)
    expect(address().get('page')).toBe('2')
    expect(range()).toBe('51–60 of 60')
  })

  it('the search, the sort, the grouping and the fleets go back to the first page, and search every page', () => {
    cluster(130)
    show('#/fleets?page=3')
    expect(range()).toBe('101–130 of 130')
    fireEvent.change(screen.getByTestId('fleet-filter'), { target: { value: 'n000' } })
    expect(range()).toBe('1–50 of 100')
    act(() => go('#/fleets?page=3'))
    fireEvent.click(screen.getByRole('button', { name: /^Node/ }))
    expect(range()).toBe('1–50 of 130')
    // Sorted before it is paged: the last of web comes first.
    expect(shown()[0]).toBe(name(59))
    fireEvent.click(screen.getByRole('button', { name: /^Node/ }))
    act(() => go('#/fleets?page=3'))
    fireEvent.click(screen.getByRole('button', { name: 'No grouping' }))
    expect(range()).toBe('1–50 of 130')
    act(() => go('#/fleets?page=3'))
    fireEvent.click(screen.getAllByTestId('fleet-pick')[0]!)
    expect(range()).toBe('1–50 of 60')
  })

  it('what is picked stays across pages, and the heading’s box picks, and says that it picks, every page', () => {
    cluster(130)
    show()
    fireEvent.click(within(grid()).getByRole('checkbox', { name: `Pick ${name(3)}` }))
    fireEvent.click(rows().getByTestId('pager-last'))
    expect(screen.getByTestId('fleet-nodebar').textContent).toContain('Picked 1 node')
    const all = screen.getByTestId('fleet-pick-all')
    expect(all.getAttribute('aria-label')).toBe('Pick the 130 nodes in view, on every page')
    expect(all).toHaveProperty('indeterminate', true)
    fireEvent.click(all)
    expect(screen.getByTestId('fleet-nodebar').textContent).toContain('Picked 130 nodes')
    expect(range()).toBe('101–130 of 130')
    expect(all.getAttribute('aria-label')).toBe('Unpick the 130 nodes in view, on every page')
    fireEvent.change(screen.getByTestId('fleet-filter'), { target: { value: 'n0000' } })
    expect(all.getAttribute('aria-label')).toBe('Unpick the 10 nodes in view')
    fireEvent.click(all)
    expect(screen.getByTestId('fleet-nodebar').textContent).toContain('Picked 120 nodes')
  })

  it('a live update keeps the page, and a page past the end is the last', () => {
    cluster(130)
    const { rerender } = show('#/fleets?page=3&group=none')
    cluster(131)
    rerender(<Page />)
    expect(range()).toBe('101–131 of 131')
    cluster(70)
    rerender(<Page />)
    expect(range()).toBe('51–70 of 70')
  })

  it('shows every column up to 200, and pages of 50 beyond', () => {
    cluster(60, (i) => ({ host: name(i) }))
    show()
    expect(grid().querySelectorAll('[data-col]')).toHaveLength(62)
    expect(screen.queryByTestId('fleet-columns-pager')).toBeNull()
    cleanup()
    cluster(COLUMNS_WHOLE, (i) => ({ host: name(i) }))
    show('#/fleets?page=2')
    const pager = within(screen.getByTestId('fleet-columns-pager'))
    expect(pager.getByTestId('pager-range').textContent).toBe('Columns 1–50 of 202')
    expect(grid().querySelectorAll('[data-col]')).toHaveLength(50)
    expect(grid().querySelector('[data-node]')!.querySelectorAll('.rk-mxc')).toHaveLength(50)
    fireEvent.click(pager.getByTestId('pager-last'))
    expect(pager.getByTestId('pager-range').textContent).toBe('Columns 201–202 of 202')
    expect(address().get('colpage')).toBe('5')
    // The rows' page is its own.
    expect(range()).toBe('51–100 of 200')
    fireEvent.click(rows().getByTestId('pager-prev'))
    expect(address().get('colpage')).toBe('5')
    // Another search finds other rows, with the columns where they are.
    fireEvent.change(screen.getByTestId('fleet-filter'), { target: { value: 'n0000' } })
    expect(pager.getByTestId('pager-range').textContent).toBe('Columns 201–202 of 202')
  })

  it('draws 15,000 nodes, each with a column of its own', () => {
    cluster(15_000, (i) => ({ 'kubernetes.io/hostname': name(i), zone: `z${i % 3}` }))
    show()
    expect(range()).toBe('1–50 of 15,000')
    expect(shown()).toHaveLength(50)
    expect(grid().querySelectorAll('.rk-mxc')).toHaveLength(50 * 50)
    expect(screen.getByTestId('fleet-pick-all').getAttribute('aria-label')).toBe('Pick the 15000 nodes in view, on every page')
    fireEvent.click(rows().getByTestId('pager-last'))
    expect(shown().at(-1)).toBe(name(14_999))
  })
})
