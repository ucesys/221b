// The Alerts cards and Access' identities, a page at a time (check-26).
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AlertRow } from '../api/types'
import { setRouteForTests, useRoute } from '../lib/router'
import { AccessTab } from './AccessTab'
import { AlertsTab } from './AlertsTab'

const state = vi.hoisted(() => ({ alerts: [] as unknown[], access: [] as unknown[] }))
const view = (name: string | null) => ({ rows: name === 'access' ? state.access : [], usage: new Map(), version: 1, loaded: true, waiting: false, unasked: false })
vi.mock('../api/acks', () => ({ useAlerts: () => ({ rows: state.alerts, loaded: true }), acknowledge: vi.fn() }))
vi.mock('../api/live', async (original) => ({ ...(await original<typeof import('../api/live')>()), useView: (name: string | null) => view(name), useLiveMeta: () => ({ settings: {} }) }))
vi.mock('./aiops/AlertReports', () => ({ AlertAckTag: () => null, AlertReports: () => null }))
vi.mock('./Sherlock', async (original) => ({ ...(await original<typeof import('./Sherlock')>()), AskSherlock: () => null }))

const alert = (kind: string, name: string, over: object = {}) =>
  ({ key: `${kind}:${name}`, kind, severity: 'warning', name, status: 'Failing', statusTone: 'warn', role: 'worker', since: '2026-12-01T00:00:00Z', events: [], ...over }) as unknown as AlertRow
const pod = (node: string, i: number) => alert('pod', `web-${String(i).padStart(3, '0')}`, { namespace: 'web', node })

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
}
const Alerts = () => <AlertsTab cluster={null} now={Date.parse('2026-12-01T01:00:00Z')} onToast={() => undefined} route={useRoute()} />
const groups = () =>
  screen.getAllByTestId('alert-group').map((g) => [
    g.dataset.node,
    within(g)
      .queryAllByTestId('alert-node-pods')
      .flatMap((e) => [...e.children]).length,
  ])
const range = () => screen.getByTestId('pager-range').textContent

afterEach(() => {
  cleanup()
  state.alerts = []
  state.access = []
  act(() => go('#/'))
})

describe('the Alerts cards are paged (check-26)', () => {
  it('under their nodes, which are named again where their pods go on, with the sections after them', () => {
    state.alerts = [alert('node', 'n1'), ...Array.from({ length: 70 }, (_, i) => pod('n1', i)), ...Array.from({ length: 5 }, (_, i) => pod('n2', 100 + i)), alert('pvc', 'data', { namespace: 'web' })]
    go('#/alerts')
    render(<Alerts />)
    expect(range()).toBe('1–50 of 77')
    // The node's own card, and 49 of its pods.
    expect(groups()).toEqual([['n1', 49]])
    expect(screen.queryByTestId('alert-section-volumes')).toBeNull()
    fireEvent.click(screen.getByTestId('pager-next'))
    expect(groups()).toEqual([
      ['n1', 21],
      ['n2', 5],
    ])
    expect(screen.getByTestId('alert-section-nodes').textContent).toContain('2 nodes')
    expect(screen.getByTestId('alert-section-volumes')).toBeTruthy()
    // A details pane over it keeps the page; another kind starts again.
    act(() => go('#/alerts?page=2&peek=node:n1'))
    expect(range()).toBe('51–77 of 77')
    fireEvent.click(screen.getByRole('button', { name: 'By kind' }))
    expect(range()).toBe('1–50 of 77')
    expect(within(screen.getByTestId('alert-section-pods')).getByRole('heading', { name: 'Pods' }).parentElement!.textContent).toBe('Pods75')
  })

  it('says that there are none, on one page, as before', () => {
    go('#/alerts')
    render(<Alerts />)
    expect(screen.getAllByTestId('alert-empty').map((e) => e.textContent)).toEqual(['No node or pod problems right now.', 'No volume problems right now.'])
    fireEvent.click(screen.getByRole('button', { name: 'By kind' }))
    expect(screen.getAllByTestId('alert-empty')).toHaveLength(4)
    expect(screen.queryByTestId('pager')).toBeNull()
  })
})

describe('Access’ identities are paged (check-26)', () => {
  it('with each kind’s whole count, staying where they are as one opens', () => {
    const subjects = Array.from({ length: 120 }, (_, i) => ({ kind: 'User', name: `user${String(i).padStart(3, '0')}` }))
    state.access = [{ key: 'binding:ClusterRoleBinding/all', kind: 'ClusterRoleBinding', name: 'all', roleKind: 'ClusterRole', roleName: 'view', subjects, findings: [], source: { kind: 'manual' } }]
    go('#/access')
    const Access = () => <AccessTab cluster={null} now={0} onToast={() => undefined} route={useRoute()} />
    render(<Access />)
    const aside = within(screen.getByTestId('access-aside'))
    const users = () => [...screen.getByTestId('access-aside').querySelectorAll('[data-identity]')]
    expect(users()).toHaveLength(50)
    expect(aside.getByRole('heading', { name: 'Users' }).parentElement!.textContent).toBe('Users120')
    fireEvent.click(aside.getByTestId('pager-last'))
    expect(users()[0]!.getAttribute('data-identity')).toBe('User:user100')
    act(() => go('#/access?id=User:user110'))
    expect(aside.getByTestId('pager-range').textContent).toBe('101–120 of 120')
    fireEvent.change(aside.getByTestId('access-search'), { target: { value: 'user00' } })
    expect(users()).toHaveLength(10)
  })
})
