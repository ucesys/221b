// Install monitoring on a real cluster (Phase 14, MX-38), run by
// hack/monitoring-kind.sh and by nothing else: it installs the preset for
// real, so it is skipped unless E2E_MONITORING_RW names a connection that
// may change a kind cluster with no Prometheus, and E2E_MONITORING_RO a
// read-only connection to the same cluster. What MX-38's Done when asks,
// in the browser: on the read-only connection no card is offered and the
// values are shown; on the other, Install monitoring, one approval, then
// the source is found, its test passes in steps and a chart draws. With
// E2E_SHOTS set, each step leaves a screenshot there.
import type { Page } from '@playwright/test'
import { expect, test } from './test'
import type { NodeRow, PodRow, Snapshot } from '../src/api/types'

const RW = process.env.E2E_MONITORING_RW ?? ''
const RO = process.env.E2E_MONITORING_RO ?? ''
const SHOTS = process.env.E2E_SHOTS ?? ''

test.skip(!RW || !RO, 'installs Prometheus for real: hack/monitoring-kind.sh runs it, on a kind cluster of its own')
test.describe.configure({ mode: 'serial' })

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true })
}

async function openDialog(page: Page, id: string) {
  await page.goto('/#/admin/observability')
  await page.locator(`[data-testid="install-monitoring-open"][data-cluster="${id}"]`).click()
  const dialog = page.getByRole('dialog', { name: `Install monitoring on ${id}` })
  await expect(dialog).toBeVisible()
  return dialog
}

const row = (page: Page, id: string) => page.locator(`[data-testid="metrics-source-row"][data-cluster="${id}"]`)

test('a read-only connection offers no card, and shows the values and the command to apply by hand (MX-38)', async ({ page, request }) => {
  const dialog = await openDialog(page, RO)
  await expect(dialog.getByTestId('install-monitoring-refusal')).toContainText('read-only')
  await expect(dialog.getByTestId('install-monitoring-propose')).toHaveCount(0)
  await expect(dialog.getByTestId('install-monitoring-values')).toContainText('extraManifests:')
  await expect(dialog.getByTestId('install-monitoring-values')).toContainText('retention: 15d')
  await expect(dialog.getByTestId('install-monitoring-command')).toContainText('helm upgrade --install prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2')
  await shot(page, '1-read-only')
  const refused = await request.post(`/api/v1/clusters/${RO}/monitoring/install`, { data: { namespace: 'monitoring', release: 'prometheus', days: 15, size: '8Gi', storageClass: '' }, headers: { 'Sec-Fetch-Site': 'same-origin' } })
  expect(refused.status()).toBe(409)
  expect(await refused.text()).toContain('read-only')
})

test('Install monitoring, one approval: the source is found and saved, its test passes in steps (MX-38)', async ({ page }) => {
  test.setTimeout(15 * 60_000)
  const dialog = await openDialog(page, RW)
  await expect(dialog.getByTestId('install-monitoring-lead')).toContainText(`${RW} has no Prometheus.`)
  await expect(dialog.getByTestId('install-monitoring-permission')).toContainText('may read the new Service, prometheus-server, and nothing else')
  await shot(page, '2-dialog')
  await dialog.getByTestId('install-monitoring-propose').click()
  const card = dialog.getByTestId('install-card')
  await expect(card.getByTestId('install-card-command')).toHaveText('helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace')
  await expect(card.getByTestId('install-card-state')).toHaveText('Waiting for your approval')
  // The one approval, once the dry run has passed.
  await expect(card.getByTestId('install-card-approve')).toBeEnabled({ timeout: 120_000 })
  await shot(page, '3-card')
  await card.getByTestId('install-card-approve').click()
  await expect(card.getByTestId('install-card-state')).toHaveText('Done', { timeout: 10 * 60_000 })
  await expect(card.getByTestId('install-card-ended')).toContainText('Installed.')
  await shot(page, '4-installed')
  await card.getByTestId('install-card-close').click()

  // The console finds the new server and saves it, confirmed by the approver, and its test passes.
  await page.goto('/#/admin/observability')
  await expect(async () => {
    await page.reload()
    await expect(row(page, RW)).toHaveAttribute('data-state', 'ready', { timeout: 2_000 })
  }).toPass({ timeout: 10 * 60_000, intervals: [5_000] })
  await expect(row(page, RW).getByTestId('metrics-source-where')).toContainText('prometheus-server')
  await expect(row(page, RW).getByTestId('install-monitoring-open')).toHaveCount(0)
  await expect(row(page, RW).getByTestId('metrics-source-keeps')).toHaveText('15 days')
  await expect(row(page, RW).getByTestId('metrics-source-scrapes')).toHaveText('30 s')
  await shot(page, '5-sources')

  // Its test, in steps, as a SuperAdmin runs it again.
  await row(page, RW).getByTestId('metrics-source-edit').click()
  const source = page.getByTestId('source-dialog')
  await source.getByTestId('source-test-run').click()
  await expect(source.getByTestId('source-step')).toHaveCount(5, { timeout: 60_000 })
  await expect(source.locator('[data-tone=err]')).toHaveCount(0)
  await expect(source.getByTestId('source-test-summary')).toContainText('Keeps 15 days, scrapes every 30 s.')
  await shot(page, '6-test')
  await page.keyboard.press('Escape')
})

test("a chart draws from the installed Prometheus: a node's and a pod's Metrics tabs (MX-38, MX-09)", async ({ page, request }) => {
  test.setTimeout(6 * 60_000)
  const snap = (await (await request.get(`/api/v1/clusters/${RW}/snapshot?views=nodes,pods`)).json()) as Snapshot
  const node = (snap.views.nodes?.rows ?? []).map((r) => r as NodeRow).find((n) => n.internalIP)!
  expect(node, 'the cluster has a node with an address').toBeTruthy()
  const pod = (snap.views.pods?.rows ?? []).map((r) => r as PodRow).find((p) => p.status === 'Running' && p.namespace === 'kube-system' && p.name.startsWith('kube-apiserver'))!
  expect(pod, 'the API server runs as a pod').toBeTruthy()
  const chart = (key: string) => page.getByTestId(`metric-chart-${key}`)
  // A drawer's Metrics tab over the last hour, its charts drawn. A store a
  // minute old has too few samples for a rate, and says it has none: the
  // tab is opened again until they come.
  const drawn = async (hash: string, panel: string, keys: string[]) => {
    await expect(async () => {
      await page.goto(hash)
      await page.reload()
      await page.getByTestId(panel).locator('[data-dtab="metrics"]').click()
      await page.getByTestId('metrics-window-1h').click()
      await expect(page.getByTestId('metrics-tab')).toHaveAttribute('data-state', 'ready', { timeout: 20_000 })
      for (const key of keys) {
        await expect(chart(key)).toHaveAttribute('data-state', 'ready', { timeout: 5_000 })
        await expect(chart(key).getByTestId(`metric-chart-${key}-plot`).locator('canvas').first()).toBeVisible()
      }
    }).toPass({ timeout: 5 * 60_000, intervals: [15_000] })
  }
  await drawn(`/#/c/${RW}/nodes?peek=node:${node.name}`, 'node-panel', ['cpu', 'memory', 'network'])
  await shot(page, '7-node-metrics')
  await drawn(`/#/c/${RW}/pods?peek=pod:${pod.namespace}/${pod.name}`, 'pod-panel', ['cpu', 'memory'])
  await shot(page, '8-pod-metrics')
})
