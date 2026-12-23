// A case's evidence snapshot (Phase 14 M3, MX-28), on the simulator's
// kube-prometheus-stack with no AI provider: the leak-day scenario raises
// its trend, which opens a case with the chart of the leak; the simulated
// store then drops the scenario's data, and the case still draws its
// chart, as drawn in docs/design/observability/CaseEvidence.html.
//
// Written to the M3 contract. The first test runs on part E alone: a case
// with no snapshot shows no evidence. The second NEEDS THE JOIN: part D's
// scenario leak-day, and part B's slow lane, which raises the trend and
// takes its chart through Evidence.Snapshot; it skips where the simulator
// has no leak-day. The Go test TestACaseKeepsItsChartAfterTheStoreDroppedItMX28
// (casework) covers the same on the Memory stores in part E's tree, and a
// Viewer's filtered lines.
import type { APIRequestContext } from '@playwright/test'
import { inKind } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'

/**
 * How long leak-day's trend takes to be raised: Lestrade's slow lane looks
 * every 30 minutes (decision 15), and the first look comes one interval
 * after the console starts. The join may set the lane's interval shorter
 * for the browser run, as alertHistoryEvery is for the Go tests.
 */
const TREND_WITHIN = 35 * 60_000

interface EvidenceChart {
  id: string
  title: string
  query: string
  reason: string
  object: { kind: string; namespace?: string; name: string }
  series: { name: string; role: string; points: [number, string][] }[]
  cut?: string[]
}

interface CaseBrief {
  id: string
  number: number
  title: string
  status: string
  resource?: string
}

test.skip(inKind, "the simulated Prometheus is the simulator's")
test.beforeEach(async ({ request }) => {
  const view = (await (await request.get('/api/v1/admin/metrics/sources')).json()) as { enabled: boolean }
  test.skip(!view.enabled, 'metrics are off in this run (metrics-off.spec.ts is its test)')
})

async function evidenceOf(request: APIRequestContext, id: string): Promise<EvidenceChart[]> {
  const r = await request.get(`/api/v1/aiops/cases/${id}/evidence`)
  expect(r.status(), await r.text()).toBe(200)
  return ((await r.json()) as { charts: EvidenceChart[] }).charts
}

// Part E alone: the answer and the drawer of a case that keeps nothing.
test('a case with no snapshot shows no evidence (MX-28)', async ({ page }) => {
  const tag = `evidence-${Date.now()}`
  await page.goto('/#/nodes')
  const made = await page.request.post('/api/v1/aiops/cases', { headers: SAME, data: { title: `${tag}: the shop is slow`, priority: 3 } })
  expect(made.status(), await made.text()).toBe(201)
  const c = (await made.json()) as CaseBrief
  try {
    expect(await evidenceOf(page.request, c.id)).toEqual([])
    await page.goto(`/#/aiops/inbox/case/${c.number}`)
    await expect(page.getByTestId('case-drawer')).toBeVisible()
    await expect(page.getByTestId('case-drawer')).toContainText(`${tag}: the shop is slow`)
    await expect(page.getByTestId('case-evidence')).toHaveCount(0)
    // A case that is none is not found.
    expect((await page.request.get('/api/v1/aiops/cases/C-999999/evidence')).status()).toBe(404)
  } finally {
    await page.request.post(`/api/v1/aiops/cases/${c.id}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
  }
})

// NEEDS THE JOIN: part D's leak-day, part B's slow lane and its call of Evidence.Snapshot.
test("the leak's case keeps its chart after the store dropped the data (MX-28)", async ({ page, request }) => {
  test.setTimeout(TREND_WITHIN + 120_000)
  await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  const started = await request.post(`${SIM}/sim/prometheus/scenarios/leak-day`)
  test.skip(started.status() === 404, "leak-day is part D's scenario: this runs at the join")
  expect(started.status(), await started.text()).toBe(204)
  try {
    // The local cluster reads the stack detection found, confirmed and tested.
    const found = (await (await request.get('/api/v1/admin/metrics/sources/local')).json()) as { from: string }
    if (found.from !== 'saved') expect((await request.post('/api/v1/admin/metrics/sources/local/confirm', { headers: SAME })).status()).toBe(200)
    expect(((await (await request.post('/api/v1/admin/metrics/sources/local/test', { headers: SAME })).json()) as { ok: boolean }).ok).toBe(true)

    // 1. leak-day raises its trend.
    let trendId = ''
    await expect
      .poll(
        async () => {
          // Part C's list: its rows are under anomalies; all=1 lists the ended too.
          const r = await request.get('/api/v1/observability/anomalies?type=trend&all=1')
          expect(r.status(), await r.text()).toBe(200)
          const rows = ((await r.json()) as { anomalies?: { type?: string; anomalyId?: string; check?: string }[] }).anomalies ?? []
          trendId = rows.find((x) => x.type === 'trend' && x.check === 'workload.memory-floor')?.anomalyId ?? ''
          return trendId
        },
        { timeout: TREND_WITHIN, intervals: [15_000] },
      )
      .not.toBe('')

    // 2. Its case is opened, with the leak's chart.
    let kase: CaseBrief | undefined
    let before: EvidenceChart[] = []
    await expect
      .poll(
        async () => {
          const list = (await (await request.get('/api/v1/aiops/cases?q=Trend')).json()) as { cases: CaseBrief[] }
          kase = list.cases.find((c) => c.status !== 'closed' && c.title.startsWith('Trend:') && (c.resource ?? '').includes('engine-executor'))
          before = kase ? await evidenceOf(request, kase.id) : []
          return before.length
        },
        { timeout: 120_000, intervals: [5_000] },
      )
      .toBeGreaterThan(0)
    const chart = before[0]!
    expect(chart.reason).toBe('trend')
    expect(chart.query).toContain('container_memory_working_set_bytes')
    expect(chart.series.length).toBeGreaterThan(0)
    expect(chart.series[0]!.points.length).toBeGreaterThan(10)

    // 3. The simulated store drops the scenario's data.
    const dropped = await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
    expect(dropped.status()).toBeLessThan(300)

    // 4. The case still draws its chart: the same lines and points, in the drawer.
    const after = await evidenceOf(request, kase!.id)
    expect(after.map((c) => c.series.map((s) => s.points.length))).toEqual(before.map((c) => c.series.map((s) => s.points.length)))
    await page.goto(`/#/aiops/inbox/case/${kase!.number}`)
    const evidence = page.getByTestId('case-evidence')
    await expect(evidence).toBeVisible()
    await expect(evidence.getByTestId('case-evidence-chart').first()).toHaveAttribute('data-state', 'ready')
    await expect(evidence.getByTestId('case-evidence-chart').first()).toContainText('taken when the trend was raised')
  } finally {
    await request.delete(`${SIM}/sim/prometheus/scenarios/leak-day`)
  }
})
