// The drawers' Metrics tabs (Phase 14, MX-09) and a cluster of each kind of
// metrics source (MX-01): through the API server's service proxy (the
// simulated cluster's kube-prometheus-stack, which make e2e-sim starts with
// -prometheus), at a direct address with a credential (a simulator of its
// own here, with -prometheus-listen and -prometheus-auth), and none, which
// leaves today's pages as they were.
import { spawn, type ChildProcess } from 'node:child_process'
import AxeBuilder from '@axe-core/playwright'
import type { APIRequestContext, Page } from '@playwright/test'
import { inKind, OTHER_TOKEN, podRows, snapshot, nodeRows } from './cluster'
import type { NamespaceRow, ObjectRow, Snapshot } from '../src/api/types'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const PROXY = `${SIM}/api/v1/namespaces/monitoring/services/kube-prometheus-stack-prometheus:9090/proxy`

// The simulated store the direct source reads, and the cluster it belongs to.
const DIRECT_SIM = '127.0.0.1:7446'
const DIRECT_STORE = '127.0.0.1:7491'
const DIRECT_TOKEN = 'e2e-fake-prometheus-token-not-a-secret'

test.skip(inKind, "the simulated Prometheus is the simulator's")
test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
})
test.describe.configure({ mode: 'serial' })

let direct: ChildProcess | undefined

test.afterAll(async ({ browser }) => {
  direct?.kill()
  // The local cluster back to no source saved, as the other specs expect.
  const page = await browser.newPage()
  await page.goto('/#/nodes')
  await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  await page.close()
})

/** The local cluster reads the kube-prometheus-stack detection found: confirmed and tested, as a SuperAdmin does. */
async function proxySource(request: APIRequestContext) {
  const found = await request.get('/api/v1/admin/metrics/sources/local')
  expect(found.status(), await found.text()).toBe(200)
  const row = (await found.json()) as { from: string; proposed?: { service: string; port: number; namespace: string } }
  if (row.from !== 'saved') {
    expect(row.proposed, 'detection found the simulated kube-prometheus-stack').toBeTruthy()
    const ok = await request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })
    expect(ok.status(), await ok.text()).toBe(200)
  }
  const tested = await request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })
  const result = (await tested.json()) as { ok: boolean; summary: string }
  expect(result.ok, JSON.stringify(result)).toBe(true)
}

