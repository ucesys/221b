// What each kind shows on the Namespaces tab (owner-47): its own columns,
// its drawer, and what is said when a person may not list what is around it.
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { ObjectDetails, ObjectRow, Related } from '../api/types'
import { columnsFor, OBJECT_COLUMNS, objectTerms, tableFor } from '../columns/objects'
import { exportTable, gridTemplate, matchesQuery, sortRows } from '../lib/table'
import { ObjectSections } from './ObjectSections'

const now = Date.parse('2026-11-30T12:00:00Z')
const row = (kind: string, extra: Partial<ObjectRow> = {}): ObjectRow => ({
  key: `${kind}/x`,
  kind,
  kindName: '',
  apiVersion: 'v1',
  name: 'x',
  namespace: 'web',
  status: 's',
  tone: 'muted',
  details: 'd',
  created: '2026-11-30T11:00:00Z',
  order: 1,
  ...extra,
})
const exported = (r: ObjectRow) => exportTable([r], columnsFor(r.kind), now).json[0]!

describe('the columns of each kind', () => {
  it('are its own, and Status and Details for the rest', () => {
    const ids = (kind: string) => columnsFor(kind).map((c) => c.id)
    expect(ids('Endpoints')).toEqual(['name', 'status', 'ips', 'ports', 'service', 'age'])
    expect(ids('EndpointSlice')).toEqual(ids('Endpoints'))
    expect(ids('NetworkPolicy')).toEqual(['name', 'selector', 'pods', 'directions', 'rules', 'blocks', 'age'])
    expect(ids('PersistentVolumeClaim')).toEqual(['name', 'status', 'size', 'used', 'class', 'modes', 'pods', 'age'])
    expect(ids('Role')).toEqual(['name', 'rules', 'grants', 'bindings', 'age'])
    expect(ids('RoleBinding')).toEqual(['name', 'role', 'subjects', 'age'])
    expect(ids('PodDisruptionBudget')).toEqual(['name', 'rule', 'status', 'healthy', 'pods', 'age'])
    expect(ids('Lease')).toEqual(['name', 'status', 'holder', 'age'])
    expect(columnsFor('ConfigMap')).toBe(OBJECT_COLUMNS)
    expect(columnsFor('constructor')).toBe(OBJECT_COLUMNS)
    expect(tableFor('ConfigMap')).toBe('namespace-objects')
    expect(tableFor('Role')).not.toBe(tableFor('RoleBinding'))
  })

  it('fit beside the list of namespaces at 1280 px', () => {
    for (const kind of ['Endpoints', 'NetworkPolicy', 'PersistentVolumeClaim', 'Role', 'RoleBinding', 'PodDisruptionBudget', 'Lease', 'Event']) expect(gridTemplate(columnsFor(kind), false).minWidth, kind).toBeLessThanOrEqual(930)
  })

  it('export, sort and find what they show', () => {
    const slice = row('EndpointSlice', { endpoints: { ips: ['10.0.0.1', '10.0.0.2'], more: 4, ports: ['http 8080/TCP'], ready: 1, total: 6, service: 'front' } })
    expect(exported(slice)).toMatchObject({ IPs: '10.0.0.1, 10.0.0.2 +4', Ports: 'http 8080/TCP', Service: 'front' })
    expect(exported(row('Endpoints', { endpoints: { ips: [], ports: [], ready: 0, total: 0 }, linked: { service: 'back' } }))).toMatchObject({ IPs: '', Service: 'back' })
    const claim = (pct: number | undefined, name: string) => row('PersistentVolumeClaim', { name, claim: { capacity: 10, modes: ['ReadWriteOnce'] }, linked: pct === undefined ? undefined : { usage: { used: pct, capacity: 100, pct } } })
    expect(exported(claim(50, 'a'))).toMatchObject({ 'Used (bytes)': 50, 'Used (%)': 50, Access: 'RWO' })
    const sorted = sortRows([claim(undefined, 'unknown'), claim(5, 'low'), claim(90, 'high')], columnsFor('PersistentVolumeClaim'), { col: 'used', dir: 'desc' }, now)
    expect(sorted.map((r) => r.name)).toEqual(['high', 'low', 'unknown'])
    expect(matchesQuery(objectTerms(row('PersistentVolumeClaim', { linked: { pods: 1, podNames: ['db-0'] } })), ['db-0'])).toBe(true)
  })

  it('tell what is hidden or unknown from none', () => {
    const policy = { selector: 'every pod', ingress: true, rules: 0, blocksIn: true }
    expect(exported(row('NetworkPolicy', { netpol: policy }))).toMatchObject({ Pods: null, Blocks: 'blocks everything in' })
    expect(exported(row('NetworkPolicy', { netpol: policy, linked: { pods: 0 } })).Pods).toBe(0)
    expect(exported(row('PersistentVolumeClaim', { linked: { pods: 0 } })).Pods).toBe('none')
    expect(exported(row('PersistentVolumeClaim')).Pods).toBe('')
    expect(exported(row('Role', { role: { rules: 1, summary: 'get on pods' } })).Bindings).toBeNull()
    const binding = { roleKind: 'Role', roleName: 'r', subjects: [] }
    expect(exported(row('RoleBinding', { binding }))['Role exists']).toBeNull()
    expect(exported(row('RoleBinding', { binding, linked: { roleExists: false } }))['Role exists']).toBe('no')
  })
})

