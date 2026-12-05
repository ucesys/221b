// Observability › Anomalies and Lestrade, the watch (Phase 14 M2, MX-21,
// MX-22, MX-25), on the simulator's kube-prometheus-stack with no AI
// provider: the fabric-drop scenario raises its early warning, listed
// under Anomalies; a person who may not list its namespace does not see
// it; an exception for the signature on the object keeps it from being
// raised there; a channel switched on for early warnings got one message;
// AIOps › Jobs lists Lestrade with "no AI".
//
// Written to M2's contract. Only the last test runs on part C alone: the
// others need a live signature, which only part A's API can make, and the
// message sink, which is part E's. Each such test says what it needs.
import type { APIRequestContext, Page } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { cluster, inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'

/** The scenario's signature, as the design writes it, on the simulator's metric and namespace. */
const CHECK = 'engine.fabric-drop'
const FORM = `id: ${CHECK}
title: Fabric connection drop between executors
applies_to: StatefulSet in namespace analytics
detector: invariant-break
metric: fabric_connection_drops_total
fires: at once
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
  - Other executors on the same node or switch
`

/** One scrape interval and one look of Lestrade, with room: the design's "about a minute". */
const RAISED_WITHIN = 120_000

test.skip(inKind, "the simulated Prometheus is the simulator's")
test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
})
// Each test waits on Lestrade's looks of a replayed scenario: up to
// RAISED_WITHIN for a warning, 75 s to show that none is raised, a scrape and
// a look before the sink is read. The timing asserted is those waits', so a
// test is given room for them beyond the config's 60 s.
test.describe.configure({ mode: 'serial', timeout: RAISED_WITHIN + 60_000 })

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

/** Starts a scenario of the simulated store, its zero now (server/internal/sim/prometheus.go). */
async function startScenario(request: APIRequestContext, name: string) {
  await request.delete(`${SIM}/sim/prometheus/scenarios/${name}`)
  const r = await request.post(`${SIM}/sim/prometheus/scenarios/${name}`)
  expect(r.status(), await r.text()).toBe(204)
}

async function stopScenario(request: APIRequestContext, name: string) {
  await request.delete(`${SIM}/sim/prometheus/scenarios/${name}`)
}

/**
 * A live signature from its form. NEEDS PART A, and the calls are a guess
 * to be checked at the join: a PUT of a new signature's id saves a draft
 * version from the form; POST …/state takes it live, untested, with the
 * reason decision 8 asks for. Returns the signature's id.
 */
async function createLiveSignature(request: APIRequestContext, form: string): Promise<string> {
  const list = (await (await request.get('/api/v1/observability/signatures')).json()) as { signatures?: { signatureId?: string; id?: string; check: string }[] }
  let id = list.signatures?.find((s) => s.check === CHECK)?.signatureId ?? list.signatures?.find((s) => s.check === CHECK)?.id
  if (!id) id = crypto.randomUUID()
  const saved = await request.put(`/api/v1/observability/signatures/${id}`, { data: { form }, headers: SAME })
  expect(saved.status(), await saved.text()).toBeLessThan(300)
  // A run before this one left it retired, and Retired goes only back to
  // Draft.
  await request.post(`/api/v1/observability/signatures/${id}/state`, { data: { to: 'draft' }, headers: SAME })
  const live = await request.post(`/api/v1/observability/signatures/${id}/state`, { data: { to: 'live', reason: 'e2e: untested on purpose' }, headers: SAME })
  expect(live.status(), await live.text()).toBeLessThan(300)
  return id
}

/** Retires it again, so the other specs meet no live signature. NEEDS PART A. */
async function retireSignature(request: APIRequestContext, id: string) {
  await request.post(`/api/v1/observability/signatures/${id}/state`, { data: { to: 'retired', reason: 'e2e: done' }, headers: SAME })
}

/**
 * A webhook channel switched on for early warnings, pointing at the
 * simulator's message sink. NEEDS PART E: its channel field `earlyWarnings`
 * (is_early_warning_enabled), saved through Settings › Watson's
 * notifications as E's own tests do, and its sink, POST and GET
 * /sim/webhook/{name}, which answers {"messages": [...]}.
 */
