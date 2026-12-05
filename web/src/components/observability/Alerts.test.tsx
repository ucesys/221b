// Observability › Alerts (MX-34): every cluster's alerts in the drawn
// table, with a cluster filter; a row opens its alert, with its events and
// what can be done about it (P4-07, owner-49).
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ClusterAlerts } from '../../api/alertsAcross'
import type { AlertEntry, AlertRow } from '../../api/types'
import { setRouteForTests, useRoute } from '../../lib/router'
import { download } from '../../lib/xlsx'
import { acknowledge } from '../../api/acks'
import { AlertsTab, alertTag, beganOf } from '../AlertsTab'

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
