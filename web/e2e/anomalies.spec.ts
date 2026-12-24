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
import AxeBuilder from '@axe-core/playwright'
import type { APIRequestContext, Page } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { cluster, inKind, podRows, snapshot } from './cluster'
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
  // Its tag, Active, and what it says now (MX-70).
  await expect(tr.getByTestId('anomaly-phase')).toHaveText('Active')
  await expect(tr.getByTestId('anomaly-state')).toContainText(/[Uu]ntil /)
  await tr.click()
  await expect(page).toHaveURL(new RegExp(`#/observability/anomalies/${row.earlyWarningId}`))
  const drawer = page.getByTestId('early-warning')
  await expect(drawer.getByTestId('early-warning-raised-by')).toHaveText('Lestrade, the watch · no AI')
  await expect(drawer.getByTestId('early-warning-state')).toContainText('Waiting for the outcome')
  // Its signature is one click away, open, not the list alone.
  await drawer.getByTestId('early-warning-signature').click()
  await expect(page.getByTestId('signature-drawer')).toContainText(CHECK)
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
test('Anomalies lists a trend and a confirmed anomaly, an unconfirmed one only behind Show unconfirmed, and a row opens its drawer, the Timeline a link in both (MX-24, MX-45)', async ({ page }) => {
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
  // A trend's row opens its drawer over the table; it opened the Timeline
  // until MX-45 (the owner, December 17, 2026), which is a link in both.
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-trend$/, (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ...TREND, mayAck: true, mayAct: true, triages: [], warnings: [] }) }))
  await trend.click()
  await expect(page).toHaveURL(/#\/observability\/anomalies\/anomaly\/e2e-trend\?/)
  const drawer = page.getByRole('dialog', { name: 'Trend' })
  await expect(drawer.getByTestId('anomaly-timeline')).toHaveAttribute('href', '#/observability/timeline/e2e-trend')
  await page.keyboard.press('Escape')
  await expect(drawer).toHaveCount(0)
  await trend.getByTestId('anomaly-row-timeline').click()
  await expect(page).toHaveURL(/#\/observability\/timeline\/e2e-trend$/)
})

