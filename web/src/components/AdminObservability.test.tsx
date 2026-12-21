// Administration › Observability (MX-36; MX-02, MX-03 the dialog's half;
// MX-35 History): the metrics sources from the server's answers, the
// monitors that honour labels, the source's dialog and its test in steps,
// the Role to copy or apply through Watson, and History's option.
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MetricSourceRow, MetricSourcesView, MetricTest } from '../api/metricSources'
import { AdminObservability, sectionOf } from './AdminObservability'
import { cleaned, formProblem, initialInput, onlyPermissionMissing, SourceDialog } from './AdminSourceDialog'
import { daysProblem } from './AdminHistory'

type Call = { method: string; url: string; body?: unknown }
let calls: Call[] = []
type Handler = (method: string, url: string, body: unknown) => { status?: number; body?: unknown }

function serve(h: Handler) {
  calls = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const body = init?.body ? JSON.parse(String(init.body)) : undefined
      const method = init?.method ?? 'GET'
      calls.push({ method, url, body })
      const r = h(method, url, body)
      const status = r.status ?? 200
      return { ok: status < 400, status, headers: new Headers(), json: async () => r.body ?? {} } as Response
    }),
  )
}

const manifest =
  'apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: 221b-metrics\n  namespace: cattle-monitoring-system\nrules:\n- apiGroups: [""]\n  resources: ["services/proxy"]\n  resourceNames: ["rancher-monitoring-prometheus:9090"]\n  verbs: ["get"]\n'

const ready: MetricSourceRow = {
  cluster: 'local',
  name: 'lakehouse-prod',
  local: true,
  running: true,
  source: {
    cluster: 'local',
    kind: 'proxy',
    namespace: 'monitoring',
    service: 'prometheus-operated',
    port: 9090,
    detectedStack: 'operator',
    version: 2,
    lastTest: { testedAt: '2026-12-04T10:00:00Z', ok: true, retentionSeconds: 15 * 86400, scrapeIntervalSeconds: 30 },
  },
  from: 'saved',
  found: 'Found: Prometheus Operator',
  candidates: [],
  state: 'ready',
  stateText: 'Ready.',
  monitors: [
    { kind: 'ServiceMonitor', namespace: 'monitoring', name: 'obs-kube-state-metrics', endpoints: 1, honouring: 1, targets: ['monitoring'], exporter: 'kube-state-metrics', expected: true },
    { kind: 'ServiceMonitor', namespace: 'analytics', name: 'engine-metrics', endpoints: 1, honouring: 1, targets: ['analytics'], expected: false },
  ],
  monitorsState: 'listed',
  mayApply: false,
  applyRefused: 'On its own cluster the console’s Role comes from the chart: set metrics.source.',
}

const proposed: MetricSourceRow = {
  cluster: 'dev',
  name: 'lakehouse-dev',
  running: true,
  source: { cluster: 'dev', kind: 'none', version: 0 },
  from: 'none',
  found: 'Found: Rancher monitoring',
  proposed: { cluster: 'dev', kind: 'proxy', namespace: 'cattle-monitoring-system', service: 'rancher-monitoring-prometheus', port: 9090, detectedStack: 'rancher-monitoring', version: 0, stackName: 'Rancher monitoring' },
  candidates: [],
  state: 'proposed',
  stateText: 'Found Rancher monitoring: confirm it, or set the source by hand.',
  manifest,
  monitors: [],
  monitorsState: 'absent',
  monitorsText: 'This cluster has no Prometheus Operator monitors (no monitoring.coreos.com API).',
  mayApply: true,
}

const nothing: MetricSourceRow = { ...proposed, cluster: 'lab', name: 'lab', proposed: undefined, found: 'Nothing found', state: 'none', manifest: undefined, monitorsState: 'listed' }

const refused: MetricTest = {
  steps: [
    { k: 'service', tone: 'ok', t: 'rancher-monitoring-prometheus, port 9090.' },
    { k: 'access', tone: 'err', t: 'Forbidden: its account may not get services/proxy for rancher-monitoring-prometheus:9090 in the namespace cattle-monitoring-system. Apply the Role below, then test again.' },
    { k: 'prometheus', tone: 'muted', t: 'Not reached.' },
    { k: 'retention', tone: 'muted', t: 'Not reached.' },
    { k: 'interval', tone: 'muted', t: 'Not reached.' },
  ],
  ok: false,
  summary: 'Forbidden',
  failedStep: 'access',
  error: 'Forbidden',
  retentionSeconds: 0,
  scrapeIntervalSeconds: 0,
  manifest,
  recorded: false,
}

