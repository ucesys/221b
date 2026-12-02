import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { NodeRow, PodRow } from '../api/types'
import { parseHash } from '../lib/router'
import { PodsTab } from './PodsTab'

// How often a node's name is read, which says whether the whole list of
// nodes is searched for each of its lines.
let reads = 0

const node = (name: string) => {
  const n = { role: 'worker', labels: {}, taints: [], cordoned: false } as unknown as NodeRow
  Object.defineProperty(n, 'name', {
    enumerable: true,
    get: () => {
      reads++
      return name
    },
  })
  return n
}
const pod = (i: number, on: string) => ({ key: `web/p${i}`, name: `p${i}`, namespace: 'web', node: on, status: 'Running', tone: 'ok', ready: 1, total: 1, restarts: 0, done: false, labels: {} }) as unknown as PodRow

const rows = vi.hoisted(() => ({ nodes: [] as unknown[], pods: [] as unknown[] }))
vi.mock('../api/live', () => ({
  useView: (view: 'nodes' | 'pods') => ({ rows: rows[view], usage: EMPTY, loaded: true, waiting: false }),
}))
const EMPTY = new Map()
// The table's own tests are in DataTable.test.tsx; its rows do not matter here.
vi.mock('./DataTable', () => ({ DataTable: () => null }))

afterEach(cleanup)

const tab = (now = 0) => <PodsTab cluster={null} now={now} onToast={() => undefined} route={parseHash('#/pods')} />

test('the node list is drawn without a search of all the nodes for each line (check-29)', () => {
  const n = 500
  rows.nodes = Array.from({ length: n }, (_, i) => node(`worker-${i}`))
  rows.pods = [pod(1, 'worker-1'), pod(2, 'worker-1'), pod(3, '')]
  reads = 0
  const { rerender } = render(tab())
  const list = screen.getByTestId('node-list')
  expect(list.querySelectorAll('input').length).toBeGreaterThan(1)
  // Sorting reads each name a few dozen times; a search for each line, n / 2 times.
  expect(reads).toBeLessThan(100 * n)
  reads = 0
  rerender(tab(60_000))
  expect(reads).toBeLessThan(10 * n)
})