// MX-45 (the owner, December 17, 2026: "State column content does not fit
// the row and misaligned"): checked by geometry, with the longest content
// the column can have, at the two widths the design is drawn for.
test('the State column fits its row, under its header, with its longest content (MX-45)', async ({ page }) => {
  const at = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString().replace(/\.\d+Z$/, 'Z')
  const pilot = (verdict: string | undefined, over: Record<string, unknown> = {}) => ({
    id: 't',
    state: 'answered',
    mode: 'pilot',
    verdict,
    confidence: 'medium',
    reason: 'It moved with the rollout in the window.',
    costUSD: 0.004,
    created: at(20),
    outcomes: [],
    ...over,
  })
  const dismissed = { by: 'on-call.platform.lead@corp.example', at: at(5), reason: 'A planned load test.' }
  const warning = {
    earlyWarningId: 'geo-warning',
    type: 'early-warning',
    cluster: 'local',
    signatureId: 's',
    check: 'engine.fabric-drop',
    title: 'Fabric connection drop between executors',
    metric: 'fabric_connection_drops_total',
    sentence: 'engine-executor-3: fabric_connection_drops_total rose by 3',
    basis: 'Followed by loss of the executor within 20 minutes in 4 of 5 past occurrences.',
    severity: 'error',
    objects: [{ kind: 'Pod', namespace: 'analytics', name: 'engine-executor-3', node: 'worker-07', value: 3, firstAt: at(7) }],
    began: at(7),
    holdsUntil: at(-23),
    outcomeDueAt: at(-13),
    state: 'waiting',
    needsAttention: true,
    told: [
      { channel: 'a', name: '#ops-early-warnings', at: at(7) },
      { channel: 'b', name: 'platform on-call pager', at: at(7), error: 'timeout' },
    ],
    case: { id: 'C-1042', number: 1042 },
  }
  const anomalies = [
    warning,
    { ...warning, earlyWarningId: 'geo-held', state: 'held', needsAttention: false, ended: at(2) },
    {
      ...warning,
      earlyWarningId: 'geo-recorded',
      type: 'recorded-during-change',
      state: 'recorded',
      needsAttention: false,
      case: undefined,
      change: { kind: 'rollout', words: 'rolling restart of StatefulSet engine-executor started through Watson at 12:18' },
    },
    { ...TREND, anomalyId: 'geo-trend', finding: { ...TREND.finding, arrives: { from: at(-300), to: at(-420) } }, case: { id: 'C-1043', number: 1043 } },
    { ...TREND, anomalyId: 'geo-trend-ended', state: 'returned', needsAttention: false, ended: at(3) },
    { ...CONFIRMED, anomalyId: 'geo-pilot', triage: pilot('case'), dismissed },
    { ...CONFIRMED, anomalyId: 'geo-ended', state: 'returned', needsAttention: false, ended: at(3), triage: pilot('dismiss'), dismissed, case: { id: 'C-1044', number: 1044 } },
    { ...CONFIRMED, anomalyId: 'geo-waiting', diagnosis: { state: 'started' }, triage: pilot(undefined, { state: 'waiting', error: 'the provider Anthropic did not answer: 529 overloaded.' }) },
    { ...CONFIRMED, anomalyId: 'geo-capped', confirmedBy: 'early-warning', triage: pilot(undefined, { state: 'capped', error: 'not asked: the 50 triages of the day are used' }) },
    { ...UNCONFIRMED, anomalyId: 'geo-unconfirmed' },
    { ...UNCONFIRMED, anomalyId: 'geo-pending', state: 'verdict-pending', shape: 'constant-break' },
  ].map((a, i) => ({ ...a, number: 123450 + i, risk: { level: ['high', 'medium', 'low'][i % 3], reason: 'More than 20% above its usual range.' } }))
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies }) }),
  )
  for (const width of [1280, 1440]) {
    await page.setViewportSize({ width, height: 1100 })
    await page.goto('/#/observability/anomalies?show=all&unconfirmed=show&dismissed=show&risk=any')
    await expect(page.getByTestId('anomaly-row')).toHaveCount(anomalies.length)
    const wrong = await page.evaluate(() => {
      const out: string[] = []
      const textBoxes = (el: Element) => {
        const boxes: { text: string; r: DOMRect }[] = []
        const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
        while (walk.nextNode()) {
          const n = walk.currentNode as Text
          const range = document.createRange()
          range.selectNodeContents(n)
          for (const r of range.getClientRects()) if (r.width > 0) boxes.push({ text: n.data, r })
        }
        return boxes
      }
      const label = textBoxes(document.querySelector('[data-col="state"]')!)[0]!.r.left
      const rows = [...document.querySelectorAll('[data-testid="anomaly-row"]')]
      rows.forEach((row, i) => {
        const id = row.getAttribute('data-id') ?? ''
        const r = row.getBoundingClientRect()
        // Nothing of any column leaves its row, and no row lies over the next.
        for (const el of row.querySelectorAll('.rk-cell *')) {
          const b = el.getBoundingClientRect()
          if (b.top < r.top - 0.5 || b.bottom > r.bottom + 0.5) out.push(`${id}: ${el.textContent?.slice(0, 40)} leaves its row by ${Math.max(r.top - b.top, b.bottom - r.bottom).toFixed(1)} px`)
        }
        const next = rows[i + 1]?.getBoundingClientRect()
        if (next && next.top < r.bottom - 0.5) out.push(`${id}: lies over the row after it`)
        // The Type's words stay within their pill.
        const pill = row.querySelector('[data-testid="anomaly-type"]')!
        for (const t of textBoxes(pill)) if (t.r.right > pill.getBoundingClientRect().right + 0.5) out.push(`${id}: "${t.text}" runs out of its pill`)
        // The State column: every word whole, inside its cell, under its header.
        const state = row.querySelector('[data-testid="anomaly-state"]')!
        const cell = state.closest('.rk-cell')!.getBoundingClientRect()
        for (const t of textBoxes(state)) {
          if (t.r.left < cell.left || t.r.right > cell.right + 0.5 || t.r.top < r.top || t.r.bottom > r.bottom + 0.5) out.push(`${id}: "${t.text}" does not fit the State cell`)
        }
        for (const line of state.children) {
          const left = line.getBoundingClientRect().left
          if (Math.abs(left - label) > 1) out.push(`${id}: "${line.textContent}" starts ${(left - label).toFixed(1)} px from its header`)
        }
      })
      return out
    })
    expect(wrong, `at ${width} px`).toEqual([])
    // The page itself does not scroll sideways for it.
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `at ${width} px`).toBeLessThanOrEqual(0)
  }
})