async function open(page: Page, hash: string) {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

const tab = (page: Page) => page.getByTestId('metrics-tab')
const chart = (page: Page, key: string) => page.getByTestId(`metric-chart-${key}`)

/** A chart drawn from series: its state, a canvas, a legend and its values. */
async function drawn(page: Page, key: string) {
  await expect(chart(page, key)).toHaveAttribute('data-state', 'ready')
  await expect(chart(page, key).getByTestId(`metric-chart-${key}-plot`).locator('canvas').first()).toBeVisible()
  await expect(chart(page, key).getByTestId(`metric-chart-${key}-now`)).not.toBeEmpty()
}

/** A chart whose query matched nothing says so, naming the metric. */
async function matchedNothing(page: Page, key: string, metric: string) {
  await expect(chart(page, key)).toHaveAttribute('data-state', 'empty')
  await expect(chart(page, key)).toContainText('No series matched')
  await expect(chart(page, key)).toContainText(metric)
}

test("a pod's Metrics tab draws its charts from the simulated store, and one that matches nothing says so (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  const pod = podRows(await snapshot(request, ['pods'])).find((p) => p.status === 'Running' && p.namespace !== 'monitoring' && p.node)!
  await open(page, `#/pods?peek=pod:${pod.namespace}/${pod.name}`)
  const panel = page.getByTestId('pod-panel')
  // Second, after Overview, and asked only when opened.
  await expect(panel.locator('[data-dtab]')).toHaveText([/^Overview/, /^Metrics/, /^Containers/, /^Environment/, /^Volumes/, /^Events/, /^Logs/, /^YAML/])
  await panel.locator('[data-dtab="metrics"]').click()
  await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
  await expect(page.getByTestId('metrics-source')).toContainText('One point every 90 s')
  await expect(page.getByTestId('metrics-source')).toContainText('through the API server')
  await expect(page.getByTestId('metrics-source')).toContainText('scrapes every 30 s')
  await drawn(page, 'cpu')
  await drawn(page, 'memory')
  await expect(chart(page, 'cpu')).toContainText('in use')
  // The simulator publishes no CFS figures: the throttling query matches nothing.
  await matchedNothing(page, 'throttling', 'container_cpu_cfs_throttled_periods_total')
  await expect(chart(page, 'restarts')).toHaveAttribute('data-state', /^(ready|quiet)$/)
  // The simulated pods publish only what the catalogue charts.
  await expect(page.getByTestId('app-metrics')).toContainText('only what the catalogue charts')
  // The values behind a chart, for those who do not see it.
  await chart(page, 'memory').getByTestId('metric-chart-memory-values').locator('summary').click()
  await expect(chart(page, 'memory').getByRole('region', { name: 'Memory: the values' }).locator('tbody tr').first()).toBeVisible()
  expect(await chart(page, 'memory').getByRole('region', { name: 'Memory: the values' }).locator('tbody tr').count()).toBeGreaterThan(100)
  // Another window: a point every 30 s for an hour.
  await page.getByTestId('metrics-window-1h').click()
  await expect(page.getByTestId('metrics-source')).toContainText('One point every 30 s')
  await expect(tab(page)).toHaveAttribute('data-state', 'ready')
  // By container: the pod's own figure split.
  await page.getByTestId('metrics-by-container').click()
  await expect(tab(page)).toHaveAttribute('data-state', 'ready')
  await drawn(page, 'cpu')
  // Dragging across a chart narrows the window, and Back returns to the hour.
  const plot = chart(page, 'cpu').getByTestId('metric-chart-cpu-plot')
  const box = (await plot.boundingBox())!
  await page.mouse.move(box.x + box.width * 0.4, box.y + box.height / 2)
  await page.mouse.down()
  await page.mouse.move(box.x + box.width * 0.6, box.y + box.height / 2, { steps: 8 })
  await page.mouse.up()
  await expect(page.getByTestId('metrics-window-back')).toBeVisible()
  await expect(page.getByTestId('metrics-window-1h')).toHaveAttribute('aria-pressed', 'false')
  await page.getByTestId('metrics-window-back').click()
  await expect(page.getByTestId('metrics-window-1h')).toHaveAttribute('aria-pressed', 'true')
  await page.getByTestId('metrics-window-6h').click()
})

test("a workload's Metrics tab draws a line for each of its pods (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  const namespaces = (await snapshot(request, ['namespaces'])).views.namespaces!.rows as NamespaceRow[]
  const ns = namespaces.find((n) => n.name !== 'monitoring' && (n.counts.deployments ?? 0) > 0 && n.pods > 0)!.name
  const objects = (await snapshot(request, [`ns:${ns}`])).views[`ns:${ns}`]!.rows as ObjectRow[]
  const deployment = objects.find((o) => o.kind === 'Deployment' && /^[1-9]\d*\/\d+ ready/.test(o.status))!
  const details = (await (await request.get(`/api/v1/objects/deployments/${ns}/${deployment.name}`)).json()) as { pods: { name: string; status: string }[] }
  const running = details.pods.filter((p) => p.status === 'Running').map((p) => p.name)
  await open(page, `#/pods?peek=object:Deployment/${ns}/${deployment.name}`)
  const panel = page.getByTestId('object-panel')
  await expect(panel.locator('[data-dtab]').nth(1)).toHaveText(/^Metrics/)
  await panel.locator('[data-dtab="metrics"]').click()
  await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
  await drawn(page, 'cpu')
  await drawn(page, 'memory')
  if (running.length <= 10) {
    for (const name of running) await expect(chart(page, 'cpu')).toContainText(name)
  } else {
    // More than ten pods: the highest, the median and the lowest at each moment.
    for (const name of ['highest', 'median', 'lowest']) await expect(chart(page, 'cpu')).toContainText(name)
    await expect(chart(page, 'cpu')).toContainText(/\d+ series: the highest, the median and the lowest at each moment/)
  }
  await matchedNothing(page, 'throttling', 'container_cpu_cfs_periods_total')
})

