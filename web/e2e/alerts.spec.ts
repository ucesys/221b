// The Alerts tab, Observability's since MX-34, across clusters, the
// banners it puts on every Kubernetes tab (P4-07), and what was active as of
// a past moment, from the history of alerts (MX-35).
import type { Page } from '@playwright/test'
import { expect, test } from './test'
import { cluster, consoleNode, healthyWorkers, snapshot } from './cluster'

async function open(page: Page, hash = '#/observability/alerts') {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

// The console's own cluster; a row is keyed by its cluster and the alert's key.
const LOCAL = 'local'
const row = (page: Page, key: string) => page.locator(`[data-alert="${LOCAL}/${key}"]`)
/** The alert's drawer, opened from its row: its events and what can be done about it. */
async function openAlert(page: Page, key: string) {
  await row(page, key).locator('[role=gridcell]').first().click()
  const card = page.getByTestId('alert-drawer').locator(`[data-alert="${key}"]`)
  await expect(card).toBeVisible()
  return card
}
const closeAlert = (page: Page) => page.getByTestId('alert-drawer').getByRole('button', { name: /close/i }).first().click()

// The injected faults are new pods: they would wait out the Pending grace
// period (2 minutes by default) before they are alerts. Set to 0 here, and
// put back after. The banners are off by default (0.13): turned on here.
const SAME = { 'Sec-Fetch-Site': 'same-origin' }
test.beforeEach(async ({ request }) => {
  const cur = (await (await request.get('/api/v1/settings')).json()) as { refreshSeconds: number }
  const res = await request.put('/api/v1/settings', { data: { refreshSeconds: cur.refreshSeconds, pendingGraceSeconds: 0, alertBanners: true }, headers: SAME })
  expect(res.status(), await res.text()).toBe(200)
})
test.afterEach(async ({ request }) => {
  const cur = (await (await request.get('/api/v1/settings')).json()) as { refreshSeconds: number }
  await request.put('/api/v1/settings', { data: { refreshSeconds: cur.refreshSeconds, pendingGraceSeconds: 120, alertBanners: false }, headers: SAME })
})

/** A worker the tests may break: healthy, and not the one 221B runs on. */
async function worker(request: Parameters<typeof snapshot>[0]): Promise<string> {
  const skip = await consoleNode()
  const w = healthyWorkers(await snapshot(request)).find((r) => r.name !== skip)
  if (!w) throw new Error('no healthy worker to use')
  return w.name
}

test('each injected fault appears within 30 seconds', async ({ page, request }) => {
  const node = await worker(request)
  // Recovered pods too: the out-of-memory pod may be running again. Read
  // every 15 seconds, so the waits are longer than the stream's were.
  await open(page, '#/observability/alerts?show=all')
  const f = await cluster.alertFaults(node)
  try {
    const pull = row(page, `pod:${f.pull}`)
    const nowhere = row(page, `pod:${f.unschedulable}`)
    const oom = row(page, `pod:${f.oom}`)

    // The image that cannot be pulled: the pod failed to start, and says why, on its cluster.
    await expect(pull.getByTestId('alert-sev')).toHaveText('Failed to start', { timeout: 45_000 })
    await expect(pull.getByTestId('alert-said')).toContainText(/ErrImagePull|ImagePullBackOff/)
    await expect(pull.getByTestId('alert-object')).toHaveText(f.pull.replace('/', ' / '))
    await expect(pull.getByTestId('alert-cluster')).not.toBeEmpty()
    await expect(pull).toContainText('still active')
    // The pod no node can take: pending, with the scheduler's reason in its drawer.
    await expect(nowhere.getByTestId('alert-sev')).toHaveText('Pending', { timeout: 45_000 })
    const nowhereCard = await openAlert(page, `pod:${f.unschedulable}`)
    await expect(nowhereCard.getByTestId('alert-context')).toContainText(/didn't match|node affinity|selector/)
    await expect(nowhereCard.locator('[data-testid="alert-event"][data-reason="FailedScheduling"]')).toHaveCount(1, { timeout: 45_000 })
    // Grouped by object, with counts and first and last seen.
    const ev = nowhereCard.locator('[data-testid="alert-event"]').first()
    await expect(ev).toContainText(/×\d+/)
    await expect(ev).toContainText(/ago/)
    await closeAlert(page)
    await expect(page.getByTestId('alert-drawer')).toHaveCount(0)
    // The pod the kernel killed: failing again or running again, but the
    // out-of-memory kill is named either way.
    await expect(oom).toBeVisible({ timeout: 45_000 })
    const oomCard = await openAlert(page, `pod:${f.oom}`)
    await expect(oomCard).toContainText('OOMKilled', { timeout: 45_000 })
    await closeAlert(page)

    // The bar's Alerts tab counts them, in Observability.
    await expect(page.getByTestId('observability-alerts-count')).toHaveText(/^[1-9]\d*$/)

    // Searching narrows the table to the one asked for.
    await page.getByTestId('alert-search').fill(f.pull.split('/')[1]!)
    await expect(pull).toBeVisible()
    await expect(nowhere).toHaveCount(0)
    await page.getByTestId('alert-search').fill('')
    // Nodes only: the pods go.
    await page.getByRole('group', { name: 'Kind of object' }).locator('[data-kind="nodes"]').click()
    await expect(pull).toHaveCount(0)
    await page.getByRole('group', { name: 'Kind of object' }).locator('[data-kind="all"]').click()
    await expect(pull).toBeVisible()
    // The cluster filter: this cluster's alone, then every cluster's again.
    await page.getByTestId('alert-cluster-filter').selectOption(LOCAL)
    await expect(page).toHaveURL(/cluster=local/)
    await expect(pull).toBeVisible()
    await page.getByTestId('alert-cluster-filter').selectOption('')
    await expect(page).not.toHaveURL(/cluster=/)

    // Opening the pod shows its details, in its cluster's Kubernetes area.
    const pullCard = await openAlert(page, `pod:${f.pull}`)
    await pullCard.getByTestId('alert-open').click()
    await expect(page).toHaveURL(/#\/pods\?peek=pod/)
    await expect(page.getByTestId('pod-panel')).toContainText(f.pull.split('/')[1]!)
    await page.keyboard.press('Escape')

    // Every Kubernetes tab gets a banner that leads to Observability with the cluster chosen.
    await open(page, '#/nodes')
    const banner = page.getByTestId('alert-banner').filter({ hasText: /failed to start/ })
    await expect(banner).toContainText(f.pull)
    await expect(page.getByTestId('alert-banner').filter({ hasText: /pending/ })).toContainText(f.unschedulable)
    await banner.getByTestId('alert-banner-link').click()
    await expect(page).toHaveURL(/#\/observability\/alerts\?cluster=local/)
    await expect(pull).toBeVisible({ timeout: 45_000 })
  } finally {
    await f.cleanup()
  }
  // Gone pods have no alerts.
  await expect(row(page, `pod:${f.pull}`)).toHaveCount(0, { timeout: 45_000 })
  await expect(row(page, `pod:${f.unschedulable}`)).toHaveCount(0)
})

test('Observability counts every cluster’s alerts on its bar; the cluster open loads them only for its banners, and the Inbox its count (check-29)', async ({ page, request }) => {
  const streams: URLSearchParams[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (u.pathname.endsWith('/events') && !u.pathname.includes('assistants')) streams.push(u.searchParams)
  })
  // What the page's stream carries, once it is open for the page shown.
  const loads = (views: string, count: string | null) => expect.poll(() => [streams.at(-1)?.get('views'), streams.at(-1)?.get('count') ?? null]).toEqual([views, count])
  const badge = page.getByTestId('observability-alerts-count')
  const tab = page.locator('[data-observability-tab="alerts"]')
  const n = async () => Number(await badge.innerText())
  const all = async () => Number(((await page.locator('[data-kind="all"]').innerText()) ?? '').replace(/\D+/g, ''))

  // Observability › Alerts: the count on its tab is the table's, every cluster's, and the stream carries nothing for it.
  await open(page)
  await expect(badge).toBeVisible({ timeout: 30_000 })
  await loads('', null)
  await expect.poll(async () => (await n()) === (await all())).toBe(true)
  const before = await n()
  // Another of its tabs keeps the count.
  await page.locator('[data-observability-tab="timeline"]').click()
  await expect(badge).toHaveText(String(before))
  // Administration loads nothing of them now: the Kubernetes bar has no Alerts tab (MX-34).
  await page.getByTestId('area-kubernetes').click()
  await expect(page.locator('[data-tab="alerts"]')).toHaveCount(0)
  await page.getByTestId('admin-link').click()
  await expect(page).toHaveURL(/#\/admin/)
  await loads('', null)
  const f = await cluster.alertFaults(await worker(request))
  try {
    await open(page)
    await expect.poll(n, { timeout: 45_000 }).toBeGreaterThan(before)
    await expect(badge).toHaveAttribute('data-tone', 'err')
    await expect(tab).toHaveAttribute('data-tone', 'err')
    // The Inbox says how many in the cluster open, by its link; the rest of AIOps asks for nothing of them.
    await page.getByTestId('inbox-bell').click()
    await expect(page).toHaveURL(/#\/aiops\/inbox/)
    await loads('', 'alerts')
    await expect(page.getByTestId('inbox-alerts')).toHaveText(/^\d+ alerts? now$/)
    await page.locator('[data-cases-tab="jobs"]').click()
    await loads('', null)
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('AIOps: Jobs')
    // A Kubernetes tab loads the alerts for its banners.
    await page.getByTestId('area-kubernetes').click()
    await expect.poll(() => streams.at(-1)?.get('views')).toContain('alerts')
  } finally {
    await f.cleanup()
  }
  await open(page)
  await expect.poll(n, { timeout: 45_000 }).toBe(before)
})

test('a cordoned node is a node warning until it is uncordoned', async ({ page, request }) => {
  const node = await worker(request)
  await open(page)
  await cluster.cordon(node, true)
  try {
    const r = row(page, `node:${node}`)
    await expect(r.getByTestId('alert-sev')).toHaveText('Node warning', { timeout: 30_000 })
    const c = await openAlert(page, `node:${node}`)
    await expect(c).toHaveAttribute('data-severity', 'warning')
    await expect(c.getByTestId('alert-context')).toContainText('Cordoned')
    await expect(c.locator('[data-testid="alert-event"][data-reason="Unschedulable"]')).toContainText('Node spec')
    // Opening a node shows its details, on its cluster's Nodes tab.
    await c.getByTestId('alert-open').click()
    await expect(page.getByTestId('node-panel')).toContainText(node)
    await expect(page).toHaveURL(new RegExp(`#/nodes\\?peek=node%3A${node}`))
    await page.keyboard.press('Escape')
  } finally {
    await cluster.cordon(node, false)
  }
  await open(page)
  await expect(row(page, `node:${node}`)).toHaveCount(0, { timeout: 30_000 })
})

test('an acknowledged alert leaves the banners for everyone, and stays here and in the count', async ({ page, request }) => {
  const node = await worker(request)
  await open(page)
  const f = await cluster.alertFaults(node)
  try {
    const pull = row(page, `pod:${f.pull}`)
    await expect(pull.getByTestId('alert-sev')).toHaveText('Failed to start', { timeout: 45_000 })
    const badge = async () => Number(((await page.getByTestId('observability-alerts-count').textContent()) ?? '').replace(/\D+/g, '') || 0)
    const shown = async () => Number(((await page.locator('[data-kind="all"]').innerText()) ?? '').replace(/\D+/g, ''))
    const card = await openAlert(page, `pod:${f.pull}`)

    await card.getByTestId('alert-ack').click()
    // At once, not when the server's rows come round (asked after 0.7.1).
    await expect(card).toHaveAttribute('data-acked', 'true', { timeout: 500 })
    await expect(card.getByTestId('alert-acked')).toContainText('Acknowledged by')
    // Yellow, not red (asked at the Phase 4 review), in the table and the drawer.
    await expect(pull.getByTestId('alert-sev')).toHaveAttribute('data-tone', 'warn')
    await expect(card.getByTestId('alert-sev')).toHaveAttribute('data-tone', 'warn')
    await expect(card.getByTestId('alert-acked')).toHaveAttribute('data-tone', 'warn')
    // The tab's name keeps its colour while any alert is on, acknowledged or not.
    await expect(page.locator('[data-observability-tab="alerts"]')).toHaveAttribute('data-tone', /^(err|warn)$/)
    // Everyone sees it: the server marks the row.
    await expect.poll(async () => ((await snapshot(request, ['alerts'])).views.alerts?.rows as { key: string; ack?: { by: string } }[]).find((r) => r.key === `pod:${f.pull}`)?.ack?.by ?? '').not.toBe('')
    // Still on the badge, which counts every active alert, acknowledged or not
    // (asked at the Phase 6 review; others may come and go meanwhile).
    await expect.poll(async () => (await badge()) === (await shown())).toBe(true)
    expect((await cluster.auditLog()).some((r) => r.action === 'alert.ack' && r.target === `pod:${f.pull}`)).toBe(true)

    // Not on the Kubernetes tabs' banners; the pending pod still is.
    await open(page, '#/nodes')
    await expect(page.getByTestId('alert-banner').filter({ hasText: /pending/ })).toContainText(f.unschedulable)
    await expect(page.getByTestId('alert-banner').filter({ hasText: f.pull })).toHaveCount(0)

    // Taken back, it is on them again.
    await open(page)
    const again = await openAlert(page, `pod:${f.pull}`)
    await again.getByTestId('alert-ack').click()
    await expect(again).not.toHaveAttribute('data-acked', 'true', { timeout: 500 })
    await expect(again.getByTestId('alert-sev')).toHaveAttribute('data-tone', 'err')
    await expect(page.locator('[data-observability-tab="alerts"]')).toHaveAttribute('data-tone', 'err')
    await open(page, '#/nodes')
    await expect(page.getByTestId('alert-banner').filter({ hasText: /failed to start/ })).toContainText(f.pull)
  } finally {
    await f.cleanup()
  }
})

test('only active alerts by default; the acknowledged after the others, then the resolved', async ({ page, request }) => {
  await open(page)
  const active = page.getByTestId('alert-active')
  await expect(active).toBeChecked()
  const rows = (await snapshot(request, ['alerts'])).views.alerts?.rows as { key: string; severity: string; ack?: object }[]
  const recovered = rows.filter((r) => r.severity === 'recovered')
  await expect(page.getByTestId('alert-row').first()).toBeVisible({ timeout: 30_000 })
  for (const r of recovered) await expect(row(page, r.key)).toHaveCount(0)
  await active.uncheck()
  await expect(page).toHaveURL(/show=all/)
  if (recovered.length) {
    const tag = row(page, recovered[0]!.key).getByTestId('alert-sev')
    await expect(tag).toHaveText('Resolved')
    await expect(tag).toHaveAttribute('data-tone', 'ok')
  }
  // In order (6.5): what nobody acknowledged, then the acknowledged, then the resolved.
  const keys = await page.getByTestId('alert-row').evaluateAll((els) => els.map((e) => e.getAttribute('data-alert') ?? ''))
  const by = new Map(rows.map((r) => [`${LOCAL}/${r.key}`, r]))
  const rank = (k: string) => {
    const r = by.get(k)
    return !r ? -1 : r.severity === 'recovered' ? 2 : r.ack ? 1 : 0
  }
  const ranks = keys.map(rank).filter((x) => x >= 0)
  expect(ranks).toEqual([...ranks].sort((a, b) => a - b))
  await active.check()
  await expect(page).not.toHaveURL(/show=all/)
})

// MX-35: the history keeps an alert from the recorder's first look that
// finds it to the first that does not (every 30 s), and As of a moment in
// between lists it, with when it began and ended.
test('As of a past moment lists what was active then, with when each began and ended (MX-35)', async ({ page, request }) => {
  test.setTimeout(300_000)
  const node = await worker(request)
  const key = `node:${node}`
  type Entry = { key: string; began?: string; ended?: string }
  const kept = async (asOf?: string): Promise<Entry | undefined> => {
    const res = await request.get('/api/v1/observability/alerts?cluster=' + LOCAL + (asOf ? '&asOf=' + encodeURIComponent(asOf) : ''))
    expect(res.status(), await res.text()).toBe(200)
    return ((await res.json()) as { alerts: Entry[] }).alerts.find((e) => e.key === key)
  }
  let began = ''
  await cluster.cordon(node, true)
  try {
    await expect.poll(async () => (began = (await kept())?.began ?? ''), { timeout: 90_000, intervals: [2_000] }).not.toBe('')
    // Active over a whole minute, which the control sets.
    const minute = Math.ceil(Date.parse(began) / 60_000) * 60_000
    await expect.poll(() => Date.now(), { timeout: 90_000, intervals: [1_000] }).toBeGreaterThan(minute + 5_000)
  } finally {
    await cluster.cordon(node, false)
  }
  let ended = ''
  await expect.poll(async () => (ended = (await kept(began))?.ended ?? ''), { timeout: 90_000, intervals: [2_000] }).not.toBe('')
  const minute = Math.ceil(Date.parse(began) / 60_000) * 60_000
  expect(minute).toBeLessThan(Date.parse(ended))

  // Now it is gone; As of that minute, set with the control, it is there.
  await open(page)
  await expect(row(page, key)).toHaveCount(0, { timeout: 30_000 })
  await expect(page.getByTestId('alert-asof')).toHaveText(/As of: now/)
  await page.getByTestId('alert-asof').click()
  const local = await page.evaluate((ms) => {
    const d = new Date(ms)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
  }, minute)
  await page.getByTestId('alert-asof-input').fill(local)
  await page.getByTestId('alert-asof-show').click()
  await expect(page).toHaveURL(new RegExp('asOf=' + encodeURIComponent(new Date(minute).toISOString().replace(/\.\d+Z$/, 'Z'))))
  const banner = page.getByTestId('alert-asof-banner')
  await expect(banner).toContainText('You are looking at')
  await expect(banner).toContainText(/\d+ alerts? (was|were) active then\. \d+ (is|are) active now\./)
  const r = row(page, key)
  await expect(r.getByTestId('alert-sev')).toHaveText('Node warning', { timeout: 30_000 })
  const shown = await page.evaluate(
    ([b, e]) => {
      const f = (iso: string) => new Date(iso).getTime()
      return { began: f(b!), ended: f(e!) }
    },
    [began, ended],
  )
  expect(shown.ended).toBeGreaterThan(shown.began)
  await expect(r.getByTestId('alert-began')).not.toHaveText('—')
  await expect(r.getByTestId('alert-ended')).not.toHaveText(/still active|resolved|—/)
  await expect(r.getByTestId('alert-lasted')).toHaveText(/^\d+(s|m)|^\d+h/)
  // Its drawer is the alert as it was: nothing to do to it from there.
  const card = await openAlert(page, key)
  await expect(card.getByTestId('alert-ack')).toHaveCount(0)
  await expect(page.getByTestId('alert-drawer')).toContainText('as of')
  await closeAlert(page)
  // Back to now: the uncordoned node has no alert.
  await page.getByTestId('alert-asof-now').click()
  await expect(page).not.toHaveURL(/asOf=/)
  await expect(page.getByTestId('alert-asof-banner')).toHaveCount(0)
  await expect(row(page, key)).toHaveCount(0)
})
