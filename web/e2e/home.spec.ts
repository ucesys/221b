// The home page (asked at the Phase 4 review; a dashboard since MX-59): the
// landing page, reached from the logo, with what needs attention across
// the clusters and a strip of their health. Each cluster's card with its
// figures is on its connection page; adding and editing clusters is
// Administration › Clusters'.
import AxeBuilder from '@axe-core/playwright'
import type { Page } from '@playwright/test'
import { expect, test } from './test'
import { cluster, consoleNode, healthyWorkers, nodeRows, snapshot } from './cluster'
import { E2E_PASSWORD, E2E_VIEWER, signInAs } from './accounts'

const TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']

async function violations(page: Page): Promise<string[]> {
  // Once the drawers have slid in: axe samples colors as painted.
  await page.evaluate(() => Promise.allSettled(document.getAnimations().map((a) => a.finished)))
  const results = await new AxeBuilder({ page }).withTags(TAGS).analyze()
  return results.violations.map(
    (v) =>
      `${v.id} (${v.impact}): ${v.help} — ${v.nodes
        .slice(0, 3)
        .map((n) => n.target.join(' '))
        .join(', ')}`,
  )
}

const section = (page: Page, id: string) => page.locator(`[data-testid=home-section][data-section=${id}]`)

test('the console opens on the home page, with what needs attention and a strip of the clusters (MX-59)', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByTestId('home')).toBeVisible()
  await expect(page).toHaveTitle(/^Home · 221B/)
  const tile = page.locator('[data-testid=home-tile][data-cluster=local]')
  await expect(tile).toBeVisible()
  await expect(tile).toHaveAttribute('data-health', /^(ok|warn|err)$/)
  // The cards and bars are the cluster page's now.
  await expect(page.getByTestId('home-card')).toHaveCount(0)
  await expect(page.getByTestId('home-add')).toHaveCount(0)

  // The sections everyone has, each counted or saying why not, and linking its page.
  for (const [id, href] of [
    ['alerts', '#/observability/alerts'],
    ['anomalies', '#/observability/anomalies?risk=any'],
    ['warnings', '#/observability/anomalies?type=early-warning&risk=any'],
    ['changes', '#/observability/timeline?show=changes'],
  ] as const) {
    const s = section(page, id)
    await expect(s).toBeVisible({ timeout: 30_000 })
    await expect(s).toHaveAttribute('data-state', /^(ready|off|failed)$/)
    await expect(s.getByTestId('home-section-all')).toHaveAttribute('href', href)
    if ((await s.getAttribute('data-state')) === 'ready') await expect(s.getByTestId('home-section-count')).toHaveText(/^\d+$/)
  }
  // A SuperAdmin's: cases waiting, the proposed changes for their approval, today's spend.
  for (const id of ['cases', 'proposals', 'spend']) await expect(section(page, id)).toBeVisible()
  await expect(page.getByTestId('home-manage')).toHaveAttribute('href', '#/admin/clusters')

  // A tile opens its cluster on its first tab: Nodes, since Alerts moved.
  await tile.click()
  await expect(page).toHaveURL(/#\/nodes$/)

  // The logo leads back home from any tab; #/home is the same page.
  await page.goto('/#/pods')
  await expect(page.getByTestId('home')).toHaveCount(0)
  await page.getByTestId('home-link').click()
  await expect(page).toHaveURL(/#\/$/)
  await expect(page.getByTestId('home')).toBeVisible()
  await expect(page.getByTestId('home-link')).toHaveAttribute('aria-current', 'page')
  await page.goto('/#/home')
  await expect(page.getByTestId('home-strip')).toBeVisible()
})

