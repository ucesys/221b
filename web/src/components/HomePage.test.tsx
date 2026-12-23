// The home page's dashboard (MX-59): the strip of clusters, and each
// section's count, first items and link, from one answer; what is not set
// up says so, an empty section says so in one line, and each item opens
// over the page.
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HomeAttention, HomeCluster, HomeSection } from '../api/home'
import type { SetupView } from '../api/setup'
import type { Me } from '../api/types'
import { setShowCosts } from '../lib/costs'
import { HomePage } from './HomePage'

const NOW = Date.parse('2026-12-18T13:00:00Z')

const setup: SetupView = {
  steps: [{ id: 'clusters', title: 'Clusters: connect the clusters to manage', why: '', link: '#/admin/clusters', where: 'Administration › Clusters', action: '', docs: '', state: 'open' } as SetupView['steps'][number]],
  done: 0,
  dismissed: 0,
  open: 1,
  next: 'clusters',
  complete: false,
  kept: false,
}
vi.mock('../api/setup', async (original) => ({
  ...(await original<typeof import('../api/setup')>()),
  useSetup: () => ({ view: setup, error: '', reload: () => undefined, set: () => undefined }),
}))

const cluster = (over: Partial<HomeCluster>): HomeCluster => ({
  id: 'local',
  name: 'Here',
  env: 'production',
  state: 'connected',
  synced: true,
  metrics: 'available',
  nodes: { total: 3, ready: 3, controlPlane: 1, cordoned: 0, errors: 0, warnings: 0 },
  cpu: { allocatable: 12000, requested: 3000, used: 1500, usedNodes: 3 },
  memory: { allocatable: 48e9, requested: 12e9, used: 20e9, usedNodes: 3 },
  pods: { total: 30, running: 30, capacity: 330, notReady: 0, failing: 0, ready: 30, unready: 0, pending: 0, completed: 0, unknown: 0 },
  namespaces: 5,
  services: 8,
  storage: { claims: 4, bound: 4, attention: 0, errors: 0 },
  alerts: { failed: 0, unknown: 0, pending: 0, nodesDown: 0, nodeErrors: 0, nodeWarnings: 0, volumes: 0, acknowledged: 0, recovered: 0 },
  ...over,
})

const ready = (over: Partial<HomeSection> = {}): HomeSection => ({ state: 'ready', count: 0, items: [], ...over })

let answer: { clusters: HomeCluster[]; attention?: HomeAttention }
let asked: string[] = []

beforeEach(() => {
  asked = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      asked.push(url)
      return { ok: true, status: 200, json: async () => answer } as Response
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  setShowCosts(true)
})

const me = (over: Partial<Me> = {}): Me => ({ mode: 'local', user: { subject: 'sam', username: 'sam' }, admin: true, roles: ['superAdmin'], method: 'local', sessionIdleSeconds: 3600, ...over })
const viewer = me({ admin: false, roles: ['viewer'], user: { subject: 'vera', username: 'vera' } })

