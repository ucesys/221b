// Sherlock answers with a chart (Phase 14, M1; MX-09, MX-15): the
// simulated model calls query_metrics, scripted in the question as
// [[query_metrics {…}]], against the simulated cluster's kube-prometheus-
// stack, which make e2e-sim starts with -prometheus. The answer keeps each
// query and its window, never its values; the browser asks the console
// for the series of each chart, read as the person looking, and draws it
// under the answer's text with the drawers' chart, the window it covers
// and a link to the object. Chromium, and WebKit and Firefox for the
// layout at 390 px in both themes.
import AxeBuilder from '@axe-core/playwright'
import type { APIRequestContext, Page } from '@playwright/test'
import { inKind, podRows, snapshot } from './cluster'
import { setDock, sherlockOff } from './dock'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }

test.skip(inKind, "the simulated Prometheus is the simulator's")
test.describe.configure({ mode: 'serial' })

test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
})

test.afterAll(async ({ browser }) => {
  // Sherlock off and no source saved, as the other specs expect.
  const page = await browser.newPage()
  await page.goto('/#/nodes')
  await sherlockOff(page.request)
  await page.request.delete('/api/v1/sherlock/key', { headers: SAME })
  await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  await page.close()
})

/** The local cluster reads the kube-prometheus-stack detection found: confirmed and tested, as a SuperAdmin does. */
async function proxySource(request: APIRequestContext) {
  const found = await request.get('/api/v1/admin/metrics/sources/local')
  expect(found.status(), await found.text()).toBe(200)
  const row = (await found.json()) as { from: string; proposed?: { service: string } }
  if (row.from !== 'saved') {
    expect(row.proposed, 'detection found the simulated kube-prometheus-stack').toBeTruthy()
    const ok = await request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })
    expect(ok.status(), await ok.text()).toBe(200)
  }
  const tested = await request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })
  const result = (await tested.json()) as { ok: boolean }
  expect(result.ok, JSON.stringify(result)).toBe(true)
}

/** A question that has the simulated model run each query over a window, one per round. */
function asking(...calls: { query: string; window: string }[]): string {
  return 'Show me ' + calls.map((c) => `[[query_metrics ${JSON.stringify(c)}]]`).join(' ')
}

/** Opens the console with Sherlock's dock, on Sherlock's pane. */
async function openSherlock(page: Page) {
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  // On a narrow screen the dock shows one pane at a time, each with the switch.
  const show = page.getByTestId('dock-show-sherlock').filter({ visible: true })
  if (await show.count()) await show.first().click()
  await expect(page.getByTestId('sherlock-input')).toBeVisible({ timeout: 15_000 })
}

/** Asks in a new conversation and waits for the answer. */
async function ask(page: Page, q: string) {
  if (await page.getByTestId('sherlock-new').isVisible()) await page.getByTestId('sherlock-new').click()
  await page.getByTestId('sherlock-input').fill(q)
  await page.getByTestId('sherlock-input').press('Enter')
  await expect(page.getByTestId('sherlock-answer').last()).toHaveAttribute('data-status', 'done', { timeout: 30_000 })
}

const chart = (page: Page, i: number) => page.getByTestId('sherlock-answer').last().getByTestId(`sherlock-chart-${i}`)

/** A chart is asked for when it comes into view: scrolled to, then drawn from the store. */
async function drawnAt(page: Page, i: number) {
  await chart(page, i).scrollIntoViewIfNeeded()
  await expect(chart(page, i)).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
  await expect(chart(page, i).getByTestId(`sherlock-chart-${i}-plot`).locator('canvas').first()).toBeVisible()
}

let pod = { namespace: '', name: '' }

