// Kubernetes could not be asked what the person may see (check-28): the
// tabs show the rows there are, and say of the others neither that there
// are none nor how many. The banner says why (Banners).
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ClusterAlerts } from '../api/alertsAcross'
import type { AlertRow } from '../api/types'
import { parseHash } from '../lib/router'
import { row } from '../test/rows'
import { AccessTab } from './AccessTab'
import { AlertsTab } from './AlertsTab'
import { NetworksTab } from './NetworksTab'
import { NodesTab } from './NodesTab'
import { PodsTab } from './PodsTab'
import { PoliciesTab } from './PoliciesTab'
import { ServicesTab } from './ServicesTab'
import { StorageTab } from './StorageTab'

const state = vi.hoisted(() => ({ rows: {} as Record<string, unknown[]> }))
const view = (name: string | null) => ({ rows: (name && state.rows[name]) || [], usage: new Map(), version: 1, loaded: false, waiting: false, unasked: true })

vi.mock('../api/acks', () => ({ useAlerts: () => view('alerts'), acknowledge: vi.fn() }))
vi.mock('../api/live', async (original) => ({ ...(await original<typeof import('../api/live')>()), useView: (name: string | null) => view(name), useLiveMeta: () => ({ settings: {} }) }))
vi.mock('../api/storage', async (original) => ({ ...(await original<typeof import('../api/storage')>()), useStorageScope: () => ({ classes: true, volumes: true, attachments: true }) }))
vi.mock('./aiops/AlertReports', () => ({ AlertAck: () => null, AlertReports: () => null }))
vi.mock('./Sherlock', async (original) => ({ ...(await original<typeof import('./Sherlock')>()), AskSherlock: () => null }))

const NONE = /\bNo (nodes|pods|services|bindings|roles|volumes|claims|identity|Ingress|\w+ problems|\w+ alerts|namespaces|binding)|Nothing|Nobody|None\./
const cluster = { name: 'test', synced: true, metrics: 'available', uptime: 'available' } as never
const tabs = { nodes: NodesTab, pods: PodsTab, services: ServicesTab, storage: StorageTab, networks: NetworksTab, access: AccessTab, policies: PoliciesTab }
const show = (tab: keyof typeof tabs, hash = `#/${tab}`) => {
  const Tab = tabs[tab]
  return render(<Tab cluster={cluster} now={Date.parse('2026-12-01T00:00:00Z')} onToast={vi.fn()} route={parseHash(hash)} />)
}

// Observability › Alerts (MX-34): every cluster's alerts, from one answer
// whose cluster says that Kubernetes could not be asked (alertsAcross).
const UNASKED = 'Kubernetes could not be asked what you may see: it is away.'
const showAlerts = (rows: AlertRow[]) => {
  const alerts: ClusterAlerts[] = [{ cluster: 'local', rows, loaded: false, unasked: true, error: UNASKED }]
  return render(<AlertsTab route={parseHash('#/observability/alerts')} me={null} now={Date.parse('2026-12-01T00:00:00Z')} onToast={vi.fn()} clusters={[{ id: 'local', name: 'test' }]} alerts={alerts} chosen="" onChoose={vi.fn()} />)
}
vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    disconnect() {}
    unobserve() {}
  },
)

/** What a person sees: what is marked as not known is not drawn (app.css). */
function seen(root: HTMLElement): string {
  const copy = root.cloneNode(true) as HTMLElement
  for (const el of copy.querySelectorAll('[data-unread] .rk-known, [data-unread] .rk-cnt, [data-unread] .rk-count, [data-unread] .rk-seg button > span')) el.remove()
  return copy.textContent ?? ''
}

afterEach(() => {
  cleanup()
  state.rows = {}
})

describe('while Kubernetes cannot be asked what may be seen', () => {
  for (const tab of Object.keys(tabs) as (keyof typeof tabs)[])
    it(`${tab} says that it is not known, and never that there is none`, () => {
      const { container } = show(tab)
      expect(seen(container)).toMatch(/It is not known yet which [\w ]+ you may see\./)
      expect(seen(container)).not.toMatch(NONE)
    })

  it('alerts says that it is not known, and never that there is none', () => {
    const { container } = showAlerts([])
    expect(seen(container)).toMatch(/It is not known yet which alerts you may see\./)
    expect(seen(container)).not.toMatch(NONE)
    expect(screen.getByTestId('alert-unread').textContent).toContain(UNASKED)
  })

  it('the rows that are there show', () => {
    const alerts = showAlerts([{ key: 'node:worker-1', kind: 'node', severity: 'warning', name: 'worker-1', status: 'Cordoned', statusTone: 'warn', role: 'worker', events: [] } as unknown as AlertRow]).container
    expect(alerts.querySelector('[data-alert="local/node:worker-1"]')).toBeTruthy()
    expect(seen(alerts)).not.toMatch(NONE)
    expect(seen(alerts)).not.toMatch(/All 1|1 hidden/)
    cleanup()
    state.rows = { nodes: [row('worker-1')] }
    show('nodes')
    expect(within(screen.getByRole('grid', { name: 'Nodes' })).getByText('worker-1')).toBeTruthy()
  })

  it('pods of nodes that are not known show under the nodes’ names, without saying that they may not be listed', () => {
    state.rows = { pods: [{ key: 'web/shop', namespace: 'web', name: 'shop', node: 'worker-1', tone: 'ok', status: 'Running', containers: [], labels: {} }] }
    show('pods')
    expect(screen.getByTestId('node-list').textContent).toContain('worker-1')
    expect(screen.queryByTestId('nodes-by-name')).toBeNull()
    expect(document.querySelector('[data-pod="web/shop"]')).toBeTruthy()
  })

  it('an identity’s page is not shown, and a notice says why and that it comes back', () => {
    show('access', '#/access?id=User:ada')
    const notice = screen.getByTestId('access-unasked')
    expect(notice.getAttribute('role')).toBe('status')
    expect(notice.closest('.rk-known')).toBeNull()
    expect(notice.textContent).toContain('This page is hidden for now')
    expect(notice.textContent).toContain('Kubernetes can’t be asked right now which roles and bindings you may see')
    expect(notice.textContent).toContain('comes back by itself')
    expect(screen.getByTestId('identity-summary').closest('.rk-known')).toBeTruthy()
    expect(seen(screen.getByTestId('access-main'))).not.toMatch(NONE)
  })

  it('the overview says that its counts are hidden, and why', () => {
    show('access')
    const notice = screen.getByTestId('access-unasked')
    expect(notice.textContent).toContain('Counts are hidden for now')
    expect(notice.textContent).toContain('Kubernetes can’t be asked right now')
    expect(seen(screen.getByTestId('access-main'))).toContain('Counts are hidden for now')
  })
})
