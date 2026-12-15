// The Helm tab (Phase 10, HA-01 to HA-19): every release in one table
// with its source and drift, a release's panel with its history, diffs and
// images, the tools an Admin gets and a Viewer does not, and on the kind
// cluster an install from a public git repository through Watson.
import { E2E_VIEWER, signInAs } from './accounts'
import { cluster, inKind, releaseRows, snapshot } from './cluster'
import { serveRepo, type LocalRepo } from './gitrepo'
import { expect, test } from './test'

const SAME = { 'Sec-Fetch-Site': 'same-origin' }
const SHERLOCK_ON = { clusters: { local: true }, model: 'claude-opus-5-5', dailyUSD: 20, monthlyUSD: 200 }
// The git repositories of Administration › Settings › Repositories the Setup cards and the
// new application pick (0.12.1, RP-03).
const REPO = 'e2e-221b'
const EXAMPLES = 'e2e-helm-examples'
const CHART = 'deploy/helm/221b'
// What REPO is: a small repository this machine serves (gitrepo.ts), to a
// console's pod in kind too, so no test of it reads github.com (check-19).
// In kind the install below reads helm/examples there, a small public one.
let local: LocalRepo | undefined
let repoUrl = ''

// The tools need Watson, which runs where Sherlock is on.
test.beforeAll(async ({ browser }) => {
  local = await serveRepo('221b', CHART)
  repoUrl = local.url
  const page = await browser.newPage()
  await page.goto('/#/helm', { waitUntil: 'domcontentloaded' })
  const on = await page.request.put('/api/v1/sherlock/config', { data: SHERLOCK_ON, headers: SAME })
  expect(on.status(), await on.text()).toBe(200)
  for (const [name, url] of [
    [REPO, repoUrl],
    [EXAMPLES, 'https://github.com/helm/examples'],
  ] as const) {
    const listed = await page.request.put(`/api/v1/helm-repositories/${name}`, { data: { kind: 'git', url }, headers: SAME })
    expect(listed.status(), await listed.text()).toBe(200)
  }
  // Its certificate is no CA's: trusted as a person does it, by the fingerprint (CR-16).
  const trusted = await page.request.post(`/api/v1/helm-repositories/${REPO}/trust`, { data: { sha256: local.fingerprint }, headers: SAME })
  expect(trusted.status(), await trusted.text()).toBe(200)
  await page.close()
})

test.afterAll(async ({ browser }) => {
  const page = await browser.newPage()
  await page.goto('/#/helm', { waitUntil: 'domcontentloaded' })
  await page.request.put('/api/v1/sherlock/config', { data: { ...SHERLOCK_ON, clusters: {} }, headers: SAME })
  for (const name of [REPO, EXAMPLES]) await page.request.delete(`/api/v1/helm-repositories/${name}`, { headers: SAME })
  await page.close()
  await local?.close()
})

test('lists every release with its chart, revision, status, drift and source (HA-01)', async ({ page, request }) => {
  const releases = releaseRows(await snapshot(request, ['helm']))
  expect(releases.length).toBeGreaterThan(0)
  await page.goto('/#/helm')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  const table = page.getByTestId('apps-table')
  await expect(table.locator('[data-release]')).toHaveCount(releases.length)
  const first = releases[0]!
  const row = table.locator(`[data-release="${first.key}"]`)
  await expect(row).toContainText(first.name)
  await expect(row).toContainText(first.namespace)
  await expect(row).toContainText(`${first.chart}-${first.chartVersion}`)
  await expect(row).toContainText(String(first.revision))
  // No source kept: no drift and no source.
  await expect(row).toContainText('—')
  const ok = await request.get('/api/v1/apps')
  expect(ok.status()).toBe(200)
  expect(await ok.json()).toEqual([])
})

