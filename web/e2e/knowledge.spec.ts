// Mycroft's knowledge (Phase 12, KN-01 to KN-18): Administration › AI › Knowledge
// lists the sources and keeps the wiki in the console's database until
// another store is chosen (DB-96), saying so;
// a source names a credential of Administration › Credentials (0.12.1, CR-11),
// whose token never comes back from any endpoint; the
// webhook refuses a call without its token; and Administration › AI › Issues has no
// Confluence publisher or API tokens any more (0.12.1). AIOps › Library (Phase 12, wave 5, MY-01
// to MY-10): its sub-tabs and addresses, the Wiki in the default store
// (never loading for good), and, since MY-11, adding in Administration › AI ›
// Knowledge's Uploaded documents section (0.12.1) with a store (the
// simulator's fake S3 bucket): a note under Notes and a CSV document under
// Documents, listed in AIOps › Library › Sources, and removed again. An S3
// bucket's item is excluded in Library › Sources and included again. A source's Test is in its dialog, with the values as typed (KN-26). A page's own actions (KN-23, KN-24): This is outdated…
// sends a correction, and a page retired by one person and approved by
// another leaves the agents' index, then comes back the same way.
import { createHash, createHmac } from 'node:crypto'
import type { Page } from '@playwright/test'
import { E2E_ADMIN2, signInAs } from './accounts'
import { expect, test } from './test'
import { cluster, inKind } from './cluster'

const TOKEN = 'e2e-confluence-read-token-7f3a'
const SAME_ORIGIN = { 'Sec-Fetch-Site': 'same-origin' }

/** Adds a credential through the API, for a source to name; its id. */
async function credential(page: Page, data: Record<string, unknown>): Promise<string> {
  const r = await page.request.post('/api/v1/credentials', { data, headers: SAME_ORIGIN })
  expect(r.status(), await r.text()).toBe(201)
  return ((await r.json()) as { id: string }).id
}

test('Administration › AI › Knowledge takes a source whose token never comes back, and keeps the wiki in the database by default', async ({ page }) => {
  await page.goto('/#/admin/ai/knowledge')
  const section = page.getByTestId('knowledge-section')
  await expect(section).toBeVisible({ timeout: 20_000 })
  await expect(section.locator('[data-testid=knowledge-source][data-source=console]')).toBeVisible()
  // The uploads are not a source to sync again (0.12.1): no row, but the Uploaded documents section.
  await expect(section.locator('[data-testid=knowledge-source][data-source=documents]')).toHaveCount(0)
  await expect(section.locator('[data-testid=knowledge-source][data-source=added]')).toHaveCount(0)
  await expect(section.getByTestId('uploads-section')).toBeVisible()
  // The fixes proven in cases, there from the start, offered by the
  // housekeeping for a runbook (KN-34).
  await expect(section.locator('[data-testid=knowledge-source][data-source=fixes]')).toContainText('offered by the housekeeping for a runbook')
  // The database store is the default (DB-96), and says so.
  await expect(page.getByTestId('knowledge-database-store')).toContainText('The wiki is kept in the console’s database')
  await expect(page.getByTestId('knowledge-store-database')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByTestId('knowledge-no-store')).toHaveCount(0)

  const credId = await credential(page, { name: 'E2E Confluence', kind: 'token', endpoint: 'https://e2e.atlassian.net', sendAs: { method: 'basic', username: 'e2e@example.com' }, secret: { token: TOKEN } })
  await page.getByTestId('knowledge-add').click()
  const drawer = page.getByTestId('knowledge-source-drawer')
  await drawer.getByTestId('knowledge-source-name').fill('E2E space')
  await drawer.getByTestId('knowledge-source-url').fill('https://e2e.atlassian.net')
  await drawer.getByTestId('knowledge-source-space').fill('E2E')
  // No token of its own: the one credential that covers the site is preselected.
  await expect(drawer.getByTestId('knowledge-source-token')).toHaveCount(0)
  await expect(drawer.getByTestId('knowledge-source-credential-select')).toHaveValue(credId)
  await drawer.getByTestId('knowledge-source-save').click()
  const row = section.locator('[data-testid=knowledge-source][data-source=e2e-space]')
  await expect(row).toContainText('credential E2E Confluence')
  for (const path of ['/api/v1/knowledge/settings', '/api/v1/knowledge/status']) {
    const body = await page.evaluate(async (p) => (await fetch(p)).text(), path)
    expect(body).not.toContain(TOKEN)
  }
  await expect.poll(async () => (await cluster.auditLog()).some((r) => r.action === 'knowledge.source'), { timeout: 15_000 }).toBe(true)
  expect(JSON.stringify(await cluster.auditLog())).not.toContain(TOKEN)

  // The webhook wants its token, not a session.
  const hook = await page.request.post('/api/v1/knowledge/hook/wiki', { data: {} })
  expect(hook.status()).toBe(401)

  // Removed again, for the other tests, and its credential with it.
  await row.getByText('Edit…').click()
  await page.getByTestId('knowledge-source-remove').click()
  await expect(row).toHaveCount(0)
  expect((await page.request.delete(`/api/v1/credentials/${credId}`, { headers: SAME_ORIGIN })).status()).toBe(204)

  // Administration › AI › Issues: no Confluence publisher and no API tokens since 0.12.1.
  await page.locator('[data-testid=settings-section][data-section=issues]').click()
  await expect(page.getByTestId('issue-settings')).toContainText('issues.reportURL')
  await expect(page.getByTestId('confluence-settings')).toHaveCount(0)
  await expect(page.getByTestId('issue-tokens')).toHaveCount(0)
})

