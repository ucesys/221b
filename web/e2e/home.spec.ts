// Home (docs/home.md): the landing page, reached from the logo, with one
// row for each problem, ending in the one step this person may take, and
// the clusters. Each cluster's card with its
// figures is on its connection page; adding and editing clusters is
// Administration › Clusters'.
import AxeBuilder from '@axe-core/playwright'
import type { APIRequestContext, Page } from '@playwright/test'
import { expect, test } from './test'
import type { AlertCovers } from '../src/api/casework'
import { cluster, consoleNode, healthyWorkers, inKind, nodeRows, podCrashing, podRows, snapshot } from './cluster'
import { E2E_DEV, E2E_PASSWORD, E2E_VIEWER, signInAs } from './accounts'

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

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const HOME = /\/api\/v1\/home\?attention=1(&|$)/
const rows = (page: Page) => page.getByTestId('home-row')

interface Row {
  key: string
  title: string
  objects: { kind: string; namespace?: string; name: string }[]
  counts: { alerts?: number }
  step: { do: string; alerts?: { key: string }[] }
}
interface Attention {
  problems: Row[]
  unread: { what: string }[]
  total: number
}

async function attentionOf(request: APIRequestContext): Promise<Attention> {
  const res = await request.get('/api/v1/home?attention=1')
  expect(res.status(), await res.text()).toBe(200)
  return ((await res.json()) as { attention: Attention }).attention
}