test('a release opens beside the table: overview, history with a diff of two revisions, and images (HA-14 to HA-17)', async ({ page, request }) => {
  const releases = releaseRows(await snapshot(request, ['helm']))
  const multi = releases.find((r) => r.revisions > 1) ?? releases[0]!
  await page.goto('/#/helm')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.getByTestId('apps-table').locator(`[data-release="${multi.key}"]`).click()
  await expect(page).toHaveURL(new RegExp(`#/helm/${multi.namespace}/${multi.name}`))
  const panel = page.getByTestId('app-panel')
  await expect(panel.getByTestId('app-title')).toContainText(multi.name)
  await expect(panel.getByTestId('app-source-line')).toContainText('keeps no source')
  // The table folds into the side list, with the Helm tab's details.
  await expect(page.getByTestId('apps-table').getByRole('columnheader', { name: /^Source/ })).toHaveCount(0)
  await expect(page.getByTestId('apps-table').locator('.rk-rrow', { hasText: multi.name })).toContainText(`${multi.chart}-${multi.chartVersion}`)
  await expect(page.getByTestId('apps-addons')).toBeVisible()
  // The panel shows what the Helm tab shows: the cards and the pods section.
  await expect(panel.getByTestId('release-cards')).toBeVisible()
  await panel.locator('[data-subtab="pods"]').click()
  await expect(panel.getByRole('heading', { name: 'Pods in this release' })).toBeVisible()

  await panel.locator('[data-subtab="history"]').click()
  await expect(panel.locator('[data-revision]')).toHaveCount(multi.revisions)
  // The revisions Helm still keeps, newest first: a release's history need not start at 1.
  const hist = ((await (await request.get(`/api/v1/helm/${multi.namespace}/${multi.name}`)).json()) as { history: { revision: number }[] }).history.map((h) => h.revision)
  const [newest, before] = [hist[0]!, hist[1]!]
  if (multi.revisions > 1) {
    // A revision's wrench: Diff… opens the diff against the revision before it, in a dialog large enough to read.
    await panel.getByTestId(`revision-tools-${newest}`).click()
    await page.getByTestId('revision-tool-diff').click()
    const dlg = page.getByTestId('diff-dialog')
    await expect(dlg.getByTestId('diff-from')).toHaveValue(String(before))
    await expect(dlg.getByTestId('diff-to')).toHaveValue(String(newest))
    await expect(dlg.getByTestId('app-diff').or(dlg.getByTestId('app-diff-same'))).toBeVisible({ timeout: 15_000 })
    const box = (await dlg.boundingBox())!
    expect(box.height).toBeGreaterThan(500)
    await page.keyboard.press('Escape')
    await expect(dlg).toHaveCount(0)
    // The current revision's menu cannot roll back; an older one's hands helm rollback to Watson as a card (M-03).
    await panel.getByTestId(`revision-tools-${newest}`).click()
    await expect(page.getByTestId('revision-tool-rollback')).toHaveAttribute('aria-disabled', 'true')
    await expect(page.getByTestId('revision-tool-rollback')).toContainText('runs now')
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('revision-menu')).toHaveCount(0)
    await panel.getByTestId(`revision-tools-${before}`).click()
    await page.getByTestId('revision-tool-rollback').click()
    const card = page.getByTestId('watson').getByTestId('watson-card').last()
    await expect(card).toHaveAttribute('data-command', `helm rollback ${multi.name} ${before} -n ${multi.namespace}`, { timeout: 15_000 })
    await card.getByTestId('watson-discard').click()
  }
  const images = await request.get(`/api/v1/apps/${multi.namespace}/${multi.name}/images`)
  expect(images.status()).toBe(200)
  const list = (await images.json()) as { revision: number; images: { image: string }[] }
  await panel.locator('[data-subtab="images"]').click()
  if (list.images.length) await expect(panel.getByTestId('app-images').locator('[data-image]')).toHaveCount(list.images.length)
  else await expect(panel).toContainText('runs no container')

  // Close returns to the full table.
  await panel.getByTestId('app-close').click()
  await expect(page).toHaveURL(/#\/helm$/)
  await expect(page.getByTestId('apps-table').getByRole('columnheader', { name: /^Source/ })).toBeVisible()
})