test("a node's Metrics tab draws node exporter's series by its address, and says what it does not have (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  const node = nodeRows(await snapshot(request, ['nodes'])).find((n) => n.internalIP && n.tone === 'ok')!
  await open(page, `#/nodes?peek=node:${node.name}`)
  const panel = page.getByTestId('node-panel')
  await panel.locator('[data-dtab="metrics"]').click()
  await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
  await expect(tab(page)).toContainText(node.internalIP!)
  for (const key of ['cpu', 'memory', 'disk-space', 'network', 'network-errors', 'pressure']) {
    if (key === 'network-errors') continue
    await drawn(page, key)
  }
  // The simulator's node exporter has no disk or error counters.
  await matchedNothing(page, 'disk-io', 'node_disk_read_bytes_total')
  await matchedNothing(page, 'network-errors', 'node_network_receive_errs_total')
  await expect(chart(page, 'cpu')).toContainText('requested by pods')
})

test("a volume claim's Metrics tab draws its space over time; its figure now stays on Overview (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  // A claim the kubelet reports, as the store has it.
  const series = (await (await fetch(`${PROXY}/api/v1/series?match[]=kubelet_volume_stats_used_bytes`)).json()) as { data: { namespace: string; persistentvolumeclaim: string }[] }
  const claim = series.data.find((s) => s.namespace !== 'monitoring')!
  expect(claim, 'the simulated store has a claim').toBeTruthy()
  await open(page, `#/storage?peek=claim:${claim.namespace}/${claim.persistentvolumeclaim}`)
  const panel = page.getByTestId('storage-panel')
  await expect(panel.locator('[data-dtab]').nth(1)).toHaveText(/^Metrics/)
  await panel.locator('[data-dtab="metrics"]').click()
  await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
  await drawn(page, 'space')
  await expect(chart(page, 'space')).toContainText('size')
  await matchedNothing(page, 'inodes', 'kubelet_volume_stats_inodes_used')
  await panel.locator('[data-dtab="overview"]').click()
  await expect(page.getByTestId('storage-intro')).toBeVisible()
})

for (const theme of ['light', 'dark'] as const) {
  test(`a node's Metrics tab, its values open, meets WCAG 2.2 AA in the ${theme} theme (MX-09)`, async ({ page, request }) => {
    await proxySource(request)
    const node = nodeRows(await snapshot(request, ['nodes'])).find((n) => n.internalIP && n.tone === 'ok')!
    await page.addInitScript((t) => window.localStorage.setItem('221b.theme', JSON.stringify(t)), theme)
    await open(page, `#/nodes?peek=node:${node.name}`)
    await expect(page.locator('.rk')).toHaveAttribute('data-theme', theme)
    await page.getByTestId('node-panel').locator('[data-dtab="metrics"]').click()
    await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
    await drawn(page, 'cpu')
    await chart(page, 'cpu').getByTestId('metric-chart-cpu-values').locator('summary').click()
    await page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)))
    const results = await new AxeBuilder({ page }).include('[data-testid="metrics-tab"]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(
      results.violations.map(
        (v) =>
          `${v.id}: ${v.help} — ${v.nodes
            .slice(0, 3)
            .map((n) => n.target.join(' '))
            .join(', ')}`,
      ),
    ).toEqual([])
  })
}

/** A Running pod outside the stack's namespace, on a node. */
async function aPod(request: APIRequestContext) {
  return podRows(await snapshot(request, ['pods'])).find((p) => p.status === 'Running' && p.namespace !== 'monitoring' && p.node)!
}

interface ReachAnswer {
  charts: { key: string; state: string; reach?: { from: string; basis: string; started?: string } }[]
}

/** The pod's charts as the console answers them now, by their keys. */
async function chartsOf(request: APIRequestContext, ns: string, name: string): Promise<Record<string, ReachAnswer['charts'][number]>> {
  const v = (await (await request.get(`/api/v1/metrics/pods/${ns}/${name}?window=6h`)).json()) as ReachAnswer
  return Object.fromEntries((v.charts ?? []).map((c) => [c.key, c]))
}