async function sinkChannel(request: APIRequestContext, name: string): Promise<void> {
  await request.delete(`${SIM}/sim/webhook/${name}`)
  const r = await request.put('/api/v1/aiops/notifications', {
    data: { link: '', channels: [{ id: 'e2e-early', kind: 'webhook', name: 'e2e early warnings', on: false, earlyWarnings: true, url: `${SIM}/sim/webhook/${name}` }] },
    headers: SAME,
  })
  expect(r.status(), await r.text()).toBe(200)
}

/** The messages the sink got. NEEDS PART E. */
async function sinkMessages(request: APIRequestContext, name: string): Promise<unknown[]> {
  const r = await request.get(`${SIM}/sim/webhook/${name}`)
  expect(r.status()).toBe(200)
  const body = (await r.json()) as { messages?: unknown[] } | unknown[]
  return Array.isArray(body) ? body : (body.messages ?? [])
}

/** The rows of Anomalies the API answers this person, for the local cluster. */
async function rowsOf(request: APIRequestContext): Promise<{ earlyWarningId: string; check: string; objects: { namespace?: string; name: string }[]; told: unknown[] }[]> {
  const r = await request.get('/api/v1/observability/anomalies?cluster=local')
  expect(r.status(), await r.text()).toBe(200)
  return ((await r.json()) as { anomalies: { earlyWarningId: string; check: string; objects: { namespace?: string; name: string }[]; told: unknown[] }[] }).anomalies
}

let signature = ''

test.afterAll(async ({ browser }) => {
  const page = await browser.newPage()
  await page.goto('/#/nodes')
  await stopScenario(page.request, 'fabric-drop')
  if (signature) await retireSignature(page.request, signature)
  await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })
  await page.close()
})

// NEEDS PART A (a live signature), and B's Evaluate and the join's wiring of Lestrade.
test('fabric-drop raises its early warning within a scrape and a look, listed under Anomalies, with no AI provider (MX-21, MX-22)', async ({ page, request }) => {
  await proxySource(request)
  signature = await createLiveSignature(request, FORM)
  // Lestrade runs no agent and asks no provider: nothing here depends on one,
  // and the AI is never turned on for this spec.
  await startScenario(request, 'fabric-drop')
  await expect.poll(async () => (await rowsOf(request)).filter((r) => r.check === CHECK).length, { timeout: RAISED_WITHIN, intervals: [5_000] }).toBe(1)
  const row = (await rowsOf(request)).find((r) => r.check === CHECK)!
  expect(row.objects.map((o) => `${o.namespace}/${o.name}`)).toEqual(['analytics/executor-3'])
  await page.goto('/#/observability/anomalies')
  const tr = page.locator(`[data-testid="anomaly-row"][data-id="${row.earlyWarningId}"]`)
  await expect(tr).toBeVisible({ timeout: 30_000 })
  await expect(tr.getByTestId('anomaly-type')).toHaveText('Early warning')
  await expect(tr.getByTestId('anomaly-state')).toContainText('Waiting for the outcome')
  await tr.click()
  await expect(page).toHaveURL(new RegExp(`#/observability/anomalies/${row.earlyWarningId}`))
  const drawer = page.getByTestId('early-warning')
  await expect(drawer.getByTestId('early-warning-raised-by')).toHaveText('Lestrade, the watch · no AI')
  await expect(drawer.getByTestId('early-warning-state')).toContainText('Waiting for the outcome')
})

