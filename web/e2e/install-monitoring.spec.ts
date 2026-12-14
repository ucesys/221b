// Install monitoring (Phase 14, MX-38): where a cluster has no Prometheus,
// a SuperAdmin opens the dialog from Administration › Observability, which
// says what it installs and shows the values in full, and proposes one
// Watson card, the helm upgrade --install of 221B's preset; nothing runs
// until it is approved. On a read-only connection no card is offered, and
// the values are shown to apply by hand. The clusters are connections to
// the second simulator, which has no Prometheus.
import type { APIRequestContext, Page } from '@playwright/test'
import { expect, test } from './test'
import { cluster, inKind, OTHER_TOKEN } from './cluster'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const OTHER_SIM = process.env.E2E_OTHER_SIM_URL ?? 'http://127.0.0.1:7444'

test.skip(inKind, 'the second simulator is the place without a Prometheus')
test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
})

async function connect(request: APIRequestContext, id: string, mode: 'read' | 'write') {
  const other = await cluster.other()
  await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  const added = await request.post('/api/v1/clusters', {
    data: { name: id, env: 'staging', description: 'Install monitoring test', server: other.server, ca: other.ca, caPem: other.caPem, auth: 'token', token: other.token, mode },
    headers: SAME,
  })
  expect(added.status(), await added.text()).toBe(201)
  await expect.poll(async () => ((await (await request.get(`/api/v1/clusters/${id}`)).json()) as { state: string }).state, { timeout: 30_000 }).toBe('connected')
}

/** Opens the dialog for a cluster from Administration › Observability. */
async function openDialog(page: Page, id: string, button = 'install-monitoring-open') {
  await page.goto('/#/admin/observability')
  await page.locator(`[data-testid="${button}"][data-cluster="${id}"]`).click()
  const dialog = page.getByRole('dialog', { name: `Install monitoring on ${id}` })
  await expect(dialog).toBeVisible()
  return dialog
}

/** What the second simulator holds at a path, as its API server answers. */
const onOther = (path: string) => fetch(OTHER_SIM + path, { headers: { Authorization: `Bearer ${OTHER_TOKEN}` } })

test('proposes one Watson card with the preset, and nothing runs until it is approved (MX-38)', async ({ page, request, browserName }) => {
  const id = `${browserName}-install`
  await connect(request, id, 'write')
  try {
    const dialog = await openDialog(page, id)
    await expect(dialog.getByTestId('install-monitoring-lead')).toContainText(`${id} has no Prometheus.`)
    await expect(dialog.getByTestId('install-monitoring-parts')).toContainText('node exporter on every node: vCPU, memory, disks, network')
    await expect(dialog.getByTestId('install-monitoring-namespace')).toHaveValue('monitoring')
    await expect(dialog.getByTestId('install-monitoring-release')).toHaveValue('prometheus')
    await expect(dialog.getByTestId('install-monitoring-days')).toHaveValue('15')
    await expect(dialog.getByTestId('install-monitoring-size')).toHaveValue('8Gi')
    await expect(dialog.getByTestId('install-monitoring-values')).toContainText('retention: 15d')
    await expect(dialog.getByTestId('install-monitoring-values')).toContainText('extraManifests:')
    await expect(dialog.getByTestId('install-monitoring-permission')).toContainText('may read the new Service, prometheus-server, and nothing else')
    await expect(dialog.getByTestId('install-monitoring-podsecurity')).toContainText('privileged')
    // The values follow the answers.
    await dialog.getByTestId('install-monitoring-days').selectOption('30')
    await dialog.getByTestId('install-monitoring-size').fill('20Gi')
    await expect(dialog.getByTestId('install-monitoring-values')).toContainText('retention: 30d')
    await expect(dialog.getByTestId('install-monitoring-values')).toContainText('size: 20Gi')
    await dialog.getByTestId('install-monitoring-propose').click()

    const card = dialog.getByTestId('install-card')
    await expect(card).toBeVisible()
    await expect(card.getByTestId('install-card-command')).toHaveText('helm upgrade prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2 -n monitoring --app --install --create-namespace')
    await expect(card).toContainText('Changes the cluster')
    await expect(card).toContainText('From Install monitoring')
    await expect(card.getByTestId('install-card-why')).toContainText(`Installs Prometheus, node exporter and kube-state-metrics on ${id} as a release of its own, and lets the console read it.`)
    await expect(card.getByTestId('install-card-creates')).toContainText('Prometheus server: one Deployment, a volume of 20Gi')
    await expect(card.getByTestId('install-card-creates')).toContainText('30 days kept')
    await expect(card.getByTestId('install-card-creates')).toContainText('may get services/proxy of prometheus-server:80, and nothing else')
    await expect(card.getByTestId('install-card-state')).toHaveText('Waiting for your approval')
    const cardId = await card.getByTestId('install-card-card').getAttribute('data-id')
    // Nothing ran: no release, no server, no approval.
    await page.waitForTimeout(1500)
    expect((await onOther('/api/v1/namespaces/monitoring/secrets/sh.helm.release.v1.prometheus.v1')).status).toBe(404)
    expect((await onOther('/apis/apps/v1/namespaces/monitoring/deployments/prometheus-server')).status).toBe(404)
    const log = await cluster.auditLog()
    expect(log.some((e) => e.action === 'app.save' && String(e.detail).includes('preset=monitoring'))).toBe(true)
    expect(log.some((e) => e.action === 'watson.approve' && JSON.stringify(e).includes(String(cardId)))).toBe(false)
    // Discarded, it ends there and nothing is installed.
    await card.getByTestId('install-card-discard').click()
    await expect(card.getByTestId('install-card-ended')).toHaveText('Discarded: nothing was installed.')
    expect((await onOther('/apis/apps/v1/namespaces/monitoring/deployments/prometheus-server')).status).toBe(404)
  } finally {
    await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  }
})

test('offers no card on a read-only connection, and shows the values to apply by hand (MX-38)', async ({ page, request, browserName }) => {
  const id = `${browserName}-install-ro`
  await connect(request, id, 'read')
  try {
    // The row offers the values, and no Install monitoring that cannot install.
    const dialog = await openDialog(page, id, 'install-monitoring-show')
    await expect(page.locator(`[data-testid="install-monitoring-open"][data-cluster="${id}"]`)).toHaveCount(0)
    await expect(dialog.getByTestId('install-monitoring-refusal')).toContainText('read-only')
    await expect(dialog.getByTestId('install-monitoring-propose')).toHaveCount(0)
    await expect(dialog.getByTestId('install-monitoring-values')).toContainText('extraManifests:')
    await expect(dialog.getByTestId('install-monitoring-command')).toContainText('helm upgrade --install prometheus oci://ghcr.io/prometheus-community/charts/prometheus --version 31.0.2')
    const refused = await request.post(`/api/v1/clusters/${id}/monitoring/install`, { data: { namespace: 'monitoring', release: 'prometheus', days: 15, size: '8Gi', storageClass: '' }, headers: SAME })
    expect(refused.status()).toBe(409)
    expect(await refused.text()).toContain('read-only')
  } finally {
    await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  }
})