/**
 * Runs a scenario of the simulated store that says when it started, until
 * the console's answers show it (its status is cached for 15 s), and after
 * the test stops it, until they no longer do.
 */
async function withStoreStarted(request: APIRequestContext, scenario: string, ns: string, name: string, shows: (c: Record<string, ReachAnswer['charts'][number]>) => boolean, body: () => Promise<void>) {
  expect((await request.post(`${SIM}/sim/prometheus/scenarios/${scenario}`)).status()).toBe(204)
  try {
    await expect.poll(async () => shows(await chartsOf(request, ns, name)), { timeout: 30_000 }).toBe(true)
    await body()
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/${scenario}`)
    await expect.poll(async () => (await chartsOf(request, ns, name)).memory?.reach?.basis !== 'started', { timeout: 30_000 }).toBe(true)
  }
}

test("on a store that has just started, a pod's rates wait, saying when it started, and its gauges draw (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  const pod = await aPod(request)
  await withStoreStarted(
    request,
    'young-store',
    pod.namespace,
    pod.name,
    (c) => c.cpu?.state === 'waiting',
    async () => {
      await open(page, `#/pods?peek=pod:${pod.namespace}/${pod.name}`)
      await page.getByTestId('pod-panel').locator('[data-dtab="metrics"]').click()
      await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
      for (const key of ['cpu', 'restarts', 'throttling']) {
        await expect(chart(page, key)).toHaveAttribute('data-state', 'waiting')
        await expect(chart(page, key)).toContainText(/Prometheus started \d+ s ago/)
        await expect(chart(page, key)).toContainText('Rates draw from its second scrape, within about 4 min of its start.')
        await expect(chart(page, key)).not.toContainText('No series matched')
      }
      // Memory is a gauge: its one scrape draws, after the span before the store's data.
      await drawn(page, 'memory')
      await expect(chart(page, 'memory').getByTestId('metric-chart-memory-before-reach')).toContainText(/^before .+: Prometheus started at /)
    },
  )
})

test("a window that starts before the store's reach draws the span before it hatched, and the windows the store cannot fill are off (MX-09)", async ({ page, request }) => {
  await proxySource(request)
  const pod = await aPod(request)
  await withStoreStarted(
    request,
    'two-hour-store',
    pod.namespace,
    pod.name,
    (c) => c.memory?.reach?.basis === 'started' && c.cpu?.state === 'ready',
    async () => {
      await open(page, `#/pods?peek=pod:${pod.namespace}/${pod.name}`)
      await page.getByTestId('pod-panel').locator('[data-dtab="metrics"]').click()
      await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
      await drawn(page, 'cpu')
      await drawn(page, 'memory')
      // Six hours asked, two held: the first four hatched, with the reason.
      const span = chart(page, 'cpu').getByTestId('metric-chart-cpu-before-reach')
      await expect(span).toBeVisible()
      await expect(span).toContainText(/^before .+: Prometheus started at /)
      const plot = (await chart(page, 'cpu').getByTestId('metric-chart-cpu-plot').boundingBox())!
      const hatched = (await span.boundingBox())!
      expect(hatched.x).toBeCloseTo(plot.x + 48, 0)
      expect(hatched.width / (plot.width - 60)).toBeGreaterThan(0.6)
      expect(hatched.width / (plot.width - 60)).toBeLessThan(0.7)
      // The windows it cannot fill are off, with the reason on hover; the hour is not.
      for (const id of ['6h', '24h', '7d']) {
        await expect(page.getByTestId(`metrics-window-${id}`)).toBeDisabled()
        await expect(page.getByTestId(`metrics-window-${id}`)).toHaveAttribute('title', /^Prometheus started at /)
      }
      await page.getByTestId('metrics-window-1h').click()
      await expect(page.getByTestId('metrics-source')).toContainText('One point every 30 s')
      await drawn(page, 'cpu')
      await expect(chart(page, 'cpu').getByTestId('metric-chart-cpu-before-reach')).toHaveCount(0)
    },
  )
})

