// Secret editing (Phase 10, SE-02 to SE-05): an Admin replaces a key blind
// and makes a Secret, each approved in Watson and written as whoever
// approves it (owner-45); with secrets.reveal off (the
// default here) no value comes back, and the planted value stays planted.
import { approveCard, askedCard } from './cards'
import { cluster, inKind, PLANTED } from './cluster'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'

test.describe.configure({ mode: 'serial' })

test('an Admin replaces a value blind and, once its card is approved, the cluster changes; revealing is off (SE-02, SE-03, owner-45)', async ({ page, request }) => {
  test.skip(inKind, 'the simulator keeps the planted Secret')
  const secret = await cluster.plantedSecret()
  const cfg = await (await request.get('/api/v1/secrets/config')).json()
  expect(cfg).toEqual({ read: true, reveal: false, edit: true })
  await page.goto(`/#/namespaces/${secret.namespace}?kinds=Secret`)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.locator(`[data-object="Secret/${secret.name}"]`).click()
  const drawer = page.getByTestId('object-panel')
  await expect(drawer.getByTestId('keys-note')).toContainText('never their values')
  await expect(drawer.getByTestId('keys-note')).toContainText('Revealing is off')
  await expect(drawer.getByTestId('secret-reveal-token')).toHaveCount(0)
  await drawer.getByTestId('secret-edit').click()
  await drawer.getByTestId('secret-replace-token').click()
  await drawer.getByTestId('secret-draft-token').fill('changed-by-e2e')
  await drawer.getByTestId('secret-save').click()
  await expect(drawer.getByTestId('secret-edit')).toBeVisible({ timeout: 10_000 })
  try {
    // Nothing is written before its card is approved; the card names the
    // key, says when the value goes, and never shows it.
    const summary = `edit Secret ${secret.namespace}/${secret.name}`
    const card = askedCard(page, summary)
    await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 30_000 })
    await expect(card.getByTestId('watson-impact')).toContainText('Changes 1 key: token.')
    await expect(card.getByTestId('watson-holds')).toContainText('must then be entered again')
    await expect(card.getByTestId('watson-dryrun')).toContainText('configured (server dry run)')
    await expect(card.getByTestId('watson-edit')).toHaveCount(0)
    const before = (await (await request.get(`${SIM}/api/v1/namespaces/${secret.namespace}/secrets/${secret.name}`)).json()) as { data: Record<string, string> }
    expect(before.data.token).toBe(Buffer.from(PLANTED).toString('base64'))
    expect(await page.getByTestId('watson').textContent()).not.toContain('changed-by-e2e')
    expect(await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain('changed-by-e2e')
    await approveCard(page, summary)
    expect(await page.getByTestId('watson').textContent()).not.toContain('changed-by-e2e')
    const live = (await (await request.get(`${SIM}/api/v1/namespaces/${secret.namespace}/secrets/${secret.name}`)).json()) as { data: Record<string, string> }
    expect(live.data.token).toBe(Buffer.from('changed-by-e2e').toString('base64'))
    // No value comes back while revealing is off, and the drawer shows none.
    const refused = await request.get(`/api/v1/secrets/${secret.namespace}/${secret.name}/value?key=token`)
    expect(refused.status()).toBe(403)
    expect(await refused.text()).not.toContain('changed-by-e2e')
    expect(await drawer.textContent()).not.toContain('changed-by-e2e')
    const log = await cluster.serverLog()
    expect(log).not.toContain('changed-by-e2e')
    const audit = JSON.stringify(await cluster.auditLog())
    expect(audit).toContain('secret.update')
    expect(audit).not.toContain('changed-by-e2e')
  } finally {
    // The planted value goes back, for the leak test that follows.
    const live = (await (await request.get(`${SIM}/api/v1/namespaces/${secret.namespace}/secrets/${secret.name}`)).json()) as { data: Record<string, string> }
    live.data.token = Buffer.from(PLANTED).toString('base64')
    const back = await request.put(`${SIM}/api/v1/namespaces/${secret.namespace}/secrets/${secret.name}`, { data: live })
    expect(back.status()).toBe(200)
    await secret.cleanup()
  }
})

test('New Secret… makes a Secret with its keys (SE-05)', async ({ page, request }) => {
  test.skip(inKind, 'the simulator serves Secret writes')
  await page.goto('/#/namespaces/default?kinds=Secret')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.getByTestId('secret-new').click()
  const dlg = page.getByTestId('secret-dialog')
  await dlg.getByTestId('secret-new-name').fill('e2e-made')
  await dlg.getByTestId('secret-new-key-0').fill('username')
  await dlg.getByTestId('secret-new-value-0').fill('una')
  await dlg.getByTestId('secret-create').click()
  await expect(dlg).toHaveCount(0)
  try {
    const card = askedCard(page, 'create Secret default/e2e-made')
    await expect(card.getByTestId('watson-impact')).toContainText('Adds 1 key: username.', { timeout: 30_000 })
    expect((await request.get(`${SIM}/api/v1/namespaces/default/secrets/e2e-made`)).status()).toBe(404)
    await approveCard(page, 'create Secret default/e2e-made')
    const row = page.locator('[data-object="Secret/e2e-made"]')
    await expect(row).toBeVisible({ timeout: 15_000 })
    await expect(row).toContainText('username (3 B)')
  } finally {
    await request.delete(`${SIM}/api/v1/namespaces/default/secrets/e2e-made`)
  }
})