// The drawer's chart and the early warnings beside it (MX-45), on answers
// of the API's contract: the band, the median, the onset and the limit in
// the browser's own canvas, each named in words, in both themes; and the
// drawer with the store away.
test('an anomaly’s drawer charts its series with the usual range, and lists the early warnings beside it (MX-45)', async ({ page }) => {
  const now = Math.floor(Date.now() / 1000)
  const iso = (s: number) => new Date(s * 1000).toISOString().replace(/\.\d+Z$/, 'Z')
  const GiB = 1024 ** 3
  const chart = {
    state: 'ready',
    metric: 'container_memory_working_set_bytes',
    line: 'the median across its pods',
    quantity: 'level',
    unit: 'bytes',
    window: { from: iso(now - 4 * 3600), to: iso(now) },
    onset: iso(now - 2 * 3600),
    points: Array.from({ length: 49 }, (_, i) => [now - 4 * 3600 + i * 300, String((i < 24 ? 2.1 + 0.1 * Math.sin(i) : 3.4) * GiB)]),
    usual: { low: 1.8 * GiB, high: 2.5 * GiB, median: 2.1 * GiB, kind: 'oscillating', words: 'oscillating, from 14 days', historyStart: iso(now - 14 * 86400), historyEnd: iso(now) },
    limit: { value: 4 * GiB, text: 'the memory limit' },
  }
  const warning = {
    earlyWarningId: 'e2e-beside',
    title: 'Fabric connection drop between executors',
    check: 'engine.fabric-drop',
    sentence: 'rose by 3',
    severity: 'error',
    object: 'Pod web/checkout-5c9',
    objects: 1,
    began: iso(now - 2 * 3600 - 600),
    state: 'held',
    ended: iso(now - 3600),
  }
  const row = { ...CONFIRMED, anomalyId: 'e2e-chart' }
  let answer: Record<string, unknown> = chart
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: iso(now), clusters: [{ id: 'local', name: 'local' }], anomalies: [row] }) }),
  )
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-chart$/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ...row, mayAck: true, mayAct: true, triages: [], warnings: [warning] }) }),
  )
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-chart\/chart$/, (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(answer) }))
  const drawer = page.getByTestId('anomaly-drawer')
  for (const theme of ['light', 'dark'] as const) {
    await page.goto('/#/observability/anomalies')
    await page.evaluate((t) => window.localStorage.setItem('221b.theme', JSON.stringify(t)), theme)
    await page.reload()
    await expect(page.locator('.rk').first()).toHaveAttribute('data-theme', theme)
    await page.locator('[data-testid="anomaly-row"][data-id="e2e-chart"]').click()
    await expect(drawer.getByTestId('anomaly-chart').locator('canvas').first()).toBeVisible()
    await expect(drawer.getByTestId('anomaly-chart-band')).toHaveText('usual range 1.8 GiB to 2.5 GiB')
    await expect(drawer.getByTestId('anomaly-chart-usual')).toContainText('oscillating, from 14 days')
    await expect(drawer.getByTestId('anomaly-chart')).toContainText('the memory limit')
    await page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)))
    const axe = await new AxeBuilder({ page }).include('[data-testid="anomaly-drawer"]').withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
    expect(
      axe.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`),
      theme,
    ).toEqual([])
    await page.keyboard.press('Escape')
  }
  await page.locator('[data-testid="anomaly-row"][data-id="e2e-chart"]').click()
  await expect(drawer.getByTestId('anomaly-warning')).toHaveCount(1)
  await expect(drawer.getByTestId('anomaly-warning').getByTestId('anomaly-warning-link')).toHaveAttribute('href', '#/observability/anomalies/e2e-beside')
  // The store away: the drawer opens with everything else, and says so.
  await page.keyboard.press('Escape')
  answer = { ...chart, state: 'unreachable', message: 'The metrics store did not answer.', points: [] }
  await page.locator('[data-testid="anomaly-row"][data-id="e2e-chart"]').click()
  await expect(drawer.getByTestId('anomaly-chart')).toContainText('The metrics store did not answer.')
  await expect(drawer.getByTestId('anomaly-chart-usual')).toContainText('Its usual range is 1.8 GiB to 2.5 GiB')
  await expect(drawer.getByTestId('anomaly-case')).toBeVisible()
  await expect(drawer.getByTestId('anomaly-warning')).toHaveCount(1)
})

// NEEDS THE JOIN: part B's Lestrade raising leak-day's trend (part D's
// scenario) on its slow lane, at the interval the join's wiring gives the
// browser run. A namespace-bound person who may not list analytics does
// not see it, nor any anomaly there, even behind the switch.
test("leak-day's trend is listed, drawing its own points, and not to a person who may not list its namespace (MX-24, MX-52)", async ({ browser, page: admin, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  await proxySource(request)
  await startScenario(request, 'leak-day')
  try {
    const trends = async (r: APIRequestContext) => {
      const res = await r.get('/api/v1/observability/anomalies?cluster=local&unconfirmed=1&all=1')
      expect(res.status(), await res.text()).toBe(200)
      return (
        (await res.json()) as {
          anomalies: { anomalyId?: string; number?: number; risk?: { level: string; reason: string }; type: string; objects: { namespace?: string }[]; sketch?: { points: [number, string][] } }[]
        }
      ).anomalies.filter((a) => a.type === 'trend' || a.type === 'anomaly')
    }
    await expect.poll(async () => (await trends(request)).filter((a) => a.type === 'trend' && a.objects.some((o) => o.namespace === 'analytics')).length, { timeout: RAISED_WITHIN, intervals: [5_000] }).toBeGreaterThan(0)
    // Numbered, and of high risk: it reaches its limit within the day (MX-46).
    const leak = (await trends(request)).find((a) => a.type === 'trend')!
    expect(leak.number).toBeGreaterThan(0)
    expect(leak.risk).toMatchObject({ level: 'high', reason: expect.stringContaining('within 24 hours') })
    // Its Shape is its own series, the points Lestrade kept from its slow looks (MX-52).
    const pts = leak.sketch?.points ?? []
    expect(pts.length, 'the trend has its points').toBeGreaterThan(1)
    expect(pts.length).toBeLessThanOrEqual(40)
    await admin.goto('/#/observability/anomalies')
    const shape = admin.locator(`[data-testid="anomaly-row"][data-id="${leak.anomalyId}"]`).getByTestId('anomaly-shape')
    await expect(shape).toHaveAttribute('data-drawn', 'points')
    await expect(shape.getByTestId('anomaly-shape-line')).toHaveCount(1)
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
  let row: Record<string, unknown> = { ...CONFIRMED, anomalyId: 'e2e-triaged', number: 321, risk: { level: 'low', reason: 'Inside its usual range.' }, triage }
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
  // Its chart has an answer of its own (MX-45), here of a console with no source.
  const chartAt = new Date().toISOString()
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-triaged\/chart$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        state: 'off',
        message: 'This cluster has no metrics source.',
        metric: CONFIRMED.metric,
        line: 'the median across its pods',
        quantity: 'level',
        window: { from: chartAt, to: chartAt },
        onset: chartAt,
        points: [],
        noUsual: 'Its profile is no longer kept.',
      }),
    }),
  )
  await page.goto('/#/observability/anomalies')
  const tr = page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]')
  // Its risk is low: hidden until asked for, and the page says so (MX-46).
  await expect(page.getByTestId('anomalies-hidden')).toContainText('1 low-risk hidden')
  await expect(tr).toHaveCount(0)
  await page.getByTestId('anomalies-show-hidden').click()
  await expect(tr.getByTestId('anomaly-id')).toHaveText('A-321')
  await expect(tr.getByTestId('anomaly-risk')).toHaveText('Low')
  await expect(tr.getByTestId('anomaly-row-triage')).toHaveText('Wiggins: Dismiss · pilot')
  await tr.click()
  await expect(page).toHaveURL(/#\/observability\/anomalies\/anomaly\/e2e-triaged/)
  const drawer = page.getByTestId('anomaly-drawer')
  await expect(drawer.getByTestId('anomaly-triage-mode')).toHaveText('Pilot: recorded only')
  await expect(drawer.getByTestId('anomaly-triage-reason')).toContainText('rollout')
  await drawer.getByTestId('anomaly-case').click()
  await expect(drawer.getByTestId('anomaly-open-case-link')).toHaveText('Open case C-901')
  await drawer.getByTestId('anomaly-diagnose').click()
  await expect(drawer.getByTestId('anomaly-diagnose')).toHaveText('Diagnosis started')
  await drawer.getByTestId('anomaly-dismiss').click()
  // In a dialog over the drawer, which says what it does and offers the reasons (MX-46).
  const dialog = page.getByRole('alertdialog', { name: 'Dismiss A-321?' })
  await expect(dialog.getByTestId('anomaly-dismiss-does')).toContainText('Nothing changes on the cluster')
  // Expected for this workload is first, and chosen to begin with (MX-68).
  await expect(dialog.getByTestId('anomaly-dismiss-normal')).toBeChecked()
  await expect(dialog.getByTestId('confirm-ok')).toBeEnabled()
  await expect(dialog.getByTestId('anomaly-dismiss-learns')).toContainText('slow leak')
  await expect(dialog).toBeInViewport({ ratio: 1 })
  // Escape leaves the dialog, and the drawer stays.
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(drawer).toBeVisible()
  await drawer.getByTestId('anomaly-dismiss').click()
  await dialog.getByTestId('anomaly-dismiss-other').check()
  await dialog.getByTestId('anomaly-dismiss-reason').fill('The nightly batch: it does this every night.')
  await dialog.getByTestId('confirm-ok').click()
  await expect(drawer.getByTestId('anomaly-dismissed')).toContainText('The nightly batch')
  expect(posted.map((p) => p.action)).toEqual(['case', 'diagnose', 'dismiss'])
  expect(posted[2]!.body).toEqual({ kind: 'other', reason: 'The nightly batch: it does this every night.' })
  // Closed, the table lists it only behind Show dismissed.
  await page.keyboard.press('Escape')
  await page.goto('/#/observability/anomalies?show=all&risk=any')
  await expect(page.getByTestId('observability-anomalies')).not.toHaveAttribute('data-unread')
  await expect(page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]')).toHaveCount(0)
  await page.getByTestId('anomalies-dismissed').check()
  await expect(page.locator('[data-testid="anomaly-row"][data-id="e2e-triaged"]').getByTestId('anomaly-row-dismissed')).toHaveText('Dismissed by a person')
  await page.goto('/#/observability/anomalies/anomaly/e2e-triaged?show=all&dismissed=show&risk=any')
  await page.getByTestId('anomaly-drawer').getByTestId('anomaly-restore').click()
  await expect(page.getByTestId('anomaly-drawer').getByTestId('anomaly-dismissed')).toHaveCount(0)
  expect(posted.map((p) => p.action)).toEqual(['case', 'diagnose', 'dismiss', 'restore'])
})

// MX-70 (the owner, December 21, 2026): "High risk anomaly should stay in
// Needs attention even after it's back to normal until 'Dismissed'", and
// "It would need to show active/past status in the table on Anomalies
// page". The rows are the API's contract: an active anomaly, and a past
// one rated high, newer, that waits for a person; Needs attention lists the
// active one first, each row tagged; the past one's drawer says Past and
// offers Dismiss, and dismissed, it leaves Needs attention.
test('a past anomaly rated high stays in Needs attention, after the active ones, until a person dismisses it (MX-70)', async ({ page }) => {
  const ended = new Date(Date.now() - 20 * 60_000).toISOString().replace(/\.\d+Z$/, 'Z')
  const active = { ...CONFIRMED, anomalyId: 'e2e-active', number: 401, risk: { level: 'medium', reason: 'It holds.' }, peakRisk: 'medium', active: true }
  let past: Record<string, unknown> = {
    ...CONFIRMED,
    anomalyId: 'e2e-past',
    number: 402,
    sentence: 'Memory at its ceiling of 8 GiB',
    began: new Date(Date.now() - 60 * 60_000).toISOString().replace(/\.\d+Z$/, 'Z'),
    ended,
    state: 'returned',
    active: false,
    risk: { level: 'high', reason: 'At its limit.' },
    peakRisk: 'high',
  }
  const posted: string[] = []
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies: [past, active] }) }),
  )
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-past(\/[a-z]+)?$/, async (route) => {
    const action = route.request().url().split('/e2e-past')[1]?.replace('/', '') ?? ''
    if (action === 'chart')
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ state: 'off', message: 'No source.', metric: CONFIRMED.metric, line: '', quantity: 'level', window: { from: ended, to: ended }, onset: ended, points: [] }),
      })
    if (route.request().method() === 'POST') {
      posted.push(action)
      if (action === 'dismiss') past = { ...past, needsAttention: false, dismissed: { by: 'e2e@example.com', at: new Date().toISOString(), reason: 'Looked at it.', reasonKind: 'other' } }
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ...past, mayAck: false, mayAct: true, triages: [] }) })
  })
  await page.goto('/#/observability/anomalies')
  const rows = page.getByTestId('anomaly-row')
  await expect(rows).toHaveCount(2)
  // The active one first, though the past one began later; each says which it is.
  await expect(rows.nth(0)).toHaveAttribute('data-id', 'e2e-active')
  await expect(rows.nth(1)).toHaveAttribute('data-id', 'e2e-past')
  await expect(rows.nth(0).getByTestId('anomaly-phase')).toHaveText('Active')
  await expect(rows.nth(1).getByTestId('anomaly-phase')).toHaveText('Past')
  await expect(rows.nth(1).getByTestId('anomaly-state')).toContainText('Back to usual at ')
  // All lists by the table's sort: the newest first.
  await page.getByTestId('anomalies-all').click()
  await expect(rows.nth(0)).toHaveAttribute('data-id', 'e2e-past')
  await page.getByTestId('anomalies-needs').click()
  await rows.nth(1).click()
  const drawer = page.getByTestId('anomaly-drawer')
  await expect(drawer.getByTestId('anomaly-drawer-phase')).toHaveText('Past')
  // A person decides on it: Open a case and Diagnose are offered, as Dismiss is (MX-87).
  await expect(drawer.getByTestId('anomaly-case')).toBeVisible()
  await expect(drawer.getByTestId('anomaly-diagnose')).toBeVisible()
  await drawer.getByTestId('anomaly-dismiss').click()
  const dialog = page.getByRole('alertdialog', { name: 'Dismiss A-402?' })
  await expect(dialog).toBeVisible()
  await dialog.getByTestId('anomaly-dismiss-other').check()
  await dialog.getByTestId('anomaly-dismiss-reason').fill('Looked at it.')
  await dialog.getByTestId('confirm-ok').click()
  await expect(drawer.getByTestId('anomaly-dismissed')).toContainText('Looked at it.')
  expect(posted).toEqual(['dismiss'])
  await page.keyboard.press('Escape')
  await expect(rows).toHaveCount(1)
  await expect(rows.nth(0)).toHaveAttribute('data-id', 'e2e-active')
})

// MX-57 and MX-58 (the owner, December 18, 2026: "When opening case from
// Anomalies page, stay on that page" and "Anomaly's object must be a link
// in the drawer"): the anomaly is the API's contract, answered here around
// a real case and a real pod; the case opened, the pod and a pod that is
// gone each open over the page, and closed, the page is as it was.
test('a case opened from an anomaly’s drawer, and its objects, open over Anomalies, which stays as it was (MX-57, MX-58)', async ({ page }) => {
  await page.goto('/#/nodes')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  const pod = podRows(await snapshot(page.request, ['pods'])).find((p) => p.status === 'Running')!
  const [ns, name] = pod.key.split('/') as [string, string]
  const made = await page.request.post('/api/v1/aiops/cases', { headers: SAME, data: { title: `e2e: a case over Anomalies ${Date.now()}`, priority: 3 } })
  expect(made.status(), await made.text()).toBe(201)
  const c = (await made.json()) as { id: string; number: number }
  const firstAt = new Date().toISOString()
  let row: Record<string, unknown> = {
    ...CONFIRMED,
    anomalyId: 'e2e-over',
    number: 457,
    risk: { level: 'medium', reason: 'Above its usual range.' },
    objects: [
      { kind: 'Pod', namespace: ns, name, value: 200, firstAt },
      { kind: 'Pod', namespace: ns, name: 'e2e-gone-0', value: 190, firstAt },
    ],
  }
  const detail = () => ({ ...row, mayAck: true, mayAct: true, triages: [] })
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies: [row] }) }),
  )
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-over(\/case)?$/, async (route) => {
    if (route.request().method() === 'POST') row = { ...row, case: { id: c.id, number: c.number } }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(detail()) })
  })
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-over\/chart$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        state: 'off',
        message: 'This cluster has no metrics source.',
        metric: CONFIRMED.metric,
        line: 'the median across its pods',
        quantity: 'level',
        window: { from: firstAt, to: firstAt },
        onset: firstAt,
        points: [],
      }),
    }),
  )
  try {
    await page.goto('/#/observability/anomalies?show=all&risk=any')
    await page.locator('[data-testid="anomaly-row"][data-id="e2e-over"]').click()
    const drawer = page.getByTestId('anomaly-drawer')
    await expect(drawer.getByTestId('anomaly-drawer-body')).toHaveAttribute('data-id', 'e2e-over')
    await expect(page).toHaveURL(/#\/observability\/anomalies\/anomaly\/e2e-over\?show=all&risk=any$/)
    const here = page.url()

    // Its objects are links, with their kind; one opens over the page, and closed, the drawer is there.
    const objects = drawer.getByTestId('anomaly-objects')
    await expect(objects).toHaveText(`Pod ${ns} / ${name}, Pod ${ns} / e2e-gone-0`)
    await objects.getByRole('link', { name: `${ns} / ${name}` }).click()
    await expect(page).toHaveURL(`${here}&peek=pod%3A${encodeURIComponent(ns)}%2F${encodeURIComponent(name)}`)
    await expect(page.getByTestId('pod-panel')).toContainText(name)
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('pod-panel')).toHaveCount(0)
    await expect(page).toHaveURL(here)
    await expect(drawer).toBeVisible()
    // A pod that is gone still links, and its pane says so in words.
    await objects.getByRole('link', { name: `${ns} / e2e-gone-0` }).click()
    await expect(page.getByTestId('pod-deleted')).toContainText('It is gone from the cluster')
    await page.keyboard.press('Escape')
    await expect(page).toHaveURL(here)

    // Open a case: the page stays, and the toast links the case.
    await drawer.getByTestId('anomaly-case').click()
    const toast = page.getByRole('status').filter({ hasText: `Case ${c.id} opened` })
    await expect(toast).toBeVisible()
    await expect(page).toHaveURL(here)
    await toast.getByTestId('toast-link').click()
    await expect(page).toHaveURL(`${here}&peek=case%3A${c.number}`)
    const kase = page.getByTestId('case-drawer')
    await expect(kase).toContainText(c.id)
    // Closed, Anomalies is as it was: its filters, its drawer.
    await page.keyboard.press('Escape')
    await expect(kase).toHaveCount(0)
    await expect(page).toHaveURL(here)
    await expect(drawer.getByTestId('anomaly-drawer-body')).toHaveAttribute('data-id', 'e2e-over')
    await expect(page.getByTestId('anomalies-all')).toHaveAttribute('aria-pressed', 'true')
    // Open case C-n opens it over the page too; its address opens both on its own, as a new tab does.
    const link = drawer.getByTestId('anomaly-open-case-link')
    await expect(link).toHaveText(`Open case ${c.id}`)
    await link.click()
    await expect(kase).toContainText(c.id)
    await page.keyboard.press('Escape')
    const href = await link.getAttribute('href')
    await page.goto('/' + href!)
    await expect(kase).toContainText(c.id)
    await expect(drawer.getByTestId('anomaly-drawer-body')).toHaveAttribute('data-id', 'e2e-over')
  } finally {
    await page.request.post(`/api/v1/aiops/cases/${c.id}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
  }
})

