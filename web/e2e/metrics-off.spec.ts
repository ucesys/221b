// MX-04: with the chart's metrics.enabled off (METRICS_ENABLED=false for
// the console of make e2e-sim) no cluster is asked for metrics. The run
// goes through today's pages and the Observability area, opens a pod's
// and a node's drawer and Administration › Observability, tries a test of
// a source, and then reads the simulated store's count of the requests it
// answered since the simulator started: none, through the whole run so
// far. The pages say why. In a run with metrics on it is skipped.
import type { Page } from '@playwright/test'
import { inKind } from './cluster'
import { expect, test } from './test'

const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const SAME = { 'Sec-Fetch-Site': 'same-origin' }

async function open(page: Page, hash: string) {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

async function asked(page: Page): Promise<number> {
  const res = await page.request.get(`${SIM}/sim/prometheus/requests`)
  expect(res.ok(), await res.text()).toBe(true)
  return ((await res.json()) as { requests: number }).requests
}

test('with metrics.enabled off, a whole run sends the simulated store no request, and the pages say why (MX-04)', async ({ page }) => {
  test.skip(inKind, "the simulated Prometheus is the simulator's")
  const res = await page.request.get(`${SIM}/sim/prometheus/requests`)
  test.skip(!res.ok(), 'the simulator has no Prometheus (make e2e-sim starts it with -prometheus)')
  const view = (await (await page.request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(view.enabled, 'metrics are on in this run: start the console with METRICS_ENABLED=false')

  // Today's pages work as they do today.
  await open(page, '#/nodes')
  await expect(page.locator('[data-node]').first()).toBeVisible()
  await page.locator('[data-node]').first().focus()
  await page.keyboard.press('Enter')
  await expect(page.getByTestId('node-panel')).toBeVisible()
  await page.keyboard.press('Escape')
  await open(page, '#/pods')
  await expect(page.locator('[data-pod]').first()).toBeVisible()
  await page.locator('[data-pod]').first().focus()
  await page.keyboard.press('Enter')
  await expect(page.getByTestId('pod-panel')).toBeVisible()
  await page.keyboard.press('Escape')
  await open(page, '#/storage')
  await open(page, '#/observability/alerts')
  await expect(page.getByTestId('observability-alerts')).toBeVisible()

  // Administration › Observability says why, and offers nothing to edit.
  await open(page, '#/admin/observability')
  await expect(page.getByTestId('metrics-off')).toContainText('metrics.enabled')
  await expect(page.getByTestId('metrics-source-edit').first()).toBeDisabled()
  await expect(page.getByTestId('metrics-source-state').first()).toHaveText('Metrics off')
  await expect(page.locator('[data-testid=label-monitors-cluster][data-cluster=local]')).toContainText('metrics are off in the chart')
  await open(page, '#/admin/observability/history')
  await expect(page.locator('[data-testid=history-cluster][data-cluster=local] [data-testid=history-store]')).toHaveText('Metrics are off')

  // A test of a source asks nothing either, and says why.
  const test1 = await page.request.post('/api/v1/admin/metrics/sources/local/test', {
    headers: SAME,
    data: { kind: 'proxy', namespace: 'monitoring', service: 'prometheus-operated', port: 9090 },
  })
  expect(test1.status()).toBe(200)
  expect(((await test1.json()) as { error: string }).error).toContain('metrics.enabled')

  expect(await asked(page)).toBe(0)
})