/** Starts a simulator whose store answers at a direct address with a credential; its own cluster has no Prometheus in it. */
async function startDirect(): Promise<void> {
  direct = spawn('../bin/221b-sim', ['-nodes', '3', '-pods', '24', '-seed', '11', '-listen', DIRECT_SIM, '-prometheus-listen', DIRECT_STORE, '-prometheus-auth', `bearer:${DIRECT_TOKEN}`])
  await expect
    .poll(
      async () => {
        try {
          return (await fetch(`http://${DIRECT_SIM}/version`)).ok
        } catch {
          return false
        }
      },
      { timeout: 15_000 },
    )
    .toBe(true)
  const res = await fetch(`http://${DIRECT_SIM}/sim/token`, { method: 'POST', body: JSON.stringify({ token: OTHER_TOKEN }) })
  expect(res.ok).toBe(true)
  // Without the credential the store refuses.
  expect((await fetch(`http://${DIRECT_STORE}/api/v1/query?query=up`)).status).toBe(401)
}

test('a cluster with no source shows its pages as before; at a direct address with a credential it draws its charts (MX-01)', async ({ page, request, browserName }) => {
  await startDirect()
  const id = `${browserName}-metrics-direct`
  await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  const added = await request.post('/api/v1/clusters', {
    data: { name: id, env: 'development', description: 'The end-to-end suite: a store at a direct address', server: `http://${DIRECT_SIM}`, ca: 'system', auth: 'token', token: OTHER_TOKEN, mode: 'read' },
    headers: SAME,
  })
  expect(added.status(), await added.text()).toBe(201)
  let credId = ''
  try {
    await expect.poll(async () => ((await (await request.get(`/api/v1/clusters/${id}`)).json()) as { state: string }).state, { timeout: 30_000 }).toBe('connected')
    const podsOf = async () => ((await (await request.get(`/api/v1/clusters/${id}/snapshot?views=pods`)).json()) as Snapshot).views.pods?.rows.length ?? 0
    await expect.poll(podsOf, { timeout: 30_000 }).toBeGreaterThan(0)
    const rows = podRows((await (await request.get(`/api/v1/clusters/${id}/snapshot?views=pods`)).json()) as Snapshot)
    const pod = rows.find((p) => p.status === 'Running' && p.node)!

    // No source: the pod's drawer is as it was, and its Metrics tab says what a source would add.
    await open(page, `#/c/${id}/pods?peek=pod:${pod.namespace}/${pod.name}`)
    const panel = page.getByTestId('pod-panel')
    await expect(panel.locator('[data-dtab="overview"]')).toHaveAttribute('aria-current', 'page')
    await expect(panel).toContainText('memory in use')
    await panel.locator('[data-dtab="metrics"]').click()
    await expect(tab(page)).toHaveAttribute('data-state', 'none')
    await expect(page.getByTestId('metrics-state-none')).toContainText(`${id} has no metrics source`)
    await expect(page.getByTestId('metrics-set-source')).toBeVisible()

    // A credential in Administration › Credentials, and the source at the store's address with it.
    const cred = await request.post('/api/v1/credentials', { data: { name: `${id}-prometheus`, kind: 'token', endpoint: `http://${DIRECT_STORE}`, secret: { token: DIRECT_TOKEN } }, headers: SAME })
    expect(cred.status(), await cred.text()).toBe(201)
    credId = ((await cred.json()) as { id: string }).id
    const saved = await request.put(`/api/v1/admin/metrics/sources/${id}`, { data: { kind: 'direct', address: `http://${DIRECT_STORE}`, credentialId: credId }, headers: SAME })
    expect(saved.status(), await saved.text()).toBe(200)
    const tested = (await (await request.post(`/api/v1/admin/metrics/sources/${id}/test`, { headers: SAME })).json()) as { ok: boolean }
    expect(tested.ok, JSON.stringify(tested)).toBe(true)

    await page.reload()
    await page.getByTestId('pod-panel').locator('[data-dtab="metrics"]').click()
    await expect(tab(page)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
    await expect(page.getByTestId('metrics-source')).toContainText('at a direct address')
    await drawn(page, 'cpu')
    await drawn(page, 'memory')
  } finally {
    await request.delete(`/api/v1/admin/metrics/sources/${id}`, { headers: SAME })
    await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
    if (credId) await request.delete(`/api/v1/credentials/${credId}`, { headers: SAME })
  }
})