const passed: MetricTest = {
  steps: [
    { k: 'service', tone: 'ok', t: 'rancher-monitoring-prometheus, port 9090.' },
    { k: 'access', tone: 'ok', t: 'Its account may get services/proxy.' },
    { k: 'prometheus', tone: 'ok', t: 'It answers the Prometheus API, version 3.12.0.' },
    { k: 'retention', tone: 'ok', t: 'It keeps 10 days (10d).' },
    { k: 'interval', tone: 'ok', t: 'It scrapes most targets every 1 min (40 of 40).' },
  ],
  ok: true,
  summary: 'Ready, version 3.12.0, keeps 10 days, scrapes every 1 min.',
  retentionSeconds: 10 * 86400,
  scrapeIntervalSeconds: 60,
  recorded: false,
}

const view = (over: Partial<MetricSourcesView> = {}): MetricSourcesView => ({ enabled: true, clusters: [ready, proposed, nothing], ...over })

beforeEach(() => {
  serve((_m, url) => (url.endsWith('/admin/metrics/sources') ? { body: view() } : {}))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('Metrics sources', () => {
  it('lists each cluster: where it reads from, how it was found, what it keeps, its state', async () => {
    render(<AdminObservability path={['observability']} onToast={vi.fn()} />)
    const rows = await screen.findAllByTestId('metrics-source-row')
    expect(rows.map((r) => r.getAttribute('data-state'))).toEqual(['ready', 'proposed', 'none'])
    expect(within(rows[0]!).getByTestId('metrics-source-where').textContent).toBe('monitoring / prometheus-operated : 9090')
    expect(within(rows[0]!).getByTestId('metrics-source-keeps').textContent).toBe('15 days')
    expect(within(rows[0]!).getByTestId('metrics-source-scrapes').textContent).toBe('30 s')
    expect(within(rows[0]!).getByTestId('metrics-source-state').textContent).toBe('Ready')
    expect(rows[1]!.textContent).toContain('Proposed: Through the API server')
    expect(within(rows[1]!).getByTestId('metrics-source-found').textContent).toBe('Found: Rancher monitoring')
    expect(within(rows[1]!).getByTestId('metrics-source-keeps').textContent).toBe('—')
    expect(screen.getByTestId('metrics-source-nothing').textContent).toContain('lab has no Prometheus')
  })

  it('lists the monitors that honour labels, kube-state-metrics expected, and says where none could be listed', async () => {
    render(<AdminObservability path={['observability']} onToast={vi.fn()} />)
    const box = await screen.findByTestId('label-monitors')
    const items = within(box).getAllByTestId('label-monitors-cluster')
    expect(items[0]!.textContent).toBe('lakehouse-prod: kube-state-metrics (expected), analytics / engine-metrics')
    expect(items[1]!.textContent).toContain('no Prometheus Operator monitors')
    expect(items[2]!.textContent).toBe('lab: none.')
  })

  it('says why with metrics off in the chart, and opens no dialog', async () => {
    serve((_m, url) => (url.endsWith('/admin/metrics/sources') ? { body: view({ enabled: false, clusters: [{ ...ready, state: 'off' }] }) } : {}))
    render(<AdminObservability path={['observability']} onToast={vi.fn()} />)
    expect((await screen.findByTestId('metrics-off')).textContent).toContain('metrics.enabled')
    expect((screen.getByTestId('metrics-source-edit') as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByTestId('metrics-source-state').textContent).toBe('Metrics off')
  })

  it('has its sections, Logs with nothing to set yet, and Early warnings from its own answer', async () => {
    expect(sectionOf(['observability'])).toBe('sources')
    expect(sectionOf(['observability', 'history'])).toBe('history')
    expect(sectionOf(['observability', 'early-warnings'])).toBe('early-warnings')
    expect(sectionOf(['observability', 'profiles'])).toBe('profiles')
    expect(sectionOf(['observability', 'detection'])).toBe('detection')
    expect(sectionOf(['observability', 'nonsense'])).toBe('sources')
    render(<AdminObservability path={['observability', 'logs']} onToast={vi.fn()} />)
    const page = screen.getByTestId('admin-observability')
    expect(screen.getAllByTestId('observability-section').map((a) => a.getAttribute('data-section'))).toEqual(['sources', 'logs', 'early-warnings', 'history', 'profiles', 'detection'])
    expect(screen.getByTestId('observability-logs').textContent).toContain('later iteration')
    expect(within(page).queryAllByRole('textbox')).toHaveLength(0)
    expect(within(page.querySelector('section')!).queryAllByRole('button')).toHaveLength(0)
    expect(calls).toHaveLength(0)
    expect(screen.getByTestId('admin-observability-activity').getAttribute('href')).toBe('#/observability/activity')
    cleanup()
    const early = { at: '2026-12-05T10:00:00Z', link: '', channels: [], live: 0, pilot: 0, silent: [], signatures: [], clusters: [], seriesCap: 5000, maxNamespaces: 50 }
    serve((_m, url) => (url.endsWith('/early-warnings') ? { body: early } : {}))
    render(<AdminObservability path={['observability', 'early-warnings']} onToast={vi.fn()} />)
    expect((await screen.findByTestId('early-warnings-no-channels')).textContent).toContain('Settings › Watson')
    expect(calls.map((c) => c.url)).toEqual(['/api/v1/admin/observability/early-warnings'])
  })
})

describe('The source’s dialog', () => {
  it('fills the form from what was found, and only with its kind’s fields', () => {
    expect(initialInput(proposed)).toMatchObject({ kind: 'proxy', namespace: 'cattle-monitoring-system', service: 'rancher-monitoring-prometheus', port: 9090 })
    expect(initialInput(ready)).toMatchObject({ kind: 'proxy', service: 'prometheus-operated' })
    expect(cleaned({ kind: 'none', namespace: 'x' })).toEqual({ kind: 'none' })
    expect(cleaned({ kind: 'direct', address: ' https://m.example.com ', namespace: 'x', credentialId: '' })).toEqual({
      kind: 'direct',
      address: 'https://m.example.com',
      credentialId: undefined,
      clusterLabel: undefined,
      clusterLabelValue: undefined,
    })
    expect(formProblem({ kind: 'proxy', namespace: 'm', service: 's', port: 0 })).toContain('port')
    expect(formProblem({ kind: 'proxy', namespace: 'm', service: 's', port: 9090, clusterLabel: 'cluster' })).toContain('cluster label')
    expect(formProblem({ kind: 'direct', address: 'metrics.example.com' })).toContain('https://')
    expect(formProblem({ kind: 'none' })).toBe('')
    expect(onlyPermissionMissing(proposed, refused, 'proxy')).toBe(true)
    expect(onlyPermissionMissing(proposed, passed, 'proxy')).toBe(false)
    expect(onlyPermissionMissing({ ...proposed, state: 'permission-missing' }, null, 'proxy')).toBe(true)
    expect(onlyPermissionMissing(proposed, refused, 'direct')).toBe(false)
  })

  it('tests in steps, says what to do, and offers Apply through Watson where only the permission is missing', async () => {
    let tested = refused
    serve((_method, url) => {
      if (url.endsWith('/admin/metrics/sources/dev/test')) return { body: tested }
      if (url.endsWith('/admin/metrics/sources/dev/role')) return { status: 202, body: { id: 'c1', status: 'pending' } }
      return {}
    })
    render(<SourceDialog row={proposed} onClose={vi.fn()} onSaved={vi.fn()} />)
    expect(screen.getByTestId('source-found').textContent).toContain('Rancher monitoring, in cattle-monitoring-system. The fields below are filled from it.')
    expect((screen.getByTestId('source-service') as HTMLInputElement).value).toBe('rancher-monitoring-prometheus')
    fireEvent.click(screen.getByTestId('source-test-run'))
    await screen.findByTestId('source-steps')
    expect(calls.at(-1)).toMatchObject({ method: 'POST', body: { kind: 'proxy', namespace: 'cattle-monitoring-system', service: 'rancher-monitoring-prometheus', port: 9090 } })
    const steps = screen.getAllByTestId('source-step')
    expect(steps.map((s) => [s.getAttribute('data-step'), s.getAttribute('data-tone')])).toEqual([
      ['service', 'ok'],
      ['access', 'err'],
    ])
    expect(steps[1]!.textContent).toContain('FailedThe console may reach it Forbidden')
    expect(screen.getByTestId('source-not-run').textContent).toBe('Not run: it answers as Prometheus · how far back it keeps data · how often it scrapes')
    expect(screen.getByTestId('source-manifest').textContent).toContain('Apply this on lakehouse-dev, then test again')
    expect(screen.getByTestId('source-manifest-text').textContent).toContain('resourceNames: ["rancher-monitoring-prometheus:9090"]')
    expect(screen.getByTestId('source-copy')).toBeTruthy()
    fireEvent.click(screen.getByTestId('source-apply'))
    await screen.findByTestId('source-note')
    expect(calls.at(-1)).toMatchObject({ method: 'POST', url: '/api/v1/admin/metrics/sources/dev/role', body: { kind: 'proxy', service: 'rancher-monitoring-prometheus', port: 9090 } })

    // Once the Role is there every step passes, with what it keeps.
    tested = passed
    fireEvent.click(screen.getByTestId('source-test-run'))
    await waitFor(() => expect(screen.getAllByTestId('source-step')).toHaveLength(5))
    expect(screen.getByTestId('source-test-summary').textContent).toContain('Keeps 10 days, scrapes every 1 min.')
    expect(screen.queryByTestId('source-apply')).toBeNull()
    expect(screen.queryByTestId('source-not-run')).toBeNull()
  })

  it('shows the manifest to copy, and no Watson, where the chart or the connection allow no change', async () => {
    serve(() => ({ body: refused }))
    render(<SourceDialog row={{ ...proposed, mayApply: false, applyRefused: 'lakehouse-dev is connected read-only, so the console changes nothing there.' }} onClose={vi.fn()} onSaved={vi.fn()} />)
    fireEvent.click(screen.getByTestId('source-test-run'))
    await screen.findByTestId('source-steps')
    expect(screen.queryByTestId('source-apply')).toBeNull()
    expect(screen.getByTestId('source-manifest-hint').textContent).toContain('Apply it by hand. lakehouse-dev is connected read-only')
    cleanup()
    render(<SourceDialog row={{ ...ready, state: 'permission-missing', manifest }} onClose={vi.fn()} onSaved={vi.fn()} />)
    expect(screen.queryByTestId('source-apply')).toBeNull()
    expect(screen.getByTestId('source-manifest-hint').textContent).toContain('metrics.source')
  })

  it('closes with Escape wherever the focus is', () => {
    const onClose = vi.fn()
    render(<SourceDialog row={ready} onClose={onClose} onSaved={vi.fn()} />)
    ;(document.activeElement as HTMLElement | null)?.blur()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(onClose).toHaveBeenCalled()
  })

  it('keeps the test it ran with what it saves: a save of the values tested tests the saved source, which the server keeps', async () => {
    const onSaved = vi.fn()
    serve((method, url) => {
      if (url.endsWith('/admin/metrics/sources/dev/test')) return { body: passed }
      if (method === 'PUT') return { body: { ...proposed, from: 'saved' } }
      return {}
    })
    render(<SourceDialog row={proposed} onClose={vi.fn()} onSaved={onSaved} />)
    fireEvent.click(screen.getByTestId('source-test-run'))
    await screen.findByTestId('source-steps')
    await waitFor(() => expect((screen.getByTestId('source-save') as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(screen.getByTestId('source-save'))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    const put = calls.findIndex((c) => c.method === 'PUT')
    expect(calls.slice(put).map((c) => [c.method, c.url, c.body === undefined])).toEqual([
      ['PUT', '/api/v1/admin/metrics/sources/dev', false],
      ['POST', '/api/v1/admin/metrics/sources/dev/test', true],
    ])
  })

  it('saves over the version it read, a direct address with its credential, or none', async () => {
    const onSaved = vi.fn()
    serve((method, url) => {
      if (url.includes('/credentials/choices')) return { body: { choices: [{ id: 'cr1', name: 'mimir read', kind: 'token', endpoint: 'https://mimir.example.net' }] } }
      if (method === 'PUT') return { body: { ...ready } }
      return {}
    })
    render(<SourceDialog row={ready} onClose={vi.fn()} onSaved={onSaved} />)
    fireEvent.click(screen.getByTestId('source-kind-direct'))
    fireEvent.change(screen.getByTestId('source-address'), { target: { value: 'https://mimir.example.net' } })
    await waitFor(() => expect(screen.getByTestId('source-credential').querySelectorAll('option')).toHaveLength(2))
    fireEvent.change(screen.getByTestId('source-credential'), { target: { value: 'cr1' } })
    fireEvent.change(screen.getByTestId('source-cluster-label'), { target: { value: 'cluster' } })
    fireEvent.change(screen.getByTestId('source-cluster-value'), { target: { value: 'edge-01' } })
    fireEvent.click(screen.getByTestId('source-save'))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(calls.at(-1)).toMatchObject({
      method: 'PUT',
      url: '/api/v1/admin/metrics/sources/local',
      body: { kind: 'direct', address: 'https://mimir.example.net', credentialId: 'cr1', clusterLabel: 'cluster', clusterLabelValue: 'edge-01', version: 2 },
    })
    cleanup()
    render(<SourceDialog row={proposed} onClose={vi.fn()} onSaved={onSaved} />)
    fireEvent.click(screen.getByTestId('source-kind-none'))
    expect(screen.queryByTestId('source-test')).toBeNull()
    fireEvent.click(screen.getByTestId('source-save'))
    await waitFor(() => expect(calls.at(-1)).toMatchObject({ method: 'PUT', url: '/api/v1/admin/metrics/sources/dev', body: { kind: 'none', version: 0 } }))
  })
})

describe('History', () => {
  const options = {
    sets: [
      {
        id: 'observability.history_days',
        group: 'History of alerts',
        name: '',
        options: [{ id: 'observability.history_days', name: 'Days of history', description: '', kind: 'int', value: 90, default: 90, changed: false, min: 1, max: 3650, unit: 'days', version: 3 }],
      },
    ],
  }
  const history = {
    at: '2026-12-05T10:00:00Z',
    days: 90,
    kept: {
      kinds: [
        { kind: 'pod', rows: 11950, oldest: '2026-09-05T14:10:00Z' },
        { kind: 'node', rows: 1402 },
        { kind: 'pvc', rows: 856 },
        { kind: 'early-warning', rows: 12 },
        { kind: 'anomaly', rows: 36 },
        { kind: 'trend', rows: 2 },
      ],
      clusters: [],
      oldest: '2026-09-05T14:10:00Z',
      since: '2026-09-01T00:00:00Z',
      lastSweep: { at: '2026-12-05T03:00:00Z', before: '2026-09-06T03:00:00Z', deleted: 42 },
    },
    clusters: [
      { cluster: 'local', name: 'lakehouse-prod', asOfFrom: '2026-09-06T10:00:00Z', bound: 'days', store: 'kept', storeSeconds: 15 * 86400, storeFrom: '2026-11-20T10:00:00Z' },
      { cluster: 'dev', name: 'lakehouse-dev', asOfFrom: '2026-10-02T09:31:00Z', bound: 'connected', store: 'untested' },
      { cluster: 'lab', name: 'lab', asOfFrom: '2026-11-30T16:02:00Z', bound: 'connected', store: 'none' },
    ],
  }

  it('sets the days with the Save bar, says what lowering deletes, and how far back each cluster reaches', async () => {
    serve((method, url) => {
      if (url.endsWith('/admin/options')) return { body: options }
      if (url.endsWith('/admin/observability/history')) return { body: history }
      if (method === 'PUT') return { body: options }
      return {}
    })
    render(<AdminObservability path={['observability', 'history']} onToast={vi.fn()} />)
    const days = (await screen.findByTestId('history-days')) as HTMLInputElement
    expect(days.value).toBe('90')
    expect(screen.getByTestId('history-days-hint').textContent).toContain('90 as built in, from 1 to 3,650. Older rows are deleted once a day. Also in All options, under History of alerts.')
    const rows = screen.getAllByTestId('history-cluster')
    expect(within(rows[0]!).getByTestId('history-store').textContent).toMatch(/^15 days, from /)
    expect(within(rows[1]!).getByTestId('history-asof').textContent).toContain('connected that day')
    expect(within(rows[1]!).getByTestId('history-store').textContent).toBe('Not tested yet')
    expect(within(rows[2]!).getByTestId('history-store').textContent).toBe('No metrics source')
    expect(screen.getAllByTestId('history-kind').map((k) => k.textContent)).toEqual(['Pod11,950', 'Node1,402', 'Volume claim856', 'Early warning12', 'Anomaly36', 'Trend2'])
    expect(screen.getByTestId('history-lowering').getAttribute('data-tone')).toBeNull()
    // When the daily sweep last ran, and what it deleted.
    expect(screen.getByTestId('history-swept').textContent).toBe(
      `Last swept ${new Date('2026-12-05T03:00:00Z').toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}: 42 rows older than ${new Date('2026-09-06T03:00:00Z').toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })} deleted.`,
    )

    fireEvent.change(days, { target: { value: '0' } })
    expect(screen.getByRole('alert').textContent).toBe('From 1 to 3,650.')
    fireEvent.change(days, { target: { value: '30' } })
    expect(screen.getByTestId('history-lowering').getAttribute('data-tone')).toBe('warn')
    fireEvent.click(screen.getByTestId('history-save'))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')).toMatchObject({
      url: '/api/v1/admin/options/observability.history_days',
      body: { values: { 'observability.history_days': 30 }, reset: [], versions: { 'observability.history_days': 3 } },
    })
  })

  it('takes 1 to 3,650 whole days', () => {
    expect(daysProblem(1, undefined)).toBe('')
    expect(daysProblem(3650, undefined)).toBe('')
    expect(daysProblem(3651, undefined)).toBe('From 1 to 3,650.')
    expect(daysProblem(1.5, undefined)).not.toBe('')
  })
})