test('a source is set in place from a listed git repository, one added that is not https is refused, and it is forgotten; a Viewer may do none of it (HA-02, HA-11, RP-03)', async ({ page, request, browser }) => {
  const releases = releaseRows(await snapshot(request, ['helm']))
  const r = releases[0]!
  // A record a failed run left behind would get in the way.
  await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
  await page.goto(`/#/helm/${r.namespace}/${r.name}`)
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  const panel = page.getByTestId('app-panel')
  await expect(panel.getByTestId('app-source-state')).toHaveText('Not set')
  // Save with a field missing reports it and keeps what was typed, across a reload (round 2 review).
  await panel.getByTestId('app-src-path').fill('deploy/helm/221b')
  await panel.getByTestId('app-src-save').click()
  await expect(panel.getByTestId('app-source-state')).toContainText('needs a repository and a branch or tag')
  await page.reload()
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await expect(panel.getByTestId('app-src-path')).toHaveValue('deploy/helm/221b')
  await expect(panel.getByTestId('app-source-state')).toContainText('needs a repository and a branch or tag')
  await panel.getByTestId('app-src-ref').fill('main')
  await panel.getByTestId('app-src-ref').blur()
  // A repository added here must be https: refused, said why, nothing listed.
  await panel.getByTestId('app-src-repository-select').selectOption('__add')
  const add = panel.getByTestId('app-src-repository-new')
  await add.getByTestId('app-src-repository-new-url').fill('http://github.com/ucesys/221b')
  await add.getByTestId('app-src-repository-new-name').fill('e2e-not-https')
  await expect(add.getByTestId('app-src-repository-new-credential-select')).toHaveValue('')
  await add.getByTestId('app-src-repository-new-save').click()
  await expect(add.getByTestId('app-src-repository-new-error')).toContainText('https://')
  await add.getByRole('button', { name: 'Cancel' }).click()
  // The listed one, public: picked, it saves with the path and branch typed. A deployed release has no create-namespace box.
  await expect(panel.getByTestId('app-src-create-ns')).toHaveCount(0)
  await panel.getByTestId('app-src-repository-select').selectOption(REPO)
  await expect(panel.getByTestId('app-src-repository-hint')).toContainText('Public: no credential')
  // A save reads the repository, once per save in a row.
  await expect(panel.getByTestId('app-source-state')).toHaveText('Saved', { timeout: 30_000 })
  await expect(panel.getByTestId('app-source-line')).toContainText(`${repoUrl.replace('https://', '')}/${CHART} @ main`)
  try {
    const list = await request.get('/api/v1/apps')
    const apps = (await list.json()) as { namespace: string; name: string; source: { repo: string; ref: string; refKind: string }; ignoreDefaults?: boolean }[]
    expect(apps.find((a) => a.name === r.name)?.source).toEqual({ repo: repoUrl, repository: REPO, path: 'deploy/helm/221b', ref: 'main', refKind: 'branch' })
    await panel.getByTestId(`app-tools-${r.namespace}-${r.name}`).click()
    await expect(page.getByTestId('app-tool-upgrade')).not.toHaveAttribute('aria-disabled', 'true')
    await page.keyboard.press('Escape')
    // The deploy options save at once (R2-08, R2-09).
    await expect(panel.getByTestId('app-deploy-options')).toContainText('Applied lowest first')
    await panel.getByTestId('app-src-ignore-defaults').check()
    await expect(panel.getByTestId('app-deploy-options-state')).toContainText('Saved', { timeout: 10_000 })
    expect(((await (await request.get('/api/v1/apps')).json()) as typeof apps).find((a) => a.name === r.name)?.ignoreDefaults).toBe(true)
    // The values save by themselves, and show at once.
    await panel.locator('[data-subtab="values"]').click()
    await panel.getByTestId('app-values').fill('replicaCount: 2\n')
    await expect(panel.getByTestId('app-values-state')).toHaveText('Saved', { timeout: 10_000 })
    await page.reload()
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    await page.getByTestId('app-panel').locator('[data-subtab="values"]').click()
    await expect(page.getByTestId('app-panel').getByTestId('app-values')).toContainText('replicaCount: 2')

    const me = (await (await request.get('/api/v1/me')).json()) as { mode: string }
    if (me.mode !== 'none') {
      const viewer = await signInAs(browser, E2E_VIEWER)
      try {
        await viewer.goto('/#/helm')
        await expect(viewer.getByTestId('cluster-state')).toHaveText('Connected')
        await expect(viewer.getByTestId('apps-new')).toHaveCount(0)
        await expect(viewer.locator('[data-testid^="app-tools-"]')).toHaveCount(0)
        const refused = await viewer.request.post('/api/v1/apps', { data: { namespace: 'web', name: 'nope', source: { repo: 'https://github.com/ucesys/221b', ref: 'main', refKind: 'branch' } }, headers: SAME })
        expect(refused.status()).toBe(403)
      } finally {
        await viewer.context().close()
      }
    }
  } finally {
    const forget = await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
    expect([204, 404]).toContain(forget.status())
  }
})

