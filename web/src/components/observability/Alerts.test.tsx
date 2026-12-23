// Observability › Alerts (MX-34, MX-35): every cluster's alerts in the
// drawn table, with a cluster filter; a row opens its alert, with its
// events and what can be done about it (P4-07, owner-49); As of a past
// moment, what the history of alerts says was active then.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AlertsAnswer, ClusterAlerts } from '../../api/alertsAcross'
import type { AlertEntry, AlertRow, Me } from '../../api/types'
import { setRouteForTests, useRoute } from '../../lib/router'
import { download } from '../../lib/xlsx'
import { fmtTs } from '../../lib/format'
import { acknowledge } from '../../api/acks'
import { momentText } from '../../lib/asOf'
import { ALERT_COLUMNS, AlertsTab, alertTag, beganOf, hourHref } from '../AlertsTab'

vi.mock('../../api/acks', async (original) => ({ ...(await original<typeof import('../../api/acks')>()), acknowledge: vi.fn(() => Promise.resolve()) }))
vi.mock('../aiops/AlertReports', async (original) => ({ ...(await original<typeof import('../aiops/AlertReports')>()), AlertReports: () => null }))
vi.mock('../Sherlock', async (original) => ({
  ...(await original<typeof import('../Sherlock')>()),
  AskSherlock: ({ question, testId }: { question: string; testId?: string }) => <button data-testid={testId} data-question={question} />,
}))
vi.mock('../../lib/xlsx', async (original) => ({ ...(await original<typeof import('../../lib/xlsx')>()), download: vi.fn() }))

// jsdom has no scrolling; the drawer scrolls its body to the top.
Element.prototype.scrollTo = () => {}

const NOW = Date.parse('2026-12-01T14:00:00Z')
const entry = (reason: string, extra: Partial<AlertEntry> = {}): AlertEntry => ({ source: 'event', reason, message: 'm', tone: 'warn', count: 1, ...extra })
const alert = (kind: 'pod' | 'node' | 'pvc', name: string, over: Partial<AlertRow> = {}): AlertRow =>
  ({
    key: kind === 'node' ? `node:${name}` : `${kind}:web/${name}`,
    kind,
    severity: kind === 'pod' ? 'failed' : 'warning',
    name,
    namespace: kind === 'node' ? undefined : 'web',
    status: 'Failing',
    statusTone: 'err',
    events: [],
    ...over,
  }) as AlertRow

const clusters = [
  { id: 'local', name: 'prod' },
  { id: 'dev', name: 'dev' },
]
let alerts: ClusterAlerts[] = []

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

let me: Me = { mode: 'local', user: { subject: 'a', username: 'ada' }, admin: false, roles: ['admin'], method: 'local', sessionIdleSeconds: 0 }

function Page() {
  const route = useRoute()
  const chosen = route.params.get('cluster') ?? ''
  return <AlertsTab route={route} me={me} now={NOW} onToast={() => undefined} clusters={clusters} alerts={alerts} chosen={chosen} onChoose={(c) => go(c ? `#/observability/alerts?cluster=${c}` : '#/observability/alerts')} />
}

const rows = () => screen.queryAllByTestId('alert-row')
const col = (testId: string) => rows().map((r) => within(r).getByTestId(testId).textContent)

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  alerts = [
    {
      cluster: 'local',
      loaded: true,
      error: '',
      rows: [
        alert('pod', 'api-1', {
          status: 'CrashLoopBackOff',
          waiting: 'CrashLoopBackOff',
          waitingMessage: 'back-off restarting failed container',
          events: [entry('BackOff', { type: 'Warning', first: '2026-12-01T13:30:00Z', last: '2026-12-01T13:58:00Z' })],
        }),
        alert('node', 'worker-1', { status: 'NotReady', severity: 'error', role: 'worker', events: [entry('NodeNotReady', { source: 'condition', first: '2026-12-01T13:52:00Z' })] }),
        alert('pod', 'old-1', { severity: 'recovered', status: 'Running' }),
      ],
    },
    {
      cluster: 'dev',
      loaded: true,
      error: '',
      rows: [
        alert('pvc', 'data-0', { events: [entry('ProvisioningFailed', { type: 'Warning', first: '2026-12-01T11:47:00Z' })] }),
        alert('node', 'worker-9', { severity: 'warning', status: 'Ready', ack: { by: 'ann', at: '2026-12-01T12:00:00Z', run: 'run-7', case: 'C-44' }, events: [entry('MemoryPressure', { source: 'condition' })] }),
      ],
    },
  ]
  go('#/observability/alerts')
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

