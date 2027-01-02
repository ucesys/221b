// Home (docs/home.md): one row for each problem, ending in the one step
// this person may take; the first row open; what an opened row says read
// from the case, the anomaly or the request when it opens; and a refresh
// that closes no row and moves no focus.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HomeAttention, HomeCluster, HomeDay, HomeProblem } from '../api/home'
import type { Me } from '../api/types'
import { onShowToast, type ToastMessage } from '../lib/toast'
import { setShowCosts } from '../lib/costs'
import { HomePage } from './HomePage'
import { SherlockContext } from './sherlockContext'

const at = (hm: string, day = 30) => new Date(2026, 11, day, Number(hm.slice(0, 2)), Number(hm.slice(3))).toISOString()
const NOW = Date.parse(at('07:00'))

const cluster = (over: Partial<HomeCluster> = {}): HomeCluster => ({
  id: 'prod',
  name: 'lakehouse-prod',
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

const base = { cluster: 'prod', clusterName: 'lakehouse-prod', env: 'production' as const, objects: [], counts: {}, moments: [], began: at('05:00') }

const engine: HomeProblem = {
  ...base,
  key: 'anomaly/a118',
  severity: 'high',
  title: 'Executors lose the fabric at night',
  lead: 'case',
  ref: 'C-41',
  objects: [{ kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }],
  cases: [{ id: 'C-41', number: 41, priority: 1, mine: true }],
  counts: { alerts: 1, anomalies: 2, warnings: 1, changes: 1 },
  began: at('03:54'),
  new: true,
  step: { do: 'review', what: 'change', kind: 'proposal', id: 'proposal/PC-12', ref: 'PC-12', why: 'PC-12 waits for your approval', since: at('06:10') },
  moments: [
    { at: at('03:54'), kind: 'anomaly', severity: 'medium', text: 'Memory starts to climb' },
    { at: at('06:39'), kind: 'change', text: 'engine restarted through Watson', full: 'Watson: kubectl rollout restart statefulset engine -n analytics' },
  ],
  next: { by: at('07:13'), text: 'The engine slows', basis: 'It did after 4 of the last 5 drops like this one' },
  tied: ['case', 'workload'],
  holds: ['PC-12'],
}
const crash: HomeProblem = {
  ...base,
  key: 'alert/prod/pod:web/shop-1',
  severity: 'high',
  title: 'shop-1 crash-loops',
  lead: 'alert',
  objects: [{ kind: 'Pod', namespace: 'web', name: 'shop-1' }],
  counts: { alerts: 1 },
  step: {
    do: 'take',
    kind: 'alert',
    id: 'alert/prod/pod:web/shop-1',
    why: 'No case yet',
    opensAt: at('07:05'),
    alerts: [{ cluster: 'prod', key: 'pod:web/shop-1', name: 'CrashLoopBackOff', severity: 'critical', object: 'web/Pod/shop-1' }],
  },
  moments: [{ at: at('05:00'), kind: 'alert', severity: 'high', text: 'shop-1 crash-loops' }],
}
const request: HomeProblem = {
  ...base,
  key: 'approval/run-prod-7',
  severity: 'medium',
  title: 'Run containerd-mirror v3 on 12 nodes',
  lead: 'request',
  by: 'Dana Reyes',
  began: at('16:40', 29),
  step: { do: 'review', what: 'run', kind: 'request', id: 'approval/run-prod-7', why: 'Waits for your approval', since: at('16:40', 29) },
}
const restarts: HomeProblem = {
  ...base,
  key: 'anomaly/a109',
  severity: 'medium',
  title: 'The gateway now restarts twice an hour',
  lead: 'anomaly',
  ref: 'A-109',
  objects: [{ kind: 'Deployment', namespace: 'web', name: 'gateway' }],
  counts: { anomalies: 1, changes: 1 },
  step: { do: 'decide', kind: 'anomaly', id: 'anomaly/a109', ref: 'A-109', why: 'Wiggins says: keep watching', since: at('07:00', 28) },
  moments: [{ at: at('04:04'), kind: 'change', text: 'gateway scaled to 5 through Watson' }],
}

const attention = (problems: HomeProblem[], over: Partial<HomeAttention> = {}): HomeAttention => ({
  view: 'clusters',
  problems,
  less: [],
  urgent: problems.filter((p) => p.severity === 'high').length,
  production: problems.filter((p) => p.severity === 'high').length,
  new: problems.filter((p) => p.new).length,
  total: problems.length,
  more: 0,
  unread: [],
  ...over,
})

const kase = {
  id: 'C-41',
  number: 41,
  title: engine.title,
  created: at('05:00'),
  proposals: [{ id: 'PC-12', title: 'raise the memory limit to 24 GiB', state: 'queued', linkedBy: 'agent' }],
  analysis: { at: at('05:10'), cause: 'The engine outgrows its memory limit overnight.', confidence: 'likely', fix: {}, sameCauseAs: ['C-38'] },
}

let answer: { clusters: HomeCluster[]; attention?: HomeAttention }
let day: HomeDay | undefined
let calls: { url: string; method: string; body?: unknown }[] = []
let other: Record<string, unknown> = {}
const asked = (part: string) => calls.filter((c) => c.url.includes(part))
const askedHome = () => calls.filter((c) => c.url.startsWith('/api/v1/home?')).length

beforeEach(() => {
  calls = []
  day = { from: at('07:00', 29), to: at('07:00'), by: 'clusters', lines: [], cut: [] }
  window.localStorage.clear()
  window.location.hash = '#/'
  other = {
    '/api/v1/aiops/cases/41': kase,
    '/api/v1/aiops/proposals/PC-12': { id: 'PC-12', state: 'queued', production: true, needed: 2, approvals: [], plans: [] },
    '/api/v1/observability/anomalies/a109': { triage: { state: 'answered', verdict: 'watch', reason: 'Requests still succeed.', confidence: 'medium' } },
    '/api/v1/admin/approvals': { items: [{ kind: 'run', state: 'pending', id: '7', cluster: 'prod', clusterName: 'lakehouse-prod', fleet: 'workers', what: 'containerd-mirror v3 on 12 nodes', requestedBy: 'Dana Reyes' }] },
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET'
      calls.push({ url, method, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      const key = url.startsWith('/api/v1/home/day') ? 'day' : url.startsWith('/api/v1/home') ? '' : `${method === 'GET' ? '' : method + ' '}${url.split('?')[0]}`
      // An answer may be a promise, for a test that says when it comes.
      const body = await (key === 'day' ? day : key ? other[key] : answer)
      if (body instanceof Error || body === undefined) return new Response(JSON.stringify({ error: body instanceof Error ? body.message : `no ${key}` }), { status: 500, headers: { 'Content-Type': 'application/json' } })
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const me = (over: Partial<Me> = {}): Me => ({ mode: 'local', user: { subject: 'sam', username: 'sam' }, admin: true, roles: ['superAdmin'], method: 'local', sessionIdleSeconds: 3600, ...over })
const viewer = me({ admin: false, roles: ['superViewer'], user: { subject: 'sue', username: 'sue' } })
const show = (who = me(), ai = true) => render(<HomePage me={who} now={NOW} ai={ai} />)
const rows = () => screen.getAllByTestId('home-row')
const openRows = () => rows().map((r) => within(r).getByTestId('home-row-title').getAttribute('aria-expanded'))
const facts = (r: HTMLElement) =>
  within(r)
    .getAllByTestId('home-fact')
    .map((f) => f.textContent)

describe('Home: what needs attention', () => {
  it('has a heading, a row for each problem with its one step, and the first row open', async () => {
    answer = { clusters: [cluster()], attention: attention([engine, crash, request, restarts], { less: [{ what: 'alerts', count: 5 }] }) }
    show()
    await screen.findAllByTestId('home-row')
    expect(calls[0]!.url).toBe('/api/v1/home?attention=1')
    expect(screen.getByTestId('home-headline').textContent).toBe('2 urgent problems on production')
    expect(screen.getByTestId('home-newline').textContent).toBe('1 began in the last 24 hours.')
    expect(rows().map((r) => within(r).getByTestId('home-row-title').textContent)).toEqual([engine.title, crash.title, request.title, restarts.title])
    expect(rows().map((r) => within(r).getByTestId('home-step').textContent)).toEqual(['Review PC-12', 'Take it', 'Review run', 'Decide'])
    // Only the first row's button is filled.
    expect(rows().map((r) => within(r).getByTestId('home-step').getAttribute('data-primary'))).toEqual(['true', null, null, null])
    expect(openRows()).toEqual(['true', 'false', 'false', 'false'])
    expect(within(rows()[0]!).getByTestId('home-row-meta').textContent).toContain('C-41 P1, yours')
    expect(rows()[0]!.textContent).toContain('1 alert, 2 anomalies, 1 early warning and 1 change since 03:54')
    expect(within(rows()[0]!).getByTestId('home-row-new').textContent).toBe('New')
    expect(within(rows()[1]!).getByTestId('home-row-why').textContent).toBe('No case yet221B opens one at 07:05')
    expect(within(rows()[2]!).getByTestId('home-row-meta').textContent).toContain('asked by Dana Reyes, yesterday at 16:40')
    expect(screen.getByTestId('home-less').textContent).toContain('5 warnings in Alerts')
  })

  it('says of a case what happened, its cause and its fix with who says each, and why it is one problem', async () => {
    answer = { clusters: [cluster()], attention: attention([engine]) }
    show()
    const r = (await screen.findAllByTestId('home-row'))[0]!
    await waitFor(() => expect(within(r).getAllByTestId('home-fact')).toHaveLength(3))
    await waitFor(() => expect(facts(r)[2]).toContain('approvals'))
    expect(facts(r)).toEqual([
      'Likely causeThe engine outgrows its memory limit overnight.Troubleshooter, likely',
      'What happens nextThe engine slows by 07:13. It did after 4 of the last 5 drops like this one.Lestrade, no AI',
      'Proposed fixPC-12: raise the memory limit to 24 GiB.Production: needs two approvals, has none',
    ])
    expect(
      within(r)
        .getAllByTestId('home-moment')
        .map((m) => m.textContent),
    ).toEqual(['03:54 AnomalyMemory starts to climb', '06:39 Changeengine restarted through Watson', 'by 07:13 ExpectedThe engine slows'])
    expect(within(r).getByTestId('home-row-one').textContent).toBe('One problem because C-41 holds PC-12, and the rest are on the workloads they name')
    expect(within(r).getByTestId('home-same-cause').textContent).toContain('C-38 has the same cause')
    // The case is read once, when its row opens.
    expect(asked('/aiops/cases/41')).toHaveLength(1)
  })

  it('says of an alert, a request and an anomaly what each has to say, read when the row opens', async () => {
    answer = { clusters: [cluster()], attention: attention([crash, request, restarts]) }
    show()
    await screen.findAllByTestId('home-row')
    expect(facts(rows()[0]!)).toEqual(['Likely causeNot known yet.', 'What changedNothing on it in the last 24 hours, that 221B saw.'])
    expect(within(rows()[0]!).getAllByTestId('home-moment')[1]!.textContent).toBe('07:05 Expected221B opens a case for it, if it is still on')
    expect(asked('approvals')).toHaveLength(0)
    fireEvent.click(within(rows()[1]!).getByTestId('home-row-title'))
    await waitFor(() => expect(facts(rows()[1]!)).toEqual(['What runscontainerd-mirror v3 on 12 nodes', 'WhereThe fleet workers, lakehouse-prod']))
    fireEvent.click(within(rows()[2]!).getByTestId('home-row-title'))
    await waitFor(() =>
      expect(facts(rows()[2]!)).toEqual(['Why keep watchingRequests still succeed.Wiggins, medium confidence', 'What changedgateway scaled to 5 through Watson, 04:04.', 'You canOpen a case, have it diagnosed, or dismiss it.']),
    )
  })

  it('leaves the cause out with AI off, and says what could not be read', async () => {
    other['/api/v1/aiops/cases/41'] = new Error('the database is away')
    answer = { clusters: [cluster()], attention: attention([crash, engine]) }
    show(me(), false)
    await screen.findAllByTestId('home-row')
    expect(facts(rows()[0]!).join()).not.toContain('Likely cause')
    fireEvent.click(within(rows()[1]!).getByTestId('home-row-title'))
    expect((await within(rows()[1]!).findByTestId('home-facts-failed')).textContent).toContain('the database is away')
  })

  it('Take it opens a case from the alert, gives it to the person, says so and reads the page again', async () => {
    const toasts: ToastMessage[] = []
    const off = onShowToast((m) => toasts.push(m))
    other['POST /api/v1/aiops/cases'] = { id: 'C-44', number: 44, title: 'x' }
    other['PUT /api/v1/aiops/cases/C-44'] = { id: 'C-44', number: 44, title: 'x' }
    answer = { clusters: [cluster()], attention: attention([crash]) }
    show()
    const step = await screen.findByTestId('home-step')
    const before = askedHome()
    const taken: HomeProblem = { ...crash, cases: [{ id: 'C-44', number: 44, priority: 0, mine: true }], step: { do: 'open', kind: 'case', id: 'case/C-44', ref: 'C-44', why: 'It is yours' } }
    other['/api/v1/aiops/cases/44'] = { ...kase, id: 'C-44', number: 44, proposals: [], analysis: undefined }
    answer = { clusters: [cluster()], attention: attention([taken]) }
    step.focus()
    fireEvent.click(step)
    await waitFor(() => expect(screen.getByTestId('home-step').textContent).toBe('Open C-44'))
    expect(calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.url, c.body])).toEqual([
      ['POST', '/api/v1/aiops/cases', { fromAlert: crash.step.alerts![0] }],
      ['PUT', '/api/v1/aiops/cases/C-44', { assignee: { id: 'me' } }],
    ])
    expect(toasts.map((t) => t.text)).toEqual(['Case C-44 opened, and it is yours.'])
    expect(askedHome()).toBe(before + 1)
    // The row is the same one: still open, and the focus is in it.
    expect(openRows()).toEqual(['true'])
    expect(document.activeElement).toBe(screen.getByTestId('home-row-title'))
    off()
  })

  it('says so when the case it opened could not be given to them', async () => {
    other['POST /api/v1/aiops/cases'] = { id: 'C-44', number: 44, title: 'x' }
    other['PUT /api/v1/aiops/cases/C-44'] = new Error('no such person')
    answer = { clusters: [cluster()], attention: attention([crash]) }
    show()
    fireEvent.click(await screen.findByTestId('home-step'))
    expect((await screen.findByRole('alert')).textContent).toBe('C-44 is opened, but it could not be given to you: no such person')
  })

  it('links and reads the thing a row starts from, also when another of its things is older', async () => {
    const older: HomeProblem = { ...restarts, key: 'alert/prod/pod:web/gateway-1', leadKey: 'anomaly/a109' }
    answer = { clusters: [cluster()], attention: attention([older]) }
    show()
    await waitFor(() => expect(facts(rows()[0]!)[0]).toBe('Why keep watchingRequests still succeed.Wiggins, medium confidence'))
    expect(screen.getByTestId('home-row-ref').getAttribute('href')).toContain('a109')
    expect(screen.getByTestId('home-row-ref').getAttribute('href')).not.toContain('gateway-1')
    expect(rows()[0]!.getAttribute('data-key')).toBe(older.key)
  })

  const two: HomeProblem = {
    ...base,
    key: 'case/C-50',
    severity: 'high',
    title: 'n1 and n2 are down',
    lead: 'case',
    ref: 'C-50',
    cases: [{ id: 'C-50', number: 50, priority: 1 }],
    step: { do: 'take', kind: 'case', id: 'case/C-50', ref: 'C-50', why: 'Nobody has it', cases: ['C-50'], alerts: [{ cluster: 'prod', key: 'node:n2', name: 'Node is down', severity: 'critical', object: '/Node/n2' }] },
  }
  const changed = () => calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.url}`)

  it('Take it takes the case that is there and opens one for the other node down', async () => {
    const toasts: ToastMessage[] = []
    const off = onShowToast((m) => toasts.push(m))
    other['PUT /api/v1/aiops/cases/C-50'] = { id: 'C-50', number: 50, title: 'x' }
    other['POST /api/v1/aiops/cases'] = { id: 'C-51', number: 51, title: 'x' }
    other['PUT /api/v1/aiops/cases/C-51'] = { id: 'C-51', number: 51, title: 'x' }
    answer = { clusters: [cluster()], attention: attention([two]) }
    show()
    fireEvent.click(await screen.findByTestId('home-step'))
    await waitFor(() => expect(toasts.map((t) => t.text)).toEqual(['C-50, C-51 are yours.']))
    expect(changed()).toEqual(['PUT /api/v1/aiops/cases/C-50', 'POST /api/v1/aiops/cases', 'PUT /api/v1/aiops/cases/C-51'])
    off()
  })

  it('Take it does the rest when one part fails, and says both', async () => {
    const toasts: ToastMessage[] = []
    const off = onShowToast((m) => toasts.push(m))
    other['PUT /api/v1/aiops/cases/C-50'] = new Error('it is closed')
    other['POST /api/v1/aiops/cases'] = { id: 'C-51', number: 51, title: 'x' }
    other['PUT /api/v1/aiops/cases/C-51'] = { id: 'C-51', number: 51, title: 'x' }
    answer = { clusters: [cluster()], attention: attention([two]) }
    const { unmount } = show()
    fireEvent.click(await screen.findByTestId('home-step'))
    expect((await screen.findByRole('alert')).textContent).toBe('C-50 could not be given to you: it is closed')
    expect(toasts.map((t) => t.text)).toEqual(['Case C-51 opened, and it is yours.'])
    unmount()
    other['PUT /api/v1/aiops/cases/C-50'] = { id: 'C-50', number: 50, title: 'x' }
    other['POST /api/v1/aiops/cases'] = new Error('the database is away')
    show()
    fireEvent.click(await screen.findByTestId('home-step'))
    expect((await screen.findByRole('alert')).textContent).toBe('No case could be opened for n2: the database is away')
    expect(toasts.at(-1)!.text).toBe('C-50 is yours.')
    off()
  })

  it('Take it cannot be pressed again until the page was read again, so it opens no second case', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    other['POST /api/v1/aiops/cases'] = { id: 'C-44', number: 44, title: 'x' }
    other['PUT /api/v1/aiops/cases/C-44'] = { id: 'C-44', number: 44, title: 'x' }
    answer = { clusters: [cluster()], attention: attention([crash]) }
    show()
    const step = (await screen.findByTestId('home-step')) as HTMLButtonElement
    const before = askedHome()
    // The page is asked again at once, and that answer fails.
    answer = new Error('away') as never
    fireEvent.click(step)
    await waitFor(() => expect(askedHome()).toBe(before + 1))
    await act(() => vi.advanceTimersByTimeAsync(500))
    expect(step.disabled).toBe(true)
    fireEvent.click(step)
    expect(changed().filter((c) => c.startsWith('POST'))).toHaveLength(1)
    // The next one that comes ends it.
    answer = { clusters: [cluster()], attention: attention([{ ...crash, step: { do: 'open', kind: 'case', id: 'case/C-44', ref: 'C-44', why: 'It is yours' } }]) }
    await act(() => vi.advanceTimersByTimeAsync(15_100))
    await waitFor(() => expect(screen.getByTestId('home-step').textContent).toBe('Open C-44'))
  })

  it('does not credit the case that 221B opens by itself to Lestrade', async () => {
    const net: HomeProblem = { ...crash, next: { by: at('07:05'), text: '221B opens a case, if it still fires' } }
    answer = { clusters: [cluster()], attention: attention([net]) }
    show()
    await screen.findAllByTestId('home-row')
    expect(facts(rows()[0]!)[1]).toBe('What happens next221B opens a case, if it still fires by 07:05.221B, no AI')
  })

  it('a refresh closes no row and moves no focus, and a new urgent row is said once (HM-15)', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    answer = { clusters: [cluster()], attention: attention([crash, restarts]) }
    show()
    await screen.findAllByTestId('home-row')
    fireEvent.click(within(rows()[0]!).getByTestId('home-row-title'))
    fireEvent.click(within(rows()[1]!).getByTestId('home-row-title'))
    const kept = within(rows()[1]!).getByTestId('home-row-title')
    kept.focus()
    expect(openRows()).toEqual(['false', 'true'])
    expect(screen.getByTestId('home-said').textContent).toBe('')
    for (const list of [
      [engine, crash, restarts],
      [engine, crash, restarts],
      [restarts, engine, crash],
    ]) {
      answer = { clusters: [cluster()], attention: attention(list) }
      await act(() => vi.advanceTimersByTimeAsync(15_100))
      await waitFor(() => expect(rows()).toHaveLength(3))
    }
    expect(rows()[0]!.getAttribute('data-key')).toBe(restarts.key)
    expect(openRows()).toEqual(['true', 'false', 'false'])
    expect(document.activeElement).toBe(kept)
    expect(kept.isConnected).toBe(true)
    expect(screen.getByTestId('home-said').textContent).toBe(`New: ${engine.title}`)
  })

  it('shows ten rows, and opens the rest in place', async () => {
    const many = Array.from({ length: 14 }, (_, i) => ({ ...restarts, key: `anomaly/x${i}`, title: `Row ${i}` }))
    answer = { clusters: [cluster()], attention: attention(many) }
    show()
    await waitFor(() => expect(rows()).toHaveLength(10))
    expect(screen.getByTestId('home-more').textContent).toBe('Show 4 more')
    fireEvent.click(screen.getByTestId('home-more'))
    expect(rows()).toHaveLength(14)
    expect(screen.queryByTestId('home-more')).toBeNull()
  })

  it('names what could not be read, and then never says that all is quiet', async () => {
    answer = { clusters: [cluster()], attention: attention([], { unread: [{ what: 'cases', why: 'it did not answer in time' }], noWatch: 'No cluster has a metrics source yet.' }) }
    show()
    expect((await screen.findByTestId('home-unread')).textContent).toBe('The cases could not be read: it did not answer in time.')
    expect(screen.getByTestId('home-headline').textContent).toBe('Nothing found, but not everything could be read')
    expect(screen.getByTestId('home-nowatch').textContent).toContain('No cluster has a metrics source yet.')
  })

  it('offers who only reads no deed', async () => {
    const read: HomeProblem = { ...restarts, step: { ...restarts.step, do: 'open' } }
    answer = { clusters: [cluster()], attention: attention([read], { reads: true }) }
    show(viewer)
    expect((await screen.findByTestId('home-step')).textContent).toBe('Open A-109')
    await waitFor(() => expect(facts(rows()[0]!)).toHaveLength(2))
    expect(facts(rows()[0]!).join()).not.toContain('You can')
  })

  it('says nothing of the clusters when the first reading failed', async () => {
    answer = new Error('away') as never
    show()
    expect((await screen.findByRole('alert')).textContent).toBe('The console answered 500.')
    expect(screen.queryByTestId('home-no-clusters')).toBeNull()
  })

  it('says how to connect a cluster when there is none, to who may', async () => {
    answer = { clusters: [], attention: attention([]) }
    const { unmount } = show()
    expect((await screen.findByTestId('home-no-clusters-add')).getAttribute('href')).toBe('#/admin/clusters')
    expect(screen.queryByTestId('home-needs')).toBeNull()
    unmount()
    show(viewer)
    expect((await screen.findByTestId('home-no-clusters')).textContent).toBe('A SuperAdmin connects clusters on Administration › Clusters.')
  })
})

describe('Home: the last 24 hours (HM-18 to HM-21)', () => {
  const bars = (marks: Record<number, string> = {}) => Array.from({ length: 48 }, (_, i) => marks[i] ?? 'o').join('')

  it('has a line for each cluster, the worst first, twelve of them, each a link to its Timeline', async () => {
    const many = Array.from({ length: 12 }, (_, i) => cluster({ id: `c${i}`, name: `edge-${i}`, env: 'development' }))
    const lab = cluster({ id: 'lab', name: 'lab', env: 'other', state: 'disconnected', since: at('04:10'), message: 'connection refused' })
    answer = { clusters: [cluster(), ...many, lab], attention: attention([], { unread: [{ what: 'prometheus', cluster: 'prod', why: 'it did not answer in time' }] }) }
    day!.gaps = true
    day!.cut = ['The changes of lab could not be read: it did not answer in time']
    day!.lines = [
      { key: 'prod', bars: bars({ 7: 'e' }), changes: [{ at: at('05:04'), text: 'worker-7 cordoned through Watson', full: 'Watson: kubectl cordon worker-7' }] },
      { key: 'lab', bars: bars({ 47: '-' }), changes: [] },
    ]
    window.localStorage.setItem('221b.home.visit.sam', JSON.stringify({ last: Date.parse(at('17:52', 29)), seen: NOW }))
    show()
    await screen.findByTestId('home-day')
    await waitFor(() => expect(screen.getAllByTestId('home-line-day')).toHaveLength(2))
    expect(calls.filter((c) => c.url.includes('/day')).map((c) => c.url)).toEqual(['/api/v1/home/day?by=clusters'])
    const lines = screen.getAllByTestId('home-line')
    expect(lines.map((l) => l.getAttribute('data-key')).slice(0, 4)).toEqual(['lab', 'prod', 'c0', 'c1'])
    expect(lines).toHaveLength(12)
    expect(within(lines[0]!).getByTestId('home-line-now').textContent).toBe('Can’t connect since 04:10, so nothing is watched')
    expect(within(lines[1]!).getByTestId('home-line-now').textContent).toContain('Prometheus does not answer')
    expect(within(lines[1]!).getByRole('link', { name: 'lakehouse-prod' }).getAttribute('href')).toBe('#/c/prod/nodes')
    const link = within(lines[1]!).getByTestId('home-line-day')
    expect(link.getAttribute('aria-label')).toBe('lakehouse-prod, last 24 hours. Errors from yesterday at 10:30 to 11:00 and healthy otherwise. 1 change: worker-7 cordoned through Watson, 05:04. Open its Timeline.')
    expect(link.querySelectorAll('[data-bar]')).toHaveLength(48)
    expect(link.getAttribute('href')).toMatch(/^#\/observability\/timeline\?cluster=prod&from=/)
    const mark = within(link).getByTestId('home-mark')
    expect([mark.title, mark.style.left]).toEqual(['05:04 Watson: kubectl cordon worker-7', '91.94%'])
    expect(screen.getByTestId('home-cut').textContent).toBe('The changes of lab could not be read: it did not answer in time.')
    expect(screen.getByTestId('home-day').textContent).toContain('Not watched')
    fireEvent.click(screen.getByTestId('home-day-more'))
    expect(screen.getAllByTestId('home-line')).toHaveLength(14)
    expect(screen.getByTestId('home-manage').getAttribute('href')).toBe('#/admin/clusters')
  })

  it('has one cluster’s namespaces, a sentence for the rest, and its room beside them', async () => {
    answer = { clusters: [cluster()], attention: attention([]) }
    day = {
      ...day!,
      by: 'namespaces',
      cluster: 'prod',
      lines: [
        { key: 'web', bars: bars({ 47: 'w' }), changes: [], now: { errors: 0, warnings: 1, total: 12, running: 11 } },
        { key: '', bars: bars(), changes: [{ at: at('05:04'), text: 'n1 cordoned through Watson' }], now: { errors: 0, warnings: 0, total: 3, running: 3 } },
      ],
      rest: { nodes: 0, namespaces: 3 },
    }
    show(viewer)
    await waitFor(() => expect(screen.getAllByTestId('home-line')).toHaveLength(2))
    expect(asked('/day').map((c) => c.url)).toEqual(['/api/v1/home/day?by=namespaces&cluster=prod'])
    expect(screen.getByRole('heading', { name: 'What happened on lakehouse-prod' })).toBeTruthy()
    expect(screen.getAllByTestId('home-line-now').map((x) => x.textContent)).toEqual(['1 warning', '3 of 3 nodes ready'])
    expect(screen.getByRole('link', { name: 'web' }).getAttribute('href')).toBe('#/c/prod/namespaces/web')
    expect(screen.getByTestId('home-rest').textContent).toBe('3 more namespaces: healthy, and nothing changed.')
    expect(screen.getByTestId('home-now').textContent).toContain('3 of 3 nodes ready')
    expect(screen.getByTestId('home-now-pods-text').textContent).toContain('30 of 330')
    // The day was watched whole, and who does not manage the clusters is not led there.
    expect(screen.getByTestId('home-day').textContent).not.toContain('Not watched')
    expect(screen.queryByTestId('home-manage')).toBeNull()
  })

  it('does not say that nothing happened on a cluster it cannot reach, or has not read', async () => {
    day = { ...day!, by: 'namespaces', cluster: 'prod', rest: { nodes: 0, namespaces: 2 } }
    answer = { clusters: [cluster({ state: 'disconnected', since: at('04:10'), message: 'connection refused' })], attention: attention([]) }
    const first = show()
    expect((await screen.findByTestId('home-rest')).textContent).toBe('Can’t connect since 04:10, so nothing is watched. What happens on it is not known.')
    expect(screen.getByTestId('home-day').textContent).not.toMatch(/No alert|healthy/)
    first.unmount()
    day = { ...day!, rest: undefined, cut: ['The changes of lakehouse-prod could not be read: it did not answer in time'] }
    answer = { clusters: [cluster()], attention: attention([]) }
    show()
    await waitFor(() => expect(screen.getByTestId('home-day').textContent).toContain('No alert and no change in what could be read of the last 24 hours.'))
  })

  it('keeps the rest of the page when the day cannot be read', async () => {
    day = undefined
    answer = { clusters: [cluster()], attention: attention([crash]) }
    show()
    expect((await screen.findByTestId('home-cut')).textContent).toBe('The last 24 hours could not be read: The console answered 500.')
    expect(rows()).toHaveLength(1)
  })
})

describe('Home: what comes, what was done, and a quiet day (HM-23 to HM-26)', () => {
  afterEach(() => setShowCosts(true))
  const beside: Partial<HomeAttention> = {
    coming: [
      { at: at('07:13'), by: true, text: 'The engine slows', cluster: 'prod', clusterName: 'lakehouse-prod', kind: 'warning', id: 'anomaly/w1', ref: 'A-122' },
      { at: at('02:00', 31), text: 'Nightly audit', kind: 'job', id: 'nightly-audit' },
      { at: at('10:00', 43), text: 'The credential for edge-dev expires', note: '221B loses that cluster then', kind: 'cluster', id: 'dev' },
    ],
    agents: [
      { agent: 'Watson', text: 'did not finish "Daily digest": the provider answered 529', failed: true, kind: 'run', id: 'r9' },
      { agent: 'Troubleshooter', text: 'analyzed C-40 and C-41' },
    ],
    spentUSD: 3.42,
  }

  it('lists what comes with a link each, and a line for each agent, a failed run first', async () => {
    answer = { clusters: [cluster(), cluster({ id: 'dev', name: 'edge-dev' })], attention: attention([crash], beside) }
    show()
    expect((await screen.findAllByTestId('home-due')).map((d) => d.textContent)).toEqual([
      'by 07:13The engine slowslakehouse-prod, A-122',
      'Thu 02:00Nightly auditJob',
      'Tue, Jan 12The credential for edge-dev expires221B loses that cluster then, Its connection',
    ])
    const did = screen.getAllByTestId('home-did')
    expect(did.map((d) => d.textContent)).toEqual(['Watson did not finish "Daily digest": the provider answered 529', 'Troubleshooter analyzed C-40 and C-41'])
    expect(within(did[0]!).getByRole('link').getAttribute('href')).toBe('#/aiops/jobs/runs/r9')
    expect(screen.getByTestId('home-spent').textContent).toBe('$3.42 spent todayLimits')
  })

  it('says no amount while costs are hidden, and gives the Limits link to a SuperAdmin alone', async () => {
    answer = { clusters: [cluster()], attention: attention([crash], beside) }
    show(viewer)
    expect((await screen.findByTestId('home-spent')).textContent).toBe('$3.42 spent today')
    act(() => setShowCosts(false))
    expect(screen.queryByTestId('home-spent')).toBeNull()
  })

  const quiet = {
    cases: [{ id: 'C-6', number: 6, title: 'analytics has no network policy', priority: 3, cluster: 'prod', object: { kind: 'Namespace', name: 'analytics' }, created: at('07:00', 26) }],
    images: [{ cluster: 'prod', namespace: 'cert-manager', release: 'cert-manager', image: 'jetstack/cert-manager', runs: '1.18.2', newer: '1.19.1' }],
  }
  it('a quiet day has what there is time for in the place of the rows', async () => {
    answer = { clusters: [cluster()], attention: attention([], { quiet }) }
    show()
    expect((await screen.findByTestId('home-quiet-case')).textContent).toBe('analytics has no network policyC-6P3Namespace analyticsopened 4 days agoOpen C-6')
    expect(screen.getByTestId('home-quiet-image').textContent).toBe('cert-manager 1.19.1 is out, and 1.18.2 runs herecert-manager / cert-managerHelm release, its registry has the newer imageSee upgrade')
    expect(screen.getByTestId('home-headline').textContent).toBe('All quiet')
    expect(screen.queryByTestId('home-needs')).toBeNull()
  })
  it('is no quiet day while something could not be read', async () => {
    answer = { clusters: [cluster()], attention: attention([], { quiet, unread: [{ what: 'cases', why: 'the database does not answer' }] }) }
    show()
    expect(await screen.findByTestId('home-unread')).toBeTruthy()
    expect(screen.queryByTestId('home-quiet')).toBeNull()
  })

  it('asks Sherlock at the top about the cluster of the top bar, and in a row about its own', async () => {
    answer = { clusters: [cluster()], attention: attention([crash]) }
    const ask = vi.fn()
    render(
      <SherlockContext.Provider value={{ available: true, ask }}>
        <HomePage me={me()} now={NOW} ai clusterName="edge-dev" />
      </SherlockContext.Provider>,
    )
    const field = screen.getByRole('textbox', { name: 'Ask Sherlock about edge-dev' })
    fireEvent.submit(field.closest('form')!)
    expect(ask).not.toHaveBeenCalled()
    fireEvent.change(field, { target: { value: ' Which pods restart? ' } })
    fireEvent.submit(field.closest('form')!)
    expect(ask).toHaveBeenCalledWith('Which pods restart?')
    expect((field as HTMLInputElement).value).toBe('')
    fireEvent.click(await screen.findByTestId('home-row-ask'))
    // What the cluster wrote goes as data, not in the person's words.
    expect(ask).toHaveBeenLastCalledWith(expect.not.stringContaining('shop-1'), false, expect.objectContaining({ problem: 'shop-1 crash-loops', objects: 'Pod web/shop-1' }), 'prod')
  })
  it('gives a question back that Sherlock refused, but not over another one', async () => {
    answer = { clusters: [cluster()], attention: attention([]) }
    let refuse: (v: boolean) => void = () => {}
    const ask = vi.fn(() => new Promise<boolean>((done) => (refuse = done)))
    render(
      <SherlockContext.Provider value={{ available: true, ask }}>
        <HomePage me={me()} now={NOW} ai />
      </SherlockContext.Provider>,
    )
    const field = screen.getByTestId('home-ask') as HTMLInputElement
    const send = (q: string) => {
      fireEvent.change(field, { target: { value: q } })
      fireEvent.submit(field.closest('form')!)
    }
    send('Which pods restart?')
    expect(field.value).toBe('')
    await act(async () => refuse(false))
    expect(field.value).toBe('Which pods restart?')
    send('Which nodes are full?')
    fireEvent.change(field, { target: { value: 'And' } })
    await act(async () => refuse(false))
    expect(field.value).toBe('And')
    send('Which claims fill up?')
    await act(async () => refuse(true))
    expect(field.value).toBe('')
  })
  it('has neither without Sherlock', async () => {
    answer = { clusters: [cluster()], attention: attention([crash]) }
    show()
    await screen.findAllByTestId('home-row')
    expect(screen.queryByTestId('home-ask')).toBeNull()
    expect(screen.queryByTestId('home-row-ask')).toBeNull()
  })
})

describe('Home for who sees some namespaces only (HM-27)', () => {
  const adam = me({ admin: false, roles: ['admin'], user: { subject: 'adam', username: 'adam' } })
  const cell = (env: 'development' | 'staging' | 'production', version: string, over = {}) => ({ cluster: env, clusterName: `edge-${env}`, env, namespace: 'web', version, tone: 'ok' as const, ...over })
  const bars = 'o'.repeat(45) + 'www'
  const theirs: HomeAttention = attention([crash], {
    view: 'apps',
    apps: { total: 2, attention: 1, well: ['cart'], namespaces: ['web'] },
    became: [
      { at: at('06:00'), text: 'is fixed', case: 'C-31' },
      { at: at('05:00'), text: 'cart 3.8.1 reached staging', release: { cluster: 'staging', namespace: 'web', name: 'cart' } },
    ],
  })

  it('has their apps in the place of the clusters, a column for each environment, and what their charts say afterwards', async () => {
    answer = { clusters: [cluster(), cluster({ id: 'staging', name: 'edge-staging' })], attention: theirs }
    day = {
      ...day!,
      by: 'apps',
      apps: [
        {
          key: 'HelmRelease/reports/reports',
          kind: 'HelmRelease',
          name: 'reports',
          chart: 'reports',
          cells: [cell('production', '4.2.1', { drift: true }), cell('staging', '4.3.0', { tone: 'warn', why: '1 pod is pending' })],
          bars,
          changes: [{ at: at('05:24'), text: 'reports upgraded from 4.2.1 to 4.3.0' }],
        },
        { key: 'Deployment//cart', kind: 'Deployment', name: 'cart', cells: [cell('staging', '3.8.1')], bars, changes: [] },
      ],
    } as HomeDay
    let compared: (d: unknown) => void = () => {}
    other['/api/v1/clusters/production/apps/web/reports/drift'] = new Promise((done) => (compared = done))
    show(adam)
    const table = await screen.findByTestId('home-apps')
    expect(asked('/home/day')[0]!.url).toContain('by=apps')
    expect(
      within(table)
        .getAllByRole('columnheader')
        .map((h) => h.textContent),
    ).toEqual(['App', 'Staging', 'Production', 'Last 24 hours'])
    const lines = within(table).getAllByTestId('home-line')
    expect(
      within(lines[0]!)
        .getAllByTestId('home-cell')
        .map((c) => c.textContent),
    ).toEqual(['4.3.01 pod is pending', '4.2.1'])
    compared({ checked: at('06:30'), same: 9, changed: 1, missing: 0, unknown: 0, objects: [] })
    await waitFor(() => expect(within(lines[0]!).getAllByTestId('home-cell')[1]!.textContent).toBe('4.2.11 object differs from its chart'))
    // Only the one that 221B deployed is compared.
    expect(asked('/drift').map((c) => c.url)).toEqual(['/api/v1/clusters/production/apps/web/reports/drift?within=1h'])
    // The name leads to where it is worst.
    expect(within(lines[0]!).getByRole('link', { name: 'reports' }).getAttribute('href')).toBe('#/c/staging/helm/web/reports')
    expect(screen.getByTestId('home-headline').textContent).toBe('1 of your 2 apps needs attention')
    expect(screen.getByTestId('home-newline').textContent).toContain('cart is healthy everywhere.')
    expect(screen.getByTestId('home-needs').textContent).toContain('In your namespace, web')
    expect(screen.getAllByTestId('home-new').map((n) => n.textContent!.trim())).toEqual(['C-31 is fixed', 'cart 3.8.1 reached staging'])
    expect(screen.queryByTestId('home-agents')).toBeNull()
    expect(screen.queryByTestId('home-now')).toBeNull()
  })

  it('names what of a cluster could not be read, which has no line of its own here', async () => {
    const lab = cluster({ id: 'lab', name: 'edge-lab', state: 'disconnected' })
    answer = {
      clusters: [cluster(), lab],
      attention: {
        ...theirs,
        unread: [
          { what: 'prometheus', cluster: 'prod', why: 'it did not answer in time' },
          { what: 'cluster', cluster: 'lab', why: 'connection refused' },
          { what: 'changes', cluster: 'prod', why: 'named with the last 24 hours' },
        ],
      },
    }
    day = { ...day!, by: 'apps', apps: [] }
    show(adam)
    await screen.findByTestId('home-needs')
    expect(screen.getAllByTestId('home-unread').map((u) => u.textContent)).toEqual([
      'lakehouse-prod: Prometheus does not answer, so its alerts and anomalies are not here: it did not answer in time.',
      'edge-lab: It cannot be reached, so nothing of it is here: connection refused.',
    ])
  })

  it('has them with one cluster too, and says when there are none', async () => {
    answer = { clusters: [cluster()], attention: { ...theirs, became: [] } }
    day = { ...day!, by: 'apps' }
    show(adam)
    expect((await screen.findByTestId('home-day')).textContent).toContain('Your apps')
    await waitFor(() => expect(screen.getByTestId('home-day').textContent).toContain('No Helm release and no workload runs in your namespaces.'))
  })
})
