// Observability › Signatures (Phase 14 M2, MX-17 to MX-20) in the browser: a
// SuperAdmin writes a signature in its form and sees what is wrong on its
// line, saves a new version, and makes it live untested with a reason; a
// SuperAdmin backtests the design's fabric-drop signature on the simulated
// Prometheus's fifteen days (the scenario fabric-drop-history) and promotes
// it through Test and Pilot to Live; an Admin reads the signatures and is
// refused every change. Each signature is retired at the end, so that the
// watch evaluates nothing of this file afterwards.
import type { APIRequestContext, Page } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const API = '/api/v1/observability/signatures'

/** A check id of this run's own: signatures are never deleted, only retired. */
const runId = () => `e2e.sig-${Date.now().toString(36)}`

/** A signature on a metric no store has: the watch never fires it. */
function probeForm(id: string, outcome = 'restarted or gone'): string {
  return `id: ${id}
title: A probe of the end-to-end tests
applies_to: StatefulSet in lakehouse
detector: invariant-break
metric: e2e_signature_probe_total
predicts: nothing at all
outcome: ${outcome}
within: 20m
likelihood: 60%
lead_time: 5 to 10 minutes
severity: warning
checks:
  - The probe's own page: it watches nothing real
`
}

async function openTab(page: Page) {
  await page.goto('/#/observability/signatures')
  await expect(page.getByTestId('observability-signatures')).toBeVisible()
  await expect(page.getByTestId('signatures-table')).toBeVisible()
}

/** Retires a signature by its check, through the API, as a SuperAdmin. */
async function retire(request: APIRequestContext, check: string) {
  const list = (await (await request.get(API)).json()) as { signatures: { signatureId: string; check: string; state: string }[] }
  const s = list.signatures.find((x) => x.check === check)
  if (s && s.state !== 'retired') await request.post(`${API}/${s.signatureId}/state`, { data: { to: 'retired', reason: 'the end-to-end test is done' }, headers: SAME })
}

test('a SuperAdmin writes a signature, sees what is wrong on its line, saves a new version and makes it live with a reason (MX-17, MX-19)', async ({ page }) => {
  const id = runId()
  try {
    await openTab(page)
    await page.getByTestId('signature-new').click()
    const drawer = page.getByTestId('signature-drawer')
    await expect(drawer.getByTestId('signature-form')).toBeVisible()
    // An outcome the console cannot check is refused on its line.
    await drawer.getByTestId('signature-form').fill(probeForm(id, 'loss of the executor'))
    await drawer.getByTestId('signature-save').click()
    const errors = drawer.getByTestId('signature-form-errors')
    await expect(errors.locator('[data-field=outcome]')).toHaveAttribute('data-line', '7')
    await expect(errors).toContainText('Line 7: outcome "loss of the executor" is neither one of the list')
    // Put right, it is saved in Draft.
    await drawer.getByTestId('signature-form').fill(probeForm(id))
    await drawer.getByTestId('signature-save').click()
    await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', 'draft')
    await expect(drawer.getByTestId('signature-state-note')).toContainText('No version is in effect yet')
    await expect(drawer.getByTestId('signature-score')).toContainText('Stated 60%')
    await expect(drawer.getByTestId('signature-score')).toContainText('estimate 60%')
    await expect(drawer.getByTestId('signature-checks')).toContainText('The probe’s own page'.replace('’', "'"))
    const row = page.locator(`[data-testid=signature-row][data-check="${id}"]`)
    await expect(row).toHaveAttribute('data-state', 'draft')

    // A new version, as a draft.
    await drawer.getByTestId('signature-edit').click()
    await drawer.getByTestId('signature-form').fill(probeForm(id).replace('within: 20m', 'within: 25m'))
    await drawer.getByTestId('signature-save').click()
    await expect(drawer.getByText('restarted or gone, within 25 minutes')).toBeVisible()

    // Straight to Live: only with a reason, which is recorded.
    await drawer.locator('[data-testid=signature-to][data-to=live]').click()
    const move = drawer.getByTestId('signature-move')
    await expect(move).toContainText('Why it may go live untested (recorded)')
    await expect(move.getByTestId('signature-move-confirm')).toBeDisabled()
    await move.getByTestId('signature-move-reason').fill('known from years of running it')
    await move.getByTestId('signature-move-confirm').click()
    await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', 'live')
    await expect(drawer.getByTestId('signature-state-note')).toContainText('Version 2 is in effect')
    await expect(drawer.getByTestId('signature-state-note')).toContainText('“known from years of running it”')
    await expect(row).toHaveAttribute('data-state', 'live')

    // Retire, from its page.
    await drawer.getByTestId('signature-retire').click()
    await drawer.getByTestId('signature-move-confirm').click()
    await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', 'retired')
    await expect(row).toHaveCount(0)
    await drawer.getByTestId('signature-close').click()
    await expect(drawer).toHaveCount(0)
    await page.locator('[data-testid=signature-state-filter][data-state=retired]').click()
    await expect(row).toHaveAttribute('data-state', 'retired')
  } finally {
    await retire(page.request, id)
  }
})