test('New namespace… asks Watson, which makes it once its card is approved (NS-01, owner-45)', async ({ page, request }) => {
  test.skip(inKind, 'the simulator serves namespace writes')
  await page.goto('/#/namespaces')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.getByTestId('namespace-new').click()
  const dlg = page.getByTestId('namespace-dialog')
  await dlg.getByTestId('namespace-new-name').fill('e2e-made-ns')
  await dlg.getByTestId('namespace-new-labels').fill('team=e2e')
  await dlg.getByTestId('namespace-create').click()
  await expect(dlg).toHaveCount(0)
  try {
    // Sherlock may be off here: the card shows in Watson all the same, and
    // nothing is made before it is approved.
    const card = askedCard(page, 'create namespace e2e-made-ns')
    await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 30_000 })
    await expect(card.getByTestId('watson-dryrun')).toContainText('created (server dry run)')
    await expect(card.getByTestId('watson-edit')).toHaveCount(0)
    expect((await request.get(`${SIM}/api/v1/namespaces/e2e-made-ns`)).status()).toBe(404)
    await approveCard(page, 'create namespace e2e-made-ns')
    // The simulator pushes no watch event for this write; the object is there.
    const made = await request.get(`${SIM}/api/v1/namespaces/e2e-made-ns`)
    expect(made.status()).toBe(200)
    expect(((await made.json()) as { metadata: { labels?: Record<string, string> } }).metadata.labels?.team).toBe('e2e')
    const audit = JSON.stringify(await cluster.auditLog())
    expect(audit).toContain('namespace.create')
  } finally {
    await request.delete(`${SIM}/api/v1/namespaces/e2e-made-ns`)
  }
})

test('Delete namespace… hands the deletion to Watson, approved there (NS-02)', async ({ page, request }) => {
  test.skip(inKind, 'the simulator serves namespace writes')
  await page.request.put('/api/v1/sherlock/config', { data: { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }, headers: SAME })
  const made = await request.post(`${SIM}/api/v1/namespaces`, { data: { apiVersion: 'v1', kind: 'Namespace', metadata: { name: 'e2e-doomed' } } })
  expect([201, 409]).toContain(made.status())
  try {
    await page.goto('/#/namespaces/e2e-doomed')
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    await page.getByTestId('tools-namespace-e2e-doomed').click()
    await page.getByTestId('namespace-tool-delete').click()
    const confirm = page.getByTestId('confirm')
    await expect(confirm).toContainText('Delete namespace e2e-doomed')
    await confirm.getByTestId('confirm-ok').click()
    const card = page.getByTestId('watson').locator('[data-testid=watson-card]').filter({ hasText: 'kubectl delete namespace e2e-doomed' }).first()
    await expect(card).toContainText('Deletes namespace e2e-doomed and everything in it', { timeout: 30_000 })
    await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 30_000 })
    await card.getByTestId('watson-approve').click()
    await expect.poll(async () => (await request.get(`${SIM}/api/v1/namespaces/e2e-doomed`)).status(), { timeout: 30_000 }).toBe(404)
  } finally {
    await request.delete(`${SIM}/api/v1/namespaces/e2e-doomed`)
    await page.request.put('/api/v1/sherlock/config', { data: { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }, headers: SAME })
  }
})

test('a Secret’s Delete… hands its deletion to Watson, approved there', async ({ page, request }) => {
  test.skip(inKind, 'the simulator serves Secret writes')
  await page.request.put('/api/v1/sherlock/config', { data: { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }, headers: SAME })
  const name = `e2e-doomed-${Date.now()}`
  const made = await request.post(`${SIM}/api/v1/namespaces/default/secrets`, {
    data: { apiVersion: 'v1', kind: 'Secret', metadata: { name, namespace: 'default' }, type: 'Opaque', data: { a: Buffer.from('gone-soon').toString('base64') } },
  })
  expect([200, 201]).toContain(made.status())
  try {
    await page.goto('/#/namespaces/default?kinds=Secret')
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    await page.locator(`[data-object="Secret/${name}"]`).click()
    const drawer = page.getByTestId('object-panel')
    await drawer.getByTestId('secret-delete').click()
    const confirm = page.getByTestId('confirm')
    await expect(confirm).toContainText(`Delete Secret default/${name}`)
    await expect(confirm).toContainText('1 key go for good')
    await confirm.getByTestId('confirm-ok').click()
    const card = page
      .getByTestId('watson')
      .locator('[data-testid=watson-card]')
      .filter({ hasText: `kubectl delete secret ${name}` })
      .first()
    await expect(card).toContainText(`Deletes Secret default/${name} and its 1 key`, { timeout: 30_000 })
    await expect(card).not.toContainText('gone-soon')
    await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 30_000 })
    await card.getByTestId('watson-approve').click()
    await expect.poll(async () => (await request.get(`${SIM}/api/v1/namespaces/default/secrets/${name}`)).status(), { timeout: 30_000 }).toBe(404)
  } finally {
    await request.delete(`${SIM}/api/v1/namespaces/default/secrets/${name}`)
    await page.request.put('/api/v1/sherlock/config', { data: { clusters: {}, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }, headers: SAME })
  }
})