/** Closes the open cases that cover an alert, so it starts with none. */
async function closeCovering(request: APIRequestContext, key: string, object: string) {
  const covers = (await (await request.get('/api/v1/aiops/alert-cases?cluster=local')).json()) as AlertCovers
  const ids = new Set([...(covers.alerts[key] ?? []), ...(covers.objects[object.toLowerCase()] ?? [])].map((c) => c.id))
  for (const id of ids) await request.post(`/api/v1/aiops/cases/${id}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
}

test('the console opens on the home page, headed by what needs attention, with the clusters (HM-12)', async ({ page, request }) => {
  await page.goto('/')
  await expect(page.getByTestId('home')).toBeVisible()
  await expect(page).toHaveTitle(/^Home · 221B/)
  await expect(page.getByTestId('home-headline')).toHaveText(/^(\d+ urgent problems?( on production|, \d+ on production)?|\d+ things? needs? attention|All quiet|Nothing found, but not everything could be read)$/, { timeout: 30_000 })
  await expect(page.getByTestId('home-newline')).toHaveText(/ in the last 24 hours\.$| since you were last here, .*\.$/)
  const a = await attentionOf(request)
  await expect(page.getByTestId('home-count')).toHaveText(String(a.total))
  const now = page.locator('[data-testid=home-now][data-cluster=local]')
  await expect(now).toHaveAttribute('data-health', /^(ok|warn|err)$/)
  // A cluster opens on its first tab: Nodes, since Alerts moved.
  await now.getByTestId('home-now-link').click()
  await expect(page).toHaveURL(/#\/nodes$/)

  // The logo leads back home from any tab; #/home is the same page.
  await page.goto('/#/pods')
  await expect(page.getByTestId('home')).toHaveCount(0)
  await page.getByTestId('home-link').click()
  await expect(page).toHaveURL(/#\/$/)
  await expect(page.getByTestId('home')).toBeVisible()
  await expect(page.getByTestId('home-link')).toHaveAttribute('aria-current', 'page')
  await page.goto('/#/home')
  await expect(page.getByTestId('home-needs')).toBeVisible()
})

test('a node that stops reporting is one row with the pods on it, and its object opens over Home (HM-01)', async ({ page, request }) => {
  test.setTimeout(inKind ? 300_000 : 120_000)
  const skip = await consoleNode()
  const node = healthyWorkers(await snapshot(request)).find((r) => r.name !== skip)!.name
  await cluster.stopKubelet(node)
  try {
    const mine = async () => (await attentionOf(request)).problems.filter((p) => p.objects.some((o) => o.kind === 'Node' && o.name === node))
    await expect.poll(async () => (await mine())[0]?.counts.alerts ?? 0, { timeout: inKind ? 180_000 : 60_000 }).toBeGreaterThan(1)
    expect(await mine()).toHaveLength(1)
    // No pod of that node has a row of its own.
    await page.goto('/')
    const row = rows(page).filter({ has: page.getByTestId('home-row-object').filter({ hasText: `Node ${node}` }) })
    if (await page.getByTestId('home-more').isVisible()) await page.getByTestId('home-more').click()
    await expect(row).toHaveCount(1, { timeout: 30_000 })
    await expect(row.getByTestId('home-row-meta')).toContainText(/\d+ alerts/)
    await row.getByTestId('home-row-object').filter({ hasText: node }).click()
    await expect(page).toHaveURL(new RegExp(`#/\\?peek=node%3A${node}$`))
    await expect(page.locator('[data-peek-pane] [role=dialog]')).toBeVisible()
    await expect(page.getByTestId('home')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page).toHaveURL(/#\/$/)
    await expect(row).toBeVisible()
  } finally {
    await cluster.startKubelet(node)
    const covers = (await (await request.get('/api/v1/aiops/alert-cases?cluster=local')).json()) as AlertCovers
    for (const c of covers.alerts[`node:${node}`] ?? []) await request.post(`/api/v1/aiops/cases/${c.id}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
  }
  await expect.poll(async () => healthyWorkers(await snapshot(request)).some((r) => r.name === node), { timeout: 90_000 }).toBe(true)
})

test('Take it opens a case from the alert and gives it to the person, and the row stays open (HM-14)', async ({ page, request }) => {
  test.setTimeout(inKind ? 300_000 : 120_000)
  let pod: string
  let cleanup = async () => {}
  if (inKind) {
    const crash = await cluster.crashLoop(await consoleNode())
    pod = crash.pod
    cleanup = crash.cleanup
    await expect.poll(() => podCrashing(pod), { timeout: 120_000, intervals: [1000] }).toBe(true)
  } else pod = podRows(await snapshot(request, ['pods'])).find((p) => p.status === 'CrashLoopBackOff')!.key
  const [ns, name] = pod.split('/') as [string, string]
  const key = `pod:${pod}`
  try {
    await closeCovering(request, key, `${ns}/Pod/${name}`)
    let at: Row | undefined
    await expect.poll(async () => (at = (await attentionOf(request)).problems.find((p) => p.step.do === 'take' && p.step.alerts?.some((x) => x.key === key)))?.key ?? '', { timeout: 60_000 }).not.toBe('')
    await page.goto('/')
    const row = page.locator(`[data-testid=home-row][data-key=${JSON.stringify(at!.key)}]`)
    await expect(page.getByTestId('home-needs')).toBeVisible({ timeout: 30_000 })
    if (await page.getByTestId('home-more').isVisible()) await page.getByTestId('home-more').click()
    const title = row.getByTestId('home-row-title')
    if ((await title.getAttribute('aria-expanded')) === 'false') await title.click()
    await expect(row.getByTestId('home-step')).toHaveText('Take it')
    await row.getByTestId('home-step').click()
    const link = row.getByTestId('home-row-case').first()
    await expect(link).toHaveText(/^C-\d+$/, { timeout: 20_000 })
    const id = (await link.textContent())!
    await expect(title).toHaveAttribute('aria-expanded', 'true')
    await expect(row.getByTestId('home-row-meta')).toContainText('yours')
    await expect(row.getByTestId('home-step')).toHaveText(`Open ${id}`)
    const made = (await (await request.get(`/api/v1/aiops/cases/${id}`)).json()) as { assignee?: { id: string } }
    const me = (await (await request.get('/api/v1/me')).json()) as { user?: { username: string } }
    if (me.user?.username) expect(made.assignee?.id).toBe(me.user.username)
    // It opens over Home, which stays.
    await link.click()
    await expect(page.getByTestId('case-drawer')).toContainText(id)
    await expect(page.getByTestId('home')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('case-drawer')).toHaveCount(0)
  } finally {
    await closeCovering(request, key, `${ns}/Pod/${name}`)
    await cleanup()
  }
})

test('a refresh closes no row, moves no focus and scrolls nothing, and reads a case once (HM-13, HM-15)', async ({ page }) => {
  const at = new Date(Date.now() - 3_600_000).toISOString()
  const row = (key: string, severity: string, title: string, more: object = {}) => ({
    key,
    severity,
    title,
    lead: 'alert',
    cluster: 'local',
    clusterName: 'sim',
    env: 'other',
    objects: [{ kind: 'Pod', namespace: 'web', name: 'e2e-shop' }],
    counts: { alerts: 1 },
    began: at,
    step: { do: 'open', kind: 'alert', id: key, why: 'No case yet' },
    moments: [{ at, kind: 'alert', severity, text: title }],
    ...more,
  })
  const kase = row('case/C-4001', 'medium', 'e2e: a case', { lead: 'case', ref: 'C-4001', cases: [{ id: 'C-4001', number: 4001, priority: 2 }], step: { do: 'open', kind: 'case', id: 'case/C-4001', ref: 'C-4001', why: 'Nobody has it' } })
  const list = [...Array.from({ length: 7 }, (_, i) => row(`alert/local/e2e-${i}`, 'medium', `e2e row ${i}`)), kase]
  let answers = 0
  let cases = 0
  await page.route(HOME, async (route) => {
    const body = (await (await route.fetch()).json()) as { attention: object }
    // A new urgent row comes above with the third answer.
    if (++answers === 3) list.unshift(row('alert/local/e2e-new', 'high', 'e2e: the new one'))
    body.attention = { ...body.attention, problems: list, total: list.length, urgent: answers >= 3 ? 1 : 0, production: 0, unread: [] }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
  })
  await page.route(/\/api\/v1\/aiops\/cases\/4001$/, async (route) => {
    cases++
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ id: 'C-4001', number: 4001, title: 'e2e: a case', created: at, proposals: [], messages: [], analysis: { at, cause: 'e2e: the cause', confidence: 'likely', fix: { summary: 'e2e: the fix' } } }),
    })
  })
  // Every 15 s, made quicker.
  await page.clock.install()
  await page.goto('/')
  await expect(rows(page)).toHaveCount(8, { timeout: 30_000 })
  await expect(rows(page).first().getByTestId('home-row-title')).toHaveAttribute('aria-expanded', 'true')
  expect(cases).toBe(0)
  const mine = page.locator('[data-testid=home-row][data-key="case/C-4001"]')
  await mine.getByTestId('home-row-title').click()
  await expect(mine.getByTestId('home-facts')).toContainText('e2e: the cause')
  await expect(mine.getByTestId('home-facts')).toContainText('Troubleshooter, likely')
  await mine.getByRole('link', { name: 'See its Timeline' }).focus()
  const top = await page.evaluate(() => window.scrollY)
  for (let i = 0; i < 3; i++) {
    const was = answers
    await page.clock.runFor(15_500)
    await expect.poll(() => answers).toBeGreaterThan(was)
  }
  await expect(rows(page)).toHaveCount(9)
  await expect(rows(page).first()).toContainText('e2e: the new one')
  await expect(rows(page).first().getByTestId('home-row-title')).toHaveAttribute('aria-expanded', 'false')
  await expect(mine.getByTestId('home-row-title')).toHaveAttribute('aria-expanded', 'true')
  await expect(mine.getByRole('link', { name: 'See its Timeline' })).toBeFocused()
  await expect(page.getByTestId('home-said')).toHaveText('New: e2e: the new one')
  expect(cases).toBe(1)
  // The page did not move what the person looks at: the browser may anchor
  // the scroll to it, and nothing else scrolls.
  const moved = (await page.evaluate(() => window.scrollY)) - top
  expect(moved).toBeGreaterThanOrEqual(0)
  expect(await violations(page)).toEqual([])
})

test('one cluster has a line for each namespace with an alert, drawn from the history, which opens the Timeline there (HM-18, HM-21)', async ({ page }) => {
  test.setTimeout(90_000)
  await page.goto('/')
  const day = page.getByTestId('home-day')
  await expect(day).toBeVisible({ timeout: 30_000 })
  // The simulator's crash-looping pod is in the history at the recorder's
  // second look, 30 seconds after the console started.
  const failing = day
    .getByTestId('home-line')
    .filter({ has: page.locator('[data-bar=e]') })
    .first()
  await expect
    .poll(
      async () => {
        await page.reload()
        await expect(day.getByTestId('home-line').first()).toBeVisible({ timeout: 20_000 })
        return failing.count()
      },
      { timeout: 60_000, intervals: [1000, 5000] },
    )
    .toBe(1)
  const bars = failing.getByTestId('home-line-day')
  await expect(bars).toHaveAttribute('data-bars', /^[ewo-]{47}e$/)
  await expect(bars.locator('[data-bar]')).toHaveCount(48)
  await expect(page.getByTestId('home-rest')).toContainText('healthy, and nothing changed')
  const box = (await bars.boundingBox())!
  await bars.click({ position: { x: box.width / 2, y: 8 } })
  await expect(page).toHaveURL(/#\/observability\/timeline\?cluster=local&from=/)
  const q = new URLSearchParams(page.url().split('?')[1])
  const mid = (Date.parse(q.get('from')!) + Date.parse(q.get('to')!)) / 2
  // Half way along the line is 12 hours before its end.
  expect(Math.abs(Date.now() - mid - 12 * 3_600_000)).toBeLessThan(45 * 60_000)
})

test('a quiet day has what there is time for, and is not called quiet while something is not read (HM-25)', async ({ page, request, browserName }) => {
  const title = `Quiet day, ${browserName}`
  const made = await request.post('/api/v1/aiops/cases', { headers: SAME, data: { title, priority: 3, cluster: 'local' } })
  expect(made.status(), await made.text()).toBe(201)
  const c = (await made.json()) as { id: string; number: number }
  // The simulator has a pod that crash-loops, so the quiet is made here, of an answer of the console's.
  let unread: { what: string; why: string }[] = []
  await page.route(HOME, async (route) => {
    const res = await route.fetch()
    const body = (await res.json()) as { attention: Record<string, unknown> }
    const quiet = { cases: [{ id: c.id, number: c.number, title, priority: 3, cluster: 'local', created: new Date(Date.now() - 4 * 86_400_000).toISOString() }], images: [] }
    body.attention = { ...body.attention, problems: [], total: 0, more: 0, urgent: 0, production: 0, unread, quiet }
    await route.fulfill({ response: res, json: body })
  })
  try {
    await page.goto('/')
    await expect(page.getByTestId('home-headline')).toHaveText('All quiet')
    await expect(page.getByTestId('home-needs')).toHaveCount(0)
    const kase = page.getByTestId('home-quiet-case')
    await expect(kase).toContainText('opened 4 days ago')
    expect(await violations(page)).toEqual([])
    await kase.getByRole('link', { name: `Open ${c.id}` }).click()
    await expect(page).toHaveURL(/peek=case/)
    await expect(page.getByTestId('home')).toBeVisible()

    unread = [{ what: 'cases', why: 'the database does not answer' }]
    await page.goto('/#/pods')
    await page.goto('/')
    await expect(page.getByTestId('home-headline')).toHaveText('Nothing found, but not everything could be read')
    await expect(page.getByTestId('home-quiet')).toHaveCount(0)
    await expect(page.getByTestId('home-unread')).toContainText('the database does not answer')
  } finally {
    await request.post(`/api/v1/aiops/cases/${c.id}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
  }
})

test('the field at the top asks about the top bar’s cluster, a row about its own, and neither shows without Sherlock (HM-26)', async ({ page, request, browserName }) => {
  test.setTimeout(90_000)
  await page.goto('/')
  await expect(page.getByTestId('home-row').first()).toBeVisible({ timeout: 30_000 })
  await expect(page.getByTestId('home-ask')).toHaveCount(0)
  await expect(page.getByTestId('home-row-ask')).toHaveCount(0)

  const other = await cluster.other()
  const id = `home-ask-${browserName}`
  const title = `Asked about on ${id}`
  await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  const added = await request.post('/api/v1/clusters', {
    data: { name: id, env: 'production', description: 'Ask Sherlock on Home', server: other.server, ca: other.ca, caPem: other.caPem, auth: 'token', token: other.token, mode: 'read' },
    headers: SAME,
  })
  expect(added.status(), await added.text()).toBe(201)
  const config = { clusters: { local: true, [id]: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
  let kase = ''
  try {
    expect((await request.put('/api/v1/sherlock/key', { headers: SAME, data: { key: 'sk-ant-e2e-fake-key-0123456789' } })).status()).toBe(200)
    expect((await request.put('/api/v1/sherlock/config', { headers: SAME, data: config })).status()).toBe(200)
    const made = await request.post('/api/v1/aiops/cases', { headers: SAME, data: { title, priority: 1, cluster: id } })
    expect(made.status(), await made.text()).toBe(201)
    kase = ((await made.json()) as { id: string }).id

    await page.reload()
    const field = page.getByTestId('home-ask')
    await expect(field).toBeVisible({ timeout: 20_000 })
    await field.fill('Which pods restart?')
    await field.press('Enter')
    await expect(page.getByTestId('sherlock-question').last()).toHaveText('Which pods restart?', { timeout: 15_000 })
    await expect(page.getByTestId('sherlock-answer').last()).toHaveAttribute('data-status', /done|failed/, { timeout: 30_000 })
    await expect(page).not.toHaveURL(new RegExp(`/c/${id}/`))

    const row = rows(page).filter({ hasText: title })
    // The first row is open when the page opens.
    if ((await row.getByTestId('home-row-title').getAttribute('aria-expanded')) !== 'true') await row.getByTestId('home-row-title').click()
    await row.getByTestId('home-row-ask').click()
    // The top bar goes to the row's cluster, where the conversation is, and Home stays.
    await expect(page).toHaveURL(new RegExp(`#/c/${id}/home`))
    await expect(page.getByTestId('home')).toBeVisible()
    await expect(page.getByTestId('sherlock-question')).toHaveCount(1, { timeout: 15_000 })
    await expect(page.getByTestId('sherlock-question')).toContainText('likely cause of this problem')
    await expect(field).toHaveAccessibleName(`Ask Sherlock about ${id}`)
  } finally {
    if (kase) await request.post(`/api/v1/aiops/cases/${kase}/close`, { headers: SAME, data: { outcome: 'noAction', explanation: 'e2e: done' } })
    await request.put('/api/v1/sherlock/config', { headers: SAME, data: { ...config, clusters: {} } })
    await request.delete('/api/v1/sherlock/key', { headers: SAME })
    await request.delete(`/api/v1/clusters/${id}`, { headers: SAME })
  }
})

test('someone who may list the pods of one namespace has their apps there, and nothing of the others (HM-27)', async ({ browser }) => {
  test.skip(inKind, 'the simulator can let the dev account list one namespace')
  await cluster.onlyDev(['web'])
  const dev = await signInAs(browser, E2E_DEV)
  try {
    await dev.goto('/')
    const day = dev.getByTestId('home-day')
    await expect(day).toContainText('Your apps', { timeout: 30_000 })
    await expect(day.getByTestId('home-line').first()).toBeVisible({ timeout: 20_000 })
    await expect(dev.getByTestId('home-needs').or(dev.getByTestId('home-quiet')).first()).toBeVisible()
    await expect(dev.getByTestId('home-agents')).toHaveCount(0)
    await expect(dev.getByTestId('home-now')).toHaveCount(0)
    for (const res of ['/api/v1/home?attention=1', '/api/v1/home/day?by=apps']) {
      const body = await (await dev.context().request.get(res)).text()
      expect(body).not.toContain('"namespace":"analytics"')
      expect(body).not.toContain('"namespace":"storage"')
    }
    // Each has a cell with its version, and its bars open the Timeline.
    const cells = day.getByTestId('home-cell')
    await expect(cells.first()).toHaveAttribute('data-tone', /^(ok|warn|err)$/)
    await expect(cells.first()).toHaveAttribute('title', /namespace web$/)
    expect(await violations(dev)).toEqual([])
    await day.getByTestId('home-line').first().getByRole('rowheader').getByRole('link').click()
    await expect(dev).toHaveURL(/#\/(helm\/web\/|namespaces\/web|.*peek=)/)

    await dev.setViewportSize({ width: 390, height: 844 })
    await dev.goto('/')
    await expect(day.getByTestId('home-cell').first()).toBeVisible({ timeout: 20_000 })
    expect(await dev.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
    await dev.screenshot({ path: 'test-results/home-apps.png', fullPage: true })
  } finally {
    await dev.context().close()
    await cluster.limitDev()
  }
})

test('Home at 390 pixels has no sideways scroll, and works by keyboard (HM-16)', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/')
  await expect(page.getByTestId('home-needs')).toBeVisible({ timeout: 30_000 })
  const title = page.getByTestId('home-row-title').first()
  await title.focus()
  const was = await title.getAttribute('aria-expanded')
  await page.keyboard.press('Enter')
  await expect(title).toHaveAttribute('aria-expanded', was === 'true' ? 'false' : 'true')
  await page.keyboard.press('Space')
  await expect(title).toHaveAttribute('aria-expanded', was!)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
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
    // Home offers them no deed: who only reads opens things, and no more.
    await page.goto('/#/')
    await expect(page.getByTestId('home-needs')).toBeVisible({ timeout: 30_000 })
    for (const step of await page.getByTestId('home-step').all()) await expect(step).toHaveAttribute('data-do', 'open')
    await expect(page.getByTestId('home-needs')).not.toContainText('approval')
  } finally {
    await page.context().close()
  }
})

for (const theme of ['light', 'dark'] as const) {
  test(`the home page and Administration › Clusters meet WCAG 2.2 AA in the ${theme} theme (MX-59)`, async ({ page }) => {
    await page.addInitScript((t) => window.localStorage.setItem('221b.theme', JSON.stringify(t)), theme)
    await page.goto('/')
    await expect(page.locator('.rk')).toHaveAttribute('data-theme', theme)
    await expect(page.getByTestId('home-needs')).toBeVisible({ timeout: 30_000 })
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
