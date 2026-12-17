// Observability › Alerts, the cluster's own (MX-27; AlertsClusterOwn): the
// rules the cluster's Prometheus fires itself are rows of their own kind,
// behind their own filter, and open a drawer of their rule, words, labels
// and the hour on the Timeline; As of a past moment they come from the
// answer's ALERTS; a moment before the store's reach says so.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AlertsAnswer, AnsweredAlert, ClusterAlerts } from '../../api/alertsAcross'
import { byCluster, resetAlertsAcrossForTests } from '../../api/alertsAcross'
import type { AlertRow } from '../../api/types'
import { setRouteForTests, useRoute } from '../../lib/router'
import { AlertsTab, hourHref } from '../AlertsTab'

vi.mock('../aiops/AlertReports', () => ({ AlertAckTag: () => <span data-testid="ack-tag" />, AlertReports: () => null }))
vi.mock('../Sherlock', async (original) => ({
  ...(await original<typeof import('../Sherlock')>()),
  AskSherlock: ({ question, testId }: { question: string; testId?: string }) => <button data-testid={testId} data-question={question} />,
}))

Element.prototype.scrollTo = () => {}

const NOW = Date.parse('2026-12-04T17:02:00Z')
const clusters = [{ id: 'local', name: 'lakehouse-prod' }]

const own = (over: Partial<AnsweredAlert> = {}): AnsweredAlert => ({
  cluster: 'local',
  key: 'prometheus:ExecutorRestarting:3d7621dda5844e33',
  kind: 'prometheus',
  objectKind: 'Pod',
  namespace: 'analytics',
  name: 'engine-executor-4',
  severity: 'warning',
  reason: 'ExecutorRestarting',
  message: 'An engine executor is restarting.',
  began: '2026-12-04T17:00:00Z',
  own: {
    rule: 'ExecutorRestarting',
    storeSeverity: 'warning',
    labels: { alertname: 'ExecutorRestarting', severity: 'warning', namespace: 'analytics', pod: 'engine-executor-4', container: 'executor', job: 'kube-state-metrics' },
    summary: 'An engine executor is restarting.',
    description: 'engine-executor restarted in the last 5 minutes.',
    runbookUrl: 'https://runbooks.example.com/executorrestarting',
  },
  ...over,
})

const pod: AlertRow = { key: 'pod:web/api-1', kind: 'pod', severity: 'failed', name: 'api-1', namespace: 'web', status: 'CrashLoopBackOff', statusTone: 'err', events: [] }

let alerts: ClusterAlerts[] = []

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

function Page() {
  const route = useRoute()
  return <AlertsTab route={route} now={NOW} onToast={() => undefined} clusters={clusters} alerts={alerts} chosen="" onChoose={() => undefined} />
}

const rows = () => screen.queryAllByTestId('alert-row')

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
      rows: [pod],
      own: [
        own(),
        own({
          key: 'prometheus:KubePersistentVolumeFillingUp:1',
          objectKind: 'PersistentVolumeClaim',
          namespace: 'shop',
          name: 'data-db-0',
          severity: 'error',
          reason: 'KubePersistentVolumeFillingUp',
          message: 'The volume is only 3% free.',
          own: { rule: 'KubePersistentVolumeFillingUp', labels: {} },
        }),
      ],
      ownState: { state: 'read', since: '2026-11-19T17:02:00Z' },
    },
  ]
  go('#/observability/alerts')
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  resetAlertsAcrossForTests()
})

