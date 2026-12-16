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
  const warning = (await rowsOf(request)).find((r) => r.check === CHECK)
  expect(warning, 'the SuperAdmin sees the warning').toBeTruthy()
  const page = await signInAs(browser, E2E_DEV)
  try {
    // What Lestrade raised in web (the slow lane looks every 30 s in this
    // run) stays theirs; nothing of analytics is listed.
    expect((await rowsOf(page.context().request)).some((r) => r.check === CHECK)).toBe(false)
    // Everything the page may list for them, as the page asks.
    const all = await page.context().request.get('/api/v1/observability/anomalies?cluster=local&all=1&duringChange=1&unconfirmed=1')
    expect(all.status(), await all.text()).toBe(200)
    const mine = ((await all.json()) as { anomalies: { check: string; objects: { namespace?: string; name: string }[] }[] }).anomalies
    expect(mine.some((r) => r.check === CHECK)).toBe(false)
    for (const r of mine) for (const o of r.objects) expect(o.namespace ?? '', `${r.check} on ${o.name}`).toBe('web')
    await page.goto('/#/observability/anomalies?show=all')
    await expect(page.getByTestId('observability-anomalies')).not.toHaveAttribute('data-unread', '')
    await expect(page.locator(`[data-testid="anomaly-row"][data-id="${warning!.earlyWarningId}"]`)).toHaveCount(0)
    for (const o of await page.getByTestId('anomaly-object').allTextContents()) expect(o).toMatch(/^web \/ /)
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
  // The sink keeps what an earlier try of this file was sent: count from here.
  const before = (await sinkMessages(request, 'e2e-early')).length
  await startScenario(request, 'fabric-drop')
  try {
    await expect.poll(async () => (await sinkMessages(request, 'e2e-early')).length, { timeout: RAISED_WITHIN, intervals: [5_000] }).toBe(before + 1)
    const row = (await rowsOf(request)).find((r) => r.check === CHECK)
    expect(row, 'the warning the message was about is listed').toBeDefined()
    expect(row!.told).toHaveLength(1)
    // Still one after another look: one warning, one message.
    await new Promise((r) => setTimeout(r, 35_000))
    expect(await sinkMessages(request, 'e2e-early')).toHaveLength(before + 1)
    const text = JSON.stringify((await sinkMessages(request, 'e2e-early')).slice(before))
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

// --- Phase 14 M3 (MX-24, the listing): anomalies and trends ---

/** A row of the anomalies' answer of M3, made up around the design's leak. */
function observedRow(over: Record<string, unknown>) {
  const began = new Date(Date.now() - 3 * 3_600_000).toISOString().replace(/\.\d+Z$/, 'Z')
  return {
    earlyWarningId: '',
    signatureId: '',
    cluster: 'local',
    metric: 'container_memory_working_set_bytes',
    basis: '',
    severity: 'warning',
    objects: [{ kind: 'StatefulSet', namespace: 'analytics', name: 'engine-executor', value: 5.4e9, firstAt: began }],
    began,
    told: [],
    confirmed: true,
    confirmedBy: 'lasted',
    finding: {
      kind: 'rising-floor',
      onset: began,
      detail: 'The lowest value in each 20 minutes rose in each of the last 6 periods.',
      basis: '6 of 6 periods rising; trend test passed.',
      value: 5.4e9,
      baseline: 2.6e9,
      window: { from: began, to: began },
    },
    ...over,
  }
}

const TREND = observedRow({
  anomalyId: 'e2e-trend',
  type: 'trend',
  check: 'workload.memory-floor',
  title: 'workload.memory-floor',
  sentence: 'Memory floor rising 0.6 GiB an hour; reaches the 8 GiB limit in 5 to 7 hours',
  state: 'confirmed',
  needsAttention: true,
  shape: 'rising-floor',
  diagnosis: { state: 'started' },
})
const CONFIRMED = observedRow({
  anomalyId: 'e2e-confirmed',
  type: 'anomaly',
  check: 'workload.connections',
  title: 'workload.connections',
  sentence: 'Active connections flat at 200 for 25 minutes',
  objects: [{ kind: 'Deployment', namespace: 'web', name: 'checkout', value: 200, firstAt: new Date().toISOString() }],
  state: 'confirmed',
  needsAttention: true,
  shape: 'flat-top',
  confirmedBy: 'second-metric',
})
const UNCONFIRMED = observedRow({
  anomalyId: 'e2e-unconfirmed',
  type: 'anomaly',
  check: 'workload.throttling',
  title: 'workload.throttling',
  sentence: 'Throttled three times the same hour last week',
  state: 'unconfirmed',
  needsAttention: false,
  confirmed: false,
  confirmedBy: undefined,
  shape: 'level-shift',
})

// Part C alone: the rows are the API's contract, answered here as part B's
// Lestrade will raise them (decision 17); the server's filtering of a
// Viewer's rows is the test after this one's, at the join, and
// TestTheAnomaliesAndTrendsThePersonMaySee in Go.
test('Anomalies lists a trend and a confirmed anomaly, an unconfirmed one only behind Show unconfirmed, and a row opens the Timeline (MX-24)', async ({ page }) => {
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, async (route) => {
    const u = new URL(route.request().url())
    expect(u.searchParams.get('unconfirmed'), 'the page asks for every row: the switch is its own').toBe('1')
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies: [TREND, CONFIRMED, UNCONFIRMED] }) })
  })
  await page.goto('/#/observability/anomalies')
  const rows = page.getByTestId('anomaly-row')
  await expect(rows).toHaveCount(2)
  const trend = page.locator('[data-testid="anomaly-row"][data-id="e2e-trend"]')
  await expect(trend.getByTestId('anomaly-type')).toHaveText('Trend')
  await expect(trend.getByTestId('anomaly-shape')).toHaveAttribute('data-shape', 'rising-floor')
  await expect(trend.getByTestId('anomaly-state')).toContainText('Diagnosed')
  const confirmed = page.locator('[data-testid="anomaly-row"][data-id="e2e-confirmed"]')
  await expect(confirmed.getByTestId('anomaly-type')).toHaveText('Anomaly')
  await expect(confirmed.getByTestId('anomaly-state')).toContainText('Confirmed by a second sign')
  // All, and still not the unconfirmed one until the switch.
  await page.getByTestId('anomalies-all').click()
  await expect(rows).toHaveCount(2)
  await expect(page.locator('[data-testid="anomaly-row"][data-id="e2e-unconfirmed"]')).toHaveCount(0)
  await page.getByTestId('anomalies-unconfirmed').check()
  await expect(rows).toHaveCount(3)
  const quiet = page.locator('[data-testid="anomaly-row"][data-id="e2e-unconfirmed"]')
  await expect(quiet.getByTestId('anomaly-type')).toHaveText('Anomaly · unconfirmed')
  await expect(quiet).toContainText('no second sign yet · raises nothing')
  // Type: Trend.
  await page.getByTestId('anomalies-type').selectOption('trend')
  await expect(rows).toHaveCount(1)
  // A trend's row opens the Timeline on it; it has no page of its own.
  await trend.click()
  await expect(page).toHaveURL(/#\/observability\/timeline\/e2e-trend$/)
})