test('an application gets its own commands: added from the Tools menu, shown, run, renamed and deleted (asked October 30, 2026)', async ({ page, request }) => {
  const releases = releaseRows(await snapshot(request, ['helm']))
  const r = releases[0]!
  await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
  const saved = await request.put(`/api/v1/apps/${r.namespace}/${r.name}`, { data: { source: { repo: repoUrl, path: CHART, ref: 'main', refKind: 'branch' } }, headers: SAME })
  expect(saved.status(), await saved.text()).toBe(200)
  try {
    await page.goto(`/#/helm/${r.namespace}/${r.name}`)
    await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
    const panel = page.getByTestId('app-panel')
    await expect(panel.getByTestId('app-source-line')).not.toContainText('keeps no source')
    const tools = panel.getByTestId(`app-tools-${r.namespace}-${r.name}`)
    await tools.click()
    await expect(page.getByTestId('app-tool-upgrade')).toContainText('Redeploy…')
    await page.getByTestId('app-tool-newCommand').click()
    const dlg = page.getByTestId('command-dialog')
    await expect(dlg).toHaveAttribute('data-mode', 'new')
    await dlg.getByTestId('command-name').fill('Scale up')
    await dlg.getByTestId('command-note').fill('three pods')
    await dlg.getByTestId('command-params').fill('replicaCount=3\nimage.tag=v2')
    await dlg.getByTestId('command-save').click()
    await expect(dlg).toHaveCount(0)
    // In the menu now, with its note; picked, it shows what it does.
    await tools.click()
    const item = page.getByTestId('app-tool-command:Scale up')
    await expect(item).toContainText('three pods')
    await item.click()
    await expect(dlg).toHaveAttribute('data-mode', 'run')
    await expect(dlg.getByTestId('command-shown-params')).toContainText('replicaCount=3')
    // Renamed and changed.
    await dlg.getByTestId('command-edit').click()
    await dlg.getByTestId('command-name').fill('Scale up more')
    await dlg.getByTestId('command-params').fill('replicaCount=5')
    await dlg.getByTestId('command-save').click()
    await expect(dlg).toHaveCount(0)
    const rec = (await (await request.get(`/api/v1/apps/${r.namespace}/${r.name}`)).json()) as { commands: { name: string; params: string[] }[] }
    expect(rec.commands).toEqual([expect.objectContaining({ name: 'Scale up more', params: ['replicaCount=5'] })])
    // The same name again, in another case, is refused.
    const dup = await request.put(`/api/v1/apps/${r.namespace}/${r.name}/commands/other`, { data: { name: 'scale UP more', params: ['a=b'] }, headers: SAME })
    expect(dup.status()).toBe(409)
    // Run: the card goes to Watson, and the dialog closes.
    await tools.click()
    await page.getByTestId('app-tool-command:Scale up more').click()
    await dlg.getByTestId('command-run').click()
    await expect(dlg).toHaveCount(0)
    // Deleted, in two presses.
    await tools.click()
    await page.getByTestId('app-tool-command:Scale up more').click()
    await dlg.getByTestId('command-delete').click()
    await expect(dlg.getByTestId('command-delete')).toContainText('really')
    await dlg.getByTestId('command-delete').click()
    await expect(dlg).toHaveCount(0)
    await tools.click()
    await expect(page.getByTestId('app-tool-newCommand')).toBeVisible()
    await expect(page.getByTestId('app-tool-command:Scale up more')).toHaveCount(0)
    await page.keyboard.press('Escape')
  } finally {
    await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
  }
})

