import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { fmtTs } from '../lib/format'
import { controlPlane, row } from '../test/rows'
import { columnName, defaultHidden, exportTable, gridTemplate, matchesQuery, queryWords, sortRows, visibleColumns } from '../lib/table'
import { NODE_COLUMNS, nodeTerms } from './nodes'

const GI = 1024 ** 3
const now = Date.parse('2026-10-12T12:00:00Z')

const rows = [
  controlPlane('cp-1', { cpu: { requested: 1000, limits: 0, allocatable: 4000, capacity: 4000, used: 500 } }),
  row('worker-10', { cpu: { requested: 12000, limits: 16000, allocatable: 16000, capacity: 16000, used: 9000 }, zone: 'zone-b' }),
  row('worker-2', {
    status: 'Cordoned',
    tone: 'warn',
    cordoned: true,
    warnings: 1,
    problems: [{ title: 'Cordoned', severity: 'warning', summary: '20 pods are still running on it until the node is drained.', entries: [] }],
    taints: [{ key: 'node.kubernetes.io/unschedulable', effect: 'NoSchedule' }],
  }),
  row('worker-3', {
    status: 'Not ready',
    tone: 'err',
    errors: 1,
    warnings: 1,
    problems: [
      { title: 'Not ready', severity: 'error', summary: 'The kubelet stopped posting status.', entries: [] },
      { title: 'Disk pressure', severity: 'warning', summary: 'The kubelet is evicting pods.', entries: [] },
    ],
    labels: { workload: 'analytics' },
    pods: { running: 3, capacity: 110, notReady: 2, failing: 1, starting: 1, unready: 0, completed: 4 },
    cpu: { requested: 2000, limits: 4000, allocatable: 16000, capacity: 16000, used: null },
    memory: { requested: 8 * GI, limits: 8 * GI, allocatable: 64 * GI, capacity: 64 * GI, used: null },
  }),
]

const search = (q: string) => rows.filter((r) => matchesQuery(nodeTerms(r), queryWords(q))).map((r) => r.name)
const names = (col: string, dir: 'asc' | 'desc') => sortRows(rows, NODE_COLUMNS, { col, dir }, now).map((r) => r.name)

describe('searching', () => {
  it('matches names, labels and taints, every word', () => {
    expect(search('WORKER-1')).toEqual(['worker-10'])
    expect(search('workload=analytics')).toEqual(['worker-3'])
    expect(search('unschedulable')).toEqual(['worker-2'])
    expect(search('worker zone-b')).toEqual(['worker-10'])
    expect(search('nothing-matches')).toEqual([])
    expect(search('')).toHaveLength(4)
  })
})

describe('sorting', () => {
  it('sorts names naturally', () => {
    expect(names('name', 'asc')).toEqual(['cp-1', 'worker-2', 'worker-3', 'worker-10'])
    expect(names('name', 'desc')).toEqual(['worker-10', 'worker-3', 'worker-2', 'cp-1'])
  })

  it('sorts CPU by share of allocatable, ties by name', () => {
    expect(names('cpu', 'desc')).toEqual(['worker-10', 'cp-1', 'worker-2', 'worker-3'])
  })

  it('puts problems first, by status', () => {
    expect(names('status', 'desc')[0]).toBe('worker-3')
    expect(names('status', 'desc').slice(0, 2)).toEqual(['worker-3', 'worker-2'])
  })

  it('puts tainted nodes first', () => {
    expect(names('taints', 'asc').slice(0, 2)).toEqual(['cp-1', 'worker-2'])
  })

  it('sorts roles, free resources and labels', () => {
    expect(names('role', 'asc')[0]).toBe('cp-1')
    expect(names('role', 'desc')[3]).toBe('cp-1')
    // Free CPU: cp-1 3, worker-10 4, worker-2 12, worker-3 14 cores.
    expect(names('cpuFree', 'desc')).toEqual(['worker-3', 'worker-2', 'worker-10', 'cp-1'])
    expect(names('cpuAlloc', 'asc')[0]).toBe('cp-1')
    expect(names('memFree', 'asc')[0]).toBe('cp-1')
    expect(names('labels', 'desc')[0]).toBe('worker-3')
  })

  it('does not change the input', () => {
    const before = rows.map((r) => r.name)
    sortRows(rows, NODE_COLUMNS, { col: 'cpu', dir: 'desc' }, now)
    expect(rows.map((r) => r.name)).toEqual(before)
  })
})