test('an answer that ran query_metrics draws its charts under its text, read from the simulated store (MX-09, MX-15)', async ({ page, request }) => {
  await proxySource(request)
  await setDock(page, true)
  const p = podRows(await snapshot(request, ['pods'])).find((r) => r.status === 'Running' && r.namespace !== 'monitoring' && r.node)!
  pod = { namespace: p.namespace, name: p.name }
  const cpu = `sum by (pod) (rate(container_cpu_usage_seconds_total{namespace="${pod.namespace}",pod="${pod.name}",container!=""}[5m]))`
  const memory = `sum by (namespace) (container_memory_working_set_bytes{container!=""})`
  await openSherlock(page)
  await ask(page, asking({ query: cpu, window: '6h' }, { query: memory, window: '1h' }, { query: 'nothing_like_this_total', window: '1h' }))
  const answer = page.getByTestId('sherlock-answer').last()
  await expect(answer.getByTestId('sherlock-steps').locator('[data-status="done"]')).toHaveCount(3)
  // Two charts: a query that matched nothing has none. Under the text.
  await expect(answer.getByTestId('sherlock-charts').locator('[data-testid^="sherlock-chart-"][data-state]')).toHaveCount(2)
  expect(await answer.locator('[data-testid="sherlock-text"] ~ [data-testid="sherlock-charts"]').count()).toBe(1)
  // Each drawn on a canvas from the store, titled in the tool's words, with its window.
  await drawnAt(page, 0)
  await expect(chart(page, 0)).toContainText(`container_cpu_usage_seconds_total`)
  await expect(chart(page, 0)).toContainText(`pod ${pod.namespace}/${pod.name} · `)
  // Six hours from a store that scrapes every 30 s: a point every 90 s.
  await expect(chart(page, 0)).toContainText('a point every 90 s')
  await expect(chart(page, 0).getByTestId('sherlock-chart-0-now')).not.toBeEmpty()
  await drawnAt(page, 1)
  await expect(chart(page, 1)).toContainText('container_memory_working_set_bytes')
  await expect(chart(page, 1)).toContainText('a point every 30 s')
  // The values behind it, for those who do not see the chart.
  await chart(page, 1).getByTestId('sherlock-chart-1-values').locator('summary').click()
  await expect(chart(page, 1).getByRole('region', { name: 'container_memory_working_set_bytes: the values' }).locator('tbody tr').first()).toBeVisible()
  // The query as it was asked, never the form narrowed to the asker.
  await chart(page, 0).scrollIntoViewIfNeeded()
  await chart(page, 0).getByTestId('sherlock-chart-0-query').locator('summary').click()
  await expect(chart(page, 0).getByTestId('sherlock-chart-0-query')).toContainText(cpu)
  // The browser had no query of its own to send: a chart is asked for by its answer and place.
  const conv = (await (await request.get('/api/v1/sherlock/conversation')).json()) as { messages: { id: number; charts?: unknown[] }[] }
  expect(JSON.stringify(conv)).not.toContain('"run"')
  const id = conv.messages.at(-1)!.id
  expect((await request.get(`/api/v1/sherlock/charts/${id}/2`)).status()).toBe(404)
  // The object it names opens its drawer, on its Metrics tab.
  await chart(page, 0).getByTestId('sherlock-chart-0-object').locator('a').click()
  await expect(page.getByTestId('pod-panel')).toBeVisible()
  await expect(page.getByTestId('pod-panel')).toContainText(pod.name)
  await expect(page.getByTestId('pod-panel').getByTestId('metrics-tab')).toBeVisible()
})

for (const theme of ['light', 'dark'] as const) {
  test(`the charts fit an answer at 390 px in the ${theme} theme`, async ({ page }) => {
    test.skip(!pod.name, 'the first test asked the question')
    await setDock(page, true)
    await page.addInitScript((t) => window.localStorage.setItem('221b.theme', JSON.stringify(t)), theme)
    await page.setViewportSize({ width: 390, height: 844 })
    await openSherlock(page)
    await expect(page.locator('.rk')).toHaveAttribute('data-theme', theme)
    if (!(await chart(page, 0).count())) {
      await ask(page, asking({ query: `sum by (namespace) (container_memory_working_set_bytes{container!=""})`, window: '1h' }))
    }
    await drawnAt(page, 0)
    // Nothing goes sideways: the chart, its legend and its query stay within the window.
    const box = (await chart(page, 0).boundingBox())!
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(390.5)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
    const chat = page.locator('.rk-chat')
    // What sticks out, named, when anything does.
    const sideways = () =>
      chat.evaluate((el) => {
        const r = el.getBoundingClientRect()
        const name = (e: Element) => `${e.tagName.toLowerCase()}${e.getAttribute('data-testid') ? '#' + e.getAttribute('data-testid') : ''}.${String(e.className)}`
        const all = [...el.querySelectorAll('*')]
        const wide = all
          .filter((e) => e.getBoundingClientRect().right > r.right + 0.5 || e.getBoundingClientRect().left < r.left - 0.5)
          .map((e) => `${name(e)} ${Math.round(e.getBoundingClientRect().left - r.left)}..${Math.round(e.getBoundingClientRect().right - r.left)}`)
        const inner = all.filter((e) => e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).overflowX === 'visible').map(name)
        return { over: el.scrollWidth - el.clientWidth, wide: wide.slice(0, 6), scrollLeft: el.scrollLeft, inner: inner.slice(0, 8) }
      })
    const charts = page.locator('[data-testid="sherlock-charts"]')
    await charts.evaluateAll((els) => els.forEach((e) => ((e as HTMLElement).style.display = 'none')))
    const without = await sideways()
    await charts.evaluateAll((els) => els.forEach((e) => ((e as HTMLElement).style.display = '')))
    const shown = await sideways()
    // Without the charts too: a step that names a long query wraps (it pushed the answer 27 px sideways).
    expect([shown.over, without.over], JSON.stringify({ shown, without })).toEqual([0, 0])
    await chart(page, 0).locator('[data-testid$="-query"] summary').click()
    expect(await sideways()).toMatchObject({ over: 0, wide: [] })
    // WCAG 2.2 AA in this theme, the charts alone.
    const axe = await new AxeBuilder({ page }).include('[data-testid="sherlock-charts"]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
  })
}