// MX-64 and MX-68 (the owner, December 21, 2026): the rows are the API's
// contract, answered here; three anomalies of one cluster event are marked
// as one, a leak says its stage, what vCPU did and N of M pods, the drawer
// lists the others of its event, each opening its own drawer. No row and no
// drawer has a one-click button (MX-66's, removed by MX-68): Dismiss… with
// Expected for this workload, chosen to begin with, says what it did, and
// the drawer says the conclusion beside the risk.
test('one cluster event is marked as one, a leak says its stage, and Expected for this workload is the Dismiss dialog’s first reason, with no one-click button (MX-64, MX-68)', async ({ page }) => {
  const at = new Date().toISOString()
  const of = (anomalyId: string, number: number, name: string, over: Record<string, unknown> = {}) =>
    observedRow({ ...CONFIRMED, anomalyId, number, event: 'e2e-ev-1', risk: { level: 'medium', reason: 'Its memory is near its limit.' }, objects: [{ kind: 'StatefulSet', namespace: 'web', name, value: 1, firstAt: at }], ...over })
  const leak = of('e2e-ev-2', 412, 'cart', {
    check: 'workload.memory-leak',
    title: 'workload.memory-leak',
    sentence: 'Memory of cart climbed for 9 hours and stays at 7.4 GiB',
    shape: 'leak',
    finding: {
      kind: 'leak',
      onset: at,
      detail: '',
      basis: '',
      value: 7.9e9,
      baseline: 3e9,
      window: { from: at, to: at },
      peers: { of: 6, showing: 2, words: '2 of 6 pods' },
      leak: { stage: 'at-ceiling', climbSeconds: 9 * 3600, restarts: 2, ceiling: 7.9e9, pods: 2, podsOf: 6, followsVcpu: false },
      together: { other: 'vCPU', change: 0.02, same: false },
    },
  })
  let rows: Record<string, unknown>[] = [of('e2e-ev-1', 411, 'orders'), leak, of('e2e-ev-3', 413, 'basket'), observedRow({ ...CONFIRMED, anomalyId: 'e2e-alone', number: 414, risk: { level: 'medium', reason: 'x' } })]
  const posted: { id: string; body: unknown }[] = []
  const others = (id: string) =>
    rows
      .filter((r) => r.event === 'e2e-ev-1' && r.anomalyId !== id)
      .map((r) => ({ anomalyId: r.anomalyId, number: r.number, cluster: 'local', kind: 'StatefulSet', namespace: 'web', name: (r.objects as { name: string }[])[0]!.name, onset: at, state: 'confirmed' }))
  await page.route(/\/api\/v1\/observability\/anomalies(\?|$)/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ at: new Date().toISOString(), clusters: [{ id: 'local', name: 'local' }], anomalies: rows }) }),
  )
  await page.route(/\/api\/v1\/observability\/anomalies\/e2e-[a-z0-9-]+(\/[a-z]+)?$/, async (route) => {
    const [, id, action] = /anomalies\/(e2e-[a-z0-9-]+)(?:\/([a-z]+))?$/.exec(new URL(route.request().url()).pathname)!
    if (action === 'chart')
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ state: 'off', message: 'This cluster has no metrics source.', metric: 'm', line: '', quantity: 'level', window: { from: at, to: at }, onset: at, points: [] }),
      })
    if (route.request().method() === 'POST' && action === 'dismiss') {
      posted.push({ id: id!, body: route.request().postDataJSON() })
      const why = 'marked by e2e@example.com at 14:02.'
      rows = rows.map((r) =>
        r.anomalyId === id
          ? {
              ...r,
              needsAttention: false,
              risk: { level: 'low', reason: `Expected for this workload: ${why}`, expected: why },
              dismissed: { by: 'e2e@example.com', at: new Date().toISOString(), reason: 'Expected for this workload.', reasonKind: 'normal' },
            }
          : r,
      )
    }
    const r = rows.find((x) => x.anomalyId === id)!
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ...r, mayAck: true, mayAct: true, triages: [], eventOthers: others(id!) }) })
  })
  await page.goto('/#/observability/anomalies')
  const row = (id: string) => page.locator(`[data-testid="anomaly-row"][data-id="${id}"]`)
  await expect(row('e2e-ev-2').getByTestId('anomaly-event')).toHaveText('1 of 3')
  await expect(row('e2e-ev-1').getByTestId('anomaly-event')).toHaveText('1 of 3')
  await expect(row('e2e-alone').getByTestId('anomaly-event')).toHaveCount(0)
  await expect(row('e2e-ev-2').getByTestId('anomaly-says')).toContainText('leak at its ceiling · 2 of 6 pods · vCPU rose 2% meanwhile')
  // No row has a one-click button, nor a column for it.
  await expect(page.getByTestId('anomaly-row-normal')).toHaveCount(0)
  await expect(page.getByRole('columnheader', { name: /Normal/ })).toHaveCount(0)

  await row('e2e-ev-2').click()
  const drawer = page.getByTestId('anomaly-drawer')
  await expect(drawer.getByTestId('anomaly-leak')).toHaveText('at its ceiling, after climbing 9 hours on 2 of 6 pods · 2 restarts · vCPU did not follow')
  await expect(drawer.getByTestId('anomaly-pods')).toHaveText('2 of 6 pods show it')
  await expect(drawer.getByTestId('anomaly-together')).toHaveText('vCPU rose 2% meanwhile')
  await expect(drawer.getByTestId('anomaly-event-words')).toContainText('2 other workloads')
  // One of the others opens its own drawer, here.
  await drawer.getByTestId('anomaly-event-other').filter({ hasText: 'web / basket' }).click()
  await expect(page).toHaveURL(/#\/observability\/anomalies\/anomaly\/e2e-ev-3$/)
  await expect(drawer.getByTestId('anomaly-drawer-body')).toHaveAttribute('data-id', 'e2e-ev-3')

  // No one-click button in the drawer: Dismiss…, Expected chosen, says what it did.
  await expect(drawer.getByTestId('anomaly-normal')).toHaveCount(0)
  await expect(drawer.getByTestId('anomaly-risk-expected')).toHaveCount(0)
  await drawer.getByTestId('anomaly-dismiss').click()
  const dialog = page.getByRole('alertdialog', { name: 'Dismiss A-413?' })
  await expect(dialog.getByTestId('anomaly-dismiss-normal')).toBeChecked()
  await expect(dialog.getByTestId('anomaly-dismiss-does-normal')).toContainText('sets its risk to low')
  await expect(dialog.getByTestId('anomaly-dismiss-does-accepted')).toContainText('Only hides it')
  await expect(dialog).toBeInViewport({ ratio: 1 })
  await dialog.getByTestId('confirm-ok').click()
  await expect(page.getByRole('status').filter({ hasText: 'A-413 dismissed as Expected for this workload: its risk is low' })).toBeVisible()
  await expect(page.getByRole('alertdialog')).toHaveCount(0)
  await expect(drawer.getByTestId('anomaly-restore')).toBeVisible()
  // The conclusion beside the risk: who marked it and when.
  await expect(drawer.getByTestId('anomaly-risk-expected')).toHaveText('Expected for this workload: marked by e2e@example.com at 14:02.')
  await expect(drawer.getByTestId('anomaly-drawer-risk')).toHaveAttribute('data-risk', 'low')
  await page.keyboard.press('Escape')
  await expect(page).toHaveURL(/#\/observability\/anomalies$/)
  await expect(row('e2e-ev-3')).toHaveCount(0)
  expect(posted).toEqual([{ id: 'e2e-ev-3', body: { kind: 'normal', reason: '' } }])
})
