// Observability › Timeline and Prometheus' alerts (Phase 14 M3, MX-16,
// MX-27, MX-47, MX-72 to MX-76), on the simulator's kube-prometheus-stack
// with no AI provider:
// - leak-day's day, replayed with its zero now: the page lists the same
//   lines as the API, in its order, each with its source and its severity;
//   its 221B records are those the live run makes (the Helm release's
//   Secrets the simulator makes when the scenario starts), the rest are the
//   store's; the alerts are numbered on the chart as the rest are;
// - a window with no finding charts its object, the whole cluster too,
//   each chart titled by its metric and its object;
// - fabric-drop's firing rule is a row of Alerts as Prometheus', a
//   person who may not list its namespace does not see it, and As of a
//   past moment of leak-day shows its rule from ALERTS.
// The trend raised at 11:10 and the pod alert at 16:27 of the design's day
// are 221B records a replay cannot make: the Go test seeds them
// (timeline_test.go, TestTheDesignsDayInOrderMX16).
import AxeBuilder from '@axe-core/playwright'
import type { APIRequestContext } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { cluster, healthyWorkers, inKind, snapshot } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const EXECUTORS = 'StatefulSet/analytics/engine-executor'

test.skip(inKind, "the simulated Prometheus is the simulator's")
test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
  await proxySource(request)
})
test.describe.configure({ mode: 'serial' })

/** The local cluster reads the kube-prometheus-stack detection found, confirmed and tested, as metrics.spec.ts does it. */
async function proxySource(request: APIRequestContext) {
  const found = await request.get('/api/v1/admin/metrics/sources/local')
  expect(found.status(), await found.text()).toBe(200)
  const row = (await found.json()) as { from: string }
  if (row.from !== 'saved') {
    const ok = await request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })
    expect(ok.status(), await ok.text()).toBe(200)
  }
  const tested = await request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })
  expect(((await tested.json()) as { ok: boolean }).ok).toBe(true)
}

/** Starts a scenario of the simulated store, its zero now or at an offset (server/internal/sim/prometheus.go). */
async function startScenario(request: APIRequestContext, name: string, at = ''): Promise<number> {
  await request.delete(`${SIM}/sim/prometheus/scenarios/${name}`)
  const before = Date.now()
  const r = await request.post(`${SIM}/sim/prometheus/scenarios/${name}${at ? `?at=${at}` : ''}`)
  expect(r.status(), await r.text()).toBe(204)
  return before
}

/** A moment as the addresses write it, to the second. */
const moment = (ms: number) => new Date(ms).toISOString().replace(/\.\d+Z$/, 'Z')

interface Line {
  at: string
  kind: string
  text: string
  source: string
  severity?: 'high' | 'medium' | 'low'
  severityWord?: string
}

const SEVERITY = { high: 'High', medium: 'Medium', low: 'Low' }