test('every dialog and drawer closes with Cancel, its cross and Escape', async ({ page, request }) => {
  const releases = releaseRows(await snapshot(request, ['helm']))
  const r = releases[0]!
  await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
  await page.goto('/#/helm')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  // New application: Cancel, then Escape.
  await page.getByTestId('apps-new').click()
  const dlg = page.getByTestId('app-dialog')
  await expect(dlg).toBeVisible()
  await dlg.getByRole('button', { name: 'Cancel' }).click()
  await expect(dlg).toHaveCount(0)
  await page.getByTestId('apps-new').click()
  await expect(dlg).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(dlg).toHaveCount(0)
  // A release's panel: the Upgrade dialog and the Uninstall confirmation, from the wrench.
  await page.getByTestId('apps-table').locator(`[data-release="${r.key}"]`).click()
  const panel = page.getByTestId('app-panel')
  await panel.getByTestId('app-src-ref').fill('main')
  await panel.getByTestId('app-src-ref').blur()
  await panel.getByTestId('app-src-repository-select').selectOption(REPO)
  // A save reads the repository, once per save in a row.
  await expect(panel.getByTestId('app-source-state')).toHaveText('Saved', { timeout: 30_000 })
  try {
    // The release was not deployed from that source: behind it (M-05).
    await expect(panel.getByTestId('app-behind')).toBeVisible({ timeout: 10_000 })
    await expect(panel.getByTestId('app-behind-note')).toHaveCount(0)
    await panel.getByTestId(`app-tools-${r.namespace}-${r.name}`).click()
    await page.getByTestId('app-tool-upgrade').click()
    await expect(dlg).toHaveAttribute('data-mode', 'upgrade')
    await expect(dlg).toContainText('Redeploy from the source')
    await dlg.getByRole('button', { name: 'Cancel' }).click()
    await expect(dlg).toHaveCount(0)
    await panel.getByTestId(`app-tools-${r.namespace}-${r.name}`).click()
    await page.getByTestId('app-tool-upgrade').click()
    await expect(dlg).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(dlg).toHaveCount(0)
    await panel.getByTestId(`app-tools-${r.namespace}-${r.name}`).click()
    await page.getByTestId('app-tool-uninstall').click()
    const confirm = page.getByTestId('confirm')
    await expect(confirm).toContainText('Uninstall release')
    await confirm.getByRole('button', { name: 'Cancel' }).click()
    await expect(confirm).toHaveCount(0)
  } finally {
    await request.delete(`/api/v1/apps/${r.namespace}/${r.name}?record=1`, { headers: SAME })
  }
  // The panel's cross.
  await panel.getByTestId('app-close').click()
  await expect(panel).toHaveCount(0)
  await expect(page).toHaveURL(/#\/helm$/)
  // New Secret and New namespace, on the Namespaces tab.
  await page.goto('/#/namespaces/default?kinds=Secret')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.getByTestId('secret-new').click()
  const secret = page.getByTestId('secret-dialog')
  await expect(secret).toBeVisible()
  await secret.getByRole('button', { name: 'Cancel' }).click()
  await expect(secret).toHaveCount(0)
  await page.getByTestId('secret-new').click()
  await page.keyboard.press('Escape')
  await expect(secret).toHaveCount(0)
  await page.getByTestId('namespace-new').click()
  const ns = page.getByTestId('namespace-dialog')
  await expect(ns).toBeVisible()
  await ns.getByRole('button', { name: 'Cancel' }).click()
  await expect(ns).toHaveCount(0)
  await page.getByTestId('namespace-new').click()
  await page.keyboard.press('Escape')
  await expect(ns).toHaveCount(0)
})

test('installs a chart from a public git repository through Watson, checks its drift and images, and uninstalls it (HA-04 to HA-09, HA-15)', async ({ page, request }) => {
  test.skip(!inKind, 'needs a real cluster and the internet')
  test.setTimeout(240_000)
  await page.goto('/#/helm')
  await expect(page.getByTestId('cluster-state')).toHaveText('Connected')
  await page.request.put('/api/v1/watson/config', { data: { twoPerson: false }, headers: SAME })
  const ns = 'e2e-apps'
  const name = 'hello'
  await page.getByTestId('apps-new').click()
  const dlg = page.getByTestId('app-dialog')
  await dlg.getByTestId('app-namespace').fill(ns)
  await dlg.getByTestId('app-name').fill(name)
  // Picking the listed repository looks it over: the chart's path and the branch fill themselves (M-07, RP-03).
  await dlg.getByTestId('app-git-repository-select').selectOption(EXAMPLES)
  await expect(dlg.getByTestId('app-inspect')).toHaveAttribute('data-state', 'done', { timeout: 60_000 })
  await expect(dlg.getByTestId('app-path')).toHaveValue('charts/hello-world')
  await dlg.getByTestId('app-path').fill('charts/hello-world')
  await dlg.getByTestId('app-load-refs').click()
  await expect(dlg.getByTestId('app-ref')).toBeVisible({ timeout: 60_000 })
  await dlg.getByTestId('app-ref').selectOption('branch:main')
  await dlg.getByTestId('app-create-ns').check()
  await dlg.getByTestId('app-params').fill('replicaCount=1')
  await dlg.getByTestId('app-submit').click()
  await expect(dlg).toHaveCount(0)
  // The install is a card: read, then approved.
  const card = page
    .getByTestId('watson')
    .locator('[data-testid=watson-card]')
    .filter({ hasText: `helm install ${name}` })
  await expect(card.getByTestId('watson-approve')).toBeEnabled({ timeout: 90_000 })
  await card.getByTestId('watson-approve').click()
  try {
    const row = page.getByTestId('apps-table').locator(`[data-release="${ns}/${name}"]`)
    await expect(row).toBeVisible({ timeout: 120_000 })
    await expect(row).toContainText('github.com/helm/examples/charts/hello-world @ main')
    await row.click()
    const panel = page.getByTestId('app-panel')
    await expect(panel.getByTestId('app-source-state')).toHaveText('Saved')
    await expect(page.getByTestId('apps-table').locator('.rk-rrow', { hasText: name })).toBeVisible()
    await panel.locator('[data-subtab="images"]').click()
    await expect(panel.getByTestId('app-images')).toContainText('nginx', { timeout: 30_000 })
    const log = JSON.stringify(await cluster.auditLog())
    expect(log).toContain('app.save')
    expect(log).toContain(`helm install hello --git ${EXAMPLES} --path 'charts/hello-world' --ref main -n e2e-apps --app --create-namespace`)
  } finally {
    const res = await request.delete(`/api/v1/apps/${ns}/${name}`, { headers: SAME })
    expect([202, 404]).toContain(res.status())
    const gone = page
      .getByTestId('watson')
      .locator('[data-testid=watson-card]')
      .filter({ hasText: `helm uninstall ${name}` })
    await expect(gone.getByTestId('watson-approve')).toBeEnabled({ timeout: 60_000 })
    await gone.getByTestId('watson-approve').click()
    await expect(page.getByTestId('apps-table').locator(`[data-release="${ns}/${name}"]`)).toHaveCount(0, { timeout: 120_000 })
  }
})