describe("the cluster's own alerts", () => {
  it('are rows of their own kind, tagged, with the rule and its words, behind their filter', () => {
    render(<Page />)
    expect(rows()).toHaveLength(3)
    const own = rows().filter((r) => within(r).getByTestId('alert-sev').textContent === 'Cluster’s own')
    expect(own).toHaveLength(2)
    expect(
      own
        .map((r) => [within(r).getByTestId('alert-says-head').textContent, within(r).getByTestId('alert-says-text').textContent, within(r).getByTestId('alert-object-type').textContent, within(r).getByTestId('alert-state').textContent])
        .sort(),
    ).toEqual([
      ['ExecutorRestarting', 'An engine executor is restarting.', 'Pod', 'Active'],
      ['KubePersistentVolumeFillingUp', 'The volume is only 3% free.', 'Volume claim', 'Active'],
    ])
    const tones = own.map((r) => within(r).getByTestId('alert-sev').getAttribute('data-tone')).sort()
    expect(tones).toEqual(['err', 'warn'])
    const objects = own.map((r) => within(r).getByTestId('alert-object').textContent).sort()
    expect(objects).toEqual(['analytics / engine-executor-4', 'shop / data-db-0'])
    // The filter: Cluster's own 2.
    const btn = document.querySelector('[data-kind="own"]')!
    expect(btn.textContent).toContain('Cluster’s own')
    expect(btn.textContent).toContain('2')
    fireEvent.click(btn)
    expect(rows()).toHaveLength(2)
    expect(window.location.hash).toContain('kind=own')
    // The note says where they come from and how far back.
    expect(screen.getByTestId('alert-own-note').textContent).toContain('read from its store’s ALERTS series, which reach back to')
  })

  it('open a drawer of their rule, words, runbook and labels, and the hour on the Timeline; no Acknowledge', () => {
    go('#/observability/alerts?open=' + encodeURIComponent('local/prometheus:ExecutorRestarting:3d7621dda5844e33'))
    render(<Page />)
    const card = screen.getByTestId('alert-own')
    expect(card.textContent).toContain('Cluster’s own · warning')
    expect(card.textContent).toContain('Rule ExecutorRestarting, severity warning')
    expect(screen.getByTestId('alert-own-summary').textContent).toBe('An engine executor is restarting.')
    expect(card.textContent).toContain('engine-executor restarted in the last 5 minutes.')
    expect(within(card).getByText('Runbook').getAttribute('href')).toBe('https://runbooks.example.com/executorrestarting')
    expect(screen.getByTestId('alert-own-labels').textContent).toContain('podengine-executor-4')
    expect(screen.queryByTestId('alert-ack')).toBeNull()
    const href = screen.getByTestId('alert-own-timeline').getAttribute('href')!
    expect(href).toBe(hourHref('local', '2026-12-04T17:00:00Z', NOW, { kind: 'Pod', namespace: 'analytics', name: 'engine-executor-4' }))
    expect(href).toContain('object=Pod%2Fanalytics%2Fengine-executor-4')
    expect(href).toContain('from=2026-12-04T16%3A02%3A00Z')
    expect(href).toContain('to=2026-12-04T17%3A02%3A00Z')
    expect(screen.getByTestId('alert-troubleshoot').getAttribute('data-question')).toContain('The cluster’s own Prometheus rule ExecutorRestarting is firing on Pod analytics / engine-executor-4')
  })

  it('leave a runbook that is not a web address unlinked', () => {
    alerts[0]!.own = [own({ own: { rule: 'X', labels: {}, runbookUrl: 'javascript:alert(1)' } })]
    go('#/observability/alerts?open=' + encodeURIComponent('local/prometheus:ExecutorRestarting:3d7621dda5844e33'))
    render(<Page />)
    expect(within(screen.getByTestId('alert-own')).queryByText('Runbook')).toBeNull()
  })

  it('say why none are shown where they could not be read', () => {
    alerts[0]!.own = []
    alerts[0]!.ownState = { state: 'failed', message: 'the cluster’s own alerts cannot be read from its store: unreachable' }
    render(<Page />)
    expect(screen.getByTestId('alert-own-unread').textContent).toBe('lakehouse-prod: its own alerts are not shown: the cluster’s own alerts cannot be read from its store: unreachable')
  })

  it('come from the answer of the moment As of, and a moment before the reach says so', async () => {
    const then: AlertsAnswer = {
      asOf: '2026-12-04T16:28:00Z',
      at: '2026-12-04T17:02:00Z',
      clusters: [{ id: 'local', name: 'lakehouse-prod', own: { state: 'read', since: '2026-11-19T17:02:00Z' } }],
      alerts: [own({ name: 'engine-executor-2', began: '2026-12-04T16:25:00Z' })],
      activeNow: 1,
    }
    let answer = then
    vi.stubGlobal(
      'fetch',
      vi.fn(() => Promise.resolve(new Response(JSON.stringify(answer), { status: 200, headers: { 'Content-Type': 'application/json' } }))),
    )
    go('#/observability/alerts?asOf=2026-12-04T16%3A28%3A00Z')
    const { unmount } = render(<Page />)
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(within(rows()[0]!).getByTestId('alert-object').textContent).toBe('analytics / engine-executor-2')
    expect(within(rows()[0]!).getByTestId('alert-ended').textContent).toBe('still active')
    unmount()
    answer = { ...then, asOf: '2026-11-01T00:00:00Z', alerts: [], clusters: [{ id: 'local', own: { state: 'too-early', message: 'the cluster’s store holds data from 2026-11-19T17:02:00Z on, so its own alerts of that moment are gone' } }] }
    go('#/observability/alerts?asOf=2026-11-01T00%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('alert-own-unread').textContent).toContain('so its own alerts of that moment are gone'))
  })

  it('are kept apart from the rows when the answer is read', () => {
    const a: AlertsAnswer = {
      at: '2026-12-04T17:02:00Z',
      clusters: [{ id: 'local', own: { state: 'read' } }],
      alerts: [
        { ...own(), row: undefined },
        { cluster: 'local', key: pod.key, kind: 'pod', objectKind: 'Pod', name: 'api-1', severity: 'failed', row: pod },
      ],
    }
    const [c] = byCluster(['local'], a)
    expect(c!.rows).toEqual([pod])
    expect(c!.own).toHaveLength(1)
    expect(c!.ownState).toEqual({ state: 'read' })
  })
})
