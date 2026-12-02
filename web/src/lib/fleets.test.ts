import { describe, expect, it } from 'vitest'
import {
  capText,
  fixCommand,
  fleetOf,
  has,
  joinCommands,
  joinNotes,
  labelValueOf,
  leaveCommands,
  leaveNotes,
  managedKey,
  matching,
  metaText,
  missing,
  mxColumns,
  mxHas,
  newId,
  nextColor,
  nodeChange,
  NODES_PER_LINE,
  ownLabels,
  parseReq,
  reqText,
  reservedGroups,
  reservedLine,
  rowsOf,
  selectorText,
  suggestions,
  TOPOLOGY_LABELS,
  topologyNotes,
  withLabel,
} from './fleets'
import type { Fleet, FleetRow, NodeRow } from '../api/types'
import { row } from '../test/rows'

const fleet = (id: string, color = 0): Fleet => ({ id, name: id, color, labels: [], taints: [] })
const gpu = { labels: ['pool=gpu'], taints: ['nvidia.com/gpu=true:NoSchedule'] }

describe('fleets', () => {
  it('says what a fleet keeps from pods, and which nodes differ', () => {
    const GI = 1024 ** 3
    const node = (name: string, held: number): NodeRow => {
      const r = row(name)
      return { ...r, memory: { ...r.memory, capacity: 64 * GI, allocatable: 64 * GI - held }, cpu: { ...r.cpu, capacity: 8000, allocatable: 8000 } }
    }
    const byName = new Map([node('a', 16 * GI), node('b', 16 * GI), node('c', 0)].map((n) => [n.name, n]))
    expect(reservedLine(reservedGroups(['a', 'b'], byName))).toBe('Reserved 16Gi per node')
    expect(reservedLine(reservedGroups(['c'], byName))).toBe('Nothing reserved')
    expect(reservedGroups(['c', 'a', 'b'], byName)).toEqual([
      { text: '16Gi', nodes: ['a', 'b'] },
      { text: 'none', nodes: ['c'] },
    ])
    expect(reservedLine(reservedGroups(['a', 'c'], byName))).toBe('Reserved differs: 2 settings')
    expect(reservedLine(reservedGroups(['gone'], byName))).toBe('')
  })

  it('takes a node with every label and taint, and nothing less', () => {
    const taint = { key: 'nvidia.com/gpu', value: 'true', effect: 'NoSchedule' }
    expect(has(gpu, { labels: { pool: 'gpu', zone: 'a' }, taints: [taint] })).toBe(true)
    expect(has(gpu, { labels: { pool: 'gpu' }, taints: [] })).toBe(false)
    expect(has(gpu, { labels: { pool: 'cpu' }, taints: [taint] })).toBe(false)
    // "key=" asks for the key with an empty value, not for any value.
    expect(has({ labels: ['edge='], taints: [] }, { labels: { edge: '' }, taints: [] })).toBe(true)
    expect(has({ labels: ['edge='], taints: [] }, { labels: { edge: 'x' }, taints: [] })).toBe(false)
  })

  it('says what a node lacks and the command that would give it', () => {
    const m = missing(gpu, { labels: { pool: 'cpu' }, taints: [] })
    expect(m.map((x) => x.id)).toEqual(['pool=gpu', 'nvidia.com/gpu=true:NoSchedule'])
    expect(m[0]!.conflict).toBe('cpu')
    expect(fixCommand('w1', m[0]!)).toBe('kubectl label nodes w1 pool=gpu --overwrite')
    expect(fixCommand('w1', m[1]!)).toBe('kubectl taint nodes w1 nvidia.com/gpu=true:NoSchedule --overwrite')
    expect(fixCommand('w1', missing({ labels: ['pool=gpu'], taints: [] }, { labels: {}, taints: [] })[0]!)).toBe('kubectl label nodes w1 pool=gpu')
  })

  it('takes a list’s nodes by name, whatever their labels', () => {
    const list: Fleet = { id: 'batch', name: 'Batch', color: 0, labels: [], taints: [], kind: 'nodes', nodes: ['w1', 'w3'] }
    expect(has(list, { name: 'w1', labels: {}, taints: [] })).toBe(true)
    expect(has(list, { name: 'w2', labels: { pool: 'gpu' }, taints: [] })).toBe(false)
    expect(reqText(list)).toBe('a list of 2 nodes')
    const row: FleetRow = {
      key: 'fleet:batch',
      kind: 'fleet',
      id: 'batch',
      name: 'Batch',
      color: 0,
      labels: [],
      taints: [],
      by: 'nodes',
      listed: ['w1', 'gone'],
      order: 0,
      members: ['w1'],
      stats: { nodes: 1, cpu: 0, memory: 0, cpuReq: 0, memoryReq: 0, pods: 0, cordoned: 0, errors: 0, warnings: 0 },
    }
    expect(fleetOf(row)).toMatchObject({ kind: 'nodes', nodes: ['w1', 'gone'] })
  })

  it('brings picked nodes into a fleet and out of it with one command per label and taint', () => {
    const t = { key: 'nvidia.com/gpu', value: 'true', effect: 'NoSchedule' }
    const w1 = { name: 'w1', labels: { pool: 'cpu' }, taints: [] }
    const w2 = { name: 'w2', labels: {}, taints: [] }
    const w3 = { name: 'w3', labels: { pool: 'gpu' }, taints: [t] }
    expect(joinCommands(gpu, [w1, w2, w3])).toEqual(['kubectl label nodes w1 w2 pool=gpu --overwrite', 'kubectl taint nodes w1 w2 nvidia.com/gpu=true:NoSchedule'])
    expect(joinCommands(gpu, [w3])).toEqual([])
    // Another value of the same taint is replaced.
    expect(joinCommands(gpu, [{ name: 'w4', labels: { pool: 'gpu' }, taints: [{ ...t, value: 'false' }] }])).toEqual(['kubectl taint nodes w4 nvidia.com/gpu=true:NoSchedule --overwrite'])
    expect(leaveCommands(gpu, [w1, w3])).toEqual(['kubectl label nodes w3 pool-', 'kubectl taint nodes w3 nvidia.com/gpu:NoSchedule-'])
  })

  it('says what else changes: fleets the nodes leave, taints that keep pods off', () => {
    const row = (id: string, labels: string[], members: string[]): FleetRow => ({
      key: id,
      kind: 'fleet',
      id,
      name: id,
      color: 0,
      labels,
      taints: [],
      order: 0,
      members,
      stats: { nodes: 0, cpu: 0, memory: 0, cpuReq: 0, memoryReq: 0, pods: 0, cordoned: 0, errors: 0, warnings: 0 },
    })
    const rows = [row('gpu', ['pool=gpu'], []), row('cpu', ['pool=cpu'], ['w1']), row('big', ['pool=gpu', 'size=l'], ['w3'])]
    const notes = joinNotes({ id: 'gpu', ...gpu }, [{ name: 'w1', labels: { pool: 'cpu' }, taints: [] }], rows)
    expect(notes[0]).toBe('w1: pool changes from cpu to gpu, so it leaves cpu.')
    expect(notes[1]).toContain('new pods that do not tolerate it are not scheduled')
    expect(leaveNotes({ id: 'gpu', ...gpu }, [{ name: 'w3' }], rows)[0]).toBe('big needs some of the same labels or taints, so the node leaves it too.')
    expect(leaveNotes({ id: 'cp', labels: ['node-role.kubernetes.io/control-plane='], taints: [] }, [{ name: 'w3' }], rows)[0]).toContain('the kubelet can put it back')
  })

  it('finds the labels only the picked nodes have, and names a label value after a fleet', () => {
    const all = [
      { name: 'a', labels: { pool: 'db', zone: '1', 'kubernetes.io/hostname': 'a' } },
      { name: 'b', labels: { pool: 'db', zone: '1', 'kubernetes.io/hostname': 'b' } },
      { name: 'c', labels: { pool: 'web', zone: '1', 'kubernetes.io/hostname': 'c' } },
    ]
    expect(ownLabels(all.slice(0, 2), all)).toEqual(['pool=db'])
    // One node: its hostname is its own, after any other.
    expect(ownLabels([all[2]!], all)).toEqual(['pool=web', 'kubernetes.io/hostname=c'])
    expect(ownLabels(all, all)).toEqual(['zone=1'])
    expect(labelValueOf('GPU nodes (A100)!')).toBe('gpu-nodes-a100')
    expect(labelValueOf('***')).toBe('fleet')
  })

  // web-lib#13: k3s and RKE2 set node-role labels to "true", kubeadm to "".
  it('picks the role value the nodes carry, so a role column selects them', () => {
    const cp = (name: string, v: string): NodeRow => ({ ...row(name), labels: { 'node-role.kubernetes.io/control-plane': v } })
    const rke2 = [cp('cp-1', 'true'), cp('cp-2', 'true'), row('w-1')]
    const roles = mxColumns(rke2).filter((c) => c.kind === 'r')
    const control = roles.find((c) => c.key === 'node-role.kubernetes.io/control-plane')!
    expect(control.fx).toBe('node-role.kubernetes.io/control-plane=true')
    expect(control.main).toBe('Control plane')
    expect(rke2.filter((n) => mxHas(n, control)).map((n) => n.name)).toEqual(['cp-1', 'cp-2'])
    // A fleet saved from the pick takes them, as the server's membership does.
    expect(rke2.filter((n) => has({ labels: [control.fx], taints: [] }, n)).map((n) => n.name)).toEqual(['cp-1', 'cp-2'])
    // Nodes of both kinds: one column per value.
    const mixed = mxColumns([cp('a', ''), cp('b', 'true')]).filter((c) => c.key === 'node-role.kubernetes.io/control-plane')
    expect(mixed.map((c) => [c.fx, c.main])).toEqual([
      ['node-role.kubernetes.io/control-plane=', 'Control plane'],
      ['node-role.kubernetes.io/control-plane=true', 'Control plane (true)'],
    ])
    // No node with the role: the column stays, for the empty value.
    expect(mxColumns([row('w-1')]).find((c) => c.key === 'node-role.kubernetes.io/worker')!.fx).toBe('node-role.kubernetes.io/worker=')
  })

  it('writes a selector that asks for an empty value as k=, not a bare key (web-lib-cut-23)', () => {
    expect(selectorText(['node-role.kubernetes.io/control-plane=', 'pool=gpu'])).toBe('node-role.kubernetes.io/control-plane=,pool=gpu')
    expect(selectorText(['zone=a', 'zone=b'])).toBe('zone in (a,b)')
  })

  it('reads typed requirements', () => {
    expect(parseReq('pool=gpu')).toEqual({ label: 'pool=gpu' })
    expect(parseReq(' edge ')).toEqual({ label: 'edge=' })
    expect(parseReq('nvidia.com/gpu=true:NoSchedule')).toEqual({ taint: 'nvidia.com/gpu=true:NoSchedule' })
    expect(parseReq('dedicated:NoExecute')).toEqual({ taint: 'dedicated:NoExecute' })
    expect(parseReq('=gpu').error).toBeTruthy()
    expect(parseReq('pool=g pu').error).toBeTruthy()
    expect(parseReq('pool=gpu:Sometimes').error).toMatch(/NoSchedule, PreferNoSchedule or NoExecute/)
    expect(parseReq('-pool=gpu').error).toMatch(/valid label or taint key/)
  })

  it('keeps one value per label key', () => {
    expect(withLabel(['pool=cpu', 'zone=a'], 'pool=gpu')).toEqual(['zone=a', 'pool=gpu'])
  })

  it('names new fleets uniquely and picks unused colours', () => {
    expect(newId('GPU workers!', [])).toBe('gpu-workers')
    expect(newId('GPU workers', [fleet('gpu-workers')])).toBe('gpu-workers-2')
    expect(newId('***', [])).toBe('fleet')
    expect(nextColor([fleet('a', 0), fleet('b', 1)])).toBe(2)
    expect(reqText(gpu)).toContain('taint nvidia.com/gpu=true:NoSchedule')
  })

  it('puts a label or taint on a fleet’s nodes, or takes it off, from checked fields only (owner-11)', () => {
    const t = { key: 'dedicated', value: 'db', effect: 'NoSchedule' }
    const ns = [
      { name: 'w1', labels: { tier: 'db', pool: 'cpu' }, taints: [t] },
      { name: 'w2', labels: { tier: 'db' }, taints: [] },
      { name: 'h1', labels: { tier: 'db' }, taints: [], host: {} },
    ] as unknown as NodeRow[]
    // The nodes that lack it, named; a node with another value is overwritten; hosts are left out.
    const add = nodeChange('add', 'l', 'pool=gpu', 'f', ns, [])
    expect(add).toMatchObject({ nodes: ['w1', 'w2'], hosts: ['h1'], commands: ['kubectl label nodes w1 w2 pool=gpu --overwrite'] })
    expect(add.refused).toBeUndefined()
    expect(nodeChange('add', 'l', 'tier=db', 'f', ns, []).commands).toEqual([])
    expect(nodeChange('remove', 'l', 'pool=cpu', 'f', ns, [])).toMatchObject({ nodes: ['w1'], commands: ['kubectl label nodes w1 pool-'] })
    expect(nodeChange('add', 't', 'dedicated=db:NoSchedule', 'f', ns, []).commands).toEqual(['kubectl taint nodes w2 dedicated=db:NoSchedule'])
    expect(nodeChange('remove', 't', 'dedicated=db:NoSchedule', 'f', ns, []).commands).toEqual(['kubectl taint nodes w1 dedicated:NoSchedule-'])
    expect(nodeChange('add', 't', 'x=y:NoExecute', 'f', ns, []).notes.join(' ')).toContain('evicts the pods')
    // The other fleets a node leaves are named.
    const rows = rowsOf([{ id: 'cpu', name: 'CPU', color: 0, labels: ['pool=cpu'], taints: [] }], ns)
    expect(rows[0]!.members).toEqual(['w1'])
    expect(nodeChange('add', 'l', 'pool=gpu', 'f', ns, rows).notes[0]).toBe('w1: pool changes from cpu to gpu, so it leaves CPU.')
    // Refused: what Kubernetes manages, and what it would not take.
    for (const [kind, id] of [
      ['l', 'kubernetes.io/hostname=w9'],
      ['l', 'kubernetes.io/os=linux'],
      ['l', 'node.kubernetes.io/instance-type=big'],
      ['l', 'topology.k8s.io/zone=a'],
      ['t', 'node.kubernetes.io/unschedulable:NoSchedule'],
      ['l', 'bad key=x'],
      ['l', 'k=a b'],
      ['l', 'k=' + 'v'.repeat(64)],
      ['t', 'k=v:Sometimes'],
    ] as const) {
      const c = nodeChange('add', kind, id, 'f', ns, [])
      expect(c.refused, id).toBeTruthy()
      expect(c.commands, id).toEqual([])
    }
    // A host row known by its role alone is left out too (owner-17).
    expect(nodeChange('add', 'l', 'pool=gpu', 'f', [{ name: 'h2', role: 'host', labels: {}, taints: [] }] as unknown as NodeRow[], [])).toMatchObject({ hosts: ['h2'], commands: [] })
    expect(managedKey('kubernetes.io/arch')).toContain('Kubernetes manages')
  })

  it('refuses the keys Watson refuses: the table of TestManagedLabelIsTheFleetEditorsRule (owner-34)', () => {
    const managed: Record<string, boolean> = {
      team: false,
      'example.com/kubernetes.io': false,
      'notkubernetes.io/x': false,
      'node-role.kubernetes.io/worker': false,
      'topology.kubernetes.io/zone': false,
      'topology.kubernetes.io/region': false,
      'topology.kubernetes.io/zones': true,
      'topology.kubernetes.io/rack': true,
      'topology.k8s.io/zone': true,
      'x.topology.kubernetes.io/zone': true,
      'failure-domain.beta.kubernetes.io/zone': true,
      'failure-domain.beta.kubernetes.io/region': true,
      'kubernetes.io/hostname': true,
      'kubernetes.io/arch': true,
      'node.kubernetes.io/instance-type': true,
      'k8s.io/x': true,
    }
    for (const [key, want] of Object.entries(managed)) expect(!!managedKey(key), key).toBe(want)
    // Their taints are still refused.
    for (const key of TOPOLOGY_LABELS) expect(managedKey(key, 'taint'), key).toContain('a taint Kubernetes manages')
  })

  it('sets, changes and removes a zone or region, and warns what that can do (owner-34)', () => {
    const ns = [
      { name: 'w1', labels: { 'topology.kubernetes.io/zone': 'a' }, taints: [] },
      { name: 'w2', labels: {}, taints: [] },
    ] as unknown as NodeRow[]
    const zone = 'Changing topology.kubernetes.io/zone can change where new pods run, and volumes tied to a zone may stop matching their node.'
    const add = nodeChange('add', 'l', 'topology.kubernetes.io/zone=b', 'f', ns, [])
    expect(add.refused).toBeUndefined()
    expect(add.nodes).toEqual(['w1', 'w2'])
    expect(add.notes).toContain(zone)
    const off = nodeChange('remove', 'l', 'topology.kubernetes.io/zone=a', 'f', ns, [])
    expect(off.commands).toEqual(['kubectl label nodes w1 topology.kubernetes.io/zone-'])
    expect(off.notes).toContain(zone)
    expect(nodeChange('add', 'l', 'topology.kubernetes.io/region=r', 'f', ns, []).notes).toContain(zone.replace('/zone', '/region').replace('a zone', 'a region'))
    // Nothing changes, or another label: no warning.
    expect(nodeChange('add', 'l', 'topology.kubernetes.io/zone=a', 'f', [ns[0]!], []).notes).toEqual([])
    expect(topologyNotes(['zone=a', 'x.topology.kubernetes.io/zone=a'])).toEqual([])
    expect(nodeChange('add', 't', 'topology.kubernetes.io/zone=a:NoSchedule', 'f', ns, []).refused).toBeTruthy()
  })

  it('names at most 50 nodes a line, more lines after (owner-11)', () => {
    const ns = Array.from({ length: 2 * NODES_PER_LINE + 1 }, (_, i) => ({ name: `n${i}`, labels: {}, taints: [] }))
    const lines = nodeChange('add', 'l', 'pool=gpu', 'f', ns, []).commands
    expect(lines.map((l) => l.split(' ').length - 4)).toEqual([50, 50, 1])
    expect(lines[2]).toBe('kubectl label nodes n100 pool=gpu')
    expect(nodeChange('remove', 'l', 'pool=gpu', 'f', ns, []).commands).toEqual([])
  })

  it('suggests the cluster’s labels and taints with their nodes, not those in the filter, and the hostname only when typed (owner-11)', () => {
    const ns = [
      { name: 'a', labels: { 'kubernetes.io/hostname': 'a', pool: 'gpu' }, taints: [{ key: 'd', value: '', effect: 'NoExecute' }] },
      { name: 'b', labels: { 'kubernetes.io/hostname': 'b', pool: 'gpu' }, taints: [] },
    ] as unknown as NodeRow[]
    const ls = suggestions('l', ns)
    expect(ls.find((s) => s.id === 'pool=gpu')!.nodes).toEqual(['a', 'b'])
    expect(matching(ls, '', []).map((s) => s.id)).toEqual(['pool=gpu'])
    expect(matching(ls, 'host', []).map((s) => s.id)).toEqual(['kubernetes.io/hostname=a', 'kubernetes.io/hostname=b'])
    expect(matching(ls, 'pool', ['pool=gpu'])).toEqual([])
    expect(suggestions('t', ns)).toEqual([{ id: 'd:NoExecute', text: 'd', effect: 'NoExecute', nodes: ['a'] }])
  })
})

describe('capacity (owner-42)', () => {
  const stats = { nodes: 3, cpu: 96000, memory: 376.8 * 1024 ** 3, cpuReq: 71000, memoryReq: 241 * 1024 ** 3, pods: 20, cordoned: 0, errors: 0, warnings: 0 }

  it('is in vCPU', () => {
    expect(metaText(stats)).toBe('96 vCPU · 376.8Gi · 74% of vCPU and 64% of memory requested · 20 pods')
    expect(capText(stats)).toMatchObject({ text: '96 vCPU · 74% requested', tip: '71 of 96 vCPU requested' })
  })
})
