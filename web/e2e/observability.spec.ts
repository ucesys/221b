// The Observability area (Phase 14): the fourth area, before AIOps, across
// clusters, with no AI provider needed (MX-33); the Alerts tab moved into it
// (MX-34); Administration › Logs moved into it as Activity (MX-37); and the
// top bar's link to Getting started while it is not complete (MX-40).
import type { Page } from '@playwright/test'
import { E2E_VIEWER, signInAs } from './accounts'
import { inKind, podRows, snapshot } from './cluster'
import { expect, test } from './test'

async function open(page: Page, hash: string) {
  await page.goto('/' + hash)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
}

const areas = (page: Page) => page.getByTestId('area').locator('button')
const tabs = (page: Page) => page.getByTestId('observability-nav').locator('[data-observability-tab]')

const SAME = { 'Sec-Fetch-Site': 'same-origin' }

test('the top bar reads Kubernetes, Automation, Observability, AIOps, and the area opens with no AI provider (MX-33)', async ({ page }) => {
  // No AI provider is on here: earlier specs leave Sherlock on, so this one
  // turns it off on every cluster, and puts back what it found.
  const before = (await (await page.request.get('/api/v1/sherlock/config')).json()) as { settings: Record<string, unknown> }
  const off = await page.request.put('/api/v1/sherlock/config', { data: { ...before.settings, clusters: {} }, headers: SAME })
  expect(off.status(), await off.text()).toBe(200)
  try {
    await withNoProvider(page)
  } finally {
    const back = await page.request.put('/api/v1/sherlock/config', { data: before.settings, headers: SAME })
    expect(back.status(), await back.text()).toBe(200)
  }
})

