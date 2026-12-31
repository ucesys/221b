// What a page says when the server left out what the person may not list
// (check-21): that it is hidden, and never that there is none.
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { LiveContext, LiveStore } from '../api/live'
import type { StoragePair } from '../api/storage'
import type { AlertRow, DrainBrief, LimitsRow, NetPolBrief, PDBBrief, PodView, PolicyNSBrief, ReleaseResource, ReleaseRow, ServiceRow } from '../api/types'
import { RESOURCE_COLUMNS } from '../columns/objects'
import { COVERAGE_COLUMNS, DRAIN_COLUMNS, ISOLATION_COLUMNS, LIMITS_COLUMNS, NETPOL_COLUMNS } from '../columns/policies'
import { POD_COLUMNS } from '../columns/pods'
import { RELEASE_COLUMNS } from '../columns/releases'
import { SERVICE_COLUMNS } from '../columns/services'
import { storageColumns } from '../columns/storage'
import { findings, modelOf, openNamespaces, sectionSub } from '../lib/policies'
import { exportTable, sortRows, type ColumnDef } from '../lib/table'
import { HIDDEN_NODE, NO_NODE, nodeEntries, nodeKeysOf } from '../lib/volumes'
import { EventsTable } from './EventsTable'
import { PolicyPanel } from './PolicyPanel'

Element.prototype.scrollTo = () => {}
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const now = Date.parse('2026-12-01T12:00:00Z')
const exported = <R,>(cols: ColumnDef<R>[], r: R) => exportTable([r], cols, now).rows[0]!
const psa = { fail: 0, reasons: [] }
const ns = (name: string, o: Partial<PolicyNSBrief> = {}): PolicyNSBrief => ({
  key: `ns:${name}`,
  name,
  pods: 3,
  hostNetwork: 0,
  policies: 0,
  isolatedIn: 0,
  isolatedOut: 0,
  open: [],
  baseline: psa,
  restricted: psa,
  quotas: [],
  limitRanges: [],
  budgets: 0,
  enforce: 'baseline',
  ...o,
})
const netpol: NetPolBrief = { key: 'np:web/db', namespace: 'web', name: 'db', selector: 'app=db', ingress: true, egress: false, pods: 0 }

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

  it('says in a drawer that pods are hidden, not that there are none', async () => {
    const pdb: PDBBrief = {
      key: 'pdb:web/db',
      namespace: 'web',
      name: 'db',
      selector: 'app=db',
      rule: 'minAvailable 1',
      currentHealthy: 1,
      desiredHealthy: 1,
      expectedPods: 1,
      disruptionsAllowed: 0,
      pods: 0,
      overlap: [],
      overlaps: 0,
    }
    for (const row of [netpol, pdb]) {
      for (const hidden of [undefined, ['pods']]) {
        vi.stubGlobal('fetch', async () => Response.json({ ...row, pods: [], overlap: [], hidden }))
        render(
          <LiveContext.Provider value={new LiveStore()}>
            <PolicyPanel keyOf={row.key} m={modelOf([{ ...row, hidden }])} now={now} onClose={() => {}} onToast={() => {}} />
          </LiveContext.Provider>,
        )
        await screen.findByText(hidden ? 'Your role does not list pods here.' : /No running pod has|It selects no running pod/)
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
    const out = (p: StoragePair) =>
      exportTable(
        [p],
        storageColumns(() => undefined),
        now,
      )
    const cell = (p: StoragePair, head: string) => out(p).rows[0]![out(p).head.indexOf(head)]
    expect(out(cut).json[0]).toMatchObject({ 'Mounted by': null, Used: null })
    expect([cell(cut, 'Mounted by'), cell(cut, 'Used')]).toEqual(['hidden', 'hidden'])
    expect(out(claim).json[0]).toMatchObject({ 'Mounted by': [], Used: null })
    expect([cell(claim, 'Mounted by'), cell(claim, 'Used')]).toEqual([null, null])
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

// check-30: the names of other objects in a row.
describe('names a role does not list', () => {
  const cell = <R,>(cols: ColumnDef<R>[], id: string, r: R) => {
    cleanup()
    render(<>{cols.find((c) => c.id === id)!.cell(r, now)}</>)
    return document.body.textContent
  }
  const value = <R,>(cols: ColumnDef<R>[], id: string, r: R) =>
    cols
      .find((c) => c.id === id)!
      .export(r, now)
      .map((c) => c.cell)[0]

  it('a pod’s release', () => {
    const pod = { namespace: 'web', hidden: ['secrets'] } as PodView
    expect(cell(POD_COLUMNS, 'release', pod)).toBe('—')
    expect(screen.getByTitle(/does not list Secrets/)).toBeTruthy()
    expect(value(POD_COLUMNS, 'release', pod)).toBe('hidden')
    // One without a release has the same dash, and no such tip.
    cell(POD_COLUMNS, 'release', { ...pod, hidden: undefined })
    expect(screen.queryByTitle(/does not list/)).toBeNull()
  })
  it('a Service’s host names', () => {
    const svc = { namespace: 'web', hostnames: [] as string[], hidden: ['ingresses'] } as unknown as ServiceRow
    expect(cell(SERVICE_COLUMNS, 'hostnames', svc)).toBe('—')
    expect(screen.queryByTitle(/No Ingress publishes/)).toBeNull()
    expect(value(SERVICE_COLUMNS, 'hostnames', svc)).toBe('hidden')
  })
  it('a drain’s budgets', () => {
    const drain = { node: 'n1', budgets: ['shop/front'], hidden: ['pod disruption budgets'] } as unknown as DrainBrief
    expect(cell(DRAIN_COLUMNS, 'budgets', drain)).toBe('shop/front, hidden')
    expect(cell(DRAIN_COLUMNS, 'budgets', { ...drain, budgets: [], hidden: undefined })).toBe('none')
  })
})