test('a SuperAdmin backtests the fabric-drop signature on fifteen days of history and promotes it through Test and Pilot to Live (MX-18, MX-19)', async ({ page }) => {
  test.skip(inKind, "the simulated Prometheus is the simulator's")
  const view = (await (await page.request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
  const id = `engine.fabric-drop-${Date.now().toString(36)}`
  // The simulated store's fifteen days of the engine's executors, ending now.
  const started = await page.request.post(`${SIM}/sim/prometheus/scenarios/fabric-drop-history`)
  expect(started.ok(), await started.text()).toBe(true)
  // The local cluster's source, confirmed and tested: a backtest needs how far back it keeps data and how often it scrapes.
  const before = (await (await page.request.get('/api/v1/admin/metrics/sources/local')).json()) as { from: string }
  try {
    if (before.from !== 'saved') expect((await page.request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })).ok()).toBe(true)
    const tested = await page.request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })
    expect(tested.ok(), await tested.text()).toBe(true)

    const made = await page.request.put(`${API}/new`, {
      data: {
        form: `id: ${id}
title: Fabric connection drop between executors
applies_to: StatefulSet in lakehouse with label app.kubernetes.io/component=executor
detector: invariant-break
metric: fabric_connection_drops_total
during_change: record
hold: 30m
predicts: loss of the executor
outcome: restarted or gone
within: 20m
likelihood: 80%
lead_time: 10 to 15 minutes, sometimes less
severity: error
checks:
  - The executor's node: network errors and drops, in the last 30 minutes
`,
      },
      headers: SAME,
    })
    expect(made.status(), await made.text()).toBe(201)
    const sig = (await made.json()) as { signatureId: string }

    await page.goto(`/#/observability/signatures?open=${sig.signatureId}`)
    const drawer = page.getByTestId('signature-drawer')
    await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', 'draft')
    // Test is not offered before a backtest.
    await expect(drawer.locator('[data-testid=signature-to][data-to=test]')).toHaveCount(0)
    await drawer.getByTestId('signature-backtest').click()
    const result = drawer.getByTestId('signature-backtest-state')
    await expect(result).toHaveAttribute('data-state', 'done', { timeout: 60_000 })
    // The four numbers the scenario was made to give, as drawn.
    await expect(drawer.getByTestId('backtest-fired')).toContainText('6')
    await expect(drawer.getByTestId('backtest-during')).toContainText('1')
    await expect(drawer.getByTestId('backtest-followed')).toContainText('4 of 5')
    await expect(drawer.getByTestId('backtest-lead')).toContainText('11 min')
    await expect(drawer.getByTestId('signature-backtest-selector')).toContainText('app.kubernetes.io/component=executor')

    for (const to of ['test', 'pilot', 'live'] as const) {
      await drawer.locator(`[data-testid=signature-to][data-to=${to}]`).click()
      const move = drawer.getByTestId('signature-move')
      // From Pilot to Live is no step untested: no reason is asked.
      await expect(move.getByTestId('signature-move-confirm')).toBeEnabled()
      await move.getByTestId('signature-move-confirm').click()
      await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', to)
    }
    await expect(drawer.getByTestId('signature-state-note')).toContainText('Version 1 is in effect')
    const row = page.locator(`[data-testid=signature-row][data-check="${id}"]`)
    await expect(row).toHaveAttribute('data-state', 'live')
    await expect(row.getByTestId('signature-estimate')).toHaveText('80%')
  } finally {
    await retire(page.request, id)
    await page.request.delete(`${SIM}/sim/prometheus/scenarios/fabric-drop-history`)
    if (before.from !== 'saved') await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  }
})

test('an Admin reads the signatures and is refused every change (MX-19)', async ({ page, browser }) => {
  const id = runId()
  const made = await page.request.put(`${API}/new`, { data: { form: probeForm(id) }, headers: SAME })
  expect(made.status(), await made.text()).toBe(201)
  const sig = (await made.json()) as { signatureId: string }
  const dev = await signInAs(browser, E2E_DEV)
  try {
    await dev.goto(`/#/observability/signatures?open=${sig.signatureId}`)
    await expect(dev.getByTestId('observability-signatures')).toBeVisible()
    await expect(dev.getByTestId('signature-new')).toHaveCount(0)
    const drawer = dev.getByTestId('signature-drawer')
    await expect(drawer.getByTestId('signature-page')).toHaveAttribute('data-state', 'draft')
    await expect(drawer.getByTestId('signature-state-note')).toContainText('One SuperAdmin moves a signature from state to state.')
    for (const t of ['signature-edit', 'signature-backtest', 'signature-retire', 'signature-to']) await expect(drawer.getByTestId(t)).toHaveCount(0)
    // The server refuses what the page does not offer.
    for (const [method, path, data] of [
      ['PUT', `${API}/new`, { form: probeForm(`${id}-2`) }],
      ['PUT', `${API}/${sig.signatureId}`, { form: probeForm(id) }],
      ['POST', `${API}/${sig.signatureId}/state`, { to: 'live', reason: 'I say so' }],
      ['POST', `${API}/${sig.signatureId}/backtests`, { cluster: 'local' }],
    ] as const) {
      const res = await dev.request.fetch(path, { method, data, headers: SAME })
      expect(res.status(), `${method} ${path}`).toBe(403)
    }
    const after = (await (await page.request.get(`${API}/${sig.signatureId}`)).json()) as { state: string; newest: number; backtests: unknown[] }
    expect(after).toMatchObject({ state: 'draft', newest: 1, backtests: [] })
  } finally {
    await dev.context().close()
    await retire(page.request, id)
  }
})
