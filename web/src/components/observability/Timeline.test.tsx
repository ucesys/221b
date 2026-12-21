// Observability › Timeline (MX-16), as drawn: the address is read into the
// answer's request, the lines are listed in the server's order with their
// kinds and sources, the chart has the marks and the span before the
// store's reach, Show and the window are kept in the address, and Add to
// case sends the timeline to a case.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { numberMarks, type TimelineAnswer, type TimelineEvent } from '../../lib/timeline'
import type { ChartMoment } from '../MetricChart'
import { parseHash, setRouteForTests, timelineHref, timelineLinkOf, useRoute } from '../../lib/router'
import { Timeline, windowText } from './Timeline'
import { setPref } from '../../lib/prefs'
import { setZone, ZONE_KEY } from '../../lib/zone'

type Drawn = { moments?: ChartMoment[]; onMoments?: (ms: ChartMoment[]) => void; before?: { from: number; caption: string }; title: string; subtitle?: string; lines: unknown[]; legendOfOne?: boolean }
const charts: Drawn[] = []
vi.mock('../MetricChart', async (original) => ({
  ...(await original<typeof import('../MetricChart')>()),
  MetricChart: (p: Drawn) => {
    charts.push(p)
    return <div data-testid="timeline-chart">{p.title}</div>
  },
}))
vi.mock('../Sherlock', async (original) => ({
  ...(await original<typeof import('../Sherlock')>()),
  AskSherlock: ({ question, testId }: { question: string; testId?: string }) => <button data-testid={testId} data-question={question} />,
}))

const NOW = Date.parse('2026-12-04T18:30:00Z')
const clusters = [
  { id: 'local', name: 'lakehouse-prod' },
  { id: 'dev', name: 'lakehouse-dev' },
]

const DAY: TimelineAnswer = {
  cluster: 'local',
  object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' },
  from: '2026-12-04T09:00:00Z',
  to: '2026-12-04T18:00:00Z',
  chart: {
    key: 'finding',
    title: 'Memory of StatefulSet engine-executor, lowest value in each 20 minutes',
    subtitle: 'analytics · 6 replicas',
    unit: 'bytes',
    state: 'ready',
    metrics: ['container_memory_working_set_bytes'],
    series: [{ line: 'use', role: 'use', name: 'pod engine-executor-0', points: [[1796374800, '2147483648']] }],
    reach: { from: '2026-12-04T08:00:00Z', basis: 'retention', retentionSeconds: 86400 },
  },
  shaded: { from: '2026-12-04T09:12:00Z', to: '2026-12-04T18:00:00Z' },
  marks: [
    { at: '2026-12-04T09:10:00Z', kind: 'change', text: 'Helm release engine revision 41 deployed', source: '221B record' },
    { at: '2026-12-04T16:25:00Z', about: true, kind: 'kubernetes', text: 'engine-executor-2 restarted, reason OOMKilled', source: 'kube-state-metrics' },
  ],
  events: [
    { at: '2026-12-04T09:10:00Z', kind: 'change', text: 'Helm release engine revision 41 deployed', source: '221B record', link: '#/helm/analytics/engine' },
    { at: '2026-12-04T09:12:00Z', kind: 'metric', text: 'Memory floor of StatefulSet engine-executor starts rising, on all 6 replicas', source: 'Prometheus' },
    { at: '2026-12-04T11:10:00Z', kind: 'trend', text: 'Trend raised: reaches the 8 GiB limit in 5 to 7 hours', source: 'Observability', severity: 'medium', severityWord: 'medium risk' },
    { at: '2026-12-04T16:25:00Z', about: true, kind: 'kubernetes', text: 'engine-executor-2 restarted, reason OOMKilled', source: 'kube-state-metrics', severity: 'high', severityWord: 'OOMKilled' },
    { at: '2026-12-04T16:27:00Z', kind: 'alert', text: 'Alert: engine-executor-2, OOMKilled', source: 'Kubernetes', severity: 'high', severityWord: 'OOMKilled (Kubernetes)' },
    { at: '2026-12-04T16:27:00Z', about: true, kind: 'cluster-alert', text: 'Prometheus alert ExecutorRestarting firing on engine-executor-2', source: 'Prometheus', severity: 'medium', severityWord: 'warning (Prometheus)' },
  ],
  cut: ['the early warnings: the database is away'],
  reach: { from: '2026-12-04T08:00:00Z', basis: 'retention', retentionSeconds: 86400 },
}