test("leak-day's timeline lists in the page what the API lists, in its order, each with its source (MX-16)", async ({ page, request }) => {
  const zero = await startScenario(request, 'leak-day')
  try {
    const from = moment(zero - 9 * 3_600_000)
    const to = moment(zero)
    const q = new URLSearchParams({ cluster: 'local', object: EXECUTORS, from, to })
    // The release's Secrets reach the console's cache on its next watch.
    let events: Line[] = []
    let marks: Line[] = []
    await expect
      .poll(
        async () => {
          const r = await request.get(`/api/v1/observability/timeline?${q}`)
          expect(r.status(), await r.text()).toBe(200)
          ;({ events, marks } = (await r.json()) as { events: Line[]; marks: Line[] })
          return events.map((e) => e.text)
        },
        { timeout: 30_000 },
      )
      .toEqual(expect.arrayContaining(['Helm release engine revision 41 deployed (chart engine 4.1.0)', 'engine-executor-2 restarted, reason OOMKilled', 'engine-executor-4 restarted, reason OOMKilled']))
    // The design's moments the replay makes, in the design's order.
    const order = ['Helm release engine revision 41 deployed', 'engine-executor-2 restarted, reason OOMKilled', 'Prometheus alert ExecutorRestarting firing on engine-executor-2', 'engine-executor-4 restarted, reason OOMKilled']
    const at = order.map((t) => events.findIndex((e) => e.text.startsWith(t)))
    expect(at.every((i) => i >= 0)).toBe(true)
    expect([...at].sort((a, b) => a - b)).toEqual(at)
    const sources = Object.fromEntries(events.map((e) => [e.text, e.source]))
    expect(sources['Helm release engine revision 41 deployed (chart engine 4.1.0)']).toBe('221B record')
    expect(sources['engine-executor-2 restarted, reason OOMKilled']).toBe('kube-state-metrics')
    expect(sources['Prometheus alert ExecutorRestarting firing on engine-executor-2']).toBe('Prometheus')
    // The page: the same lines, in the same order.
    await page.goto(`/#/observability/timeline?${q}`)
    const lines = page.getByTestId('timeline-line')
    await expect(lines).toHaveCount(events.length)
    await expect(page.getByTestId('timeline-text')).toHaveText(events.map((e) => e.text))
    await expect(page.getByTestId('timeline-source')).toHaveText(events.map((e) => e.source))
    await expect(page.getByTestId('timeline-chart')).toBeVisible()
    // Each line's severity, the server's, with the word it was read from for a screen reader and where it is pointed at (MX-75).
    await expect(page.getByRole('columnheader')).toHaveText(['#On the chart', 'Time', 'Kind', 'Severity', 'What happened', 'From'])
    await expect(page.getByTestId('timeline-severity')).toHaveText(events.map((e) => (e.severity ? `${SEVERITY[e.severity]}${e.severityWord ? `: ${e.severityWord}` : ''}` : '')))
    const killed = events.find((e) => e.text === 'engine-executor-2 restarted, reason OOMKilled')!
    const firing = events.find((e) => e.text.startsWith('Prometheus alert ExecutorRestarting firing on engine-executor-2'))!
    expect([killed.severity, killed.severityWord, firing.severity, firing.severityWord]).toEqual(['high', 'OOMKilled', 'medium', 'warning (Prometheus)'])
    expect(events.filter((e) => e.kind === 'change').map((e) => e.severity ?? '')).toEqual(events.filter((e) => e.kind === 'change').map(() => ''))
    // In a window too short for it, pointing at the line scrolls the page first, and the tip stays.
    const size = page.viewportSize()!
    await page.setViewportSize({ width: size.width, height: 560 })
    await page.getByTestId('timeline-line').filter({ hasText: firing.text }).getByTestId('timeline-severity').hover()
    await expect(page.getByTestId('tip')).toHaveText('warning (Prometheus)')
    await page.setViewportSize(size)
    // Prometheus' alert is marked on the chart, its number on its line (MX-74).
    expect(marks.map((m) => m.text)).toContain(firing.text)
    await expect(page.getByTestId('timeline-line').filter({ hasText: firing.text }).getByTestId('timeline-mark')).toHaveText(String(marks.findIndex((m) => m.text === firing.text) + 1))
    // Its title names its metric and its object; its numbers are a choice under it (MX-76).
    await expect(page.getByTestId('timeline-chart').getByRole('heading')).toHaveText(/ of StatefulSet engine-executor/)
    await expect(page.getByTestId('timeline-chart-values').locator('summary')).toHaveText('Show the numbers')
    // The chart's moments: no words on the plot, a numbered marker for each above it, and the same number on its line (MX-51).
    expect(marks.map((m) => m.text)).toContain('engine-executor-4 restarted, reason OOMKilled')
    await expect(page.getByTestId('timeline-mark')).toHaveText(marks.map((_, i) => String(i + 1)))
    const markers = page.getByTestId('timeline-chart-marker')
    await expect(markers.first()).toHaveText('1')
    // None overlaps another or leaves the chart, and a title that is a metric's name (the p99 of the application's histogram, before Lestrade raises its trend) is not in capitals.
    const boxes = await markers.evaluateAll((els) => els.map((e) => e.getBoundingClientRect()).map((r) => ({ left: r.left, right: r.right, top: r.top })))
    const chartBox = (await page.getByTestId('timeline-chart').boundingBox())!
    boxes.forEach((b, i) => {
      expect(b.left).toBeGreaterThanOrEqual(chartBox.x)
      expect(b.right).toBeLessThanOrEqual(chartBox.x + chartBox.width)
      if (i > 0) expect(b.left).toBeGreaterThan(boxes[i - 1]!.right)
    })
    const heading = page.getByTestId('timeline-chart').getByRole('heading')
    if ((await heading.textContent())?.includes('_')) await expect(heading).toHaveCSS('text-transform', 'none')
    // Pointing at one says what it marks; clicking it finds and lights its line.
    const last = page.locator('[data-testid="timeline-chart-marker"][aria-label*="engine-executor-4 restarted"]')
    await last.hover()
    await expect(page.getByTestId('tip')).toContainText('engine-executor-4 restarted, reason OOMKilled')
    await last.click()
    const row = page.getByTestId('timeline-line').filter({ hasText: 'engine-executor-4 restarted, reason OOMKilled' })
    await expect(row).toHaveAttribute('data-lit', 'true')
    await expect(row).toBeInViewport()
    await expect(row).toBeFocused()
    // Prometheus' alert two minutes later is marked too (MX-74), and may share the marker: its first number is this line's, its last the alert's.
    const [first, end] = ((await last.textContent()) ?? '').split(/[–+]/)
    await expect(row.getByTestId('timeline-mark')).toHaveText(first!)
    if (end) await expect(page.getByTestId('timeline-line').filter({ hasText: 'Prometheus alert ExecutorRestarting firing on engine-executor-4' }).getByTestId('timeline-mark')).toHaveText(end)
    // The markers and the numbers pass the accessibility checks, a target's size among them.
    const axe = await new AxeBuilder({ page }).include('[data-testid="timeline-chart"]').include('[data-testid="timeline-table"]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
    // Each heading stands over what is in its column, not left of it (MX-44).
    const lefts = await page.getByTestId('timeline-table').evaluate((t) => {
      const left = (e: Element) => e.getBoundingClientRect().left + parseFloat(getComputedStyle(e).paddingLeft)
      return [[...t.querySelectorAll('[role=columnheader]')].map(left), [...t.querySelector('[data-testid=timeline-line]')!.children].map(left)]
    })
    expect(lefts[0]).toEqual(lefts[1])
    // Show: the changes alone, which a restart is not; what Kubernetes saw is a choice of its own (MX-47).
    await page.locator('[data-show="changes"]').click()
    await expect(page.getByTestId('timeline-line').first()).toHaveAttribute('data-kind', 'change')
    for (const k of await page.getByTestId('timeline-line').evaluateAll((els) => els.map((e) => e.getAttribute('data-kind')))) expect(k).toBe('change')
    await page.locator('[data-show="kubernetes"]').click()
    await expect(page.getByTestId('timeline-text')).toHaveText(events.filter((e) => e.kind === 'kubernetes').map((e) => e.text))
    expect(events.filter((e) => e.kind === 'kubernetes').map((e) => e.text)).toContain('engine-executor-2 restarted, reason OOMKilled')
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  }
})

test("a window with no finding has the object's own charts and says what they are, the whole cluster its own (MX-44, MX-72, MX-76)", async ({ page, request }) => {
  const zero = await startScenario(request, 'leak-day')
  try {
    // An hour before the executors' memory began to climb.
    const window = { from: moment(zero - 11 * 3_600_000), to: moment(zero - 10 * 3_600_000) }
    const q = new URLSearchParams({ cluster: 'local', object: 'Pod/analytics/engine-executor-1', ...window })
    await page.goto(`/#/observability/timeline?${q}`)
    await expect(page.getByTestId('timeline-chart-words')).toHaveText('No metric finding in this window: memory of analytics/engine-executor-1, with its vCPU below.')
    await expect(page.getByTestId('timeline-chart')).toBeVisible()
    // Its title names its metric and its object, the line under it its namespace (MX-76); the simulated cluster has no such pod, so no workload is known to name (the Go test has one).
    await expect(page.getByTestId('timeline-chart').getByRole('heading')).toHaveText('Memory of pod engine-executor-1')
    await expect(page.getByTestId('timeline-chart').getByText('analytics', { exact: true })).toBeVisible()
    await expect(page.getByTestId('timeline-no-chart')).toHaveCount(0)
    await expect(page.getByTestId('timeline-chart-cpu')).toBeVisible()
    await expect(page.getByTestId('timeline-chart-cpu').getByRole('heading')).toHaveText('vCPU of pod engine-executor-1')
    // A node: the memory available, and its vCPU.
    const node = healthyWorkers(await snapshot(request))[0]!.name
    q.set('object', `Node/${node}`)
    await page.goto(`/#/observability/timeline?${q}`)
    await expect(page.getByTestId('timeline-chart-words')).toHaveText(`No metric finding in this window: available memory of node ${node}, with its vCPU below.`)
    await expect(page.getByTestId('timeline-chart')).toContainText(`Memory available of node ${node}`)
    // The whole cluster: its own memory and vCPU, and the table stays (MX-72).
    await page.goto(`/#/observability/timeline?${new URLSearchParams({ cluster: 'local', ...window })}`)
    await expect(page.getByTestId('timeline-chart-words')).toHaveText('No metric finding in this window: memory of the whole cluster, with its vCPU below.')
    await expect(page.getByTestId('timeline-chart').getByRole('heading')).toHaveText('Memory of the cluster')
    await expect(page.getByTestId('timeline-chart')).toContainText('in use by its pods')
    await expect(page.getByTestId('timeline-chart-cpu').getByRole('heading')).toHaveText('vCPU of the cluster')
    await expect(page.getByTestId('timeline-no-chart')).toHaveCount(0)
    await expect(page.getByTestId('timeline-table')).toBeVisible()
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  }
})

test('a window that starts with an alert firing says nothing of it, and numbers the alerts in it on the chart (MX-73, MX-74)', async ({ page, request }) => {
  const zero = await startScenario(request, 'leak-day')
  try {
    // Three minutes after engine-executor-2 was killed: its rule fires before the window, engine-executor-4's in it.
    const from = moment(Math.floor((zero - 92 * 60_000) / 60_000) * 60_000)
    const q = new URLSearchParams({ cluster: 'local', object: EXECUTORS, from, to: moment(zero) })
    const r = await request.get(`/api/v1/observability/timeline?${q}`)
    expect(r.status(), await r.text()).toBe(200)
    const body = (await r.json()) as { marks: Line[]; already?: unknown }
    expect(body.already).toBeUndefined()
    await page.goto(`/#/observability/timeline?${q}`)
    const firing = page.getByTestId('timeline-line').filter({ hasText: 'Prometheus alert ExecutorRestarting firing on engine-executor-4' })
    await expect(firing).toHaveCount(1)
    await expect(page.getByTestId('timeline-already')).toHaveCount(0)
    await expect(page.locator('body')).not.toContainText('already active')
    await expect(firing.getByTestId('timeline-mark')).toHaveText(String(body.marks.findIndex((m) => m.text.startsWith('Prometheus alert ExecutorRestarting firing on engine-executor-4')) + 1))
    await expect(firing.getByTestId('timeline-mark')).toHaveAttribute('data-tone', 'err')
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  }
})

test("the whole cluster's Timeline has what was done through the console, with its record (MX-47)", async ({ page, request }) => {
  // Watson is on where Sherlock is; a command typed in it needs no key.
  const sherlock = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
  const on = await request.put('/api/v1/sherlock/config', { data: sherlock, headers: SAME })
  expect(on.status(), await on.text()).toBe(200)
  const was = (await (await request.get('/api/v1/watson/config')).json()) as { twoPerson: boolean }
  expect((await request.put('/api/v1/watson/config', { data: { twoPerson: false }, headers: SAME })).status()).toBe(200)
  const node = healthyWorkers(await snapshot(request))[0]!.name
  const label = `e2e-timeline-${Date.now()}`
  const command = `kubectl label node ${node} ${label}=x`
  try {
    const sent = await request.post('/api/v1/watson/commands', { data: { command, from: 'End-to-end test', run: true }, headers: SAME })
    expect(sent.status(), await sent.text()).toBe(202)
    const id = ((await sent.json()) as { id: string }[])[0]!.id
    const item = async () => (await (await request.get(`/api/v1/watson/commands/${id}`)).json()) as { status: string; plan?: { ready: boolean; dryRunning?: boolean } }
    await expect.poll(async () => (await item()).plan?.ready && !(await item()).plan?.dryRunning, { timeout: 60_000 }).toBe(true)
    const approved = await request.post(`/api/v1/watson/commands/${id}/approve`, { headers: SAME })
    expect(approved.status(), await approved.text()).toBe(200)
    await expect.poll(async () => (await item()).status, { timeout: 60_000 }).toBe('done')
    // The records are read again every few seconds.
    const q = new URLSearchParams({ cluster: 'local', show: 'changes' })
    await expect
      .poll(
        async () => {
          const r = await request.get(`/api/v1/observability/timeline?${q}`)
          expect(r.status(), await r.text()).toBe(200)
          return ((await r.json()) as { events: Line[] }).events.map((e) => `${e.kind} ${e.text} (${e.source})`)
        },
        { timeout: 60_000 },
      )
      .toContain(`change Watson: ${command} (221B record)`)
    await page.goto(`/#/observability/timeline?${q}`)
    const line = page.getByTestId('timeline-line').filter({ hasText: label })
    await expect(line).toHaveCount(1)
    // Under the chart, with Sherlock's panel open: the table keeps its height.
    await line.scrollIntoViewIfNeeded()
    await expect(line).toBeInViewport()
    // To its record: the audit log, on the approval of this command.
    await line.getByRole('link').click()
    await expect(page).toHaveURL(/#\/observability\/activity\/audit\?/)
    await expect(page.getByTestId('admin-logs')).toContainText(label)
  } finally {
    await request.put('/api/v1/watson/config', { data: { twoPerson: was.twoPerson }, headers: SAME })
    await request.post('/api/v1/watson/commands', { data: { command: `kubectl label node ${node} ${label}-`, from: 'End-to-end test', run: true }, headers: SAME })
    await request.post('/api/v1/watson/clear', { headers: SAME })
    await request.put('/api/v1/sherlock/config', { data: { ...sherlock, clusters: {} }, headers: SAME })
  }
})

test("fabric-drop's firing rule is Prometheus' under Alerts, and not a Viewer's of another namespace (MX-27)", async ({ page, browser, request }) => {
  // The restart thirty seconds ago: the rule fires for four minutes.
  await startScenario(request, 'fabric-drop', '-13m30s')
  try {
    await page.goto('/#/observability/alerts?kind=prometheus')
    const row = page.getByTestId('alert-row').filter({ hasText: 'ExecutorRestarted' })
    await expect(row).toHaveCount(1, { timeout: 30_000 })
    await expect(row.getByTestId('alert-sev')).toHaveText('ExecutorRestarted')
    await expect(row.getByTestId('alert-source')).toHaveText('Prometheus')
    // All that 221B sees in the cluster is one choice too, and does not have it (MX-47).
    await page.locator('[data-kind="kubernetes"]').click()
    await expect(page.getByTestId('alert-row').filter({ hasText: 'ExecutorRestarted' })).toHaveCount(0)
    for (const s of await page.getByTestId('alert-source').allTextContents()) expect(s).toBe('Kubernetes')
    await page.locator('[data-kind="prometheus"]').click()
    await expect(row.getByTestId('alert-object')).toHaveText('analytics / executor-3')
    await row.click()
    await expect(page.getByTestId('alert-own-summary')).toHaveText('An executor restarted.')
    await expect(page.getByTestId('alert-own-timeline')).toHaveAttribute('href', /#\/observability\/timeline\?cluster=local&object=Pod%2Fanalytics%2Fexecutor-3/)
    // A person who may see web alone does not get it.
    const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
    if (me.mode !== 'none') {
      await cluster.onlyDev(['web'])
      const dev = await signInAs(browser, E2E_DEV)
      try {
        const answer = (await (await dev.context().request.get('/api/v1/observability/alerts')).json()) as { alerts: { kind: string }[] }
        expect(answer.alerts.filter((a) => a.kind === 'prometheus')).toEqual([])
        await dev.goto('/#/observability/alerts')
        await expect(dev.getByTestId('observability-alerts')).not.toHaveAttribute('data-unread', '')
        await expect(dev.getByTestId('alert-row').filter({ hasText: 'ExecutorRestarted' })).toHaveCount(0)
      } finally {
        await dev.context().close()
        await cluster.limitDev()
      }
    }
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/fabric-drop`)
  }
})

test("As of a past moment, leak-day's rule is shown from ALERTS (MX-27)", async ({ page, request }) => {
  const zero = await startScenario(request, 'leak-day')
  try {
    // Three minutes after engine-executor-2 was killed: firing then, not now.
    const asOf = moment(Math.floor((zero - 92 * 60_000) / 60_000) * 60_000)
    const r = await request.get(`/api/v1/observability/alerts?asOf=${asOf}`)
    expect(r.status(), await r.text()).toBe(200)
    const own = ((await r.json()) as { alerts: { kind: string; name: string; reason: string }[] }).alerts.filter((a) => a.kind === 'prometheus')
    expect(own.map((a) => `${a.reason} ${a.name}`)).toEqual(['ExecutorRestarting engine-executor-2'])
    // The filter's old name in an address still opens it.
    await page.goto(`/#/observability/alerts?asOf=${encodeURIComponent(asOf)}&kind=own`)
    const row = page.getByTestId('alert-row').filter({ hasText: 'ExecutorRestarting' })
    await expect(row).toHaveCount(1)
    await expect(row.getByTestId('alert-object')).toHaveText('analytics / engine-executor-2')
    await expect(row.getByTestId('alert-ended')).toHaveText('still active')
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  }
})
