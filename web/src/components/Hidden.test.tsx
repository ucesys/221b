// What a page says when the server left out what the person may not list
// (check-21): that it is hidden, and never that there is none.
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import type { StoragePair } from '../api/storage'
import type { AlertRow, LimitsRow, NetPolRow, PDBRow, PolicyNSRow, ReleaseResource, ReleaseRow } from '../api/types'
import { RESOURCE_COLUMNS } from '../columns/objects'
import { COVERAGE_COLUMNS, ISOLATION_COLUMNS, LIMITS_COLUMNS, NETPOL_COLUMNS } from '../columns/policies'
import { RELEASE_COLUMNS } from '../columns/releases'
import { findings, modelOf, openNamespaces, sectionSub } from '../lib/policies'
import { exportTable, sortRows, type ColumnDef } from '../lib/table'
import { HIDDEN_NODE, NO_NODE, nodeEntries, nodeKeysOf } from '../lib/volumes'
import { EventsTable } from './EventsTable'
import { PolicyPanel } from './PolicyPanel'

Element.prototype.scrollTo = () => {}
afterEach(cleanup)
const now = Date.parse('2026-12-01T12:00:00Z')
const exported = <R,>(cols: ColumnDef<R>[], r: R) => exportTable([r], cols, now).rows[0]!
const psa = { level: 'baseline', version: 'latest', fail: [], warnings: [] }
const ns = (name: string, o: Partial<PolicyNSRow> = {}): PolicyNSRow => ({
  key: `ns:${name}`,
  name,
  pods: 3,
  hostNetwork: 0,
  policies: 0,
  isolatedIn: 0,
  isolatedOut: 0,
  open: [],
  baseline: psa,
  restricted: { ...psa, level: 'restricted' },
  quotas: [],
  limitRanges: [],
  budgets: 0,
  enforce: 'baseline',
  ...o,
})
const netpol: NetPolRow = { key: 'np:web/db', namespace: 'web', name: 'db', selector: 'app=db', ingress: true, egress: false, pods: [] }

describe('Policies', () => {
  it('finds no namespace open whose network policies are hidden', () => {
    const shown = modelOf([ns('web')])
    const hidden = modelOf([ns('web', { hidden: ['network policies'] })])
    expect(openNamespaces(shown)).toHaveLength(1)
    expect(openNamespaces(hidden)).toHaveLength(0)
    expect(findings(hidden)).toEqual([])
    expect(sectionSub('netpol', hidden, [])).toBe('0 policies · 0 of 0 app namespaces isolated')
  })

  it('shows, exports and sorts by nothing that is hidden', () => {
    const all = ns('a', { hidden: ['network policies', 'pod disruption budgets', 'resource quotas', 'limit ranges'] })
    for (const cols of [ISOLATION_COLUMNS, COVERAGE_COLUMNS]) {
      for (const c of cols) {
        const kept = ['ns', 'hn', 'psa'].includes(c.id)
        expect(c.sortValue(all, now) === null, c.label).toBe(!kept)
        expect(
          c.export(all, now).every((x) => x.cell === 'hidden' && x.json === null),
          c.label,
        ).toBe(!kept)
        render(<>{c.cell(all, now)}</>)
        expect(screen.queryAllByText('—').length > 0, c.label).toBe(!kept)
        cleanup()
      }
    }
    expect(exported(NETPOL_COLUMNS, { ...netpol, hidden: ['pods'] })).toContain('hidden')
    expect(exported(NETPOL_COLUMNS, netpol)).not.toContain('hidden')
    const limits: LimitsRow = { key: 'limits:web/l', namespace: 'web', name: 'l', items: [], atDefaults: [] }
    expect(exported(LIMITS_COLUMNS, { ...limits, hidden: ['pods'] })).toContain('hidden')
    const rows = [ns('hid', { hidden: ['network policies'] }), ns('none'), ns('all', { isolatedIn: 3 })]
    expect(sortRows(rows, COVERAGE_COLUMNS, { col: 'np', dir: 'asc' }, now).map((r) => r.name)).toEqual(['none', 'all', 'hid'])
  })

  it('says in a drawer that pods are hidden, not that there are none', () => {
    const pdb: PDBRow = {
      key: 'pdb:web/db',
      namespace: 'web',
      name: 'db',
      selector: 'app=db',
      rule: 'minAvailable 1',
      currentHealthy: 1,
      desiredHealthy: 1,
      expectedPods: 1,
      disruptionsAllowed: 0,
      pods: [],
      overlap: [],
    }
    for (const row of [netpol, pdb]) {
      for (const hidden of [undefined, ['pods']]) {
        render(<PolicyPanel keyOf={row.key} m={modelOf([{ ...row, hidden }])} now={now} onClose={() => {}} onToast={() => {}} />)
        expect(!!screen.queryByText('Your role does not list pods here.'), `${row.key} ${hidden}`).toBe(!!hidden)
        expect(!!screen.queryByText(/No running pod has|It selects no running pod/), `${row.key} ${hidden}`).toBe(!hidden)
        cleanup()
      }
    }
  })
})

describe('other pages', () => {
  it('say of a release’s pods and objects that they are hidden', () => {
    const release = { pods: 0, podsReady: 0, podsFailed: 0, hidden: ['pods'] } as ReleaseRow
    expect(RELEASE_COLUMNS.find((c) => c.id === 'pods')!.export(release, now)).toEqual([{ head: 'Pods ready', cell: 'hidden' }])
    const status = RESOURCE_COLUMNS.find((c) => c.id === 'status')!
    const role: ReleaseResource = { kind: 'Deployment', name: 'web', namespace: 'web', status: '—', tone: 'muted', watched: true, hidden: true }
    expect([status.export(role, now)[0]!.cell, status.sortValue(role, now)]).toEqual(['hidden', null])
    render(<>{status.cell(role, now)}</>)
    expect(screen.getByTitle('Your role does not list Deployments here.')).toBeTruthy()
  })

  it('put a claim whose pods are hidden on no node and under no "Not on a node"', () => {
    const claim = { state: 'bound', namespace: 'web', claim: 'data', phase: 'Bound', tone: 'ok', class: '', created: '' } as StoragePair
    const cut = { ...claim, hidden: ['pods'] }
    expect([nodeKeysOf(claim), nodeKeysOf(cut)]).toEqual([[NO_NODE], [HIDDEN_NODE]])
    expect(nodeKeysOf({ ...cut, attached: ['n1'] })).toEqual(['n1'])
    expect(nodeEntries([cut], []).map((e) => e.label)).toEqual(['Not known'])
  })

  it('say that events are hidden, unless some are shown', () => {
    render(<EventsTable events={[]} now={now} hidden />)
    expect(screen.getByText('Your role does not list events here.')).toBeTruthy()
    expect(screen.queryByText(/No events/)).toBeNull()
    cleanup()
    render(<EventsTable events={[]} now={now} />)
    expect(screen.getByText(/No events/)).toBeTruthy()
  })

  it('say that the pods of a claim’s alert are hidden', async () => {
    const { contextOf } = await import('../lib/alerts')
    const alert = { key: 'pvc:web/data', kind: 'pvc', events: [] } as unknown as AlertRow
    expect(contextOf(alert, now)!.text).toContain('No pod uses it.')
    expect(contextOf({ ...alert, hidden: ['pods'] }, now)!.text).toContain('Your role does not list the pods that use it here.')
  })
})