// A live source (0.12.1, KN-39): added with its address and a credential
// whose bearer token never comes back; listed as Live, with no Wiki sync job.
// Administration › Settings › Repositories (0.12.1, RP-03): a git source picks a git
// repository of the list, keeps its own branch and directory, and the
// repository says it uses it; it is not removed while it does.
test('Administration › AI › Knowledge takes a git source from a repository of Administration › Settings › Repositories', async ({ page }) => {
  await page.goto('/#/admin/ai/knowledge')
  const listed = await page.request.put('/api/v1/helm-repositories/e2e-handbook', { data: { kind: 'git', url: 'https://git.e2e.invalid/ops/handbook', defaultBranch: 'trunk' }, headers: SAME_ORIGIN })
  expect(listed.status(), await listed.text()).toBe(200)
  try {
    await page.getByTestId('knowledge-add').click()
    const drawer = page.getByTestId('knowledge-source-drawer')
    await drawer.getByTestId('knowledge-source-kind').selectOption('git')
    await drawer.getByTestId('knowledge-source-name').fill('E2E handbook')
    // No address or credential of its own: the repository's.
    await expect(drawer.getByTestId('knowledge-source-url')).toHaveCount(0)
    await expect(drawer.getByTestId('knowledge-source-credential')).toHaveCount(0)
    await drawer.getByTestId('knowledge-source-repository-select').selectOption('e2e-handbook')
    await drawer.getByTestId('knowledge-source-save').click()
    const row = page.locator('[data-testid=knowledge-source][data-source=e2e-handbook]')
    await expect(row.getByTestId('knowledge-source-git-line')).toContainText('e2e-handbook · https://git.e2e.invalid/ops/handbook')
    await expect(row.getByTestId('knowledge-source-git-line')).toContainText('@ trunk')
    const repos = await (await page.request.get('/api/v1/helm-repositories', { headers: SAME_ORIGIN })).json()
    expect((repos as { repositories: { name: string; usedBy: string[] }[] }).repositories.find((r) => r.name === 'e2e-handbook')?.usedBy).toEqual(['knowledge source E2E handbook'])
    expect((await page.request.delete('/api/v1/helm-repositories/e2e-handbook', { headers: SAME_ORIGIN })).status()).toBe(409)
  } finally {
    await page.request.delete('/api/v1/knowledge/sources/e2e-handbook', { headers: SAME_ORIGIN })
    await page.request.delete('/api/v1/helm-repositories/e2e-handbook', { headers: SAME_ORIGIN })
  }
})

test('Administration › AI › Knowledge takes a live source, listed as Live, never read into the wiki', async ({ page }) => {
  const LIVE_TOKEN = 'e2e-live-bearer-token-5c1d'
  await page.goto('/#/admin/ai/knowledge')
  const section = page.getByTestId('knowledge-section')
  await expect(section).toBeVisible({ timeout: 20_000 })
  const credId = await credential(page, { name: 'E2E status page', kind: 'token', endpoint: 'https://status.e2e.example.com', secret: { token: LIVE_TOKEN } })
  await page.getByTestId('knowledge-add').click()
  const drawer = page.getByTestId('knowledge-source-drawer')
  await drawer.getByTestId('knowledge-source-mode-select').selectOption('live')
  await drawer.getByTestId('knowledge-source-name').fill('E2E known problems')
  await drawer.getByTestId('knowledge-live-url').fill('https://status.e2e.example.com/known')
  await expect(drawer.getByTestId('knowledge-source-credential-select')).toHaveValue(credId)
  await drawer.getByTestId('knowledge-source-save').click()
  const row = section.locator('[data-testid=knowledge-source][data-source=e2e-known-problems]')
  await expect(row.getByTestId('knowledge-source-mode')).toHaveText('Live')
  await expect(row.getByTestId('knowledge-source-state')).toHaveText('Looked up when asked')
  await expect(row.getByTestId('knowledge-source-job')).toHaveCount(0)
  await expect(row).toContainText('credential E2E status page')
  const body = await page.evaluate(async () => (await fetch('/api/v1/knowledge/settings')).text())
  expect(body).not.toContain(LIVE_TOKEN)
  await row.getByText('Edit…').click()
  await page.getByTestId('knowledge-source-remove').click()
  await expect(row).toHaveCount(0)
  expect((await page.request.delete(`/api/v1/credentials/${credId}`, { headers: SAME_ORIGIN })).status()).toBe(204)
})

// --- Library tab (Mycroft’s until 0.15.0; Phase 12, wave 5) ---

const SIM = process.env.E2E_SIM_URL ?? 'http://127.0.0.1:7443'

