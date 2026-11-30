import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { fmtTs, VCPU_LEGEND } from '../lib/format'
import { controlPlane, row } from '../test/rows'
import { columnName, columnNameWithUnit, defaultHidden, exportTable, gridTemplate, matchesQuery, queryWords, sortRows, visibleColumns } from '../lib/table'
import { nodeNameWidth } from '../lib/nodes'
import { NODE_COLUMNS, nodeTerms, withNodeWidth } from './nodes'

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

  it('sorts vCPU by share of allocatable, ties by name', () => {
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
    // Free vCPU: cp-1 3, worker-10 4, worker-2 12, worker-3 14.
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
    expect(template).toBe('minmax(128px, 260px) minmax(84px, 84fr) minmax(64px, 64fr)')
    expect(minWidth).toBe(128 + 84 + 64)
  })

  it('exports the rows and columns on screen, in screen order', () => {
    const cols = visibleColumns(NODE_COLUMNS, new Set(['taints', 'kubelet', 'reserved']), false)
    const shown = sortRows(rows, NODE_COLUMNS, { col: 'cpu', dir: 'desc' }, now)
    const sheet = exportTable(shown, cols, now)
    expect(sheet.head).toEqual([
      'Node',
      'Role',
      'Status',
      'vCPU requested',
      'vCPU requested %',
      'vCPU in use',
      'vCPU allocatable',
      'vCPU free',
      'Memory requested (GB)',
      'Memory requested %',
      'Memory in use (GB)',
      'Memory allocatable (GB)',
      'Memory free (GB)',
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

  it('puts Requested, Allocatable and Free under vCPU and Memory, and names them in full elsewhere', () => {
    const shown = visibleColumns(NODE_COLUMNS, defaultHidden(NODE_COLUMNS), false)
    expect(shown.map((c) => (c.group ? `${c.group}/${c.label}` : c.label))).toEqual([
      'Node',
      'Role',
      'Status',
      'vCPU/Requested',
      'vCPU/Allocatable',
      'vCPU/Free',
      'Memory/Requested',
      'Memory/Allocatable',
      'Memory/Free',
      'Pods',
      'Reserved',
      'Age',
    ])
    // Sherlock's table commands and the headings' names for screen readers.
    expect(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree'].map((id) => columnName(col(id)))).toEqual(['vCPU requested', 'vCPU allocatable', 'vCPU free', 'Memory requested', 'Memory allocatable', 'Memory free'])
    expect(columnName({ group: 'External', label: 'IP' })).toBe('External IP')
    // The sort tooltip names them in full too.
    for (const id of ['cpu', 'cpuAlloc', 'cpuFree']) expect(col(id).sortName).toMatch(/^vCPU /)
    for (const id of ['memory', 'memAlloc', 'memFree']) expect(col(id).sortName).toMatch(/^memory /)
  })

  it('asks no more width than the table has at 1280 px, in both widths of the columns', () => {
    // At 1280 px the table has 980 px: less the Fleets pane (250), the page's padding (48) and the card's border (2).
    const shown = visibleColumns(NODE_COLUMNS, defaultHidden(NODE_COLUMNS), false)
    expect(gridTemplate(shown, false).minWidth).toBeLessThanOrEqual(980)
    expect(gridTemplate(shown, true).minWidth).toBeLessThanOrEqual(980)
    // Each track starts at the column's least width, so their sum is what the table asks.
    for (const c of shown) expect(c.width).toMatch(new RegExp(c.group ? `^${c.min}px$` : `^minmax\\(${c.min}px, `))
    // Less two scrollbars of 11 px, the page's and the pane's, as WebKit shows at that size: the Node column keeps room for a name of seven letters.
    expect(gridTemplate(shown, false).minWidth).toBeLessThanOrEqual(980 - 22 - 24)
  })

  it('keeps Reserved narrow, cut with an ellipsis and whole in its title', () => {
    expect(col('reserved').min).toBe(78)
    const r = row('w', { cpu: { requested: 0, limits: 0, allocatable: 3900, capacity: 4000, used: null }, memory: { requested: 0, limits: 0, allocatable: 15 * GI, capacity: 16 * GI, used: null } })
    const { container } = render(<div>{col('reserved').cell(r, now)}</div>)
    const span = container.querySelector('span')!
    expect(span.title.split('\n')[0]).toBe(span.textContent)
    // The cell is a flex box, which draws no ellipsis itself.
    expect([span.style.overflow, span.style.textOverflow]).toEqual(['hidden', 'ellipsis'])
    expect(span.textContent).toBe('0.1 vCPU · 1 GB')
  })
})

describe('the Node column is as wide as the names need (owner-28)', () => {
  const named = (...names: string[]) => names.map((n) => ({ name: n }))

  it('is the longest name with its box and icons, between 128 and 260 px', () => {
    expect(nodeNameWidth([])).toBe(128)
    expect(nodeNameWidth(named('a'))).toBe(128)
    expect(nodeNameWidth(named('r740b', 'rke2cp1', 'n1'))).toBe(98 + 7 * 8)
    expect(nodeNameWidth(named('ip-10-0-12-34.eu-central-1.compute.internal', 'n1'))).toBe(260)
  })

  it('never takes a wide window’s spare width: the other columns and the gaps around the groups do, the grouped columns not (owner-43)', () => {
    const cols = withNodeWidth(visibleColumns(NODE_COLUMNS, new Set(), false), 154)
    expect(cols[0]!.width).toBe('minmax(128px, 154px)')
    expect(gridTemplate(cols, true).template).toMatch(/^minmax\(120px, 154px\) /)
    for (const c of cols.slice(1)) expect(c.width).toMatch(c.group ? /^\d+px$/ : /fr\)$/)
    expect(gridTemplate(cols, false).template.match(/minmax\(\d+px, 60fr\)/g)).toHaveLength(3)
    // The columns' own definitions are as they were, and everything else of the column is kept.
    expect(NODE_COLUMNS[0]!.width).toBe('minmax(128px, 260px)')
    expect({ ...cols[0]!, width: '', compactWidth: '' }).toEqual({ ...NODE_COLUMNS[0]!, width: '', compactWidth: '' })
    expect(cols.slice(1)).toEqual(NODE_COLUMNS.slice(1))
  })

  it('has the whole name in its title', () => {
    const { container } = render(<div>{NODE_COLUMNS[0]!.cell(rows[0]!, now)}</div>)
    expect(container.querySelector('.rk-pname')!.getAttribute('title')).toBe('cp-1')
  })
})

describe('the amounts are in GB and vCPU (owner-26, owner-42)', () => {
  const col = (id: string) => NODE_COLUMNS.find((c) => c.id === id)!
  // r740b's: 88 vCPU (2 sockets × 22 cores × 2 threads) and 376.8 GB of 1024³ bytes.
  const big = row('big', {
    cpu: { requested: 66500, limits: 0, allocatable: 84000, capacity: 88000, used: 9000 },
    memory: { requested: 240.25 * GI, limits: 0, allocatable: 360.8 * GI, capacity: 376.8 * GI, used: 100 * GI },
  })
  const text = (id: string, r = big) => {
    const { container, unmount } = render(<div>{col(id).cell(r, now)}</div>)
    const out = { text: container.textContent, tip: container.querySelector('[title]')!.getAttribute('title')! }
    unmount()
    return out
  }

  it('names the units in the group headings, vCPU being its own, so the cells hold numbers only', () => {
    for (const id of ['cpu', 'cpuAlloc', 'cpuFree']) expect(columnNameWithUnit(col(id))).toMatch(/^vCPU (requested|allocatable|free)$/)
    for (const id of ['memory', 'memAlloc', 'memFree']) expect(columnNameWithUnit(col(id))).toMatch(/^Memory .* \(GB\)$/)
    expect(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree'].map((id) => text(id).text)).toEqual(['66.5', '84', '17.5', '240.3', '360.8', '120.6'])
    // Sherlock's table commands and the sort keep the names without them.
    expect(columnName(col('memory'))).toBe('Memory requested')
  })

  it('shows Requested as its bar and amount, the percentage in the tooltip', () => {
    expect(text('cpu').tip).toContain('vCPU requested 66.5 of 84 vCPU (79%); 17.5 free to schedule; in use 9 (10%)')
    expect(text('memory').tip).toContain('Memory requested 240.3 of 360.8 GB (67%); 120.6 GB free to schedule; in use 100 GB (27%)')
    const { container } = render(<div>{col('cpu').cell(big, now)}</div>)
    expect((container.querySelector('.rk-req') as HTMLElement).style.width).toBe('79.2%')
    expect(text('cpuAlloc').tip).toBe('84 vCPU allocatable to pods, of 88 on the machine')
    expect(text('memAlloc').tip).toBe('360.8 GB allocatable to pods, of 376.8 GB on the machine')
  })

  it('says nowhere on the table or in its exports threads, cores or GiB, and keeps the exported numbers', () => {
    const all = NODE_COLUMNS.map((c) => [c.label, c.group, c.groupUnit, c.sortName, c.hint].join(' ')).join(' ')
    const cells = NODE_COLUMNS.map((c) => {
      const { container, unmount } = render(<div>{c.cell(big, now)}</div>)
      const html = container.innerHTML
      unmount()
      return html
    }).join(' ')
    const sheet = exportTable([big], NODE_COLUMNS, now)
    for (const s of [all, cells, sheet.head.join(' ')]) expect(s.replaceAll(VCPU_LEGEND, '')).not.toMatch(/\b(CPUs?|cores?|threads?)\b|GiB|\dGi\b/)
    const at = (head: string) => sheet.rows[0]![sheet.head.indexOf(head)]
    expect(at('vCPU requested')).toBe(66.5)
    expect(at('vCPU reserved')).toBe(4)
    // 1024³ bytes, as before: r740b's 376.8, not the 404.6 of decimal GB.
    expect(at('Memory requested (GB)')).toBe(240.25)
    expect(at('Memory reserved (GB)')).toBe(16)
  })

  it('sorts Requested by its share of what is allocatable, not by the amount', () => {
    const small = row('small', { cpu: { requested: 3900, limits: 0, allocatable: 4000, capacity: 4000, used: null } })
    expect(sortRows([big, small], NODE_COLUMNS, { col: 'cpu', dir: 'desc' }, now).map((r) => r.name)).toEqual(['small', 'big'])
  })
})

describe('two clear groups (owner-43)', () => {
  const shown = (hidden: string[]) => visibleColumns(NODE_COLUMNS, new Set([...defaultHidden(NODE_COLUMNS), ...hidden]), false)

  it('keeps the grouped columns at the width they need, with a gap around each group, 30 px between contents at the least', () => {
    const { template, place } = gridTemplate(shown([]), false)
    // Node, Role, Status, gap, vCPU ×3, gap, Memory ×3, gap, Pods, Reserved, Age: less the 10 px after a grouped column, and the 6 px beside another.
    expect(template).toBe('minmax(128px, 260px) minmax(68px, 68fr) minmax(84px, 84fr) minmax(24px, 60fr) 78px 76px 47px minmax(20px, 60fr) 78px 76px 47px minmax(14px, 60fr) minmax(64px, 64fr) minmax(78px, 78fr) minmax(50px, 50fr)')
    expect(place).toEqual([1, 2, 3, 5, 6, 7, 9, 10, 11, 13, 14, 15])
  })

  it('lines every number up under its heading at the right', () => {
    for (const id of ['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree']) expect(NODE_COLUMNS.find((c) => c.id === id)!.right).toBe(true)
  })

  it('keeps the gaps when columns are hidden, and fits the heading over one column', () => {
    // Only Free of each group: its heading, Memory (GB), needs more than the numbers.
    const one = gridTemplate(shown(['cpu', 'cpuAlloc', 'memory', 'memAlloc']), false)
    expect(one.template).toContain('minmax(24px, 60fr) 92px minmax(20px, 60fr) 92px minmax(14px, 60fr)')
    expect(one.minWidth).toBe(128 + 68 + 84 + 24 + 92 + 20 + 92 + 14 + 64 + 78 + 50)
    // Without one group the other keeps its gaps; with all of both hidden there are none.
    expect(gridTemplate(shown(['cpu', 'cpuAlloc', 'cpuFree']), false).template.match(/60fr/g)).toHaveLength(2)
    expect(gridTemplate(shown(['cpu', 'cpuAlloc', 'cpuFree', 'memory', 'memAlloc', 'memFree']), false)).toMatchObject({ place: undefined })
    // A group at the table's end has a gap after it too, so it does not move to the edge.
    expect(gridTemplate(shown(['pods', 'reserved', 'age']), false).template).toMatch(/47px minmax\(0px, 60fr\)$/)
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
    expect(at('vCPU requested')).toBe(null)
  })

  it('sorts after the workers by role', () => {
    expect(
      sortRows([...rows, host], NODE_COLUMNS, { col: 'role', dir: 'asc' }, now)
        .map((r) => r.name)
        .at(-1),
    ).toBe('backup-1')
  })
})