test('an item’s object opens over the home page, which stays (MX-59)', async ({ page, request }) => {
  // The simulated cluster has a pod crash-looping and a node or two in
  // trouble; a kind cluster has nothing wrong, so a worker is cordoned: a
  // node warning, which the history of alerts records within its 30 s and
  // the home page reads every 15 s.
  const skip = await consoleNode()
  const node = healthyWorkers(await snapshot(request)).find((r) => r.name !== skip)?.name
  if (node) await cluster.cordon(node, true)
  try {
    await page.goto('/')
    const alerts = section(page, 'alerts')
    await expect(alerts).toHaveAttribute('data-state', 'ready', { timeout: 30_000 })
    const object = alerts.locator('[data-testid=home-item-object][data-peek]').first()
    await expect(object).toBeVisible({ timeout: 60_000 })
    const peek = (await object.getAttribute('data-peek'))!
    await object.click()
    await expect(page).toHaveURL(new RegExp(`#/\\?peek=${encodeURIComponent(peek).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`))
    await expect(page.locator('[data-peek-pane] [role=dialog]')).toBeVisible()
    await expect(page.getByTestId('home')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page).toHaveURL(/#\/$/)
    await expect(page.getByTestId('home-strip')).toBeVisible()
  } finally {
    if (node) await cluster.cordon(node, false)
  }
  if (node) await expect.poll(async () => healthyWorkers(await snapshot(request)).some((r) => r.name === node), { timeout: 45_000 }).toBe(true)
})

// MX-70: the home page's anomalies say Active or Past, as the Anomalies
// page's State does; the server's answer, with its anomalies the API's
// contract: an active one first, then a past one rated high.
test('the home page tags each anomaly Active or Past (MX-70)', async ({ page }) => {
  const at = new Date().toISOString()
  await page.route(/\/api\/v1\/home\?attention=1$/, async (route) => {
    const body = (await (await route.fetch()).json()) as { attention?: Record<string, unknown> }
    body.attention = {
      ...body.attention,
      anomalies: {
        state: 'ready',
        count: 2,
        by: { high: 1, medium: 1 },
        items: [
          { cluster: 'local', id: 'e2e-active', ref: 'A-401', type: 'anomaly', level: 'medium', tone: 'warn', text: 'Active connections flat at 200', at },
          { cluster: 'local', id: 'e2e-past', ref: 'A-402', type: 'anomaly', level: 'high', tone: 'warn', text: 'Memory at its ceiling of 8 GiB', at, past: true },
        ],
      },
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
  })
  await page.goto('/')
  const anomalies = section(page, 'anomalies')
  await expect(anomalies.getByTestId('home-item')).toHaveCount(2, { timeout: 30_000 })
  await expect(anomalies.getByTestId('home-item-phase')).toHaveText(['Active', 'Past'])
  await expect(section(page, 'alerts').getByTestId('home-item-phase')).toHaveCount(0)
  expect(await violations(page)).toEqual([])
})

test('each cluster’s page has its card, with the figures the Nodes tab has (MX-59)', async ({ page, request }) => {
  await page.goto('/#/cluster')
  const card = page.locator('[data-testid=home-card][data-cluster=local]')
  await expect(card).toBeVisible({ timeout: 30_000 })
  await expect(card.getByTestId('home-health')).toHaveText(/Healthy|Warnings|Needs attention/)
  const nodes = nodeRows(await snapshot(request))
  // A cordoned node is ready too.
  const ready = nodes.filter((n) => n.status === 'Ready' || n.status === 'Cordoned').length
  await expect(card.getByTestId('home-nodes')).toContainText(`${ready}/${nodes.length}`)
  await expect(card.getByTestId('home-pods')).toHaveText(/^\d+\/\d+Pods ready$/)
  await expect(card.getByTestId('home-alerts')).toHaveText(/^\d+Alerts?$/)
  await expect(card.getByTestId('home-storage')).toHaveText(/^\d+\/\d+Claims bound$/)
  await expect(card.getByTestId('home-cpu-text')).toContainText(/ of [\d.]+ vCPU requested \(/)
  await expect(card.getByTestId('home-memory-text')).toContainText(/requested \(/)
  await expect(card.getByTestId('home-podroom-text')).toContainText(/^\d+ of \d+/)
  // On its own page it does not link to it.
  await expect(card.getByRole('link', { name: 'See its connection' })).toHaveCount(0)
  // Its alerts' figure leads into Observability › Alerts with this cluster chosen (MX-34).
  await expect(card.getByTestId('home-alerts')).toHaveAttribute('href', '#/observability/alerts?cluster=local')
  await card.getByTestId('home-alerts').click()
  await expect(page).toHaveURL(/#\/observability\/alerts\?cluster=local$/)
  await expect(page.getByTestId('alert-cluster-filter')).toHaveValue('local')
})

test('a SuperAdmin adds and edits clusters on Administration › Clusters (MX-59)', async ({ page }) => {
  await page.goto('/#/admin/clusters')
  await expect(page.locator('[data-admin-page=clusters]')).toHaveAttribute('aria-current', 'page')
  const row = page.locator('[data-testid=admin-cluster][data-cluster=local]')
  await expect(row).toBeVisible()
  await expect(row.getByTestId('admin-cluster-state')).toHaveText('Connected', { timeout: 30_000 })
  // The console's own cluster keeps the short form, as every address of it does.
  await expect(row.getByTestId('admin-cluster-page')).toHaveAttribute('href', '#/cluster')
  // Add opens an empty editor over the page, which stays.
  await page.getByTestId('home-add').click()
  const editor = page.getByTestId('cluster-editor')
  await expect(editor).toBeVisible()
  await expect(editor.getByTestId('cluster-name')).toHaveValue('')
  await page.keyboard.press('Escape')
  await expect(editor).toHaveCount(0)
  await expect(page).toHaveURL(/#\/admin\/clusters$/)
  // Edit opens this connection's.
  await row.getByTestId('home-edit').click()
  await expect(editor).toBeVisible()
  await expect(editor.getByTestId('cluster-name')).not.toHaveValue('')
  await page.keyboard.press('Escape')
  await expect(editor).toHaveCount(0)
  await expect(page).toHaveURL(/#\/admin\/clusters$/)
})

test('someone who may not change clusters reads them on Administration › Clusters, with no Add or Edit (MX-59)', async ({ browser, request }) => {
  const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
  test.skip(me.mode === 'none', 'sign-in is off on this console')
  const page = await signInAs(browser, E2E_VIEWER, E2E_PASSWORD)
  try {
    await page.goto('/#/admin/clusters')
    await expect(page.locator('[data-testid=admin-cluster][data-cluster=local]')).toBeVisible({ timeout: 30_000 })
    await expect(page.getByTestId('admin-refusal')).toHaveCount(0)
    await expect(page.getByTestId('home-add')).toHaveCount(0)
    await expect(page.getByTestId('home-edit')).toHaveCount(0)
    // Home leaves out what their role does not open.
    await page.goto('/#/')
    await expect(section(page, 'alerts')).toBeVisible({ timeout: 30_000 })
    await expect(section(page, 'proposals')).toHaveCount(0)
    // Today's spend: the agents' is a SuperAdmin's, never theirs; the jobs'
    // shows to whoever may read AIOps › Jobs: a SuperViewer may (kind's
    // viewer), the simulator's viewer, of no role, may not.
    if ((await page.request.get('/api/v1/jobs')).ok()) {
      await expect(section(page, 'spend')).toBeVisible()
      const home = (await (await page.request.get('/api/v1/home?attention=1')).json()) as { attention?: { spend?: { aiUSD?: number; jobsUSD?: number } } }
      expect(home.attention?.spend?.aiUSD).toBeUndefined()
      expect(home.attention?.spend?.jobsUSD).toBeDefined()
    } else {
      await expect(section(page, 'spend')).toHaveCount(0)
    }
    await expect(page.getByTestId('home-setup')).toHaveCount(0)
  } finally {
    await page.context().close()
  }
})

for (const theme of ['light', 'dark'] as const) {
  test(`the home page and Administration › Clusters meet WCAG 2.2 AA in the ${theme} theme (MX-59)`, async ({ page }) => {
    await page.addInitScript((t) => window.localStorage.setItem('221b.theme', JSON.stringify(t)), theme)
    await page.goto('/')
    await expect(page.locator('.rk')).toHaveAttribute('data-theme', theme)
    await expect(section(page, 'alerts')).toBeVisible({ timeout: 30_000 })
    expect(await violations(page)).toEqual([])
    await page.goto('/#/admin/clusters')
    await expect(page.locator('[data-testid=admin-cluster][data-cluster=local]')).toBeVisible()
    expect(await violations(page)).toEqual([])
  })
}

test('a link with no tab opens the cluster on its first tab', async ({ page }) => {
  await page.goto('/#/c/local')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await expect(page.locator('[data-tab=nodes]')).toHaveAttribute('aria-current', 'page')
})

test('the home page needs a session, like every other page', async ({ browser }) => {
  const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } })
  for (const path of ['/api/v1/home', '/api/v1/home?attention=1']) {
    const res = await ctx.request.get(path)
    expect([401, 403]).toContain(res.status())
  }
  await ctx.close()
})