const full = (): HomeAttention => ({
  alerts: ready({
    count: 7,
    by: { err: 2, warn: 5 },
    items: [
      { cluster: 'local', clusterName: 'Here', id: 'k1', type: 'kubernetes', tone: 'err', text: 'Node n2 is not ready', object: { kind: 'Node', name: 'n2' }, at: '2026-12-18T12:50:00Z' },
      { cluster: 'dev', clusterName: 'dev', id: 'k2', type: 'kubernetes', tone: 'warn', text: 'Pod crash-looping', object: { kind: 'Pod', namespace: 'web', name: 'shop-1' }, at: '2026-12-18T12:40:00Z' },
    ],
  }),
  anomalies: ready({
    count: 2,
    by: { high: 2 },
    items: [
      { cluster: 'local', clusterName: 'Here', id: 'h9', ref: 'A-12', type: 'anomaly', level: 'high', tone: 'err', text: 'Memory floor rising', object: { kind: 'Deployment', namespace: 'web', name: 'shop' }, at: '2026-12-18T12:00:00Z' },
      { cluster: 'local', clusterName: 'Here', id: 'h8', ref: 'A-11', type: 'anomaly', level: 'high', tone: 'warn', text: 'Memory at its ceiling', at: '2026-12-18T10:00:00Z', past: true },
    ],
  }),
  warnings: ready(),
  cases: ready({ count: 2, by: { mine: 1 }, items: [{ cluster: 'local', clusterName: 'Here', number: 7, ref: 'C-7', level: 'P1', text: 'The disk fills', mine: true, at: '2026-12-18T11:00:00Z' }] }),
  proposals: { state: 'off', message: 'Watson’s proposed changes are not part of this console.', count: 0, items: [] },
  changes: ready({
    count: 1,
    items: [{ cluster: 'local', clusterName: 'Here', text: 'Watson: kubectl delete pod shop -n web', detail: 'record', link: '#/aiops/inbox/case/7', object: { kind: 'Pod', namespace: 'web', name: 'shop' }, at: '2026-12-18T12:30:00Z' }],
    cut: ['what kube-state-metrics shows is not read: no metrics source'],
  }),
  spend: { state: 'ready', day: '2026-12-18', aiUSD: 1.25, aiAsked: 4, jobsUSD: 0.5, jobs: 2 },
})

const section = (id: string) => screen.getAllByTestId('home-section').find((s) => s.getAttribute('data-section') === id)