const show = (r: ObjectRow, related: Related) => render(<ObjectSections d={{ ...r, related } as ObjectDetails} now={now} />)
const card = (name: string) => within(screen.getByRole('region', { name }))

describe('the drawer', () => {
  afterEach(cleanup)

  it('links an address to its pod and node only where the person may open them', () => {
    const at = (open: boolean) => ({ ip: open ? '10.0.0.1' : '10.0.0.2', ports: ['http 8080/TCP'], state: 'ready', kind: 'Pod', namespace: 'web', name: open ? 'mine' : 'other', node: open ? 'n1' : 'n2', open, nodeOpen: open })
    show(row('Endpoints'), { endpoints: { addresses: [at(true), at(false)], truncated: true } })
    expect(screen.getByText('Pod mine').closest('a')).not.toBeNull()
    expect(screen.getByText('n1').closest('a')).not.toBeNull()
    expect(screen.getByText('Pod other').closest('a')).toBeNull()
    expect(screen.getByText('n2').closest('a')).toBeNull()
    expect(screen.getByTestId('related-callout').textContent).toContain('at most 1,000')
  })

  it('says a policy blocks everything where no rule lets anything in', () => {
    show(row('NetworkPolicy', { status: 'in', netpol: { selector: 'every pod', ingress: true, rules: 0, blocksIn: true } }), { netpol: { in: [], out: [], pods: [] } })
    expect(card('Allowed in').getByText('Blocks everything, unless another policy allows it.')).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Allowed out' })).toBeNull()
    expect(card('Pods it applies to now').getByText('No running pod matches.')).toBeTruthy()
  })

  it('says the person may not list the pods, not that there are none', () => {
    const netpol = { selector: 'every pod', ingress: true, rules: 1 }
    const budget = { rule: 'min available 1', allowed: 0, healthy: 1, wanted: 1, expected: 1 }
    for (const [r, related, title] of [
      [row('NetworkPolicy', { netpol }), { hidden: ['pods'], netpol: { in: ['x'], out: [] } }, 'Pods it applies to now'],
      [row('PodDisruptionBudget', { budget }), { hidden: ['pods'], budget: { selector: 'app=x', drain: 'text' } }, 'Pods it covers'],
    ] as [ObjectRow, Related, string][]) {
      show(r, related)
      expect(card(title).getByText('Your role does not list pods here.')).toBeTruthy()
      expect(card(title).queryByText(/No (running )?pod|covers no/)).toBeNull()
      cleanup()
    }
  })

  it('shows a claim’s used space as used of capacity, and a dash for it and its pods without the right to list pods', () => {
    const claim = row('PersistentVolumeClaim', { claim: { modes: [] } })
    const used = () => card('Storage').getByText('Used').nextElementSibling?.textContent
    show(claim, { claim: { usage: { used: 5 * 2 ** 30, capacity: 10 * 2 ** 30, pct: 50 }, pods: [] } })
    expect(used()).toBe('5 Gi of 10 Gi (50%)'.replaceAll(' Gi', 'Gi'))
    expect(card('Pods that use it').getByText('No pod uses it now.')).toBeTruthy()
    cleanup()
    // Not known, with the right; then without it: the same words.
    show(claim, { claim: { pods: [] } })
    const unknown = used()
    cleanup()
    show(claim, { hidden: ['pods'], claim: {} })
    expect(unknown).toBe('—')
    expect(used()).toBe(unknown)
    expect(card('Pods that use it').getByText('—')).toBeTruthy()
    expect(screen.queryByText(/No pod/)).toBeNull()
    // The list's column says the same, in the export too.
    const cells = (r: ObjectRow) => [exported(r)['Used (bytes)'], exported(r)['Used (%)']]
    expect(cells(claim)).toEqual([null, null])
    expect(cells({ ...claim, linked: { pods: 0 } })).toEqual([null, null])
    expect(objectTerms(claim)).toEqual(objectTerms({ ...claim, linked: undefined }))
  })

  it('says addresses could not be read, not that there are none', () => {
    show(row('Endpoints'), { endpoints: { addresses: [], error: 'The addresses could not be read: no' } })
    expect(screen.getByTestId('addresses-error').textContent).toContain('could not be read')
    expect(screen.queryByText('It has no addresses.')).toBeNull()
  })

  it('says the same of bindings and roles', () => {
    show(row('Role', { role: { rules: 0, summary: '' } }), { hidden: ['role bindings'], rbac: { rules: [] } })
    expect(card('Granted by').getByText('Your role does not list role bindings here.')).toBeTruthy()
    expect(card('Rules').getByText('No rules: it grants nothing.')).toBeTruthy()
    cleanup()
    const binding = { roleKind: 'ClusterRole', roleName: 'wide', subjects: [] }
    show(row('RoleBinding', { binding }), { hidden: ['cluster roles'], rbac: { subjects: [{ kind: 'ServiceAccount', namespace: 'other', name: 'bot' }] } })
    expect(card('What the role allows').getByText('Your role does not list cluster roles here.')).toBeTruthy()
    expect(screen.queryByText(/does not exist/)).toBeNull()
    expect(screen.getByText('ServiceAccount other/bot').closest('a')).toBeNull()
    cleanup()
    show(row('RoleBinding', { binding }), { rbac: { roleExists: false } })
    expect(screen.getByTestId('related-callout').textContent).toContain('ClusterRole wide does not exist')
  })

  it('shows a lease’s renewal, and a node that holds it as a link where it may be opened', () => {
    const lease = { holder: 'n1', seconds: 40, renewed: '2026-11-30T11:59:50Z', transitions: 2 }
    show(row('Lease', { status: 'held' }), { lease: { ...lease, holderNode: true } })
    expect(screen.getByText('n1').closest('a')).not.toBeNull()
    expect(screen.getByRole('region', { name: 'Holder and renewal' }).textContent).toContain('40 seconds after a renewal')
    expect(screen.getByRole('region', { name: 'Holder and renewal' }).textContent).toContain('2 times')
    cleanup()
    show(row('Lease'), { lease: { transitions: 0 } })
    expect(screen.getByRole('region', { name: 'Holder and renewal' }).textContent).toContain('no duration set')
  })

  it('has no section named after its kind, which the card of facts is', () => {
    const budget = { rule: 'min available 1', allowed: 0, healthy: 1, wanted: 1, expected: 1 }
    for (const [r, related] of [
      [row('Endpoints'), { endpoints: { addresses: [], service: 's' } }],
      [row('EndpointSlice'), { endpoints: { addresses: [] } }],
      [row('NetworkPolicy', { netpol: { selector: 'x', ingress: true, egress: true, rules: 0 } }), { netpol: { in: [], out: [] } }],
      [row('PersistentVolumeClaim', { claim: { modes: [] } }), { claim: {} }],
      [row('Role', { role: { rules: 0, summary: '' } }), { rbac: {} }],
      [row('RoleBinding', { binding: { roleKind: 'Role', roleName: 'r', subjects: [] } }), { rbac: {} }],
      [row('PodDisruptionBudget', { budget }), { budget: { selector: 'x', drain: 'y' } }],
      [row('Lease'), { lease: { transitions: 0 } }],
    ] as [ObjectRow, Related][]) {
      show(r, related)
      const names = screen.getAllByRole('region').map((e) => e.getAttribute('aria-label'))
      expect(names, r.kind).not.toContain(r.kind)
      expect(new Set(names).size, r.kind).toBe(names.length)
      cleanup()
    }
  })

  it('shows nothing for a kind with nothing more', () => {
    const { container } = render(<ObjectSections d={row('ConfigMap') as ObjectDetails} now={now} />)
    expect(container.innerHTML).toBe('')
  })
})
