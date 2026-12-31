// What a completed case teaches (Phase 14 M4, MX-29 to MX-31) in the
// browser, over the simulated Prometheus: the engine's leak, closed as
// fixed with its RCA, puts a suggested signature with its backtest in a
// SuperAdmin's Inbox, and Promote starts its pilot; the Capacity review
// says which disk is full in days and which workload asks for far more
// than it uses, and Home names the disk under Coming up. Both jobs answer
// from the scripted Claude.
import type { APIRequestContext } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const KEY = 'sk-ant-e2e-fake-key-0123456789'
const ON = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
const JOBS = ['signature-suggestion', 'capacity-review', 'case-analysis']

test.describe.configure({ mode: 'serial', timeout: 120_000 })

let wasOn: Record<string, boolean> = {}

test.beforeEach(async ({ page }) => {
  test.skip(inKind, "the simulated Prometheus is the simulator's")
  const view = (await (await page.request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
  const row = (await (await page.request.get('/api/v1/admin/metrics/sources/local')).json()) as { from: string }
  if (row.from !== 'saved') expect((await page.request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })).ok()).toBe(true)
  await tryStore(page.request)
  expect((await page.request.put('/api/v1/sherlock/key', { headers: SAME, data: { key: KEY } })).status()).toBe(200)
  expect((await page.request.put('/api/v1/sherlock/config', { headers: SAME, data: ON })).status()).toBe(200)
  wasOn = {}
  for (const id of JOBS) {
    wasOn[id] = ((await (await page.request.get(`/api/v1/jobs/${id}`)).json()) as { on: boolean }).on
    expect((await page.request.put(`/api/v1/jobs/${id}`, { headers: SAME, data: { on: id !== 'case-analysis' } })).status()).toBe(200)
  }
})

test.afterEach(async ({ page }) => {
  for (const [id, on] of Object.entries(wasOn)) await page.request.put(`/api/v1/jobs/${id}`, { headers: SAME, data: { on } })
  await page.request.put('/api/v1/sherlock/config', { headers: SAME, data: { ...ON, clusters: {} } })
  for (const s of ['leak-day', 'capacity-week', 'three-day-store']) await page.request.delete(`${SIM}/sim/prometheus/scenarios/${s}`)
  await tryStore(page.request)
})

/** Tests the cluster's store, from which the console knows how long it keeps its samples. */
async function tryStore(request: APIRequestContext) {
  const r = await request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })
  expect(((await r.json()) as { ok: boolean }).ok).toBe(true)
}

/** Starts a scenario of the simulated store, its zero at an offset from now. */
async function start(request: APIRequestContext, name: string, at = '') {
  await request.delete(`${SIM}/sim/prometheus/scenarios/${name}`)
  const r = await request.post(`${SIM}/sim/prometheus/scenarios/${name}${at ? `?at=${at}` : ''}`)
  expect(r.status(), await r.text()).toBe(204)
}