// NEEDS PART A and the warning the test above raised.
test("a person who may not list the warning's namespace does not see it (MX-25)", async ({ browser, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  // The dev account lists web and analytics in the other specs: here it
  // is kept out of the scenario's namespace, and given back its own after.
  await cluster.onlyDev(['web'])
  expect(
    (await rowsOf(request)).some((r) => r.check === CHECK),
    'the SuperAdmin sees the warning',
  ).toBe(true)
  const page = await signInAs(browser, E2E_DEV)
  try {
    expect((await rowsOf(page.context().request)).some((r) => r.check === CHECK)).toBe(false)
    await page.goto('/#/observability/anomalies?show=all')
    await expect(page.getByTestId('observability-anomalies')).not.toHaveAttribute('data-unread', '')
    await expect(page.getByTestId('anomaly-row')).toHaveCount(0)
  } finally {
    await page.context().close()
    await cluster.limitDev()
  }
})

// NEEDS PART A; the exception is the console's own (lessons).
test('an exception for the signature on an object keeps it from being raised there (MX-25)', async ({ request }) => {
  // The warning of the first test is acknowledged, so that the next drop raises anew.
  for (const r of (await rowsOf(request)).filter((x) => x.check === CHECK)) {
    await request.post(`/api/v1/observability/early-warnings/${r.earlyWarningId}/ack`, { data: {}, headers: SAME })
  }
  const ex = await request.post('/api/v1/aiops/exceptions', { data: { cluster: 'local', resource: 'analytics/Pod/executor-3', check: CHECK, reason: 'e2e: this executor is being replaced' }, headers: SAME })
  expect(ex.status(), await ex.text()).toBe(201)
  const exID = ((await ex.json()) as { id: string }).id
  try {
    await startScenario(request, 'fabric-drop')
    // Two looks of Lestrade go by, and nothing is raised on the object.
    await new Promise((r) => setTimeout(r, 75_000))
    expect((await rowsOf(request)).filter((r) => r.check === CHECK)).toEqual([])
  } finally {
    await request.delete(`/api/v1/aiops/exceptions/${exID}`, { headers: SAME })
    await stopScenario(request, 'fabric-drop')
  }
})

// NEEDS PART A (the signature) and PART E (a channel switched on for early warnings, and the sink).
test('a channel switched on for early warnings got one message (MX-22)', async ({ request }) => {
  await sinkChannel(request, 'e2e-early')
  await startScenario(request, 'fabric-drop')
  try {
    await expect.poll(async () => (await sinkMessages(request, 'e2e-early')).length, { timeout: RAISED_WITHIN, intervals: [5_000] }).toBe(1)
    const row = (await rowsOf(request)).find((r) => r.check === CHECK)!
    expect(row.told).toHaveLength(1)
    // Still one after another look: one warning, one message.
    await new Promise((r) => setTimeout(r, 35_000))
    expect(await sinkMessages(request, 'e2e-early')).toHaveLength(1)
    const text = JSON.stringify(await sinkMessages(request, 'e2e-early'))
    expect(text).toContain(CHECK)
    // Each message's body is {"event":"early-warning","text","earlyWarning","link"} (part E).
    expect(text).toContain('early-warning')
    // The message holds no sample of the store beyond the sentence (part E's rule).
    expect(text).not.toContain('192.0.2.')
  } finally {
    await stopScenario(request, 'fabric-drop')
    await request.put('/api/v1/aiops/notifications', { data: { link: '', channels: [] }, headers: SAME })
  }
})

/** AIOps › Jobs, read in the browser. */
async function jobsPage(page: Page) {
  await page.goto('/#/aiops/jobs')
  await expect(page.getByTestId('job-row').first()).toBeVisible({ timeout: 30_000 })
}

// Part C alone.
test('AIOps › Jobs lists Lestrade, a job with no agent, saying "no AI" (MX-21)', async ({ page, request }) => {
  const view = (await (await request.get('/api/v1/jobs')).json()) as { jobs: { id: string; label: string; agent?: string; badge?: string; on: boolean; noAI?: boolean }[] }
  const job = view.jobs.find((j) => j.id === 'lestrade')
  expect(job, 'the job kind lestrade is registered').toBeTruthy()
  expect(job!.agent).toBeFalsy()
  expect(job!.badge).toBe('no AI')
  expect(job!.on).toBe(true)
  await jobsPage(page)
  const row = page.getByTestId('job-row').filter({ hasText: 'Lestrade' })
  await expect(row.getByTestId('job-badge')).toHaveText(' · no AI')
  await expect(row.getByTestId('job-agent')).toHaveCount(0)
  await expect(row).toContainText('No agent ·')
  await page.goto('/#/aiops/jobs/lestrade')
  await expect(page.getByTestId('job-definition')).toContainText('No agent · no AI')
})