let asked: { url: string; init?: RequestInit }[] = []
let answer: () => Response

function go(hash: string) {
  window.history.replaceState(null, '', hash)
  setRouteForTests(hash)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

const toasts: string[] = []
function Page() {
  const route = useRoute()
  return <Timeline route={route} me={null} now={NOW} onToast={(m) => toasts.push(m)} clusters={clusters} />
}

const json = (v: unknown) => new Response(JSON.stringify(v), { status: 200, headers: { 'Content-Type': 'application/json' } })

beforeEach(() => {
  asked = []
  charts.length = 0
  toasts.length = 0
  answer = () => json(DAY)
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string, init?: RequestInit) => {
      asked.push({ url, init })
      if (url.endsWith('/timeline/case')) return Promise.resolve(json({ case: 'C-51', lines: 6, charts: 1 }))
      return Promise.resolve(answer())
    }),
  )
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const lines = () => screen.queryAllByTestId('timeline-line')

describe('the Timeline', () => {
  it('asks for what its address names and lists the lines in order, each with its kind and where it came from', async () => {
    go(timelineHref({ cluster: 'local', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, from: '2026-12-04T09:00:00Z', to: '2026-12-04T18:00:00Z' }))
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(asked[0]!.url).toBe('/api/v1/observability/timeline?cluster=local&object=StatefulSet%2Fanalytics%2Fengine-executor&from=2026-12-04T09%3A00%3A00Z&to=2026-12-04T18%3A00%3A00Z')
    expect(lines().map((l) => within(l).getByTestId('timeline-text').textContent)).toEqual(DAY.events.map((e) => e.text))
    expect(lines().map((l) => l.getAttribute('data-kind'))).toEqual(['change', 'metric', 'trend', 'kubernetes', 'alert', 'cluster-alert'])
    expect(lines().map((l) => within(l).getByTestId('timeline-source').textContent)).toEqual(['221B record', 'Prometheus', 'Observability', 'kube-state-metrics', 'Kubernetes', 'Prometheus'])
    expect(within(lines()[0]!).getByRole('link').getAttribute('href')).toBe('#/helm/analytics/engine')
    expect(within(lines()[3]!).getByTestId('timeline-time').getAttribute('title')).toMatch(/^Within a scrape of /)
    expect(screen.getByTestId('timeline-cut').textContent).toBe('Not read: the early warnings: the database is away')
    // The chart: its marks dashed, the span before the store's reach.
    const c = charts.at(-1)!
    // Its title and the line under it are the server's (MX-76); one line has no legend.
    expect(c.title).toBe('Memory of StatefulSet engine-executor, lowest value in each 20 minutes')
    expect(c.subtitle).toBe('analytics · 6 replicas')
    expect(c.legendOfOne).toBe(false)
    expect(c.moments?.map((m) => m.at)).toEqual([Date.parse('2026-12-04T09:10:00Z'), Date.parse('2026-12-04T16:25:00Z')])
    // Numbered in time order, in their kinds' tones, as their lines are (MX-51).
    expect(c.moments?.map((m) => [m.n, m.tone])).toEqual([
      [1, 'info'],
      [2, 'err'],
    ])
    expect(c.before).toBeUndefined()
    expect(screen.getByTestId('timeline-object').textContent).toContain('analytics / engine-executor')
    expect(screen.getByTestId('timeline-window').textContent).toBe(windowText(DAY.from, DAY.to))
    expect(screen.getByTestId('timeline-ask').getAttribute('data-question')).toContain('StatefulSet analytics/engine-executor')
  })

  it('hatches the span before the store reaches', async () => {
    answer = () => json({ ...DAY, chart: { ...DAY.chart!, reach: { from: '2026-12-04T12:00:00Z', basis: 'retention', retentionSeconds: 21600 } } })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(charts.length).toBeGreaterThan(0))
    expect(charts.at(-1)!.before?.from).toBe(Date.parse('2026-12-04T12:00:00Z'))
  })

  it('keeps Show and the window in the address, and asks again', async () => {
    go('#/observability/timeline?cluster=local&object=StatefulSet%2Fanalytics%2Fengine-executor')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    fireEvent.click(document.querySelector('[data-show="alerts"]')!)
    expect(new URLSearchParams(window.location.hash.split('?')[1]).get('show')).toBe('alerts')
    await waitFor(() => expect(asked.at(-1)!.url).toContain('&show=alerts'))
    // The window's quick spans end now.
    fireEvent.click(screen.getByTestId('timeline-window'))
    fireEvent.click(within(screen.getByTestId('timeline-window-dialog')).getByText('Last 1h'))
    const q = new URLSearchParams(window.location.hash.split('?')[1])
    expect(q.get('from')).toBe('2026-12-04T17:30:00Z')
    expect(q.get('to')).toBe('2026-12-04T18:30:00Z')
    expect(q.get('object')).toBe('StatefulSet/analytics/engine-executor')
    // The whole cluster.
    fireEvent.change(screen.getByTestId('timeline-object'), { target: { value: 'cluster' } })
    expect(new URLSearchParams(window.location.hash.split('?')[1]).get('object')).toBeNull()
  })

  // MX-85: a metric line is the onset of its anomaly or trend, which it links to, or, on an
  // object's own Timeline, a series of the object's that moved most: Onset, Moved.
  it('says a metric line’s kind as what it is: Onset, or Moved (MX-85)', async () => {
    answer = () =>
      json({
        ...DAY,
        events: [
          { at: '2026-12-04T09:12:00Z', kind: 'metric', text: 'Memory floor of StatefulSet engine-executor starts rising', source: 'Prometheus', link: '#/observability/timeline/a-1' },
          { at: '2026-12-04T09:40:00Z', about: true, kind: 'metric', text: 'vCPU of pod engine-executor-0 rose from 0.2 to 1.4', source: 'Prometheus' },
        ],
      })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(2))
    expect(lines().map((l) => within(l).getByTestId('timeline-kind').textContent)).toEqual(['Onset', 'Moved'])
    expect(screen.queryByText('Metric')).toBeNull()
  })

  it('offers what Kubernetes saw beside the changes (MX-47)', async () => {
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect([...document.querySelectorAll('[data-show]')].map((b) => b.textContent)).toEqual(['Everything', 'Changes', 'Kubernetes', 'Alerts', 'Anomalies'])
    fireEvent.click(document.querySelector('[data-show="kubernetes"]')!)
    await waitFor(() => expect(asked.at(-1)!.url).toContain('&show=kubernetes'))
  })

  it('says nothing of the alerts already active when the window starts (MX-73)', async () => {
    // An answer of a server from before it.
    answer = () => json({ ...DAY, already: { count: 3, words: '3 alerts were already active when this window starts', link: '#/observability/alerts?cluster=local' } })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(screen.queryByTestId('timeline-already')).toBeNull()
    expect(document.body.textContent).not.toContain('already active')
  })

  it('says each line’s severity on one scale, the word it was read from where it is pointed at, the lines in their order (MX-75)', async () => {
    go('#/observability/timeline?cluster=local&object=StatefulSet%2Fanalytics%2Fengine-executor')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['#On the chart', 'Time', 'Kind', 'Severity', 'What happened', 'From'])
    const cells = lines().map((l) => within(l).getByTestId('timeline-severity'))
    expect(cells.map((c) => c.querySelector('.rk-tag')?.firstChild?.textContent ?? '')).toEqual(['', '', 'Medium', 'High', 'High', 'Medium'])
    expect(cells.map((c) => c.dataset.tip ?? '')).toEqual(['', '', 'medium risk', 'OOMKilled', 'OOMKilled (Kubernetes)', 'warning (Prometheus)'])
    expect(cells.map((c) => c.querySelector('.rk-tag')?.getAttribute('data-tone') ?? '')).toEqual(['', '', 'warn', 'err', 'err', 'warn'])
    // A screen reader is told the word too.
    expect(cells[4]!.textContent).toBe('High: OOMKilled (Kubernetes)')
    // Rows stay in the server's order, which is time's.
    expect(lines().map((l) => within(l).getByTestId('timeline-text').textContent)).toEqual(DAY.events.map((e) => e.text))
  })

  it('numbers the alerts and the cases the chart marks, each in its kind’s tone (MX-74)', async () => {
    const at = (m: string) => `2026-12-04T${m}:00Z`
    const events: TimelineEvent[] = [
      { at: at('16:25'), about: true, kind: 'kubernetes', text: 'engine-executor-2 restarted, reason OOMKilled', source: 'kube-state-metrics' },
      { at: at('16:27'), kind: 'alert', text: 'Alert: engine-executor-2, OOMKilled', source: 'Kubernetes' },
      { at: at('16:27'), about: true, kind: 'cluster-alert', text: 'Prometheus alert ExecutorRestarting firing on engine-executor-2', source: 'Prometheus' },
      { at: at('16:40'), kind: 'case', text: 'Case C-12 opened', source: '221B record' },
    ]
    answer = () => json({ ...DAY, marks: events, events })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(4))
    expect(lines().map((l) => within(l).queryByTestId('timeline-mark')?.textContent ?? '')).toEqual(['1', '2', '3', '4'])
    expect(lines().map((l) => within(l).getByTestId('timeline-mark').dataset.tone)).toEqual(['err', 'err', 'err', 'info'])
    expect(charts.at(-1)!.moments?.map((m) => [m.n, m.tone])).toEqual([
      [1, 'err'],
      [2, 'err'],
      [3, 'err'],
      [4, 'info'],
    ])
  })

  it("opens on an anomaly's object and window", async () => {
    go(timelineHref({ cluster: 'local', anomaly: 'a1' }))
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(asked[0]!.url).toBe('/api/v1/observability/timeline?anomaly=a1')
  })

  it("shows an anomaly's own cluster, and reads it once whichever cluster the address moves to (MX-58)", async () => {
    answer = () => json({ ...DAY, cluster: 'dev' })
    go('#/observability/timeline/a1')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    // Its cluster is the anomaly's, not the address's (local).
    expect((screen.getByTestId('timeline-cluster') as HTMLSelectElement).value).toBe('dev')
    // An object of its cluster opened over the page moves the address there: nothing is read again.
    act(() => go('#/c/dev/observability/timeline/a1?peek=pod%3Aanalytics%2Fengine-executor-2'))
    expect(lines()).toHaveLength(6)
    expect(asked).toHaveLength(1)
    go('#/')
  })

  it("opens a line's case and object over the page, in the timeline's cluster (MX-57, MX-58)", async () => {
    const events: TimelineEvent[] = [
      { at: '2026-12-04T16:25:00Z', about: true, kind: 'kubernetes', text: 'engine-executor-2 restarted', source: 'kube-state-metrics', link: '#/c/dev/pods?peek=pod%3Aanalytics%2Fengine-executor-2' },
      { at: '2026-12-04T16:26:00Z', about: true, kind: 'kubernetes', text: 'Node w-07 not ready', source: 'kube-state-metrics', link: '#/c/dev/nodes?peek=node%3Aw-07' },
      { at: '2026-12-04T16:40:00Z', kind: 'case', text: 'Case C-12 opened', source: '221B record', link: '#/aiops/inbox/case/12' },
      { at: '2026-12-04T16:41:00Z', kind: 'alert', text: 'Alert: engine-executor-2, OOMKilled', source: 'Kubernetes', link: '#/observability/alerts?q=engine-executor-2' },
    ]
    answer = () => json({ ...DAY, cluster: 'dev', object: undefined, marks: [], events })
    // The dock on local, the timeline of dev.
    go('#/observability/timeline?cluster=dev&from=2026-12-04T09%3A00%3A00Z&to=2026-12-04T18%3A00%3A00Z')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(4))
    const here = window.location.hash
    const link = (i: number) => within(lines()[i]!).getByRole('link')
    expect(link(0).getAttribute('data-peek')).toBe('pod:analytics/engine-executor-2')
    expect(link(0).getAttribute('data-peek-cluster')).toBe('dev')
    expect(link(0).getAttribute('href')).toBe(`${here.replace('#/', '#/c/dev/')}&peek=pod%3Aanalytics%2Fengine-executor-2`)
    expect(link(1).getAttribute('data-peek')).toBe('node:w-07')
    expect(link(2).getAttribute('data-peek')).toBe('case:12')
    expect(link(2).getAttribute('href')).toBe(`${here}&peek=case%3A12`)
    // Another page of the console stays a link to it.
    expect(link(3).getAttribute('href')).toBe('#/observability/alerts?q=engine-executor-2')
    expect(link(3).getAttribute('data-peek')).toBeNull()
  })

  it('adds the timeline to a case', async () => {
    go('#/observability/timeline?cluster=local&object=StatefulSet%2Fanalytics%2Fengine-executor&case=C-51')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(screen.getByTestId('timeline-add').textContent).toBe('Add to case C-51')
    fireEvent.click(screen.getByTestId('timeline-add'))
    fireEvent.click(screen.getByTestId('timeline-add-go'))
    await waitFor(() => expect(toasts).toHaveLength(1))
    const post = asked.find((a) => a.url.endsWith('/timeline/case'))!
    expect(post.init?.method).toBe('POST')
    expect(JSON.parse(String(post.init?.body))).toEqual({ cluster: 'local', object: 'StatefulSet/analytics/engine-executor', from: DAY.from, to: DAY.to, show: 'everything', case: 'C-51' })
    expect(toasts[0]).toBe('Added the timeline to C-51: 6 lines and its chart.')
  })

  it('charts the object itself where the window holds no metric finding, its vCPU below, and says so (MX-44)', async () => {
    const own = (key: string, title: string) => ({ ...DAY.chart!, key, title, subtitle: 'analytics · Deployment api' })
    answer = () =>
      json({
        ...DAY,
        object: { kind: 'Pod', namespace: 'analytics', name: 'api-1' },
        shaded: undefined,
        chart: own('memory', 'Memory of pod api-1'),
        more: [own('cpu', 'vCPU of pod api-1')],
        chartWords: 'No metric finding in this window: memory of analytics/api-1, with its vCPU below.',
      })
    go('#/observability/timeline?cluster=local&object=Pod%2Fanalytics%2Fapi-1')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(screen.getByTestId('timeline-chart-words').textContent).toBe('No metric finding in this window: memory of analytics/api-1, with its vCPU below.')
    expect(charts.slice(-2).map((c) => c.title)).toEqual(['Memory of pod api-1', 'vCPU of pod api-1'])
    // The restart is a mark on both.
    for (const c of charts.slice(-2)) expect(c.moments?.map((m) => m.text).join()).toContain('engine-executor-2 restarted')
    expect(screen.queryByTestId('timeline-no-chart')).toBeNull()
  })

  it('says why there is no chart, in one line, and lets the whole cluster be narrowed to what its lines are about (MX-44)', async () => {
    const pod = { kind: 'Pod', namespace: 'analytics', name: 'engine-executor-2' }
    answer = () =>
      json({
        ...DAY,
        object: undefined,
        chart: undefined,
        shaded: undefined,
        noChart: 'No chart: metrics are off.',
        events: DAY.events.map((e, i) => ({ ...e, object: i === 0 ? { kind: 'HelmRelease', namespace: 'analytics', name: 'engine' } : i < 3 ? { kind: 'Node', name: 'w-07' } : pod })),
      })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(charts).toHaveLength(0)
    expect(screen.getByTestId('timeline-no-chart').textContent).toBe('No chart: metrics are off.')
    const object = screen.getByTestId('timeline-object') as HTMLSelectElement
    expect([...object.options].map((o) => o.textContent)).toEqual(['The whole cluster', 'node w-07', 'analytics / engine-executor-2 (Pod)'])
    fireEvent.change(object, { target: { value: 'Pod/analytics/engine-executor-2' } })
    const q = new URLSearchParams(window.location.hash.split('?')[1])
    expect(q.get('object')).toBe('Pod/analytics/engine-executor-2')
    expect(q.get('from')).toBe(DAY.from)
  })

  it('closes the window’s dialog on a click outside or Escape, applying nothing (MX-44)', async () => {
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    for (const close of [() => fireEvent.click(document.querySelector('.rk-ddcatch') ?? document.body), () => fireEvent.keyDown(document.body, { key: 'Escape' })]) {
      fireEvent.click(screen.getByTestId('timeline-window'))
      fireEvent.change(screen.getByTestId('timeline-from'), { target: { value: '2026-12-04T10:00' } })
      close()
      expect(screen.queryByTestId('timeline-window-dialog')).toBeNull()
      expect(window.location.hash).toBe('#/observability/timeline?cluster=local')
    }
  })

  it('says why it could not be read', async () => {
    answer = () => new Response(JSON.stringify({ error: 'you may not see this object' }), { status: 403, headers: { 'Content-Type': 'application/json' } })
    go('#/observability/timeline?cluster=local&object=StatefulSet%2Fanalytics%2Fengine-executor')
    render(<Page />)
    await waitFor(() => expect(screen.getByTestId('timeline-error').textContent).toContain('you may not see this object'))
  })

  it('numbers the lines the chart marks, and a marker clicked finds its line and lights it (MX-51)', async () => {
    go(timelineHref({ cluster: 'local', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, from: DAY.from, to: DAY.to }))
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    // Only the marked lines have a number, the chart's.
    expect(lines().map((l) => within(l).queryByTestId('timeline-mark')?.textContent ?? '')).toEqual(['1', '', '', '2', '', ''])
    expect(within(lines()[3]!).getByTestId('timeline-mark').dataset.tone).toBe('err')
    expect(screen.getAllByRole('columnheader')[0]!.textContent).toBe('#On the chart')
    const scrolled: Element[] = []
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this)
    }
    const c = charts.at(-1)!
    act(() => c.onMoments!([c.moments![1]!]))
    expect(lines()[3]!.dataset.lit).toBe('true')
    expect(lines().filter((l) => l.dataset.lit)).toHaveLength(1)
    expect(document.activeElement).toBe(lines()[3])
    expect(scrolled).toEqual([lines()[3]])
    // A marker of two lights both, and the light goes.
    vi.useFakeTimers()
    try {
      act(() => c.onMoments!(c.moments!))
      expect(
        lines()
          .filter((l) => l.dataset.lit)
          .map((l) => lines().indexOf(l)),
      ).toEqual([0, 3])
      expect(document.activeElement).toBe(lines()[0])
      act(() => vi.advanceTimersByTime(3000))
      expect(lines().filter((l) => l.dataset.lit)).toHaveLength(0)
    } finally {
      vi.useRealTimers()
    }
  })

  it('has no numbers where there is no chart (MX-51)', async () => {
    answer = () => json({ ...DAY, chart: undefined, shaded: undefined, noChart: 'No chart: the cluster’s store cannot be asked.' })
    go('#/observability/timeline?cluster=local')
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(screen.queryAllByTestId('timeline-mark')).toHaveLength(0)
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Time', 'Kind', 'Severity', 'What happened', 'From'])
  })
})