test('AIOps › Library has Wiki, Known issues and Exceptions (no RCAs: an RCA is part of its case); the Wiki is kept in the database by default', async ({ page }) => {
  await page.goto('/#/aiops/library')
  const tab = page.getByTestId('mycroft-tab')
  await expect(tab).toBeVisible({ timeout: 20_000 })
  await expect(page.getByTestId('mycroft-sub-wiki')).toHaveAttribute('aria-pressed', 'true')
  // The bug of the deployed console: loading for good. The wiki is
  // kept in the database by default (DB-96): no banner
  // asks for a store, and Add is open.
  await expect(page.getByTestId('knowledge-pages').locator('[data-loading]')).toHaveCount(0, { timeout: 15_000 })
  await expect(page.getByTestId('wiki-no-store')).toHaveCount(0)
  // Add is in Administration › AI › Knowledge only (MY-11): the Wiki has no Add view.
  await expect(page.getByTestId('knowledge-view-add')).toHaveCount(0)
  // Sources is a sub-tab of its own (0.12.1); the Wiki has no Sources view.
  await expect(page.getByTestId('knowledge-view-sources')).toHaveCount(0)
  await page.getByTestId('mycroft-sub-sources').click()
  await expect(page).toHaveURL(/#\/aiops\/library\/sources$/)
  await expect(page.getByTestId('sources-table')).toBeVisible({ timeout: 20_000 })
  // The old address opens the Sources sub-tab (the router maps it; the address stays as typed).
  await page.goto('/#/aiops/library/wiki/sources')
  await expect(page.getByTestId('mycroft-sub-sources')).toHaveAttribute('aria-pressed', 'true')
  await page.goto('/#/aiops/library')

  for (const [sub, url, view] of [
    ['known', /#\/aiops\/library\/known$/, 'known-tab'],
    ['exceptions', /#\/aiops\/library\/exceptions$/, 'knowledge-exceptions'],
    ['wiki', /#\/aiops\/library\/wiki$/, 'knowledge-tab'],
  ] as const) {
    await page.getByTestId(`mycroft-sub-${sub}`).click()
    await expect(page).toHaveURL(url)
    await expect(page.getByTestId(`mycroft-sub-${sub}`)).toHaveAttribute('aria-pressed', 'true')
    if (sub !== 'known') await expect(page.getByTestId(view)).toBeVisible()
  }
  await expect(page.getByTestId('mycroft-sub-rcas')).toHaveCount(0)
  // The old addresses open the new places. Library › RCAs' old addresses, and the wiki's before it, open the Inbox showing all, closed cases too: past RCAs are found by searching them.
  for (const old of ['/#/cases/mycroft/rcas', '/#/cases/mycroft/rcas/RCA-1', '/#/cases/knowledge/rcas/RCA-1']) {
    await page.goto(old)
    await expect(page.getByTestId('inbox-show-all')).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByTestId('mycroft-tab')).toHaveCount(0)
  }
  await page.goto('/#/cases/knowledge/exceptions/EX-999')
  await expect(page.getByTestId('mycroft-sub-exceptions')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByTestId('knowledge-exceptions')).toContainText('There is no exception EX-999.')
  await page.goto('/#/cases/knowledge/drafts')
  await expect(page.getByTestId('mycroft-sub-wiki')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByTestId('knowledge-view-drafts')).toHaveAttribute('aria-pressed', 'true')
  // The Add view's old address opens Administration › AI › Knowledge's Uploaded documents section (MY-11, 0.12.1).
  await page.goto('/#/cases/mycroft/wiki/add')
  await expect(page.getByTestId('uploads-section').getByTestId('uploads-note-open')).toBeVisible({ timeout: 20_000 })
  await expect(page.getByTestId('knowledge-section')).toBeVisible()
  await expect(page.getByTestId('uploads-refused')).toHaveCount(0)
})

test('Administration › AI › Knowledge › Uploaded documents with a store: a note under Notes and a CSV under Documents become sources the wiki quotes, listed in Library › Sources, and are removed', async ({ page }) => {
  test.skip(inKind, 'the fake S3 bucket is the simulator’s')
  test.setTimeout(120_000)
  await page.goto('/#/admin/ai/knowledge/added')
  const card = page.getByTestId('uploads-section')
  await expect(card.getByTestId('uploads-note-open')).toBeVisible({ timeout: 20_000 })
  const api = (path: string, method = 'GET', body?: unknown) =>
    page.evaluate(
      async ([p, m, b]) => {
        const r = await fetch(p as string, { method: m as string, headers: { 'Content-Type': 'application/json' }, body: b === undefined ? undefined : JSON.stringify(b) })
        return { status: r.status, body: await r.text() }
      },
      [path, method, body] as const,
    )
  // Mycroft reads them: an item is read once Mycroft was given it (a
  // batch not sent is read again at the next run), so Sherlock is on.
  const SHERLOCK = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
  expect((await api('/api/v1/sherlock/key', 'PUT', { key: 'sk-ant-e2e-fake-key-0123456789' })).status).toBe(200)
  expect((await api('/api/v1/sherlock/config', 'PUT', SHERLOCK)).status).toBe(200)
  // The wiki is kept in the simulator's bucket for this test.
  const store = { kind: 's3', endpoint: SIM, region: 'us-east-1', bucket: 'sim-wiki', prefix: 'e2e/', pathStyle: true, credentials: 'keys' }
  const saved = await api('/api/v1/knowledge/store', 'PUT', { store, keys: { accessKeyId: 'sim-access-key', secretAccessKey: 'sim-secret-key' } })
  expect(saved.status, saved.body).toBe(200)
  const row = (title: string) => card.getByTestId('uploads-row').filter({ hasText: title })
  try {
    await page.reload()
    await expect(card.getByTestId('uploads-note-open')).toBeVisible({ timeout: 20_000 })
    await expect(card.getByTestId('uploads-refused')).toHaveCount(0, { timeout: 15_000 })

    // A note, with a password that never reaches the wiki: listed under Notes.
    await card.getByTestId('uploads-tab-notes').click()
    await card.getByTestId('uploads-note-open').click()
    await card.getByTestId('uploads-note-title').fill('E2E zephyr backups')
    await card.getByTestId('uploads-note-text').fill('The zephyr backups run nightly on nas-7 and are kept for 30 days.\n\npassword=e2e-hunter2-secret-value')
    await card.getByTestId('uploads-note-submit').click()
    await expect(row('E2E zephyr backups')).toBeVisible({ timeout: 15_000 })

    // A CSV document, listed under Documents and not under Notes.
    await card.getByTestId('uploads-tab-documents').click()
    await card.getByTestId('uploads-file').setInputFiles({ name: 'e2e-quokka-hosts.csv', mimeType: 'text/csv', buffer: Buffer.from('host,address,role\nquokka-1,10.9.0.1,cache\n') })
    await expect(row('e2e-quokka-hosts.csv')).toBeVisible({ timeout: 15_000 })
    await expect(row('E2E zephyr backups')).toHaveCount(0)

    // Both are read, and their rows say so.
    await expect
      .poll(
        async () => {
          const u = JSON.parse((await api('/api/v1/knowledge/uploads')).body) as { items: { title: string; state: string }[] }
          return u.items.filter((a) => a.state === 'read' && /zephyr|quokka/.test(a.title)).length
        },
        { timeout: 60_000 },
      )
      .toBe(2)
    await page.reload()
    await card.getByTestId('uploads-tab-notes').click()
    await expect(row('E2E zephyr backups').getByTestId('uploads-state')).toHaveAttribute('data-state', 'read')

    // AIOps › Library › Sources lists Added in Mycroft as a source of uploaded
    // documents (one row a source, KN-50); opened, it lists them; the search quotes them.
    await page.goto('/#/aiops/library/sources')
    const added = page.locator('[data-testid=sources-row][data-id="added"]')
    await expect(added.getByTestId('sources-row-kind')).toHaveText('Uploaded documents', { timeout: 20_000 })
    await expect(page.getByTestId('sources-item')).toHaveCount(0)
    await added.getByTestId('sources-row-open').click()
    await expect(page).toHaveURL(/#\/aiops\/library\/sources\/added$/)
    const items = page.getByTestId('sources-item')
    await expect(items.filter({ hasText: 'E2E zephyr backups' })).toBeVisible({ timeout: 20_000 })
    await expect(items.filter({ hasText: 'e2e-quokka-hosts.csv' })).toBeVisible()
    await page.getByTestId('mycroft-search').fill('zephyr nightly')
    await expect(page.getByTestId('mycroft-search-results')).toContainText('E2E zephyr backups')
    await page.getByTestId('mycroft-search').fill('quokka cache')
    await expect(page.getByTestId('mycroft-search-results')).toContainText('quokka-1 | 10.9.0.1 | cache')
    await page.getByTestId('mycroft-search').fill('')
    const search = await api('/api/v1/knowledge/search?q=zephyr')
    expect(search.body).not.toContain('e2e-hunter2-secret-value')
    await expect.poll(async () => (await cluster.auditLog()).some((r) => r.action === 'knowledge.add'), { timeout: 15_000 }).toBe(true)
    expect(JSON.stringify(await cluster.auditLog())).not.toContain('e2e-hunter2-secret-value')

    // Write a page from it (KN-59): the answer comes at once (202), Mycroft
    // drafting in the background, and the item's drawer follows the draft
    // until it is done (web-api-out-3).
    await expect.poll(async () => (JSON.parse((await api('/api/v1/knowledge/status')).body) as { running?: boolean }).running ?? false, { timeout: 60_000 }).toBe(false)
    await items.filter({ hasText: 'E2E zephyr backups' }).getByTestId('sources-item-open').click()
    const drawer = page.getByTestId('sources-item-drawer')
    const asked = page.waitForResponse((r) => r.url().endsWith('/api/v1/knowledge/items/page') && r.request().method() === 'POST')
    await drawer.getByTestId('sources-item-write-page').click()
    expect((await asked).status()).toBe(202)
    const written = drawer.getByTestId('sources-item-write-result')
    await expect(written).toHaveAttribute('data-state', 'done', { timeout: 60_000 })
    await expect(written).toContainText(/wait for review|nothing to add/)

    // Removed again, item by item, in Administration › AI › Knowledge: final, and said so.
    await page.goto('/#/admin/ai/knowledge/added')
    for (const [tab, title] of [
      ['notes', 'E2E zephyr backups'],
      ['documents', 'e2e-quokka-hosts.csv'],
    ] as const) {
      await card.getByTestId(`uploads-tab-${tab}`).click()
      await row(title).getByTestId('uploads-remove').click()
      await expect(page.getByTestId('uploads-remove-dialog')).toContainText('This is final')
      await page.getByTestId('confirm-ok').click()
      await expect(card.getByTestId('source-impact')).toContainText(`“${title}” was removed`)
      await expect(row(title)).toHaveCount(0)
    }
  } finally {
    // Mycroft's drafts, if it wrote any, are rejected, and the wiki is
    // kept in the default store again, for the other tests.
    const drafts = JSON.parse((await api('/api/v1/knowledge/drafts')).body) as { runs?: { id: string }[] }
    for (const r of drafts.runs ?? []) await api(`/api/v1/knowledge/drafts/${r.id}/reject`, 'POST', { comment: 'e2e' })
    const back = await api('/api/v1/knowledge/store', 'PUT', { store: { kind: '' }, keys: {} })
    expect(back.status, back.body).toBe(200)
    await api('/api/v1/sherlock/config', 'PUT', { ...SHERLOCK, clusters: {} })
  }
})

// --- A wiki page's own actions (KN-23, KN-24) ---

/**
 * Puts an object in the simulator's fake bucket as a person would, outside
 * the console: a PUT signed with AWS Signature Version 4 (the fake checks
 * it), with the bucket's test key (MY-10).
 */
async function putSimObject(key: string, body: string): Promise<void> {
  const url = new URL(`${SIM}/sim-wiki/${key}`)
  const sha = (s: string) => createHash('sha256').update(s).digest('hex')
  const hmac = (k: string | Buffer, s: string) => createHmac('sha256', k).update(s).digest()
  const amzDate = new Date()
    .toISOString()
    .replace(/[-:]/g, '')
    .replace(/\.\d{3}/, '')
  const day = amzDate.slice(0, 8)
  const payload = sha(body)
  const headers: Record<string, string> = { 'content-type': 'text/markdown', host: url.host, 'x-amz-content-sha256': payload, 'x-amz-date': amzDate }
  const names = Object.keys(headers).sort()
  const canonical = ['PUT', url.pathname, '', names.map((n) => `${n}:${headers[n]}\n`).join(''), names.join(';'), payload].join('\n')
  const scope = `${day}/us-east-1/s3/aws4_request`
  const toSign = `AWS4-HMAC-SHA256\n${amzDate}\n${scope}\n${sha(canonical)}`
  let k = hmac('AWS4sim-secret-key', day)
  for (const part of ['us-east-1', 's3', 'aws4_request']) k = hmac(k, part)
  const sig = createHmac('sha256', k).update(toSign).digest('hex')
  // Host is signed but set by fetch itself, from the address.
  const sent = Object.fromEntries(Object.entries(headers).filter(([n]) => n !== 'host'))
  const r = await fetch(url, { method: 'PUT', body, headers: { ...sent, authorization: `AWS4-HMAC-SHA256 Credential=sim-access-key/${scope}, SignedHeaders=${names.join(';')}, Signature=${sig}` } })
  expect(r.status, await r.text()).toBe(200)
}

test('a wiki page: This is outdated… sends a correction; Retire page asked by one person and approved by another takes it out of the index, and Make active again brings it back', async ({ page, browser }) => {
  test.skip(inKind, 'the fake S3 bucket is the simulator’s')
  test.setTimeout(150_000)
  const stamp = Date.now().toString(36)
  const prefix = `e2e-retire-${stamp}/`
  const path = `pages/system/e2e-wombat-${stamp}.md`
  const word = `wombat${stamp}`
  // An approved page, written straight into the bucket as a person would.
  await putSimObject(prefix + path, `---\ntitle: E2E ${word} backups\nkind: system\n---\n\n# E2E ${word} backups\n\nThe ${word} backups are kept 30 days on nas-1.\n`)
  await page.goto('/#/aiops/library/wiki')
  await expect(page.getByTestId('knowledge-tab')).toBeVisible({ timeout: 20_000 })
  const api = (p: string, method = 'GET', body?: unknown, on = page) =>
    on.evaluate(
      async ([u, m, b]) => {
        const r = await fetch(u as string, { method: m as string, headers: { 'Content-Type': 'application/json' }, body: b === undefined ? undefined : JSON.stringify(b) })
        return { status: r.status, body: await r.text() }
      },
      [p, method, body] as const,
    )
  const store = { kind: 's3', endpoint: SIM, region: 'us-east-1', bucket: 'sim-wiki', prefix, pathStyle: true, credentials: 'keys' }
  const saved = await api('/api/v1/knowledge/store', 'PUT', { store, keys: { accessKeyId: 'sim-access-key', secretAccessKey: 'sim-secret-key' } })
  expect(saved.status, saved.body).toBe(200)
  const other = await signInAs(browser, E2E_ADMIN2)
  try {
    await page.goto('/#/aiops/library/wiki/' + path)
    const view = page.getByTestId('knowledge-page')
    await expect(view).toContainText(`kept 30 days on nas-1`, { timeout: 15_000 })
    expect((await api(`/api/v1/knowledge/search?q=${word}`)).body).toContain(path)

    // This is outdated…: a correction of the page, kept as a note tied to it.
    await view.getByTestId('wiki-page-outdated').click()
    await page.getByTestId('wiki-outdated-text').fill(`The ${word} backups are kept 90 days now, on nas-2.`)
    await page.getByTestId('confirm-ok').click()
    await expect(page.getByTestId('confirm')).toHaveCount(0)
    await expect
      .poll(
        async () => {
          const w = JSON.parse((await api('/api/v1/knowledge/wiki')).body) as { added: { title: string; corrects?: string; by?: string }[] }
          return w.added.some((a) => a.corrects === path && a.title === `Correction to E2E ${word} backups`)
        },
        { timeout: 30_000 },
      )
      .toBe(true)

    // Retire page: asked here, refused to the one who asked (403), approved by a second person.
    await view.getByTestId('wiki-page-retire').click()
    await page.getByTestId('wiki-request-reason').fill('The NAS was replaced.')
    await page.getByTestId('confirm-ok').click()
    await expect(view.getByTestId('wiki-page-request')).toContainText('to retire this page: “The NAS was replaced.”')
    const asked = JSON.parse((await api('/api/v1/knowledge/requests')).body) as { requests: { id: string; path: string; mine: boolean }[] }
    const req = asked.requests.find((r) => r.path === path)!
    expect(req.mine).toBe(true)
    expect((await api(`/api/v1/knowledge/requests/${req.id}/approve`, 'POST', {})).status).toBe(403)
    await other.goto(`/#/aiops/inbox/knowledge/${req.id}`)
    const card = other.getByTestId('page-request')
    await expect(card).toContainText('The NAS was replaced.', { timeout: 20_000 })
    await card.getByTestId('page-request-approve').click()
    await expect(card.getByTestId('page-request-state')).toHaveText('Approved')

    // Retired: shown with why and who, under Retired; no longer found for the agents.
    await page.reload()
    await expect(view.getByTestId('wiki-page-retired')).toContainText('The NAS was replaced.', { timeout: 15_000 })
    await expect(view.getByTestId('wiki-page-retired')).toContainText('approved by')
    await page.getByTestId('knowledge-pages-retired').click()
    await expect(page.getByTestId('knowledge-retired')).toContainText(`E2E ${word} backups`)
    expect((await api(`/api/v1/knowledge/search?q=${word}&kind=page`)).body).not.toContain(path)
    await expect(view.getByTestId('wiki-page-outdated')).toHaveCount(0)

    // Make active again, the same way.
    await view.getByTestId('wiki-page-activate').click()
    await page.getByTestId('wiki-request-reason').fill('The NAS is back.')
    await page.getByTestId('confirm-ok').click()
    await expect(view.getByTestId('wiki-page-request')).toContainText('to make this page active again')
    const again = (JSON.parse((await api('/api/v1/knowledge/requests')).body) as { requests: { id: string; path: string }[] }).requests.find((r) => r.path === path)!
    const approved = await api(`/api/v1/knowledge/requests/${again.id}/approve`, 'POST', {}, other)
    expect(approved.status, approved.body).toBe(200)
    await page.reload()
    await expect(view).toContainText('kept 30 days on nas-1', { timeout: 15_000 })
    await expect(view.getByTestId('wiki-page-retired')).toHaveCount(0)
    expect((await api(`/api/v1/knowledge/search?q=${word}&kind=page`)).body).toContain(path)

    await expect
      .poll(
        async () => {
          const actions = (await cluster.auditLog()).map((r) => r.action)
          return ['knowledge.outdated', 'knowledge.retire.request', 'knowledge.retire', 'knowledge.activate'].every((a) => actions.includes(a))
        },
        { timeout: 15_000 },
      )
      .toBe(true)
    expect(JSON.stringify(await cluster.auditLog())).not.toContain('kept 90 days now')
  } finally {
    await other.context().close()
    const reqs = JSON.parse((await api('/api/v1/knowledge/requests')).body) as { requests?: { id: string }[] }
    for (const r of reqs.requests ?? []) await api(`/api/v1/knowledge/requests/${r.id}/reject`, 'POST', { comment: 'e2e' })
    const drafts = JSON.parse((await api('/api/v1/knowledge/drafts')).body) as { runs?: { id: string }[] }
    for (const r of drafts.runs ?? []) await api(`/api/v1/knowledge/drafts/${r.id}/reject`, 'POST', { comment: 'e2e' })
    const back = await api('/api/v1/knowledge/store', 'PUT', { store: { kind: '' }, keys: {} })
    expect(back.status, back.body).toBe(200)
  }
})

// A bucket of documents (Phase 12, KN-25): the simulator's second fake
// bucket, sim-docs (MY-10), holds a Markdown runbook and a CSV under docs/
// and a picture Mycroft skips. Added in Administration › AI › Knowledge naming a
// credential of a read-only access key that never comes back, and tested. Its Wiki sync
// job (KN-28) is in AIOps › Jobs › Schedule, nightly, and read the bucket
// at once as a run of it: the fake model cut its answer to the batch of
// both documents (the runbook carries its mark), so the batch was split
// and each asked again (KN-27). Run now runs the job again. Settings
// starts no sync; its items are listed under Library › Wiki › Sources.
// Removing the source removes its job.
test('Administration › AI › Knowledge reads an S3 bucket of documents through its Wiki sync job in AIOps › Jobs', async ({ page }) => {
  test.skip(inKind, 'the fake S3 bucket is the simulator’s')
  test.setTimeout(180_000)
  const SECRET = 'sim-secret-key'
  // A source of its own for each attempt: what Mycroft read of a source
  // is kept when it is removed, and so are its runs, so one added again
  // under the same id has nothing new to read.
  const TAG = Date.now().toString(36)
  const NAME = `E2E docs bucket ${TAG}`
  const ID = `e2e-docs-bucket-${TAG}`
  const JOB = `wiki-sync-${ID}`
  const api = (path: string, method = 'GET', body?: unknown) =>
    page.evaluate(
      async ([p, m, b]) => {
        const r = await fetch(p as string, { method: m as string, headers: { 'Content-Type': 'application/json' }, body: b === undefined ? undefined : JSON.stringify(b) })
        return { status: r.status, body: await r.text() }
      },
      [path, method, body] as const,
    )
  type Brief = { id: string; status: string; trigger: { what: string } }
  const runs = async () => (JSON.parse((await api(`/api/v1/jobs/${JOB}/runs`)).body) as { runs?: Brief[] }).runs ?? []
  const sources = async () => (JSON.parse((await api('/api/v1/knowledge/settings')).body) as { settings: { sources: { id: string }[] } }).settings.sources.map((x) => x.id)
  // Mycroft writes the pages with the fake model, as the other specs give it.
  const SHERLOCK = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
  await page.goto('/#/nodes')
  expect((await api('/api/v1/sherlock/key', 'PUT', { key: 'sk-ant-e2e-fake-key-0123456789' })).status).toBe(200)
  expect((await api('/api/v1/sherlock/config', 'PUT', SHERLOCK)).status).toBe(200)
  // An attempt before this one may have stopped before its clean-up: the
  // source and the credential it left go. The audit log keeps its records
  // of the same items, so only what is new counts.
  for (const id of await sources()) if (id.startsWith('e2e-docs-bucket')) expect((await api(`/api/v1/knowledge/sources/${id}`, 'DELETE')).status).toBeLessThan(300)
  const kept = JSON.parse((await api('/api/v1/credentials')).body) as { credentials: { id: string; name: string }[] }
  for (const c of kept.credentials) if (c.name === 'E2E sim bucket key') expect((await api(`/api/v1/credentials/${c.id}`, 'DELETE')).status).toBeLessThan(300)
  const itemAudits = async () => (await cluster.auditLog()).filter((r) => JSON.stringify(r).includes('docs/backup-windows.csv')).length
  const itemAuditsBefore = await itemAudits()
  await page.goto('/#/admin/ai/knowledge')
  const section = page.getByTestId('knowledge-section')
  await expect(section).toBeVisible({ timeout: 20_000 })
  // No sync starts here: one line says where the syncs are.
  await expect(page.getByTestId('knowledge-sync')).toHaveCount(0)
  await expect(page.getByTestId('knowledge-jobs-line')).toHaveText('Each source is read by its Wiki sync job in AIOps › Jobs.')
  const credId = await credential(page, { name: 'E2E sim bucket key', kind: 'accesskey', endpoint: `${SIM}/sim-docs`, secret: { accessKeyId: 'sim-access-key', secretAccessKey: SECRET } })
  await page.getByTestId('knowledge-add').click()
  const drawer = page.getByTestId('knowledge-source-drawer')
  await drawer.getByTestId('knowledge-source-kind').selectOption('s3')
  await expect(drawer.getByTestId('knowledge-source-token')).toHaveCount(0)
  await expect(drawer.getByTestId('knowledge-source-secret')).toHaveCount(0)
  await drawer.getByTestId('knowledge-source-name').fill(NAME)
  await drawer.getByTestId('knowledge-source-bucket').fill('sim-docs')
  await drawer.getByTestId('knowledge-source-prefix').fill('docs/')
  await drawer.getByTestId('knowledge-source-region').fill('us-east-1')
  await drawer.getByTestId('knowledge-source-endpoint').fill(SIM)
  await drawer.getByTestId('knowledge-source-pathstyle').check()
  await expect(drawer.getByTestId('knowledge-source-credential-select')).toHaveValue(credId)

  // Test in the dialog, as typed, before saving (KN-26): the first keys and
  // what is skipped, kept until a field changes; an endpoint no credential
  // covers is said plainly, and nothing is sent there.
  const result = drawer.getByTestId('knowledge-source-test-result')
  const reached = 'Reached: 2 items, e.g. docs/backup-windows.csv, docs/runbooks/restart-the-wombat-cache.md. 1 skipped: 1 not a kind Mycroft reads (.png).'
  await drawer.getByTestId('knowledge-source-test').click()
  await expect(result).toHaveText(reached, { timeout: 35_000 })
  await expect(result).toHaveAttribute('data-state', 'ok')
  await drawer.getByTestId('knowledge-source-endpoint').fill('http://127.0.0.1:1')
  await expect(result).toHaveCount(0)
  await expect(drawer.getByTestId('knowledge-source-credential-hint')).toContainText('No credential covers this address')
  await drawer.getByTestId('knowledge-source-test').click()
  await expect(result).toContainText('access key', { timeout: 35_000 })
  await expect(result).toHaveAttribute('data-state', 'error')
  await drawer.getByTestId('knowledge-source-endpoint').fill(SIM)
  await expect(drawer.getByTestId('knowledge-source-credential-select')).toHaveValue(credId)
  // Test saved no source.
  expect(await sources()).not.toContain(ID)
  // Mycroft writes pages by itself only from a source of high trust
  // (KN-59), and the dialog has no trust: a source's is set apart, on its
  // row (KN-56, KN-57), after its first read. The API takes one with a
  // new source, so the save sends high and the first read drafts pages.
  const addRoute = '**/api/v1/knowledge/sources'
  await page.route(addRoute, async (route) => {
    const req = route.request()
    if (req.method() !== 'POST') return route.continue()
    const body = req.postDataJSON() as { source: Record<string, unknown> }
    await route.continue({ postData: JSON.stringify({ ...body, source: { ...body.source, trust: 'high' } }) })
  })
  await drawer.getByTestId('knowledge-source-save').click()
  const row = section.locator(`[data-testid=knowledge-source][data-source=${ID}]`)
  await expect(row).toBeVisible({ timeout: 20_000 })
  await page.unroute(addRoute)
  try {
    await expect(row.getByTestId('knowledge-source-creds')).toHaveText('credential E2E sim bucket key')
    await expect(row.getByTestId('knowledge-source-bucket-line')).toContainText('s3://sim-docs/docs/')
    await expect(row.getByTestId('knowledge-source-job')).toHaveAttribute('href', `#/aiops/jobs/${JOB}`)
    for (const path of ['/api/v1/knowledge/settings', '/api/v1/knowledge/status', '/api/v1/knowledge/wiki', `/api/v1/jobs/${JOB}`]) {
      expect((await api(path)).body).not.toContain(SECRET)
    }

    // Edit…: Test with the credential it names, whose secret never comes back.
    await expect(row.getByTestId('knowledge-source-test')).toHaveCount(0)
    await row.getByText('Edit…').click()
    await expect(drawer.getByTestId('knowledge-source-credential-select')).toHaveValue(credId)
    await drawer.getByTestId('knowledge-source-test').click()
    await expect(result).toHaveText(reached, { timeout: 35_000 })
    await drawer.getByRole('button', { name: 'Cancel' }).click()
    await expect(drawer).toHaveCount(0)

    // Added, it was read at once, as a run of its job.
    await expect.poll(async () => ((await runs()).length && (await runs()).every((r) => r.status !== 'running') ? (await runs())[0]!.status : ''), { timeout: 90_000 }).toBe('ok')
    const first = (await runs()).at(-1)!
    expect(first.trigger.what).toMatch(/^Source added by /)

    // Its job, in AIOps › Jobs › Schedule: Mycroft's, every night.
    await page.goto('/#/aiops/jobs')
    const job = page.locator(`[data-testid=job-row][data-job=${JOB}]`)
    await expect(job).toContainText(`Wiki sync: ${NAME}`, { timeout: 20_000 })
    // Its agent beside its name (I-5).
    await expect(job.getByTestId('job-agent')).toContainText('Mycroft')
    await expect(job).toContainText('Every day at 01:00')

    // The first read's run: what it read, the split batch, the drafts linked, no findings.
    await page.goto(`/#/aiops/jobs/runs/${first.id}`)
    const detail = page.getByTestId('run-detail')
    const fact = (label: string) => detail.locator(`[data-testid=run-fact][data-label="${label}"]`)
    await expect(fact('Items read')).toHaveText('2 changed items', { timeout: 20_000 })
    await expect(fact('Skipped')).toContainText('1 item: 1 not a kind Mycroft reads (.png)')
    await expect(fact('Source')).toHaveText(`${NAME} (S3 bucket)`)
    await expect(fact('Pages drafted').locator('a')).toHaveAttribute('href', /^#\/aiops\/inbox\/knowledge\/r-/)
    await expect(fact('Mycroft’s batches')).toContainText('1 cut and split in two')
    await expect(detail.getByTestId('run-report')).toContainText('split in two and asked again: its answer was cut at the most Mycroft may write')
    await expect(detail.getByTestId('run-routed')).toHaveCount(0)

    // Run now runs the job again: nothing changed since.
    await page.goto(`/#/aiops/jobs/${JOB}`)
    await page.getByTestId('job-run-now').click()
    await expect
      .poll(
        async () => {
          const r = await runs()
          return r.length >= 2 && r[0]!.status !== 'running' ? r[0]!.trigger.what : ''
        },
        { timeout: 90_000 },
      )
      .toMatch(/^Run now by /)
    await page.goto(`/#/aiops/jobs/runs/${(await runs())[0]!.id}`)
    await expect(fact('Items read')).toHaveText('0 changed items', { timeout: 20_000 })
    await expect(fact('Unchanged')).toHaveText('2 items')

    // Administration › AI › Knowledge counts it, and still starts no sync.
    await page.goto('/#/admin/ai/knowledge')
    await expect(row.getByTestId('knowledge-source-state')).toHaveText('Read · 2 items · 1 skipped', { timeout: 15_000 })
    await expect(page.getByTestId('knowledge-sync')).toHaveCount(0)
    await expect.poll(async () => (await cluster.auditLog()).some((r) => r.action === 'knowledge.source' && String(r.target) === ID), { timeout: 15_000 }).toBe(true)
    expect(JSON.stringify(await cluster.auditLog())).not.toContain(SECRET)

    // Library › Sources lists it as one row (KN-50): its kind, its items, on,
    // and its last Wiki sync (Run now, which read nothing changed); opened, it lists its items alone.
    await page.goto('/#/aiops/library/sources')
    await expect(page.getByTestId('mycroft-sources')).toBeVisible({ timeout: 20_000 })
    const source = page.locator(`[data-testid=sources-row][data-id="${ID}"]`)
    await expect(source.getByTestId('sources-row-kind')).toHaveText('S3 bucket', { timeout: 20_000 })
    await expect(source.getByTestId('sources-row-items')).toContainText(/^\d+ items/)
    await expect(source.getByTestId('sources-row-state')).toHaveText('On')
    await expect(source.getByTestId('sources-row-synced')).toContainText(' · nothing changed')
    await source.getByTestId('sources-row-open').click()
    await expect(page).toHaveURL(new RegExp(`#/aiops/library/sources/${ID}$`))
    await expect(page.getByTestId('sources-open-name')).toHaveText(NAME)
    const item = (key: string) => page.locator(`[data-testid=sources-item][data-id="${key}"]`)
    await expect(item('docs/backup-windows.csv')).toBeVisible({ timeout: 20_000 })
    await expect(item('docs/runbooks/restart-the-wombat-cache.md')).toBeVisible()
    await expect(page.locator('[data-testid=sources-item][data-source]:not([data-source="' + ID + '"])')).toHaveCount(0)
    await expect(item('docs/backup-windows.csv')).toContainText('S3 object')
    // Shown relative to the prefix docs/, the source's name leading (KN-49).
    await expect(item('docs/backup-windows.csv').getByTestId('sources-item-path')).toHaveText(`${NAME} › backup-windows.csv`)
    await expect(item('docs/runbooks/restart-the-wombat-cache.md').getByTestId('sources-item-path')).toHaveText(`${NAME} › runbooks/restart-the-wombat-cache.md`)

    // Excluded by a SuperAdmin, with a reason: its excerpts are emptied at once; listed under Excluded.
    // Directly under the prefix, nothing under it is offered: that is the whole source.
    await item('docs/backup-windows.csv').getByTestId('sources-item-exclude').click()
    await expect(page.getByTestId('sources-exclude-dialog')).toContainText(`${NAME} › backup-windows.csv`)
    await expect(page.getByTestId('sources-exclude-under')).toHaveCount(0)
    await page.getByTestId('sources-exclude-this').check()
    await page.getByTestId('sources-exclude-reason').fill('e2e: not needed')
    await page.getByTestId('confirm-ok').click()
    await expect(page.getByTestId('source-impact')).toBeVisible({ timeout: 15_000 })
    await page.getByTestId('sources-filter-state').selectOption('excluded')
    await expect(item('docs/backup-windows.csv').getByTestId('sources-item-state')).toHaveAttribute('data-state', 'excluded', { timeout: 15_000 })
    await expect(item('docs/backup-windows.csv')).toContainText('e2e: not needed')
    await expect(item('docs/runbooks/restart-the-wombat-cache.md')).toHaveCount(0)
    await expect.poll(async () => (await api('/api/v1/knowledge/search?q=backup+windows')).body, { timeout: 15_000 }).not.toContain('backup-windows.csv')
    expect((await api(`/api/v1/knowledge/settings`)).body).toContain('docs/backup-windows.csv')

    // Included again: it is read at the next sync, or Run now.
    await item('docs/backup-windows.csv').getByTestId('sources-item-include').click()
    await expect(page.getByTestId('sources-notice')).toContainText('next sync')
    await expect(item('docs/backup-windows.csv')).toHaveCount(0)
    await expect.poll(itemAudits, { timeout: 15_000 }).toBeGreaterThanOrEqual(itemAuditsBefore + 2)

    // The search quotes it, by its s3:// address.
    await page.getByTestId('mycroft-sub-wiki').click()
    await page.getByTestId('mycroft-search').fill('wombat cache rollout')
    await expect(page.getByTestId('mycroft-search-results')).toContainText('restart-the-wombat-cache.md')
    await expect(page.getByTestId('mycroft-search-results')).toContainText('rollout restart of deploy/wombat-cache')
  } finally {
    // Mycroft's drafts are rejected, and the source removed, for the other tests; its job goes with it.
    const drafts = JSON.parse((await api('/api/v1/knowledge/drafts')).body) as { runs?: { id: string }[] }
    for (const r of drafts.runs ?? []) await api(`/api/v1/knowledge/drafts/${r.id}/reject`, 'POST', { comment: 'e2e' })
    await api(`/api/v1/knowledge/sources/${ID}`, 'DELETE')
    await api(`/api/v1/credentials/${credId}`, 'DELETE')
  }
  expect((await api(`/api/v1/jobs/${JOB}`)).status).toBe(404)
  await api('/api/v1/sherlock/config', 'PUT', { ...SHERLOCK, clusters: {} })
})

// Library › Exceptions (build 14): New exception made by hand, shown with
// its Justification, Cluster by name, Object and Validation rule with what
// it means; turned off it is Inactive, saying by whom, and Make active
// again brings it back, refused while another active exception covers the
// same cluster, object and rule. The object is suggested as it is typed.
test('Library › Exceptions: New exception, Inactive with why, and Make active again (refused while another covers it)', async ({ page }) => {
  const SAME = { 'Sec-Fetch-Site': 'same-origin' }
  const stamp = Date.now().toString(36)
  const object = `e2e-${stamp}/Deployment/web`
  await page.goto('/#/aiops/library/exceptions')
  await expect(page.getByTestId('knowledge-exceptions')).toBeVisible({ timeout: 20_000 })
  const listed = (await (await page.request.get('/api/v1/aiops/exceptions')).json()) as { clusters?: { id: string; name: string }[] }
  const where = listed.clusters?.[0]
  expect(where, 'the console offers a cluster to New exception').toBeTruthy()

  await page.getByTestId('exceptions-new').click()
  const form = page.getByTestId('exception-new')
  await expect(form.getByTestId('exception-new-save')).toBeDisabled()
  await form.getByTestId('exception-new-cluster').selectOption(where!.id)
  await form.getByTestId('exception-new-object').fill(`deploy/e2e-${stamp}/web`)
  await form.getByTestId('exception-new-rule').fill('pod.root-user')
  await form.getByTestId('exception-new-reason').fill('The image needs root; tracked elsewhere.')
  await form.getByTestId('exception-new-save').click()
  await expect(form).toHaveCount(0)
  await expect(page).toHaveURL(/#\/aiops\/library\/exceptions\/EX-\d+$/)
  const first = decodeURIComponent(page.url().split('/').pop()!)
  const drawer = page.getByTestId('exception-drawer')
  await expect(drawer).toBeVisible()
  const details = drawer.getByTestId('exception-details')
  await expect(details).toContainText('Justification')
  await expect(details).toContainText('The image needs root; tracked elsewhere.')
  await expect(details.getByTestId('exception-cluster-name')).toHaveText(where!.name)
  await expect(details.getByTestId('exception-cluster-name')).toHaveAttribute('title', where!.id)
  await expect(details).toContainText(object)
  await expect(details.getByTestId('exception-rule')).toHaveText('pod.root-user · a container runs as root')
  await expect(details).not.toContainText('Accepted')

  // The same cluster, object and rule again: refused while it is active.
  const again = await page.request.post('/api/v1/aiops/exceptions', { headers: SAME, data: { cluster: where!.id, resource: object, check: 'pod.root-user', reason: 'again' } })
  expect(again.status()).toBe(409)

  // Turned off: Inactive, saying by whom; then made active again.
  await drawer.getByTestId('exception-drawer-remove').click()
  await page.getByTestId('confirm-ok').click()
  await expect(drawer.getByTestId('exception-drawer-inactive')).toContainText('turned off by')
  await expect(drawer.getByTestId('exception-drawer-state')).toHaveText('Inactive')
  await drawer.getByTestId('exception-drawer-reactivate').click()
  await page.getByTestId('confirm-ok').click()
  await expect(drawer.getByTestId('exception-drawer-state')).toHaveText('Active')
  const back = (await (await page.request.get(`/api/v1/aiops/exceptions/${first}`)).json()) as { state: string; removedBy?: string }
  expect(back.state).toBe('active')
  expect(back.removedBy).toBeUndefined()

  // Turned off again, and another made for the same: the first may not come back while the second covers it.
  expect((await page.request.delete(`/api/v1/aiops/exceptions/${first}`, { headers: SAME })).status()).toBeLessThan(300)
  const second = await page.request.post('/api/v1/aiops/exceptions', { headers: SAME, data: { cluster: where!.id, resource: object, check: 'pod.root-user', reason: 'A second one.' } })
  expect(second.status()).toBe(201)
  const secondId = ((await second.json()) as { id: string }).id
  // Changed behind the page's back: read again.
  await page.goto(`/#/aiops/library/exceptions/${first}`)
  await page.reload()
  await page.getByTestId('exception-drawer').getByTestId('exception-drawer-reactivate').click()
  await page.getByTestId('confirm-ok').click()
  await expect(page.getByTestId('confirm')).toContainText(`${secondId} already covers`)
  await page.getByTestId('confirm').getByRole('button', { name: 'Cancel' }).click()
  expect((await page.request.delete(`/api/v1/aiops/exceptions/${secondId}`, { headers: SAME })).status()).toBeLessThan(300)

  // The object is suggested as it is typed: an object of the cluster
  // (Kubernetes' own ClusterRoleBinding, in the simulator and in kind),
  // shown with its kind, picked from the list, is the exception's object.
  await page.goto('/#/aiops/library/exceptions')
  await expect(page.getByTestId('knowledge-exceptions')).toBeVisible({ timeout: 20_000 })
  await page.getByTestId('exceptions-new').click()
  const pickForm = page.getByTestId('exception-new')
  await pickForm.getByTestId('exception-new-cluster').selectOption(where!.id)
  const field = pickForm.getByTestId('exception-new-object')
  await field.fill('cluster-adm')
  const suggested = pickForm.getByTestId('exception-new-objects')
  const option = suggested.getByTestId('exception-new-object-option').filter({ has: page.getByText('ClusterRoleBinding/cluster-admin', { exact: true }) })
  await expect(option).toBeVisible({ timeout: 10_000 })
  await expect(option).toContainText('ClusterRoleBinding')
  await option.click()
  await expect(field).toHaveValue('ClusterRoleBinding/cluster-admin')
  await expect(suggested).toHaveCount(0)
  await pickForm.getByTestId('exception-new-rule').fill(`other.e2e-pick-${stamp}`)
  await pickForm.getByTestId('exception-new-reason').fill('Picked from the suggestions.')
  await pickForm.getByTestId('exception-new-save').click()
  await expect(pickForm).toHaveCount(0)
  await expect(page).toHaveURL(/#\/aiops\/library\/exceptions\/EX-\d+$/)
  const picked = decodeURIComponent(page.url().split('/').pop()!)
  await expect(page.getByTestId('exception-drawer').getByTestId('exception-details')).toContainText('ClusterRoleBinding/cluster-admin')
  expect((await page.request.delete(`/api/v1/aiops/exceptions/${picked}`, { headers: SAME })).status()).toBeLessThan(300)
})