// NEEDS THE JOIN: part B's Lestrade raising leak-day's trend (part D's
// scenario) on its slow lane, at the interval the join's wiring gives the
// browser run. A namespace-bound person who may not list analytics does
// not see it, nor any anomaly there, even behind the switch.
test("leak-day's trend is listed, and not to a person who may not list its namespace (MX-24)", async ({ browser, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  await proxySource(request)
  await startScenario(request, 'leak-day')
  try {
    const trends = async (r: APIRequestContext) => {
      const res = await r.get('/api/v1/observability/anomalies?cluster=local&unconfirmed=1&all=1')
      expect(res.status(), await res.text()).toBe(200)
      return ((await res.json()) as { anomalies: { type: string; objects: { namespace?: string }[] }[] }).anomalies.filter((a) => a.type === 'trend' || a.type === 'anomaly')
    }
    await expect.poll(async () => (await trends(request)).filter((a) => a.type === 'trend' && a.objects.some((o) => o.namespace === 'analytics')).length, { timeout: RAISED_WITHIN, intervals: [5_000] }).toBeGreaterThan(0)
    await cluster.onlyDev(['web'])
    const page = await signInAs(browser, E2E_DEV)
    try {
      expect((await trends(page.context().request)).filter((a) => a.objects.some((o) => o.namespace === 'analytics'))).toEqual([])
      await page.goto('/#/observability/anomalies?show=all&unconfirmed=show')
      await expect(page.getByTestId('observability-anomalies')).not.toHaveAttribute('data-unread', '')
      await expect(page.getByTestId('anomaly-row').filter({ hasText: 'analytics' })).toHaveCount(0)
    } finally {
      await page.context().close()
      await cluster.limitDev()
    }
  } finally {
    await stopScenario(request, 'leak-day')
  }
})

// --- After M3 (the owner, December 16, 2026; MX-41, MX-42): Wiggins, the
// Anomaly triage job, and a person's actions on an anomaly ---

// The real server: the job is Wiggins', in Pilot as built in and off, with
// its caps and its record on its page; it is set Live and back. A
// confirmed anomaly is not reached in the browser run (the steady lane
// looks every 5 minutes, and a profile needs the nightly pass), so its
// Pilot triage with the stand-in model is TestAPilotTriageOnTheStandInModel
// in Go; the real server's refusals are checked here.
test('AIOps › Jobs has the Anomaly triage job, Wiggins’, in Pilot with its caps, set Live and back (MX-41)', async ({ page, request }) => {
  const view = (await (await request.get('/api/v1/jobs')).json()) as {
    jobs: { id: string; agent?: string; agentName?: string; mode?: string; kindModes?: boolean; on: boolean; budget: { runUSD?: number; dayUSD?: number }; triage?: { perDay: number } }[]
  }
  const job = view.jobs.find((j) => j.id === 'anomaly-triage')
  expect(job, 'the job kind anomaly-triage is registered').toBeTruthy()
  expect(job!.agent).toBe('wiggins')
  expect(job!.agentName).toBe('Wiggins')
  expect(job!.kindModes).toBe(true)
  expect(job!.budget).toEqual({ runUSD: 0.05, dayUSD: 1 })
  const wasMode = job!.mode
  // Wiggins is an agent like the others, on, with no tools.
  const ai = (await (await request.get('/api/v1/ai')).json()) as { agents: { id: string; enabled: boolean; tools: string[] }[] }
  const wiggins = ai.agents.find((a) => a.id === 'wiggins')
  expect(wiggins, 'Wiggins is in the catalogue').toBeTruthy()
  expect(wiggins!.enabled).toBe(true)
  expect(wiggins!.tools).toEqual([])
  try {
    await page.goto('/#/aiops/jobs/anomaly-triage')
    const panel = page.getByTestId('job-panel')
    await expect(panel.getByTestId('job-triage')).toBeVisible({ timeout: 30_000 })
    if (wasMode !== 'live') await expect(panel.getByTestId('job-mode-pilot')).toHaveAttribute('aria-pressed', 'true')
    await expect(panel.getByTestId('job-triage-caps')).toContainText('Triages a day:')
    await expect(panel.getByTestId('job-triage-summary')).toContainText('The last 7 days')
    await expect(panel.getByTestId('job-second')).toBeVisible()
    await panel.getByTestId('job-mode-live').click()
    await expect(panel.getByTestId('job-mode-hint')).toContainText('case opens a case')
    await panel.getByTestId('job-save').click()
    await expect.poll(async () => ((await (await request.get('/api/v1/jobs/anomaly-triage')).json()) as { mode?: string }).mode).toBe('live')
  } finally {
    expect((await request.put('/api/v1/jobs/anomaly-triage', { headers: SAME, data: { mode: wasMode === 'live' ? 'live' : 'pilot' } })).status()).toBe(200)
  }
})

test('the actions on an anomaly refuse what is not there, and what is not JSON (MX-42)', async ({ request }) => {
  const none = '00000000-0000-4000-8000-0000000000e2'
  for (const action of ['case', 'diagnose', 'restore']) {
    const r = await request.post(`/api/v1/observability/anomalies/${none}/${action}`, { headers: SAME, data: {} })
    expect(r.status(), `${action}: ${await r.text()}`).toBe(404)
  }
  const dismiss = await request.post(`/api/v1/observability/anomalies/${none}/dismiss`, { headers: SAME, data: { reason: 'e2e' } })
  expect(dismiss.status(), await dismiss.text()).toBe(404)
  const notJSON = await request.post(`/api/v1/observability/anomalies/${none}/dismiss`, { headers: { ...SAME, 'Content-Type': 'text/plain' }, data: 'reason' })
  expect(notJSON.status()).toBe(415)
  const listed = await request.get('/api/v1/observability/anomalies?cluster=local&dismissed=1')
  expect(listed.status(), await listed.text()).toBe(200)
})

// The drawer and its actions, on rows answered as the API answers them: a
// Pilot triage by Wiggins on the stand-in model's words, Open a case,
// Diagnose, Dismiss with a reason, Show dismissed and Restore.
test('an anomaly’s drawer shows Wiggins’ Pilot triage, and a person opens a case, asks a diagnosis, dismisses and restores it (MX-41, MX-42)', async ({ page }) => {
  const triage = {
    id: 'e2e-triage',
    state: 'answered',
    mode: 'pilot',
    verdict: 'dismiss',
    reason: 'It moved with the rollout in the window: a new level after a planned change.',
    confidence: 'high',
    model: 'claude-haiku-5-5',
    provider: 'Anthropic',
    costUSD: 0.001,
    runKey: 'run-1',
    created: new Date().toISOString(),
    answered: new Date().toISOString(),
    outcomes: [],
  }
  let row: Record<string, unknown> = { ...CONFIRMED, anomalyId: 'e2e-triaged', triage }
  const posted: { action: string; body: unknown }[] = []
  const detail = () => ({ ...row, mayAck: true, mayAct: true, triages: [row.triage] })
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, async (route) => {
    const u = new URL(route.request().url())
    expect(u.searchParams.get('dismissed'), 'the page asks for every row: Show dismissed is its own').toBe('1')
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies: [row] }) })
  })
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-triaged(\/[a-z]+)?$/, async (route) => {
    const action = route.request().url().split('/e2e-triaged')[1]?.replace('/', '') ?? ''
    if (route.request().method() === 'POST') {
      posted.push({ action, body: route.request().postDataJSON() })
      if (action === 'case') row = { ...row, case: { id: 'C-901', number: 901 } }
      if (action === 'diagnose') row = { ...row, diagnosis: { state: 'started' } }
      if (action === 'dismiss') row = { ...row, needsAttention: false, dismissed: { by: 'e2e@example.com', at: new Date().toISOString(), reason: (route.request().postDataJSON() as { reason: string }).reason } }
      if (action === 'restore') row = { ...row, needsAttention: true, dismissed: undefined }
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(detail()) })
  })
  await page.goto('/#/observability/anomalies')
  const tr = page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]')
  await expect(tr.getByTestId('anomaly-row-triage')).toHaveText('Wiggins (pilot): Dismiss · high confidence')
  await tr.getByTestId('anomaly-act').click()
  await expect(page).toHaveURL(/#\/observability\/anomalies\/anomaly\/e2e-triaged/)
  const drawer = page.getByTestId('anomaly-drawer')
  await expect(drawer.getByTestId('anomaly-triage-mode')).toHaveText('Pilot: recorded only')
  await expect(drawer.getByTestId('anomaly-triage-reason')).toContainText('rollout')
  await drawer.getByTestId('anomaly-case').click()
  await expect(drawer.getByTestId('anomaly-open-case-link')).toHaveText('Open case C-901')
  await drawer.getByTestId('anomaly-diagnose').click()
  await expect(drawer.getByTestId('anomaly-diagnose')).toHaveText('Diagnosis started')
  await drawer.getByTestId('anomaly-dismiss').click()
  await expect(drawer.getByTestId('anomaly-dismiss-confirm')).toBeDisabled()
  await drawer.getByTestId('anomaly-dismiss-reason').fill('The nightly batch: it does this every night.')
  await drawer.getByTestId('anomaly-dismiss-confirm').click()
  await expect(drawer.getByTestId('anomaly-dismissed')).toContainText('The nightly batch')
  expect(posted.map((p) => p.action)).toEqual(['case', 'diagnose', 'dismiss'])
  expect(posted[2]!.body).toEqual({ reason: 'The nightly batch: it does this every night.' })
  // Closed, the table lists it only behind Show dismissed.
  await page.keyboard.press('Escape')
  await page.goto('/#/observability/anomalies?show=all')
  await expect(page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]')).toHaveCount(0)
  await page.getByTestId('anomalies-dismissed').check()
  await expect(page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]').getByTestId('anomaly-row-dismissed')).toHaveText('Dismissed by e2e@example.com')
  await page.goto('/#/observability/anomalies/anomaly/e2e-triaged?show=all&dismissed=show')
  await page.getByTestId('anomaly-drawer').getByTestId('anomaly-restore').click()
  await expect(page.getByTestId('anomaly-drawer').getByTestId('anomaly-dismissed')).toHaveCount(0)
  expect(posted.map((p) => p.action)).toEqual(['case', 'diagnose', 'dismiss', 'restore'])
})