describe('a Timeline address', () => {
  it('reads back what timelineHref writes', () => {
    const at = { from: '2026-12-04T09:00:00Z', to: '2026-12-04T18:00:00Z' }
    expect(timelineLinkOf(parseHash(timelineHref({ cluster: 'dev', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, ...at })))).toEqual({
      cluster: 'dev',
      object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' },
      ...at,
    })
    expect(timelineLinkOf(parseHash(timelineHref({ cluster: 'local', object: { kind: 'Node', name: 'w-07' } })))).toEqual({ cluster: 'local', object: { kind: 'Node', name: 'w-07' } })
    // An anomaly's address is its path alone, in the dock's cluster: the server knows its cluster.
    expect(timelineLinkOf(parseHash(timelineHref({ cluster: 'dev', anomaly: 'a1' })))).toEqual({ cluster: 'local', anomaly: 'a1' })
    // What does not read is left out.
    expect(timelineLinkOf(parseHash('#/observability/timeline?cluster=local&object=StatefulSet%2F%2Fx&from=yesterday'))).toEqual({ cluster: 'local' })
    expect(timelineLinkOf(parseHash('#/observability/timeline'))).toEqual({ cluster: 'local' })
  })
})

describe('the marks numbered (MX-51)', () => {
  const ev = (at: string, kind: TimelineEvent['kind'], text: string): TimelineEvent => ({ at, kind, text, source: 'Kubernetes' })
  it('numbers them in time order and ties each to the line with its moment, kind and words that no mark before took', () => {
    const a = ev('2026-12-04T10:00:00Z', 'kubernetes', 'api-1 restarted')
    const b = ev('2026-12-04T09:00:00Z', 'change', 'deployed')
    const lines = [b, ev('2026-12-04T09:30:00Z', 'metric', 'memory rises'), a, { ...a }]
    const got = numberMarks([a, b, { ...a }, ev('2026-12-04T11:00:00Z', 'trend', 'not listed')], lines)
    expect(got.map((x) => [x.n, x.mark.text, x.row, x.tone])).toEqual([
      [1, 'deployed', 0, 'info'],
      [2, 'api-1 restarted', 2, 'err'],
      [3, 'api-1 restarted', 3, 'err'],
      [4, 'not listed', undefined, 'warn'],
    ])
  })
})