describe('columns and export', () => {
  const hidden = defaultHidden(NODE_COLUMNS)

  it('hides taints, zone, labels and kubelet until picked', () => {
    expect([...hidden].sort()).toEqual(['kubelet', 'labels', 'taints', 'zone'])
    expect(visibleColumns(NODE_COLUMNS, hidden, false).map((c) => c.id)).toEqual(['name', 'role', 'status', 'cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree', 'pods', 'reserved', 'age'])
  })

  it('always shows the first column and drops wide-only ones beside the panel', () => {
    const all = new Set(NODE_COLUMNS.map((c) => c.id))
    expect(visibleColumns(NODE_COLUMNS, all, false).map((c) => c.id)).toEqual(['name'])
    expect(visibleColumns(NODE_COLUMNS, new Set(), true).map((c) => c.id)).toEqual(['name', 'role', 'status', 'cpu', 'memory', 'pods'])
    expect(visibleColumns(NODE_COLUMNS, new Set(['zone']), false).map((c) => c.id)).not.toContain('zone')
  })

  it('sizes the grid from the columns', () => {
    const { template, minWidth } = gridTemplate(visibleColumns(NODE_COLUMNS, new Set(['role', 'taints', 'zone', 'labels', 'kubelet', 'reserved', 'age', 'memory', 'memAlloc', 'memFree', 'cpu', 'cpuAlloc', 'cpuFree']), false), false)
    expect(template).toBe('minmax(140px, 1.4fr) 84px 64px')
    expect(minWidth).toBe(140 + 84 + 64)
  })

  it('exports the rows and columns on screen, in screen order', () => {
    const cols = visibleColumns(NODE_COLUMNS, new Set(['taints', 'kubelet', 'reserved']), false)
    const shown = sortRows(rows, NODE_COLUMNS, { col: 'cpu', dir: 'desc' }, now)
    const sheet = exportTable(shown, cols, now)
    expect(sheet.head).toEqual([
      'Node',
      'Role',
      'Status',
      'CPU requested (cores)',
      'CPU requested %',
      'CPU in use (cores)',
      'CPU allocatable (cores)',
      'CPU free (cores)',
      'Memory requested (GiB)',
      'Memory requested %',
      'Memory in use (GiB)',
      'Memory allocatable (GiB)',
      'Memory free (GiB)',
      'Pods',
      'Pod capacity',
      'Zone',
      'Labels',
      'Joined',
    ])
    expect(sheet.rows.map((r) => r[0])).toEqual(shown.map((r) => r.name))
    expect(sheet.rows[0]).toEqual(['worker-10', 'Worker', 'Ready', 12, 75, 9, 16, 4, 16, 25, 8, 64, 48, 20, 110, 'zone-b', '', fmtTs('2026-09-01T00:00:00Z')])
    // No reading from metrics-server stays empty rather than 0.
    expect(sheet.rows[3]![5]).toBeNull()
  })

  it('exports the same columns as JSON, with lists as arrays', () => {
    const cols = visibleColumns(NODE_COLUMNS, new Set(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree', 'pods', 'zone', 'kubelet', 'reserved', 'age']), false)
    const out = exportTable(rows, cols, now).json
    expect(out.length).toBe(4)
    expect(out[0]).toEqual({ Node: 'cp-1', Role: 'Control plane', Status: 'Ready', Taints: ['node-role.kubernetes.io/control-plane:NoSchedule'], Labels: [] })
    expect(out[3]).toMatchObject({ Node: 'worker-3', Labels: ['workload=analytics'] })
    expect(JSON.parse(JSON.stringify(out))).toEqual(out)
  })
})

describe('the table fits a laptop (owner-22)', () => {
  const col = (id: string) => NODE_COLUMNS.find((c) => c.id === id)!

  it('puts Requested, Allocatable and Free under CPU and Memory, and names them in full elsewhere', () => {
    const shown = visibleColumns(NODE_COLUMNS, defaultHidden(NODE_COLUMNS), false)
    expect(shown.map((c) => (c.group ? `${c.group}/${c.label}` : c.label))).toEqual([
      'Node',
      'Role',
      'Status',
      'CPU/Requested',
      'CPU/Allocatable',
      'CPU/Free',
      'Memory/Requested',
      'Memory/Allocatable',
      'Memory/Free',
      'Pods',
      'Reserved',
      'Age',
    ])
    // Sherlock's table commands and the headings' names for screen readers.
    expect(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree'].map((id) => columnName(col(id)))).toEqual(['CPU requested', 'CPU allocatable', 'CPU free', 'Memory requested', 'Memory allocatable', 'Memory free'])
    expect(columnName({ group: 'External', label: 'IP' })).toBe('External IP')
    // The sort tooltip names them in full too.
    for (const id of ['cpu', 'cpuAlloc', 'cpuFree']) expect(col(id).sortName).toMatch(/^CPU /)
    for (const id of ['memory', 'memAlloc', 'memFree']) expect(col(id).sortName).toMatch(/^memory /)
  })

  it('asks no more width than the table has at 1280 px, in both widths of the columns', () => {
    // At 1280 px the table has 980 px: less the Fleets pane (250), the page's padding (48) and the card's border (2).
    const shown = visibleColumns(NODE_COLUMNS, defaultHidden(NODE_COLUMNS), false)
    expect(gridTemplate(shown, false).minWidth).toBeLessThanOrEqual(980)
    expect(gridTemplate(shown, true).minWidth).toBeLessThanOrEqual(980)
    // Every column but the name has a fixed width, so the sum is what the table asks.
    const fixed = shown.slice(1).map((c) => Number(/^(\d+)px$/.exec(c.width)?.[1]))
    expect(fixed.every((w) => w > 0)).toBe(true)
  })

  it('keeps Reserved narrow, cut with an ellipsis and whole in its title', () => {
    expect(col('reserved').width).toBe('90px')
    const r = row('w', { cpu: { requested: 0, limits: 0, allocatable: 3900, capacity: 4000, used: null }, memory: { requested: 0, limits: 0, allocatable: 15 * GI, capacity: 16 * GI, used: null } })
    const { container } = render(<div>{col('reserved').cell(r, now)}</div>)
    const span = container.querySelector('span')!
    expect(span.title.split('\n')[0]).toBe(span.textContent)
    expect(span.textContent).toBe('0.1 cores · 1Gi')
  })

  it('shows a requested share as its bar and percentage, the amount in the tooltip', () => {
    const r = rows.find((x) => x.name === 'worker-10')!
    const { container } = render(<div>{col('cpu').cell(r, now)}</div>)
    expect(container.textContent).toBe('75%')
    expect(container.querySelector('.rk-meter')!.getAttribute('title')).toContain('CPU requested 12 of 16 cores')
  })
})

describe('a host outside Kubernetes', () => {
  const host = row('backup-1', {
    role: 'host',
    status: 'Paired',
    labels: { role: 'backup' },
    internalIP: '10.0.0.9',
    host: { address: '10.0.0.9', port: 22, loginUser: 'root', state: 'paired', fingerprint: 'SHA256:abc' },
  })

  it('is tagged a host, and shows nothing only Kubernetes knows', () => {
    const cell = (id: string) => {
      const c = NODE_COLUMNS.find((x) => x.id === id)!
      return render(<div data-testid={`cell-${id}`}>{c.cell(host, now)}</div>).getByTestId(`cell-${id}`).textContent
    }
    expect(cell('role')).toBe('host')
    for (const id of ['cpu', 'cpuAlloc', 'memory', 'memFree', 'pods', 'reserved', 'kubelet']) expect(cell(id)).toBe('—')
    expect(cell('name')).toContain('backup-1')
    expect(nodeTerms(host).map((t) => t.text)).toContain('host')
  })

  it('exports blanks where a node has figures, and its role as Host', () => {
    const t = exportTable([host], visibleColumns(NODE_COLUMNS, defaultHidden(NODE_COLUMNS), false), now)
    const at = (head: string) => t.rows[0]![t.head.indexOf(head)]
    expect(at('Role')).toBe('Host')
    expect(at('Pods')).toBe(null)
    expect(at('CPU requested (cores)')).toBe(null)
  })

  it('sorts after the workers by role', () => {
    expect(
      sortRows([...rows, host], NODE_COLUMNS, { col: 'role', dir: 'asc' }, now)
        .map((r) => r.name)
        .at(-1),
    ).toBe('backup-1')
  })
})