describe('Observability › Alerts (MX-34)', () => {
  it('lists the active alerts of every cluster in the drawn columns', () => {
    render(<Page />)
    const head = screen.getAllByRole('columnheader').map((h) => h.textContent?.replace(/[↑↓]/g, '').trim())
    expect(head).toEqual(['Alert', 'What it says', 'Source', 'Object', 'Object type', 'Cluster', 'State', 'Began', 'Ended', 'Lasted', 'Case'])
    expect(rows()).toHaveLength(4)
    expect(col('alert-cluster').sort()).toEqual(['dev', 'dev', 'prod', 'prod'])
    expect(col('alert-object')).toContain('web / api-1')
    expect(col('alert-object')).toContain('worker-1')
    // The resolved one is hidden, and says so.
    expect(col('alert-object')).not.toContain('web / old-1')
    expect(screen.getByText('1 hidden')).toBeTruthy()
  })

  it('names each alert by what is wrong, and says how long an active one has lasted', () => {
    render(<Page />)
    const api = rows().find((r) => r.textContent?.includes('api-1'))!
    expect(within(api).getByTestId('alert-sev').textContent).toBe('Failed to start')
    // Two lines, as Anomalies has: what, bold, then why (MX-44).
    expect(within(api).getByTestId('alert-says-head').textContent).toBe('CrashLoopBackOff')
    expect(within(api).getByTestId('alert-says-text').textContent).toBe('Back-off restarting failed container')
    expect(api.textContent).toContain('still active')
    expect(api.textContent).toContain('30m')
    expect(alertTag(alert('node', 'n', { status: 'NotReady', severity: 'error' })).label).toBe('Node not ready')
    expect(alertTag(alert('node', 'n', { status: 'Ready', events: [entry('MemoryPressure', { source: 'condition' })] })).label).toBe('Node pressure')
    expect(alertTag(alert('pvc', 'c')).label).toBe('Volume')
    // Acknowledged: yellow, as its card was.
    expect(alertTag(alert('pod', 'p', { ack: { by: 'a', at: '' } })).tone).toBe('warn')
    expect(beganOf(alert('pod', 'p', { events: [entry('A', { first: '2026-12-01T10:00:00Z' }), entry('B', { first: '2026-12-01T09:00:00Z' })] }))).toBe('2026-12-01T09:00:00Z')
  })

  it('narrows to one cluster with the cluster filter, and by kind, with counts', () => {
    render(<Page />)
    const kinds = () => [...document.querySelectorAll('[data-kind]')].map((b) => b.textContent)
    expect(kinds()).toEqual(['All 4', 'Pods 1', 'Nodes 2', 'Volumes 1'])
    act(() => {
      fireEvent.change(screen.getByTestId('alert-cluster-filter'), { target: { value: 'dev' } })
    })
    expect(window.location.hash).toBe('#/observability/alerts?cluster=dev')
    expect(col('alert-cluster')).toEqual(['dev', 'dev'])
    expect(kinds()).toEqual(['All 2', 'Pods 0', 'Nodes 1', 'Volumes 1'])
    act(() => {
      fireEvent.click(document.querySelector('[data-kind="nodes"]')!)
    })
    expect(col('alert-object')).toEqual(['worker-9'])
  })

  it('links the case a job sent the alert to, and hides acknowledged alerts when asked', () => {
    render(<Page />)
    const link = screen.getByTestId('alert-case')
    expect(link.textContent).toBe('C-44')
    expect(link.getAttribute('href')).toContain('case')
    act(() => {
      fireEvent.click(screen.getByTestId('alert-hide-acked'))
    })
    expect(col('alert-object')).not.toContain('worker-9')
    expect(rows()).toHaveLength(3)
  })

  it('opens an alert in a drawer with its events, the Type column first, and acknowledges it in its own cluster', async () => {
    render(<Page />)
    act(() => {
      fireEvent.click(within(rows().find((r) => r.textContent?.includes('data-0'))!).getAllByRole('gridcell')[0]!)
    })
    expect(window.location.hash).toContain('open=dev%2Fpvc%3Aweb%2Fdata-0')
    const drawer = screen.getByTestId('alert-drawer')
    expect(within(within(drawer).getByRole('table', { name: 'Events about data-0' })).getAllByRole('columnheader')[0]!.textContent).toContain('Type')
    // The claim opens over the page, in its own cluster (MX-58): the drawer stays open under it.
    expect(within(drawer).getByTestId('alert-open-volume').getAttribute('href')).toBe('#/c/dev/observability/alerts?open=dev%2Fpvc%3Aweb%2Fdata-0&peek=claim%3Aweb%2Fdata-0')
    expect(within(drawer).getByTestId('alert-open-volume').getAttribute('data-peek-cluster')).toBe('dev')
    expect(
      within(rows().find((r) => r.textContent?.includes('data-0'))!)
        .getByTestId('alert-object-link')
        .getAttribute('data-peek'),
    ).toBe('claim:web/data-0')
    await act(async () => {
      fireEvent.click(within(drawer).getByTestId('alert-ack'))
    })
    expect(acknowledge).toHaveBeenCalledWith('dev', 'pvc:web/data-0', true)
  })

  it('offers no Acknowledge to a role that only reads', () => {
    const was = me
    go('#/observability/alerts?open=dev%2Fpvc%3Aweb%2Fdata-0')
    for (const roles of [['viewer'], ['superViewer'], []] as Me['roles'][]) {
      me = { ...was, roles }
      render(<Page />)
      expect(screen.getByTestId('alert-drawer')).toBeTruthy()
      expect(screen.queryByTestId('alert-ack')).toBeNull()
      cleanup()
    }
    me = { ...was, roles: ['superViewer', 'admin'] }
    render(<Page />)
    expect(screen.getByTestId('alert-ack')).toBeTruthy()
    me = was
  })

  it('troubleshoots in the cluster the dock is on, and offers to move there for another', () => {
    go('#/observability/alerts?open=local%2Fpod%3Aweb%2Fapi-1')
    render(<Page />)
    expect(screen.getByTestId('alert-troubleshoot').getAttribute('data-question')).toContain('api-1')
    cleanup()
    go('#/observability/alerts?open=dev%2Fpvc%3Aweb%2Fdata-0')
    render(<Page />)
    expect(screen.queryByTestId('alert-troubleshoot')).toBeNull()
    const there = screen.getByTestId('alert-troubleshoot-there')
    expect(there.textContent).toBe('Troubleshoot in dev')
    expect(there.getAttribute('href')).toBe('#/c/dev/observability/alerts?open=dev%2Fpvc%3Aweb%2Fdata-0')
  })

  it('exports every event of the alerts shown, each with its cluster, the type before the reason', () => {
    render(<Page />)
    fireEvent.click(screen.getAllByRole('button', { name: /^Export/ })[0]!)
    fireEvent.click(screen.getByText('CSV'))
    const text = String(vi.mocked(download).mock.calls[0]![0]).replace(/^\uFEFF/, '')
    const [head, ...lines] = text
      .trim()
      .split('\r\n')
      .map((l) => l.split(','))
    expect(head![0]).toBe('Cluster')
    expect(head![head!.indexOf('Type') + 1]).toBe('Reason')
    expect(lines.map((l) => [l[0], l[head!.indexOf('Reason')]]).sort()).toEqual([
      ['dev', 'MemoryPressure'],
      ['dev', 'ProvisioningFailed'],
      ['prod', 'BackOff'],
      ['prod', 'NodeNotReady'],
    ])
    expect(String(vi.mocked(download).mock.calls[0]![1])).toMatch(/^clusters-alerts-/)
  })

  it('says when a cluster could not be read, keeping what it read before, and never that there are none while reading', () => {
    alerts = [
      { ...alerts[0]!, error: 'The server answered 503.' },
      { cluster: 'dev', rows: [], loaded: false, error: '' },
    ]
    render(<Page />)
    expect(screen.getByTestId('alert-unread').textContent).toContain('prod: The server answered 503.')
    expect(screen.getByTestId('observability-alerts').getAttribute('data-unread')).toBe('')
    expect(screen.getByTestId('observability-alerts').textContent).not.toMatch(/No problems/)
    cleanup()
    alerts = [
      { cluster: 'local', rows: [], loaded: true, error: '' },
      { cluster: 'dev', rows: [], loaded: true, error: '' },
    ]
    render(<Page />)
    expect(screen.getByTestId('observability-alerts').textContent).toContain('No problems right now, on any cluster.')
  })

  it('pages a long list, as every table does (check-26)', () => {
    alerts = [{ cluster: 'local', loaded: true, error: '', rows: Array.from({ length: 70 }, (_, i) => alert('pod', `web-${String(i).padStart(3, '0')}`)) }]
    render(<Page />)
    expect(screen.getByTestId('pager-range').textContent).toBe('1–50 of 70')
    expect(rows()).toHaveLength(50)
  })
})

