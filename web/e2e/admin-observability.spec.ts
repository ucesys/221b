// Administration › Observability (Phase 14, MX-36; the browser half of
// MX-03 and MX-02's dialog): on the simulator with its kube-prometheus-stack
// (make e2e-sim starts it with -prometheus), the source is found, edited,
// tested in steps and confirmed, with the store's retention and interval;
// the Role is shown where the permission is missing; the monitors that
// honour labels are listed; History's option; Profiles' limits and review
// (MX-43); Detection's thresholds; and nobody but a SuperAdmin gets the
// page or its API.
import { readFile } from 'node:fs/promises'
import type { Page } from '@playwright/test'
import { E2E_DEV, signInAs } from './accounts'
import { inKind } from './cluster'
import { expect, test } from './test'

const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'
const SAME = { 'Sec-Fetch-Site': 'same-origin' }

interface Row {
  cluster: string
  state: string
  from: string
  proposed?: { service: string }
}

async function open(page: Page, hash: string) {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

/** The simulated Role's names, as /sim/prometheus/proxy takes them: none for no Role, undefined for every name. */
async function role(page: Page, names?: string[]) {
  const res = await page.request.post(`${SIM}/sim/prometheus/proxy`, { data: names ? { names } : {} })
  expect(res.ok(), await res.text()).toBe(true)
}

async function local(page: Page): Promise<Row> {
  const res = await page.request.get('/api/v1/admin/metrics/sources/local')
  expect(res.status(), await res.text()).toBe(200)
  return (await res.json()) as Row
}

test('a SuperAdmin finds, tests and confirms the source, sees its steps, retention and interval, and the monitors that honour labels (MX-36, MX-03)', async ({ page }) => {
  test.skip(inKind, "the simulated Prometheus is the simulator's")
  const sim = (await (await page.request.get(`${SIM}/sim/prometheus/scenarios`)).json().catch(() => null)) as unknown
  test.skip(!Array.isArray(sim), 'the simulator has no Prometheus (make e2e-sim starts it with -prometheus)')
  const before = await local(page)
  test.skip(before.state === 'off', 'metrics are off in this run (metrics-off.spec.ts is its test)')
  // From what was found, as on a fresh console: remove a source an earlier run saved.
  if (before.from === 'saved') expect((await page.request.delete('/api/v1/admin/metrics/sources/local', { headers: SAME })).status()).toBe(204)
  await role(page)
  try {
    await open(page, '#/admin/observability')
    const row = page.locator('[data-testid=metrics-source-row][data-cluster=local]')
    await expect(row).toHaveAttribute('data-state', 'proposed')
    await expect(row.getByTestId('metrics-source-found')).toHaveText('Found: Prometheus Operator')
    await expect(row.getByTestId('metrics-source-where')).toHaveText('monitoring / prometheus-operated : 9090')
    // The monitors that honour labels: kube-state-metrics' and the kubelet's on purpose, an application's not.
    const monitors = page.locator('[data-testid=label-monitors-cluster][data-cluster=local]')
    await expect(monitors).toContainText('kube-state-metrics (expected)')
    await expect(monitors).toContainText('kubelet (expected)')
    await expect(monitors).toContainText('analytics / exporter')
    await expect(monitors.locator('[data-expected=false]')).toHaveText(['analytics / exporter'])

    // The permission missing: the access step fails, says what to do, and the Role is shown to copy.
    await role(page, [])
    await row.getByTestId('metrics-source-edit').click()
    const dialog = page.getByTestId('source-dialog')
    await expect(dialog.getByTestId('source-found')).toContainText('Prometheus Operator, in monitoring. The fields below are filled from it.')
    await expect(dialog.getByTestId('source-service')).toHaveValue('prometheus-operated')
    await dialog.getByTestId('source-test-run').click()
    await expect(dialog.getByTestId('source-step')).toHaveCount(2)
    await expect(dialog.locator('[data-step=service]')).toHaveAttribute('data-tone', 'ok')
    await expect(dialog.locator('[data-step=access]')).toHaveAttribute('data-tone', 'err')
    await expect(dialog.locator('[data-step=access]')).toContainText('Apply the Role below, then test again.')
    await expect(dialog.getByTestId('source-not-run')).toHaveText('Not run: it answers as Prometheus · how far back it keeps data · how often it scrapes')
    await expect(dialog.getByTestId('source-manifest-text')).toContainText('resourceNames: ["prometheus-operated:9090"]')
    // On its own cluster the chart grants it: no Watson card here.
    await expect(dialog.getByTestId('source-apply')).toHaveCount(0)
    await expect(dialog.getByTestId('source-manifest-hint')).toContainText('metrics.source')
    await expect(dialog.getByTestId('source-copy')).toBeVisible()

    // With the Role: every step passes, with the store's retention and interval.
    await role(page, ['prometheus-operated:9090'])
    await dialog.getByTestId('source-test-run').click()
    await expect(dialog.getByTestId('source-step')).toHaveCount(5)
    await expect(dialog.locator('[data-tone=err]')).toHaveCount(0)
    await expect(dialog.getByTestId('source-test-summary')).toContainText('Keeps 15 days, scrapes every 30 s.')
    await expect(dialog.getByTestId('source-manifest')).toHaveCount(0)

    // Saved: confirmed, and the test just run on those values is kept with
    // it, so the row is ready at once.
    await dialog.getByTestId('source-save').click()
    await expect(dialog).toHaveCount(0)
    await expect(row).toHaveAttribute('data-state', 'ready')
    await expect(row.getByTestId('metrics-source-found')).toHaveText('Found: Prometheus Operator')
    await page.reload()
    await expect(row).toHaveAttribute('data-state', 'ready')
    await expect(row.getByTestId('metrics-source-keeps')).toHaveText('15 days')
    await expect(row.getByTestId('metrics-source-scrapes')).toHaveText('30 s')
    await expect(row.getByTestId('metrics-source-state')).toHaveText('Ready')
  } finally {
    await role(page)
  }
})

test('History sets the days of the history with its Save bar, and says how far back each cluster reaches (MX-36, MX-35)', async ({ page }) => {
  await open(page, '#/admin/observability/history')
  const days = page.getByTestId('history-days')
  await expect(days).toHaveValue(/^\d+$/)
  const was = await days.inputValue()
  await expect(page.getByTestId('history-days-hint')).toContainText('90 as built in, from 1 to 3,650.')
  await expect(page.locator('[data-testid=history-cluster][data-cluster=local] [data-testid=history-asof]')).not.toHaveText('—')
  // The alerts of the three kinds, and what the watch has raised by now
  // (anomalies and trends, once a lane has looked), each in words.
  const kinds = page.getByTestId('history-kind')
  await expect.poll(async () => kinds.evaluateAll((els) => els.map((e) => e.getAttribute('data-kind')))).toEqual(expect.arrayContaining(['pod', 'node', 'pvc']))
  for (const k of await kinds.locator('td:first-child').allTextContents()) expect(k).toMatch(/^(Pod|Node|Volume claim|Early warning|Anomaly|Trend)$/)
  const next = was === '91' ? '92' : '91'
  await days.fill(next)
  await page.getByTestId('history-save').click()
  await expect(page.getByTestId('save-bar')).toContainText('Saved.')
  const opts = (await (await page.request.get('/api/v1/admin/options')).json()) as { sets: { id: string; options: { id: string; value: number }[] }[] }
  expect(opts.sets.find((s) => s.id === 'observability.history_days')?.options[0]?.value).toBe(Number(next))
  await days.fill(was)
  await page.getByTestId('history-save').click()
  await expect(page.getByTestId('save-bar')).toContainText('Saved.')
  // Early warnings has a page of its own (M2, admin-early-warnings.spec.ts).
  await page.locator('[data-testid=observability-section][data-section=early-warnings]').click()
  await expect(page).toHaveURL(/#\/admin\/observability\/early-warnings$/)
  await expect(page.getByTestId('admin-early-warnings')).toContainText('Namespaces whose constant metrics are watched')
})

test('Profiles sets the limits of the nightly pass, and shows the passes, what they cover and every profile as a CSV (MX-43)', async ({ page }) => {
  await open(page, '#/admin/observability/profiles')
  await expect(page.getByTestId('admin-profiles')).toBeVisible()
  const n = (v: number) => v.toLocaleString('en-US')
  // The three settings, each with its range, and saved together.
  const field = (id: string) => page.locator(`[data-testid=profiles-field][data-option="${id}"]`)
  const cap = field('observability.profiles_per_cluster').locator('input')
  const minutes = field('observability.pass_minutes').locator('input')
  const triages = field('observability.triages_per_day').locator('input')
  await expect(field('observability.profiles_per_cluster')).toContainText('20,000 as built in, from 100 to 100,000.')
  await expect(field('observability.pass_minutes')).toContainText('60 as built in, from 5 to 300.')
  await expect(field('observability.triages_per_day')).toContainText('50 as built in, from 0 to 500.')
  const was = [await cap.inputValue(), await minutes.inputValue(), await triages.inputValue()] as const
  const fill = async (v: readonly [string, string, string]) => {
    await cap.fill(v[0])
    await minutes.fill(v[1])
    await triages.fill(v[2])
  }
  const save = async () => {
    await page.getByTestId('profiles-save').click()
    await expect(page.getByTestId('save-bar')).toContainText('Saved.')
  }
  await cap.fill('99')
  await expect(field('observability.profiles_per_cluster')).toContainText('From 100 to 100,000.')
  await fill(['15000', '45', '40'])
  await save()
  try {
    const opts = (await (await page.request.get('/api/v1/admin/options')).json()) as { sets: { options: { id: string; value: number }[] }[] }
    const value = (id: string) => opts.sets.flatMap((s) => s.options).find((o) => o.id === id)?.value
    expect([value('observability.profiles_per_cluster'), value('observability.pass_minutes'), value('observability.triages_per_day')]).toEqual([15000, 45, 40])
    await expect(page.getByTestId('profiles-count')).toContainText('of at most 15,000')
  } finally {
    await fill(was)
    await save()
  }

  // What the server has of the cluster is what the page says.
  const v = (await (await page.request.get('/api/v1/admin/observability/profiles?cluster=local')).json()) as {
    kept: boolean
    passes: { state: string; queries: number }[]
    profiles: number
    kinds: { count: number }[]
    tooLittle: { count: number; rows: unknown[] }
  }
  expect(v.kept).toBe(true)
  expect(v.kinds.reduce((a, k) => a + k.count, 0)).toBe(v.profiles)
  await page.reload()
  await page.getByTestId('profiles-cluster').selectOption('local')
  await expect(page.getByTestId('profiles-cluster')).toHaveValue('local')
  if (v.passes.length > 0) {
    await expect(page.getByTestId('profiles-pass').first()).toBeVisible()
    await expect(page.getByTestId('profiles-count')).toContainText('of at most')
  } else {
    await expect(page.getByTestId('profiles-passes-none')).toContainText('No pass yet')
  }
  if (v.profiles > 0) {
    await expect(page.getByTestId('profiles-count')).toContainText(n(v.profiles))
    const [file] = await Promise.all([page.waitForEvent('download'), page.getByTestId('profiles-csv').click()])
    expect(file.suggestedFilename()).toMatch(/-profiles-\d{8}-\d{4}\.csv$/)
    const text = await readFile(await file.path(), 'utf8')
    expect(text.split('\r\n')[0]).toContain('Object kind,Namespace,Object,Check,Metric,Watched for,Kind,Usual level')
    expect(text.trim().split('\r\n')).toHaveLength(v.profiles + 1)
  }
})

// The owner, December 21, 2026: every threshold of what Lestrade raises is
// an option, set on Detection with its Save bar, and in All options.
test('Detection sets the thresholds of what Lestrade raises with its Save bar, and they are in All options', async ({ page }) => {
  await open(page, '#/admin/observability/detection')
  await expect(page.getByTestId('admin-detection')).toBeVisible()
  const field = (id: string) => page.locator(`[data-testid=detection-field][data-option="${id}"]`)
  await expect(page.getByTestId('detection-field')).toHaveCount(12)
  await expect(field('observability.detect_min_sockets')).toContainText('50 as built in')
  await expect(field('observability.detect_min_files')).toContainText('open files')
  const holdOff = field('observability.detect_hold_off_hours').locator('input')
  const vcpu = field('observability.detect_min_vcpu').locator('input')
  await expect(field('observability.detect_hold_off_hours')).toContainText('6 as built in')
  await expect(field('observability.detect_min_vcpu')).toContainText('vCPU')
  const was = [await holdOff.inputValue(), await vcpu.inputValue()] as const
  const save = async () => {
    await page.getByTestId('detection-save').click()
    await expect(page.getByTestId('save-bar')).toContainText('Saved.')
  }
  await holdOff.fill('73')
  await expect(field('observability.detect_hold_off_hours')).toContainText('From 0 to 72.')
  await holdOff.fill('2')
  await vcpu.fill('0.25')
  await save()
  try {
    const opts = (await (await page.request.get('/api/v1/admin/options')).json()) as { sets: { id: string; options: { id: string; value: number }[] }[] }
    const set = opts.sets.find((s) => s.id === 'observability.detection')!
    const value = (id: string) => set.options.find((o) => o.id === id)?.value
    expect([value('observability.detect_hold_off_hours'), value('observability.detect_min_vcpu')]).toEqual([2, 0.25])
    // All options has the set, and its page link leads back here.
    await page.getByTestId('detection-all-options').click()
    const form = page.locator('[data-testid=option-set][data-set="observability.detection"]')
    await expect(form).toBeVisible()
    await form.getByTestId('option-page').click()
    await expect(page).toHaveURL(/#\/admin\/observability\/detection$/)
    await expect(holdOff).toHaveValue('2')
  } finally {
    await holdOff.fill(was[0])
    await vcpu.fill(was[1])
    await save()
  }
})

test('someone who is not a SuperAdmin is refused the page and its API (MX-36)', async ({ browser, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  const page = await signInAs(browser, E2E_DEV)
  try {
    await page.getByTestId('cluster-state').waitFor({ timeout: 30_000 })
    await page.goto('/#/admin/observability')
    await expect(page.getByTestId('admin-refusal')).toContainText('Observability is for SuperAdmins')
    await expect(page.getByTestId('admin-observability')).toHaveCount(0)
    for (const [method, path] of [
      ['GET', '/api/v1/admin/metrics/sources'],
      ['GET', '/api/v1/admin/observability/history'],
      ['GET', '/api/v1/admin/observability/profiles'],
      ['GET', '/api/v1/admin/observability/profiles/local'],
      ['POST', '/api/v1/admin/metrics/sources/local/test'],
      ['PUT', '/api/v1/admin/metrics/sources/local'],
      ['POST', '/api/v1/admin/metrics/sources/local/role'],
    ] as const) {
      const res = await page.context().request.fetch(path, { method, headers: SAME, data: method === 'GET' ? undefined : { kind: 'none' } })
      expect(res.status(), `${method} ${path}`).toBe(403)
    }
  } finally {
    await page.context().close()
  }
})
