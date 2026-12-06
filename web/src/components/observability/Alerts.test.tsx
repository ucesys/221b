// Observability › Alerts (MX-34, MX-35): every cluster's alerts in the
// drawn table, with a cluster filter; a row opens its alert, with its
// events and what can be done about it (P4-07, owner-49); As of a past
// moment, what the history of alerts says was active then.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AlertsAnswer, ClusterAlerts } from '../../api/alertsAcross'
import type { AlertEntry, AlertRow } from '../../api/types'
import { setRouteForTests, useRoute } from '../../lib/router'
import { download } from '../../lib/xlsx'
import { fmtTs } from '../../lib/format'
import { acknowledge } from '../../api/acks'
import { ALERT_COLUMNS } from '../AlertsTab'
import { AlertsTab, alertTag, beganOf, momentText } from '../AlertsTab'

vi.mock('../../api/acks', async (original) => ({ ...(await original<typeof import('../../api/acks')>()), acknowledge: vi.fn(() => Promise.resolve()) }))
vi.mock('../aiops/AlertReports', () => ({ AlertAckTag: () => <span data-testid="ack-tag" />, AlertReports: () => null }))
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

function Page() {
  const route = useRoute()
  const chosen = route.params.get('cluster') ?? ''
  return <AlertsTab route={route} now={NOW} onToast={() => undefined} clusters={clusters} alerts={alerts} chosen={chosen} onChoose={(c) => go(c ? `#/observability/alerts?cluster=${c}` : '#/observability/alerts')} />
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
    expect(head).toEqual(['Alert', 'What it said', 'Object', 'Cluster', 'Began', 'Ended', 'Lasted', 'Case'])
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
    expect(within(api).getByTestId('alert-said').textContent).toContain('CrashLoopBackOff: back-off restarting failed container')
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
    expect(within(drawer).getByTestId('alert-open-volume').getAttribute('href')).toBe('#/c/dev/storage?peek=claim%3Aweb%2Fdata-0')
    await act(async () => {
      fireEvent.click(within(drawer).getByTestId('alert-ack'))
    })
    expect(acknowledge).toHaveBeenCalledWith('dev', 'pvc:web/data-0', true)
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
    expect(within(indexer).getByTestId('alert-said').textContent).toContain('ImagePullBackOff: back-off pulling image')
    expect(within(indexer).getByTestId('alert-began').textContent).toBe(fmtTs('2026-12-01T13:38:00Z'))
    expect(within(indexer).getByTestId('alert-ended').textContent).toBe(fmtTs('2026-12-01T15:02:00Z'))
    expect(within(indexer).getByTestId('alert-lasted').textContent).toBe('1h 24m')
    const node = rows().find((r) => r.textContent?.includes('worker-037'))!
    expect(within(node).getByTestId('alert-sev').textContent).toBe('Node not ready')
    expect(within(node).getByTestId('alert-lasted').textContent).toBe('28m')
    // Still active: no end, and it has lasted until now.
    const report = rows().find((r) => r.textContent?.includes('report-29pzq'))!
    expect(within(report).getByTestId('alert-ended').textContent).toBe('still active')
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