// --- The table read at a glance, the rest in the drawer (MX-44) ---

const WHY = 'The node sleeps at night, on purpose.\n' + 'Its power schedule says so, and the agent checked it. '.repeat(8)

describe('Observability › Alerts, tidied (MX-44)', () => {
  beforeEach(() => {
    alerts[1]!.rows.push(alert('pod', 'sleeper-0', { status: 'Unknown', node: 'worker-3', ack: { by: 'Alert diagnosis', at: '2026-12-01T12:30:00Z', run: 'run-9', expected: true, why: WHY }, events: [entry('NodeLost')] }))
  })
  const rowOf = (name: string) => rows().find((r) => r.textContent?.includes(name))!

  it('says the state in one word, the type of object in a column of its own, and nothing highlighted under What it says', () => {
    go('#/observability/alerts?show=all')
    render(<Page />)
    const state = (n: string) => within(rowOf(n)).getByTestId('alert-state').textContent
    expect([state('api-1'), state('worker-9'), state('sleeper-0'), state('old-1')]).toEqual(['Active', 'Acknowledged', 'Acknowledged', 'Resolved'])
    const type = (n: string) => within(rowOf(n)).getByTestId('alert-object-type').textContent
    expect([type('api-1'), type('worker-1'), type('data-0')]).toEqual(['Pod', 'Node', 'Volume claim'])
    // The object's own cell names it alone.
    expect(within(rowOf('data-0')).getByTestId('alert-object').parentElement!.textContent).toBe('web / data-0')
    for (const r of rows()) {
      const said = within(r).getByTestId('alert-said')
      expect(said.querySelector('.rk-tag, [data-tone], a')).toBeNull()
      expect(within(r).getByTestId('alert-says-head').style.fontWeight).toBe('600')
    }
    // Who acknowledged it and why are not in the table.
    expect(screen.getByRole('grid', { name: 'Alerts' }).textContent).not.toMatch(/Acknowledged by|diagnosis|sleeps/)
  })

  it('says who acknowledged an alert, when and why in its drawer, whole, with its run', () => {
    go('#/observability/alerts?open=dev%2Fpod%3Aweb%2Fsleeper-0')
    render(<Page />)
    const ack = within(screen.getByTestId('alert-drawer')).getByTestId('alert-acked')
    expect(ack.textContent).toContain(`Acknowledged by the job Alert diagnosis at ${fmtTs('2026-12-01T12:30:00Z', { seconds: true })}`)
    expect(within(ack).getByTestId('alert-ack-why').textContent).toBe(WHY)
    expect(within(ack).getByTestId('alert-ack-run').getAttribute('href')).toBe('#/aiops/jobs/runs/run-9')
  })

  it('says the whole message in the drawer, where the table shortens it', () => {
    const long = 'Back-off restarting failed container. ' + 'The container asks for a file it cannot find, and says so at length. '.repeat(5).trim()
    alerts[0]!.rows.push(alert('pvc', 'data-9', { events: [entry('ProvisioningFailed', { message: long })] }))
    go('#/observability/alerts?open=local%2Fpvc%3Aweb%2Fdata-9')
    render(<Page />)
    expect(within(rowOf('data-9')).getByTestId('alert-says-text').textContent!.length).toBeLessThan(60)
    const said = screen.getByTestId('alert-message')
    expect(said.textContent).toContain(long)
    expect(said.querySelectorAll('p')[1]!.style.whiteSpace).toBe('pre-wrap')
  })

  it('sorts by the type of object and by the state', () => {
    render(<Page />)
    act(() => {
      fireEvent.click(screen.getByRole('button', { name: /^Object type/ }))
    })
    expect(col('alert-object-type')).toEqual([...col('alert-object-type')].sort())
    act(() => {
      fireEvent.click(screen.getByRole('button', { name: /^State/ }))
    })
    expect(col('alert-state')).toEqual(['Active', 'Active', 'Active', 'Acknowledged', 'Acknowledged'])
  })

  it('has the search, the columns and the download on a line of their own, and no Timeline among the filters', () => {
    render(<Page />)
    const filters = screen.getByTestId('alert-filters')
    const tools = screen.getByTestId('alert-tools')
    expect(within(tools).getByTestId('alert-search')).toBeTruthy()
    expect(within(tools).getByRole('button', { name: 'Columns' })).toBeTruthy()
    expect(within(tools).getByRole('button', { name: 'Export' })).toBeTruthy()
    expect(within(filters).queryByTestId('alert-search')).toBeNull()
    expect(within(filters).queryByRole('button', { name: 'Export' })).toBeNull()
    expect(screen.queryByText('Open this hour on the Timeline')).toBeNull()
    // The menu hides a column, and the choice is kept.
    fireEvent.click(within(tools).getByRole('button', { name: 'Columns' }))
    fireEvent.click(within(screen.getByRole('group', { name: 'Columns to show' })).getByLabelText('Cluster'))
    expect(screen.queryAllByTestId('alert-cluster')).toHaveLength(0)
    expect(screen.queryAllByTestId('alert-object-type').length).toBeGreaterThan(0)
    cleanup()
    render(<Page />)
    expect(screen.queryAllByTestId('alert-cluster')).toHaveLength(0)
    fireEvent.click(within(screen.getByTestId('alert-tools')).getByRole('button', { name: /^Columns/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Reset to default' }))
    expect(screen.queryAllByTestId('alert-cluster').length).toBeGreaterThan(0)
  })

  it.each([
    ['local%2Fpod%3Aweb%2Fapi-1', '2026-12-01T13:30:00Z', { kind: 'Pod', namespace: 'web', name: 'api-1' }, 'local'],
    ['local%2Fnode%3Aworker-1', '2026-12-01T13:52:00Z', { kind: 'Node', name: 'worker-1' }, 'local'],
    ['dev%2Fpvc%3Aweb%2Fdata-0', '2026-12-01T11:47:00Z', { kind: 'PersistentVolumeClaim', namespace: 'web', name: 'data-0' }, 'dev'],
  ])('opens the hour it began on the Timeline of its object, from its drawer: %s', (open, began, object, cluster) => {
    go('#/observability/alerts?open=' + open)
    render(<Page />)
    const href = within(screen.getByTestId('alert-drawer')).getByTestId('alert-timeline').getAttribute('href')!
    expect(href).toBe(hourHref(cluster, began, NOW, object))
    expect(decodeURIComponent(href)).toContain(`object=${object.kind}/`)
  })

  it('exports the type of object and the state, and the source of each', () => {
    alerts[0]!.own = [
      {
        cluster: 'local',
        key: 'prometheus:Filling:1',
        kind: 'prometheus',
        objectKind: 'PersistentVolumeClaim',
        namespace: 'shop',
        name: 'data-db-0',
        severity: 'error',
        reason: 'Filling',
        message: 'Nearly full.',
        began: '2026-12-01T13:00:00Z',
        own: { rule: 'Filling', labels: {} },
      },
    ]
    render(<Page />)
    fireEvent.click(within(screen.getByTestId('alert-tools')).getByRole('button', { name: 'Export' }))
    fireEvent.click(screen.getByText('CSV'))
    const [head, ...lines] = String(vi.mocked(download).mock.calls[0]![0])
      .replace(/^\uFEFF/, '')
      .split('\r\n')
      .map((l) => l.split(','))
    const cell = (name: string, column: string) => lines.find((l) => l[head!.indexOf('Object')] === name)![head!.indexOf(column)]
    expect([cell('api-1', 'Object type'), cell('worker-1', 'Object type'), cell('data-0', 'Object type')]).toEqual(['Pod', 'Node', 'Volume claim'])
    expect([cell('api-1', 'State'), cell('worker-9', 'State')]).toEqual(['Active', 'Acknowledged'])
    expect([cell('data-db-0', 'Section'), cell('data-db-0', 'Kind'), cell('data-db-0', 'Object type')]).toEqual(['Prometheus', 'Volume claim', 'Volume claim'])
    expect([cell('data-db-0', 'Source'), cell('api-1', 'Source')]).toEqual(['Prometheus', 'Kubernetes'])
  })
})

// --- As of a past moment (MX-35) ---

/** What the history answers as of 2026-12-01T14:00:00Z: made up, as the drawn screen. */
const THEN: AlertsAnswer = {
  asOf: '2026-12-01T14:00:00Z',
  at: '2026-12-02T09:00:00Z',
  keptDays: 90,
  activeNow: 12,
  clusters: [
    { id: 'local', name: 'prod' },
    { id: 'dev', name: 'dev' },
  ],
  alerts: [
    {
      id: 'h1',
      cluster: 'local',
      key: 'pod:storage/indexer-1',
      kind: 'pod',
      objectKind: 'Pod',
      namespace: 'storage',
      name: 'indexer-1',
      severity: 'failed',
      reason: 'ImagePullBackOff',
      message: 'Back-off pulling image registry.example/indexer:1.0',
      began: '2026-12-01T13:38:00Z',
      ended: '2026-12-01T15:02:00Z',
    },
    {
      id: 'h2',
      cluster: 'local',
      key: 'node:worker-037',
      kind: 'node',
      objectKind: 'Node',
      name: 'worker-037',
      severity: 'error',
      reason: 'Not ready',
      message: 'The kubelet stopped posting node status.',
      began: '2026-12-01T13:52:00Z',
      ended: '2026-12-01T14:20:00Z',
    },
    {
      id: 'h3',
      cluster: 'dev',
      key: 'pod:batch/report-29pzq',
      kind: 'pod',
      objectKind: 'Pod',
      namespace: 'batch',
      name: 'report-29pzq',
      severity: 'pending',
      reason: 'Unschedulable',
      message: '0 of 10 nodes have enough memory',
      began: '2026-11-12T09:14:00Z',
    },
  ],
}

describe('Observability › Alerts as of a past moment (MX-35)', () => {
  let asked: string[] = []
  let answer: () => Response
  beforeEach(() => {
    asked = []
    answer = () => new Response(JSON.stringify(THEN), { status: 200, headers: { 'Content-Type': 'application/json' } })
    vi.stubGlobal(
      'fetch',
      vi.fn((url: string) => {
        asked.push(url)
        return Promise.resolve(answer())
      }),
    )
  })

  it('lists what was active then, each with when it began and ended, and says so in a banner', async () => {
    go('#/observability/alerts?asOf=2026-12-01T14%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    // One request, for every cluster, of that moment.
    expect(asked).toEqual(['/api/v1/observability/alerts?cluster=local&cluster=dev&asOf=2026-12-01T14%3A00%3A00Z'])
    const banner = screen.getByTestId('alert-asof-banner')
    expect(banner.getAttribute('role')).toBe('status')
    expect(banner.textContent).toContain(`You are looking at ${momentText('2026-12-01T14:00:00Z')}.`)
    expect(momentText('2026-12-01T14:00:00Z')).toMatch(/^\w+day, \w+ \d+, 2026 at /)
    expect(banner.textContent).toContain('3 alerts were active then. 12 are active now.')
    expect(screen.getByTestId('alert-asof').textContent).toContain(`As of: ${fmtTs('2026-12-01T14:00:00Z')}`)
    const indexer = rows().find((r) => r.textContent?.includes('indexer-1'))!
    expect(within(indexer).getByTestId('alert-sev').textContent).toBe('Failed to start')
    expect(within(indexer).getByTestId('alert-says-head').textContent).toBe('ImagePullBackOff')
    expect(within(indexer).getByTestId('alert-says-text').textContent).toBe('Back-off pulling image')
    expect(within(indexer).getByTestId('alert-state').textContent).toBe('Resolved')
    expect(within(indexer).getByTestId('alert-began').textContent).toBe(fmtTs('2026-12-01T13:38:00Z'))
    expect(within(indexer).getByTestId('alert-ended').textContent).toBe(fmtTs('2026-12-01T15:02:00Z'))
    expect(within(indexer).getByTestId('alert-lasted').textContent).toBe('1h 24m')
    const node = rows().find((r) => r.textContent?.includes('worker-037'))!
    expect(within(node).getByTestId('alert-sev').textContent).toBe('Node not ready')
    expect(within(node).getByTestId('alert-lasted').textContent).toBe('28m')
    // Still active: no end, and it has lasted until now.
    const report = rows().find((r) => r.textContent?.includes('report-29pzq'))!
    expect(within(report).getByTestId('alert-ended').textContent).toBe('still active')
    expect(within(report).getByTestId('alert-state').textContent).toBe('Active')
    expect(within(report).getByTestId('alert-cluster').textContent).toBe('dev')
    expect(within(report).getByTestId('alert-lasted').textContent).toBe('19d')
    // Every alert listed was active then: there is no Hide resolved.
    expect(screen.queryByTestId('alert-active')).toBeNull()
    expect(screen.getByTestId('observability-alerts').textContent).toContain('Alerts are kept for 90 days.')
    expect([...document.querySelectorAll('[data-kind]')].map((b) => b.textContent)).toEqual(['All 3', 'Pods 2', 'Nodes 1', 'Volumes 0'])
  })

  it('asks only the cluster chosen, and goes back to now', async () => {
    go('#/observability/alerts?cluster=dev&asOf=2026-12-01T14%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(asked).toHaveLength(1))
    expect(asked[0]).toBe('/api/v1/observability/alerts?cluster=dev&asOf=2026-12-01T14%3A00%3A00Z')
    act(() => {
      fireEvent.click(screen.getByTestId('alert-asof-now'))
    })
    expect(window.location.hash).toBe('#/observability/alerts?cluster=dev')
    cleanup()
    render(<Page />)
    expect(screen.queryByTestId('alert-asof-banner')).toBeNull()
    expect(screen.getByTestId('alert-asof').textContent).toContain('As of: now')
    expect(rows()).toHaveLength(2)
  })

  it('sets the moment with its control: a past moment, in the browser’s time; one from now on is now', () => {
    go('#/observability/alerts')
    render(<Page />)
    expect(asked).toHaveLength(0)
    act(() => {
      fireEvent.click(screen.getByTestId('alert-asof'))
    })
    const input = screen.getByTestId('alert-asof-input') as HTMLInputElement
    expect(screen.getByRole('dialog', { name: 'As of' })).toBeTruthy()
    expect(input.max).toBe(input.value)
    act(() => {
      fireEvent.change(input, { target: { value: '2026-12-01T13:05' } })
    })
    act(() => {
      fireEvent.click(screen.getByTestId('alert-asof-show'))
    })
    const want = new Date('2026-12-01T13:05').toISOString().replace(/\.\d+Z$/, 'Z')
    expect(new URLSearchParams(window.location.hash.split('?')[1]).get('asOf')).toBe(want)
    expect(screen.queryByRole('dialog', { name: 'As of' })).toBeNull()
    cleanup()
    render(<Page />)
    act(() => {
      fireEvent.click(screen.getByTestId('alert-asof'))
    })
    expect((screen.getByTestId('alert-asof-input') as HTMLInputElement).value).toBe('2026-12-01T13:05')
    act(() => {
      fireEvent.change(screen.getByTestId('alert-asof-input'), { target: { value: '2026-12-02T15:30' } })
    })
    act(() => {
      fireEvent.click(screen.getByTestId('alert-asof-show'))
    })
    expect(window.location.hash).toBe('#/observability/alerts')
  })

  it('opens an alert as it was, with nothing to do to it from there', async () => {
    go('#/observability/alerts?asOf=2026-12-01T14%3A00%3A00Z&open=local%2Fnode%3Aworker-037')
    render(<Page />)
    const drawer = await screen.findByTestId('alert-drawer')
    expect(drawer.textContent).toContain(`Node on prod, as of ${fmtTs('2026-12-01T14:00:00Z')}`)
    expect(within(drawer).getByTestId('alert-event').textContent).toContain('The kubelet stopped posting node status.')
    expect(within(drawer).queryByTestId('alert-ack')).toBeNull()
    expect(within(drawer).queryByTestId('alert-troubleshoot')).toBeNull()
    expect(within(drawer).getByTestId('alert-open')).toBeTruthy()
    // Its own words alone: nothing is made up of its object's state now.
    expect(within(drawer).getByTestId('alert-message').textContent).toBe('Node not readyThe kubelet stopped posting node status.')
    expect(within(drawer).queryByTestId('alert-context')).toBeNull()
    expect(within(drawer).getByTestId('alert-timeline').getAttribute('href')).toBe(hourHref('local', '2026-12-01T13:52:00Z', NOW, { kind: 'Node', name: 'worker-037' }))
  })

  it('an alert still active then keeps the acknowledgment it has now', async () => {
    alerts[1]!.rows.push(alert('pod', 'report-29pzq', { key: 'pod:batch/report-29pzq', namespace: 'batch', ack: { by: 'ann', at: '2026-12-01T12:00:00Z', case: 'C-45' } }))
    go('#/observability/alerts?asOf=2026-12-01T14%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(within(rows().find((r) => r.textContent?.includes('report-29pzq'))!).getByTestId('alert-case').textContent).toBe('C-45')
  })

  it('says why the moment could not be read, and never that nothing was active', async () => {
    answer = () => new Response(JSON.stringify({ error: 'this console keeps no history of alerts' }), { status: 404, headers: { 'Content-Type': 'application/json' } })
    go('#/observability/alerts?asOf=2026-12-01T14%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('alert-unread').textContent).toContain('this console keeps no history of alerts'))
    const page = screen.getByTestId('observability-alerts')
    expect(page.textContent).not.toMatch(/No alert was active|No problems/)
    expect(page.getAttribute('data-unread')).toBe('')
  })
})

describe('Observability › Alerts while Kubernetes cannot be asked what may be seen (check-28)', () => {
  it('shows the alerts known to be the person’s, and never says how many or that there are none', () => {
    alerts = [
      { cluster: 'local', loaded: false, unasked: true, error: 'Kubernetes could not be asked what you may see: it is away.', rows: [] },
      { cluster: 'dev', loaded: true, error: '', rows: [] },
    ]
    render(<Page />)
    const page = screen.getByTestId('observability-alerts')
    expect(page.getAttribute('data-unread')).toBe('')
    expect(page.textContent).toContain('It is not known yet which alerts you may see.')
    expect(page.textContent).not.toMatch(/No problems|No alert/)
    expect(screen.getByTestId('alert-unread').textContent).toContain('prod: Kubernetes could not be asked what you may see: it is away.')
    expect(screen.getByTestId('alert-unread').textContent).not.toContain('as last read')
  })

  it('a history’s moment of when an alert began is its Began', () => {
    alerts[0]!.began = { 'pod:web/api-1': '2026-12-01T13:31:00Z' }
    render(<Page />)
    const api = rows().find((r) => r.textContent?.includes('api-1'))!
    expect(within(api).getByTestId('alert-began').textContent).toBe(fmtTs('2026-12-01T13:31:00Z'))
    expect(within(api).getByTestId('alert-lasted').textContent).toBe('29m')
  })
})

describe('the columns of the table', () => {
  // Each row is a grid of its own, so a column sized by its content is as
  // wide as that row's cell: an ended alert's time put its row out of line.
  it('size none by its content', () => {
    expect(ALERT_COLUMNS.filter((c) => /auto|content/.test(c.width)).map((c) => c.id)).toEqual([])
  })
})