test('a completed case puts a suggested signature with its backtest in a SuperAdmin’s Inbox, and Promote starts its pilot (MX-29)', async ({ page, browser }) => {
  // The leak ended three hours ago; an executor was killed 95 minutes before that.
  await start(page.request, 'leak-day', '-3h')
  // The backtest reads all the store keeps, of every pod of the namespace,
  // from the store the console's own checks read: three days of it here,
  // not the simulator's fifteen.
  await start(page.request, 'three-day-store')
  await tryStore(page.request)
  const began = new Date(Date.now() - (3 * 60 + 95) * 60_000)
  const made = await page.request.post('/api/v1/aiops/cases', { headers: SAME, data: { title: 'engine-executor is killed for memory', cluster: 'local', resource: 'analytics/StatefulSet/engine-executor', priority: 1 } })
  expect(made.status(), await made.text()).toBe(201)
  const c = (await made.json()) as { id: string; number: number }

  // Closed as fixed, with when it really began and its category.
  await page.goto(`/#/aiops/inbox/case/${c.number}`)
  await page.getByTestId('case-close-open').click()
  await page.getByTestId('case-outcome-fix').check()
  await page.getByTestId('case-fix-text').fill('Rolled back to revision 40.')
  await page.getByTestId('case-rca-cause').fill('Release 41 keeps every finished query’s result in memory.')
  const wall = await page.evaluate((t) => {
    const d = new Date(t)
    const two = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}T${two(d.getHours())}:${two(d.getMinutes())}`
  }, began.getTime())
  await page.getByTestId('case-rca-began').fill(wall)
  await page.getByTestId('case-rca-category').selectOption({ label: 'Software defect' })
  await page.getByTestId('case-fix-save').click()
  await expect.poll(async () => ((await (await page.request.get(`/api/v1/aiops/cases/${c.id}`)).json()) as { rca?: { category?: string } }).rca?.category).toBe('software-defect')

  type Row = { signatureId: string; check: string; state: string; waits?: boolean; originCase?: string; suggestion?: string }
  const list = async (r: APIRequestContext) => ((await (await r.get('/api/v1/observability/signatures')).json()) as { signatures: Row[] }).signatures
  // While it is not there, the job's runs say why.
  const stateOf = async () => {
    const found = (await list(page.request)).find((s) => s.originCase === c.id)
    return found ? found.state : `none: ${await (await page.request.get('/api/v1/jobs/signature-suggestion/runs?limit=3')).text()}`
  }
  await expect.poll(stateOf, { timeout: 60_000 }).toBe('test')
  const sig = (await list(page.request)).find((s) => s.originCase === c.id)!
  try {
    // Opened anew: a page left open reads its lists every half minute.
    await page.goto('/#/aiops/inbox')
    await page.reload()
    const own = `[data-inbox-row="signature:${sig.signatureId}"]`
    const row = page.locator(own)
    await expect(row).toContainText(sig.check)
    await expect(row).toContainText('Suggested signature')
    await row.click()
    const drawer = page.getByTestId('inbox-signature')
    await expect(drawer.getByTestId('inbox-signature-why')).toContainText('never given back')
    await expect(drawer.getByTestId('inbox-signature-backtest')).toHaveAttribute('data-state', 'done')
    await expect(drawer.getByTestId('inbox-signature-backtest')).toContainText('Would have fired')

    // Someone who only reads has no Inbox, and may not promote it.
    const dev = await signInAs(browser, E2E_DEV)
    try {
      await dev.goto('/#/aiops/inbox')
      await expect(dev.getByText('Nothing in Cases is for you')).toBeVisible()
      await expect(dev.locator(own)).toHaveCount(0)
      expect((await dev.request.post(`/api/v1/observability/signatures/${sig.signatureId}/state`, { headers: SAME, data: { to: 'pilot' } })).status()).toBe(403)
    } finally {
      await dev.context().close()
    }

    await drawer.getByTestId('inbox-signature-promote').click()
    await expect(drawer).toHaveCount(0)
    await expect(row).toHaveCount(0)
    expect((await list(page.request)).find((s) => s.signatureId === sig.signatureId)?.state).toBe('pilot')
  } finally {
    await page.request.post(`/api/v1/observability/signatures/${sig.signatureId}/state`, { headers: SAME, data: { to: 'retired', reason: 'the end-to-end test is done' } })
  }
})

test('the Capacity review names the disk that is full in days and the workload that asks for far more than it uses, and Home the disk (MX-31)', async ({ page }) => {
  await start(page.request, 'capacity-week')
  const started = await page.request.post('/api/v1/jobs/capacity-review/run', { headers: SAME, data: {} })
  expect(started.ok(), await started.text()).toBe(true)
  const run = (await started.json()) as { id: string }
  const read = async () => (await (await page.request.get(`/api/v1/runs/${run.id}`)).json()) as { status: string; report?: string; note?: string }
  await expect.poll(async () => (await read()).status, { timeout: 90_000 }).toBe('ok')
  await page.goto(`/#/aiops/jobs/runs/${run.id}`)
  const drawer = page.getByRole('dialog').first()
  await expect(drawer).toContainText('data-ledger-0')
  await expect(drawer).toContainText('in about 3 days')
  await expect(drawer).toContainText('report-builder')

  await page.goto('/#/home')
  await expect(page.getByTestId('home-coming')).toContainText('data-ledger-0 reaches its limit')
})