async function withNoProvider(page: Page) {
  // The assistants' stream starts with their status: once it has answered, the dock has decided.
  const stream = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/assistants/events'))
  await open(page, '#/nodes')
  await stream
  const sherlock = (await (await page.request.get('/api/v1/clusters/local/sherlock')).json()) as { enabled?: boolean }
  expect(sherlock.enabled ?? false).toBe(false)
  await expect(areas(page)).toHaveText(['Kubernetes', 'Automation', 'Observability', 'AIOps'])
  await page.getByTestId('area-observability').click()
  await expect(page).toHaveURL(/#\/observability\/alerts$/)
  await expect(page.getByTestId('area-observability')).toHaveAttribute('aria-pressed', 'true')
  // A SuperAdmin's five tabs, Alerts with its count.
  await expect(tabs(page)).toHaveText([/^Alerts\d*$/, 'Anomalies', 'Timeline', 'Signatures', 'Activity'])
  await expect(page.getByTestId('observability-alerts')).toBeVisible()
  // No Sherlock: neither its pane nor its button. Watson's panel may still
  // show without an AI provider, where earlier specs left a card that asks
  // for an action (watsonShows): it is not an AI provider.
  await expect(page.getByTestId('sherlock')).toHaveCount(0)
  await expect(page.getByTestId('sherlock-fab')).toHaveCount(0)
  if (await page.getByTestId('sherlock-dock').count()) await expect(page.getByTestId('sherlock-dock')).toHaveAttribute('data-pane', 'watson')
  // Anomalies is built (M2): its table, with no AI provider either.
  await page.locator('[data-observability-tab=anomalies]').click()
  await expect(page).toHaveURL(/#\/observability\/anomalies$/)
  const anomalies = page.getByTestId('observability-anomalies')
  await expect(anomalies.getByRole('heading', { level: 1 })).toHaveText('Anomalies')
  await expect(anomalies).not.toContainText('Not built yet')
  // The Timeline is built (M3, MX-16): its table, with no AI provider
  // either, and no Ask Sherlock.
  await page.locator('[data-observability-tab=timeline]').click()
  await expect(page).toHaveURL(/#\/observability\/timeline$/)
  const timeline = page.getByTestId('observability-timeline')
  await expect(timeline.getByRole('heading', { level: 1 })).toHaveText('Timeline')
  await expect(timeline).not.toContainText('Not built yet')
  await expect(page.getByTestId('timeline-table')).toBeVisible()
  await expect(page.getByTestId('timeline-ask')).toHaveCount(0)
  // Signatures is built (M2): its table, with no AI provider either.
  await page.locator('[data-observability-tab=signatures]').click()
  await expect(page.getByTestId('observability-signatures').getByRole('heading', { level: 1 })).toHaveText('Signatures')
  await expect(page.getByTestId('signatures-table')).toBeVisible()
  await expect(page).toHaveTitle('Signatures · Observability · 221B')
}

test('a Viewer sees four tabs, and in Alerts what they may see elsewhere; Activity is refused (MX-33, MX-37)', async ({ browser }) => {
  const page = await signInAs(browser, E2E_VIEWER)
  try {
    await open(page, '#/observability')
    // Kubernetes and Observability, and no Automation, which is a SuperAdmin's.
    await expect(areas(page).first()).toHaveText('Kubernetes')
    await expect(page.getByTestId('area-observability')).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByTestId('area-automation')).toHaveCount(0)
    await expect(tabs(page)).toHaveText([/^Alerts\d*$/, 'Anomalies', 'Timeline', 'Signatures'])
    await expect(page.getByTestId('observability-alerts')).toBeVisible()
    await open(page, '#/observability/activity')
    await expect(page.getByTestId('activity-refusal')).toContainText('Activity is for SuperAdmins')
    await expect(page.getByTestId('admin-audit')).toHaveCount(0)
  } finally {
    await page.context().close()
  }
})

test('Alerts is under Observability with a cluster filter; #/alerts and #/c/<id>/alerts open it; the home page and the drawers still show their alerts (MX-34)', async ({ page, request }) => {
  await open(page, '#/alerts')
  await expect(page).toHaveURL(/#\/observability\/alerts\?cluster=local$/)
  await expect(page.getByTestId('alert-cluster-filter')).toHaveValue('local')
  await expect(page.locator('[data-observability-tab=alerts]')).toHaveAttribute('aria-current', 'page')
  // The filter lists every cluster; All clusters is every cluster's.
  const options = await page.getByTestId('alert-cluster-filter').locator('option').allTextContents()
  expect(options[0]).toBe('All clusters')
  expect(options.length).toBeGreaterThan(1)
  await page.getByTestId('alert-cluster-filter').selectOption('')
  await expect(page).toHaveURL(/#\/observability\/alerts$/)
  await open(page, '#/c/local/alerts?kind=pods')
  // The console's own cluster keeps the short form (#/…), as every address of it does.
  await expect(page).toHaveURL(/#\/observability\/alerts\?kind=pods&cluster=local$/)
  await expect(page.locator('[data-kind=pods]')).toHaveAttribute('aria-pressed', 'true')
  // The Kubernetes area has no Alerts tab now.
  await open(page, '#/pods')
  await expect(page.locator('[data-tab=alerts]')).toHaveCount(0)
  // The cluster's card (on its connection page since MX-59) still says how many, and leads there with the cluster chosen.
  await open(page, '#/cluster')
  const card = page.locator('[data-testid=home-card][data-cluster=local]')
  await expect(card.getByTestId('home-alerts')).toHaveText(/^\d+Alerts?$/)
  await expect(card.getByTestId('home-alerts')).toHaveAttribute('href', '#/observability/alerts?cluster=local')
  // A pod's drawer still shows what is wrong with it (the simulator has a crash loop; a kind cluster none).
  if (inKind) return
  const crashing = podRows(await snapshot(request, ['pods'])).find((p) => p.status === 'CrashLoopBackOff')!
  await open(page, `#/pods?peek=pod:${crashing.key}`)
  await expect(page.getByTestId('pod-panel')).toContainText(/CrashLoopBackOff|Error/)
})

test('the audit log and the Toolbox sessions are under Observability › Activity; #/admin/logs/… opens it; Administration has no Logs page (MX-37)', async ({ page }) => {
  await open(page, '#/admin/logs/audit')
  await expect(page).toHaveURL(/#\/observability\/activity\/audit$/)
  await expect(page.getByTestId('admin-audit')).toBeVisible()
  await expect(page.getByTestId('audit-table').locator('[data-action]').first()).toBeVisible()
  await expect(page.getByTestId('logs-audit')).toHaveAttribute('aria-pressed', 'true')
  await open(page, '#/admin/logs')
  await expect(page).toHaveURL(/#\/observability\/activity\/sessions\?cluster=local$/)
  await expect(page.getByTestId('admin-sessions')).toBeVisible()
  await open(page, '#/c/local/admin/logs/sessions')
  await expect(page).toHaveURL(/#\/observability\/activity\/sessions\?cluster=local$/)
  await expect(page.getByTestId('admin-sessions')).toBeVisible()
  await open(page, '#/admin/audit')
  await expect(page).toHaveURL(/#\/observability\/activity\/audit$/)
  // Administration: Observability in the place Logs had.
  await page.getByTestId('admin-link').click()
  await expect(page.getByTestId('admin-page')).toBeVisible()
  await expect(page.locator('[data-admin-page]')).toHaveText(['Auth', 'Clusters', 'AI', /^Credentials/, 'Settings', 'Observability', 'Toolbox', 'Backup'])
  await expect(page.locator('[data-admin-page=logs]')).toHaveCount(0)
  await page.locator('[data-admin-page=observability]').click()
  await expect(page.getByTestId('admin-observability')).toContainText('Metrics sources')
  await page.getByTestId('admin-observability-activity').click()
  await expect(page).toHaveURL(/#\/observability\/activity$/)
  await expect(page.getByTestId('admin-audit')).toBeVisible()
})

interface Setup {
  steps: { id: string; state: 'done' | 'open' | 'dismissed' }[]
  complete: boolean
}

test('the link to Getting started stands before Live, and dismissing the last open step removes it without a reload (MX-40)', async ({ page }) => {
  await open(page, '#/nodes')
  const read = async () => (await (await page.request.get('/api/v1/setup')).json()) as Setup
  const dismiss = async (steps: string[], on: boolean) => {
    const res = await page.request.post('/api/v1/setup/dismiss', { data: { steps, dismiss: on }, headers: { 'Sec-Fetch-Site': 'same-origin' } })
    expect(res.status(), await res.text()).toBe(200)
  }
  const before = await read()
  test.skip(before.complete, 'every step is done or dismissed here')
  const open1 = before.steps.filter((s) => s.state === 'open').map((s) => s.id)
  const link = page.getByTestId('start-link')
  try {
    // While a step is open: the count, before Live and apart from it.
    await expect(link).toHaveText(/^\d+ of \d+$/)
    await expect(link).toHaveAttribute('href', '#/admin/settings/start')
    const [l, live] = [await link.boundingBox(), await page.getByTestId('live').boundingBox()]
    expect(l!.x + l!.width).toBeLessThan(live!.x)
    expect(live!.x - (l!.x + l!.width)).toBeGreaterThanOrEqual(14)
    // Every step but one dismissed elsewhere; the last one here, in Settings › Getting started.
    if (open1.length > 1) await dismiss(open1.slice(1), true)
    await link.click()
    await expect(page).toHaveURL(/#\/admin\/settings\/start$/)
    const last = page.locator(`[data-testid="setup-step"][data-step="${open1[0]}"]`)
    await expect(link).toBeVisible()
    await last.getByTestId('setup-dismiss').click()
    await expect(last).toHaveAttribute('data-state', 'dismissed')
    await expect(link).toHaveCount(0)
  } finally {
    await dismiss(open1, false)
  }
  // Back when a step opens again.
  await page.reload()
  await expect(link).toBeVisible()
})

// The bar measures its tabs to decide what goes under More: the link and the fourth area take width from them.
test('the top bar keeps to a narrow window, the tabs going under More (layout)', async ({ page }) => {
  await page.setViewportSize({ width: 1024, height: 800 })
  await open(page, '#/nodes')
  await expect(page.getByTestId('more')).toBeVisible()
  for (const id of ['area-kubernetes', 'area-observability', 'live', 'account']) await expect(page.getByTestId(id)).toBeInViewport()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
  // A tab under More, opened, rides on the More button.
  await page.getByTestId('more').click()
  const last = page.getByRole('menu', { name: 'More views' }).getByRole('menuitem').last()
  const name = (await last.textContent())!.trim()
  await last.click()
  await expect(page.getByTestId('more')).toContainText(name)
  for (const width of [1024, 390]) {
    await page.setViewportSize({ width, height: 800 })
    await open(page, '#/observability/alerts')
    await expect(tabs(page).last()).toBeInViewport()
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), `${width}px`).toBeLessThanOrEqual(0)
  }
})