describe('the home page (MX-59)', () => {
  it('asks for the sections in the one answer', async () => {
    answer = { clusters: [cluster({})], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-strip')
    expect(asked[0]).toBe('/api/v1/home?attention=1')
  })

  it('shows a strip of one tile per cluster, its tone, environment and the one line why, opening the cluster', async () => {
    answer = { clusters: [cluster({}), cluster({ id: 'dev', name: 'dev', env: 'development', state: 'disconnected' })], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    const tiles = await screen.findAllByTestId('home-tile')
    expect(tiles.map((t) => [t.getAttribute('data-cluster'), t.getAttribute('data-health'), t.getAttribute('href')])).toEqual([
      ['local', 'ok', '#/nodes'],
      ['dev', 'err', '#/c/dev/nodes'],
    ])
    expect(within(tiles[0]!).queryByTestId('home-tile-why')).toBeNull()
    expect(within(tiles[1]!).getByTestId('home-tile-why').textContent).not.toBe('')
    expect(tiles[1]!.textContent).toContain('Development')
    // The cards with their bars are the cluster page's now.
    expect(screen.queryByTestId('home-card')).toBeNull()
    expect(screen.queryByTestId('home-add')).toBeNull()
    expect(screen.getByTestId('home-manage').getAttribute('href')).toBe('#/admin/clusters')
  })

  it('counts each section, shows its first items, and links its full page', async () => {
    answer = { clusters: [cluster({})], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-sections')
    const alerts = section('alerts')!
    expect(within(alerts).getByTestId('home-section-count').textContent).toBe('7')
    expect(within(alerts).getByTestId('home-section-by').textContent).toBe('2 errors · 5 warnings')
    expect(within(alerts).getAllByTestId('home-item')).toHaveLength(2)
    expect(alerts.textContent).toContain('and 5 more')
    expect(within(alerts).getByTestId('home-section-all').getAttribute('href')).toBe('#/observability/alerts')
    expect(within(section('anomalies')!).getByTestId('home-section-by').textContent).toBe('2 high')
    expect(within(section('anomalies')!).getByTestId('home-section-all').getAttribute('href')).toBe('#/observability/anomalies?risk=any')
    expect(within(section('cases')!).getByTestId('home-section-by').textContent).toBe('1 yours')
    expect(within(section('cases')!).getByTestId('home-section-all').getAttribute('href')).toBe('#/aiops/inbox?kind=case')
    expect(within(section('changes')!).getByTestId('home-section-all').getAttribute('href')).toBe('#/observability/timeline?show=changes')
    expect(within(section('changes')!).getByTestId('home-section-cut').textContent).toContain('kube-state-metrics')
    expect(within(section('spend')!).getByTestId('home-spend').textContent).toBe('$1.25 on AI (4 requests) · $0.50 by jobs (2 jobs)')
  })

  it('opens each item over the page: an object of this cluster in its pane, a case, an anomaly in its drawer', async () => {
    answer = { clusters: [cluster({})], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-sections')
    const [node, pod] = within(section('alerts')!).getAllByTestId('home-item-object')
    expect(node!.getAttribute('data-peek')).toBe('node:n2')
    expect(node!.getAttribute('href')).toBe('#/?peek=node%3An2')
    // Another cluster's object opens over Home too, in its own cluster.
    expect(pod!.getAttribute('data-peek')).toBe('pod:web/shop-1')
    expect(pod!.getAttribute('data-peek-cluster')).toBe('dev')
    expect(pod!.getAttribute('href')).toBe('#/c/dev/home?peek=pod%3Aweb%2Fshop-1')
    expect(within(section('anomalies')!).getByTestId('home-item-object').getAttribute('data-peek')).toBe('object:Deployment/web/shop')
    // Each anomaly says Active or Past, as the Anomalies page's State does (MX-70); another section's item says neither.
    expect(
      within(section('anomalies')!)
        .getAllByTestId('home-item-phase')
        .map((t) => t.textContent),
    ).toEqual(['Active', 'Past'])
    expect(within(section('cases')!).queryByTestId('home-item-phase')).toBeNull()
    expect(within(section('anomalies')!).getAllByTestId('home-item-open')[0]!.getAttribute('data-peek')).toBe('anomaly:h9')
    expect(within(section('cases')!).getByTestId('home-item-open').getAttribute('data-peek')).toBe('case:7')
    expect(within(section('changes')!).getByTestId('home-item-open').getAttribute('data-peek')).toBe('case:7')
  })

  it('says in one line what is empty, and what is not set up, rather than an error', async () => {
    answer = { clusters: [cluster({})], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-sections')
    expect(within(section('warnings')!).getByTestId('home-section-none').textContent).toBe('No early warning is active.')
    expect(within(section('warnings')!).getByTestId('home-section-count').textContent).toBe('0')
    const off = section('proposals')!
    expect(off.getAttribute('data-state')).toBe('off')
    expect(within(off).getByTestId('home-section-off').textContent).toBe('Watson’s proposed changes are not part of this console.')
    expect(within(off).queryByTestId('home-section-count')).toBeNull()
    expect(within(off).queryByTestId('home-section-none')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('leaves out the sections the person’s role does not open', async () => {
    const a = full()
    delete a.cases
    delete a.proposals
    delete a.spend
    answer = { clusters: [cluster({})], attention: a }
    render(<HomePage me={viewer} now={NOW} />)
    await screen.findByTestId('home-sections')
    expect(screen.getAllByTestId('home-section').map((s) => s.getAttribute('data-section'))).toEqual(['alerts', 'anomalies', 'warnings', 'changes'])
    // Getting started is a SuperAdmin's (GS-06).
    expect(screen.queryByTestId('home-setup')).toBeNull()
  })

  it('hides the dollars where costs are hidden (CF-40)', async () => {
    setShowCosts(false)
    answer = { clusters: [cluster({})], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-sections')
    expect(within(section('spend')!).getByTestId('home-spend').textContent).not.toContain('$')
  })

  it('keeps Getting started for a SuperAdmin, and with no cluster says where clusters are added', async () => {
    answer = { clusters: [], attention: full() }
    render(<HomePage me={me()} now={NOW} />)
    await screen.findByTestId('home-no-clusters')
    expect(screen.getByTestId('home-setup')).toBeTruthy()
    expect(screen.getByTestId('home-no-clusters-add').getAttribute('href')).toBe('#/admin/clusters')
    cleanup()
    render(<HomePage me={viewer} now={NOW} />)
    await waitFor(() => expect(screen.getByTestId('home-no-clusters').textContent).toContain('A SuperAdmin connects clusters on Administration › Clusters.'))
    expect(screen.queryByTestId('home-no-clusters-add')).toBeNull()
  })
})