// MX-77: the times are in the zone the top bar picks, and the Time column
// says the day where the window crosses midnight in it.
describe('the Timeline’s times, in the zone picked', () => {
  afterEach(() => setPref(ZONE_KEY, undefined))
  const times = () => lines().map((l) => within(l).getByTestId('timeline-time').textContent)

  it('shows hours and minutes in a window of one day, and the day too in one that crosses midnight', async () => {
    setZone('UTC')
    go(timelineHref({ cluster: 'local', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, from: DAY.from, to: DAY.to }))
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    expect(times()).toEqual(['09:10', '09:12', '11:10', '16:25', '16:27', '16:27'])
    expect(screen.getByTestId('timeline-window').textContent).toBe('Dec 4, 09:00 to 18:00')
    // In Tokyo the same window runs from 6pm on the 4th to 3am on the 5th; the open page follows the pick at once.
    act(() => setZone('Asia/Tokyo'))
    expect(times()).toEqual(['Dec 4 18:10', 'Dec 4 18:12', 'Dec 4 20:10', 'Dec 5 01:25', 'Dec 5 01:27', 'Dec 5 01:27'])
    expect(screen.getByTestId('timeline-window').textContent).toBe('Dec 4, 18:00 to Dec 5, 03:00')
    expect(within(lines()[0]!).getByTestId('timeline-time').getAttribute('title')).toBe('2026-12-04 6:10:00pm GMT+9')
    // The chart's marks are drawn again with their times there.
    expect(charts.at(-1)!.moments?.map((m) => m.text)).toEqual(['18:10 Helm release engine revision 41 deployed', '01:25 engine-executor-2 restarted, reason OOMKilled'])
  })

  it('reads the window’s fields in the zone picked', async () => {
    setZone('Asia/Tokyo')
    go(timelineHref({ cluster: 'local', object: { kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor' }, from: DAY.from, to: DAY.to }))
    render(<Page />)
    await waitFor(() => expect(lines()).toHaveLength(6))
    fireEvent.click(screen.getByTestId('timeline-window'))
    expect((screen.getByTestId('timeline-from') as HTMLInputElement).value).toBe('2026-12-04T18:00')
    fireEvent.change(screen.getByTestId('timeline-from'), { target: { value: '2026-12-04T19:00' } })
    fireEvent.change(screen.getByTestId('timeline-to'), { target: { value: '2026-12-05T01:00' } })
    fireEvent.click(screen.getByTestId('timeline-window-show'))
    const q = new URLSearchParams(window.location.hash.split('?')[1])
    expect([q.get('from'), q.get('to')]).toEqual(['2026-12-04T10:00:00Z', '2026-12-04T16:00:00Z'])
  })
})
